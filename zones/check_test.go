package zones

import (
	"bytes"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

const checkApex = `"": {"ns": ["ns1.example.net", "ns2.example.net"]}`

func TestCheckSampleZones(t *testing.T) {
	files, err := filepath.Glob("../dns/*.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no zone files in ../dns")
	}

	for _, f := range files {
		origin := strings.TrimSuffix(filepath.Base(f), ".json")
		t.Run(origin, func(t *testing.T) {
			fh, err := os.Open(f)
			if err != nil {
				t.Fatal(err)
			}
			defer fh.Close()

			err = Check(origin, fh)

			// test.example.org leaves out the apex NS records on purpose
			if origin == "test.example.org" {
				if err == nil || !strings.Contains(err.Error(), "no NS records") {
					t.Fatalf("expected a missing NS records error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestCheck(t *testing.T) {
	tests := []struct {
		name string
		zone string
		// want lists a substring for each error Check should return.
		want []string
		// serverLoads is whether ReadZoneFile loads the zone anyway.
		serverLoads bool
	}{
		{
			name:        "valid",
			zone:        `{"data": {` + checkApex + `, "www": {"a": [["192.0.2.1", 10]]}}}`,
			serverLoads: true,
		},
		{
			name:        "targeting without a geo provider",
			zone:        `{"targeting": "@ country asn", "data": {` + checkApex + `, "www": {"closest": true, "a": [["192.0.2.1", 10]]}}}`,
			serverLoads: true,
		},
		{
			name: "JSON syntax error",
			zone: "{\n  \"data\": {,\n}",
			want: []string{"line 2, column"},
		},
		{
			name: "not an object",
			zone: `["data"]`,
			want: []string{"parsing JSON"},
		},
		{
			name:        "extra data",
			zone:        `{"data": {` + checkApex + `}} {}`,
			want:        []string{"extra data"},
			serverLoads: true,
		},
		{
			name:        "unsupported record type",
			zone:        `{"data": {` + checkApex + `, "www": {"aaa": ["192.0.2.1"]}}}`,
			want:        []string{"label 'www': unsupported record type 'aaa'"},
			serverLoads: true,
		},
		{
			name:        "unknown logger",
			zone:        `{"logging": {"syslog": true}, "data": {` + checkApex + `}}`,
			want:        []string{"unknown logger option 'syslog'"},
			serverLoads: true,
		},
		{
			name:        "no apex NS records",
			zone:        `{"data": {"www": {"a": [["192.0.2.1"]]}}}`,
			want:        []string{"no NS records"},
			serverLoads: true,
		},
		{
			name:        "empty apex NS list",
			zone:        `{"data": {"": {"ns": []}}}`,
			want:        []string{"no NS records"},
			serverLoads: true,
		},
		{
			name:        "NS names syntax",
			zone:        `{"data": {"": {"ns": {"ns1.example.net": "192.0.2.53"}}}}`,
			want:        []string{"label '': ns record 1: values in the NS names syntax are not supported; '192.0.2.53' for 'ns1.example.net' is ignored"},
			serverLoads: true,
		},
		{
			name:        "health reference without a name",
			zone:        `{"data": {` + checkApex + `, "www": {"health": {}, "a": [["192.0.2.1"]]}}}`,
			want:        []string{"label 'www': health: could not setup reference to health check: name or type required"},
			serverLoads: true,
		},
		{
			name:        "health reference is not an object",
			zone:        `{"data": {` + checkApex + `, "www": {"health": "tcp", "a": [["192.0.2.1"]]}}}`,
			want:        []string{"label 'www': health: expected object, got string"},
			serverLoads: true,
		},
		{
			name: "health reference with a bad name",
			zone: `{"data": {` + checkApex + `, "www": {"health": {"name": false}, "a": [["192.0.2.1"]]}}}`,
			want: []string{"label 'www': health: could not setup reference to health check: name: can't convert false (boolean) to string"},
		},
		{
			name:        "SRV port not an integer",
			zone:        `{"data": {` + checkApex + `, "_ntp._udp": {"srv": [{"target": "ntp.example.net.", "port": 65535.5}]}}}`,
			want:        []string{"label '_ntp._udp': srv record 1: port 65535.5 is not an integer"},
			serverLoads: true,
		},
		{
			name:        "MX preference out of range",
			zone:        `{"data": {"": {"ns": ["ns1.example.net"], "mx": [{"mx": "mx.example.net", "preference": 70000}]}}}`,
			want:        []string{"label '': mx record 1: preference 70000 is out of range"},
			serverLoads: true,
		},
		{
			name:        "negative weight",
			zone:        `{"data": {` + checkApex + `, "www": {"a": [["192.0.2.1", -5]]}}}`,
			want:        []string{"label 'www': a record 1: weight -5 is negative"},
			serverLoads: true,
		},
		{
			name:        "negative label ttl",
			zone:        `{"data": {` + checkApex + `, "www": {"ttl": -1, "a": [["192.0.2.1"]]}}}`,
			want:        []string{"label 'www': ttl: -1 is negative"},
			serverLoads: true,
		},
		{
			name:        "negative zone ttl",
			zone:        `{"ttl": -5, "data": {` + checkApex + `}}`,
			want:        []string{"ttl -5 is negative"},
			serverLoads: true,
		},
		{
			name:        "zone ttl that wraps to zero",
			zone:        `{"ttl": 4294967296, "data": {` + checkApex + `}}`,
			want:        []string{"ttl 4294967296 is larger than 2147483647"},
			serverLoads: true,
		},
		{
			name:        "label ttl above the RFC 2181 maximum",
			zone:        `{"data": {` + checkApex + `, "www": {"ttl": 2147483648, "a": [["192.0.2.1"]]}}}`,
			want:        []string{"label 'www': ttl: 2147483648 is larger than 2147483647"},
			serverLoads: true,
		},
		{
			name:        "empty NS target",
			zone:        `{"data": {"": {"ns": ["", "ns1.example.net"]}}}`,
			want:        []string{"label '': ns record 1: NS record without a target"},
			serverLoads: true,
		},
		{
			name:        "empty NS target as an object key",
			zone:        `{"data": {"": {"ns": {"": null, "ns1.example.net": null}}}}`,
			want:        []string{"label '': ns record 1: NS record without a target"},
			serverLoads: true,
		},
		{
			name:        "equivalent IPv6 targets",
			zone:        `{"targeting":"ip","data":{` + checkApex + `, "www.[2001:0db8::1]": {"a": [["192.0.2.1"]]}, "www.[2001:db8::1]": {"a": [["192.0.2.2"]]}}}`,
			want:        []string{"label 'www.[2001:db8::1]': replaces another label with the same IPv6 target"},
			serverLoads: true,
		},
		{
			name:        "labels that differ only in case",
			zone:        `{"data": {` + checkApex + `, "WWW": {"a": [["192.0.2.1"]]}, "www": {"a": [["192.0.2.2"]]}}}`,
			want:        []string{"label 'www': replaces another label that differs only in case"},
			serverLoads: true,
		},
		{
			name:        "weight of the wrong type",
			zone:        `{"data": {` + checkApex + `, "www": {"a": [["192.0.2.1", true]]}}}`,
			want:        []string{"label 'www': a record 1: weight must be a number, got boolean; it is ignored"},
			serverLoads: true,
		},
		{
			name:        "PTR as a string",
			zone:        `{"data": {` + checkApex + `, "2": {"ptr": "host.example.com."}}}`,
			want:        []string{"label '2': ptr record 1: expected array or object, got string; the record has no target"},
			serverLoads: true,
		},
		{
			name:        "PTR without a target",
			zone:        `{"data": {` + checkApex + `, "2": {"ptr": [{"ptr": ""}]}}}`,
			want:        []string{"label '2': ptr record 1: PTR record without a target"},
			serverLoads: true,
		},
		{
			name:        "CNAME in the object syntax",
			zone:        `{"data": {` + checkApex + `, "www": {"cname": {"target.example.com.": null}}}}`,
			want:        []string{"label 'www': cname record 1: expected string, array or object, got object entry; the record has no target"},
			serverLoads: true,
		},
		{
			name:        "MX with a null weight",
			zone:        `{"data": {"": {"ns": ["ns1.example.net"], "mx": [{"mx": "mx.example.net", "weight": null}]}}}`,
			serverLoads: true,
		},
		{
			name:        "health reference with a number type",
			zone:        `{"data": {` + checkApex + `, "www": {"health": {"type": 5}, "a": [["192.0.2.1"]]}}}`,
			serverLoads: true,
		},
		{
			name:        "null document",
			zone:        `null`,
			want:        []string{"no NS records"},
			serverLoads: true,
		},
		{
			name: "A record in the object syntax",
			zone: `{"data": {` + checkApex + `, "www": {"a": {"192.0.2.1": null}}}}`,
			want: []string{"label 'www': a record 1: expected array or object, got object entry"},
		},
		{
			name: "NS object with a number value",
			zone: `{"data": {"": {"ns": {"ns1.example.net": 5}}}}`,
			want: []string{"label '': ns: value for 'ns1.example.net' must be a string or null, got number", "no NS records"},
		},
		{
			name: "data is not an object",
			zone: `{"data": []}`,
			want: []string{"data: expected object, got array", "no NS records"},
		},
		{
			name: "data is null",
			zone: `{"data": null}`,
			want: []string{"data: expected object, got null", "no NS records"},
		},
		{
			name: "logging is not an object",
			zone: `{"logging": true, "data": {` + checkApex + `}}`,
			want: []string{"logging: expected object, got boolean"},
		},
		{
			name: "label closest is not a boolean",
			zone: `{"data": {` + checkApex + `, "www": {"closest": "yes", "a": [["192.0.2.1"]]}}}`,
			want: []string{"label 'www': closest: expected boolean, got string"},
		},
		{
			name: "health reference with a null name",
			zone: `{"data": {` + checkApex + `, "www": {"health": {"name": null}, "a": [["192.0.2.1"]]}}}`,
			want: []string{"label 'www': health: could not setup reference to health check: name: can't convert <nil> (null) to string"},
		},
		{
			name: "alias is not a string",
			zone: `{"data": {` + checkApex + `, "www": {"alias": [["x"]]}}}`,
			want: []string{"label 'www': alias record 1: expected string, got array"},
		},
		{
			name: "SRV without target",
			zone: `{"data": {` + checkApex + `, "_ntp._udp": {"srv": [{"port": 123}]}}}`,
			want: []string{"label '_ntp._udp': srv record 1: missing 'target'"},
		},
		{
			name: "empty record array",
			zone: `{"data": {` + checkApex + `, "www": {"a": [[]]}}}`,
			want: []string{"label 'www': a record 1: empty array"},
		},
		{
			name: "record value is a number",
			zone: `{"data": {` + checkApex + `, "www": {"a": 5}}}`,
			want: []string{"label 'www': a: expected array, got number"},
		},
		{
			name: "empty SPF record",
			zone: `{"data": {` + checkApex + `, "www": {"spf": [{"spf": ""}]}}}`,
			want: []string{"label 'www': spf record 1: zero length SPF record"},
		},
		{
			name: "bad A record",
			zone: `{"data": {` + checkApex + `, "www": {"a": [["192.0.2.300"]]}}}`,
			want: []string{`label 'www': a record 1: bad A record "192.0.2.300"`},
		},
		{
			name: "IPv6 address in A record",
			zone: `{"data": {` + checkApex + `, "www": {"a": [["2001:db8::1"]]}}}`,
			want: []string{"not IPv4"},
		},
		{
			name: "number for address",
			zone: `{"data": {` + checkApex + `, "www": {"a": [[192]]}}}`,
			want: []string{"expected string as the first element, got number"},
		},
		{
			name: "bad weight",
			zone: `{"data": {` + checkApex + `, "www": {"a": [["192.0.2.1", "heavy"]]}}}`,
			want: []string{`weight: can't convert "heavy" to integer`},
		},
		{
			name: "MX without mx",
			zone: `{"data": {"": {"ns": ["ns1.example.net"], "mx": [{"preference": 10}]}}}`,
			want: []string{"label '': mx record 1: missing 'mx'"},
		},
		{
			name: "empty TXT record",
			zone: `{"data": {` + checkApex + `, "www": {"txt": [""]}}}`,
			want: []string{"label 'www': txt record 1: zero length TXT record"},
		},
		{
			name: "bad targeting",
			zone: `{"targeting": "@ planet", "data": {` + checkApex + `}}`,
			want: []string{"parsing targeting '@ planet'"},
		},
		{
			name: "several bad targeting options",
			zone: `{"targeting": "planet @ galaxy", "data": {` + checkApex + `}}`,
			want: []string{
				"parsing targeting 'planet @ galaxy': unknown targeting option 'planet'",
				"parsing targeting 'planet @ galaxy': unknown targeting option 'galaxy'",
			},
		},
		{
			name: "wrong type for ttl",
			zone: `{"ttl": true, "data": {` + checkApex + `}}`,
			want: []string{"ttl: can't convert true (boolean) to integer"},
		},
		{
			name: "label is not an object",
			zone: `{"data": {` + checkApex + `, "www": ["192.0.2.1"]}}`,
			want: []string{"label 'www': expected object, got array"},
		},
		{
			name: "every problem is returned",
			zone: `{"data": {"www": {"a": [["192.0.2.300"], ["192.0.2.1"], ["2001:db8::1"]], "aaa": []}}}`,
			want: []string{
				`a record 1: bad A record "192.0.2.300"`,
				`a record 3: bad A record "2001:db8::1" (not IPv4)`,
				"unsupported record type 'aaa'",
				"no NS records",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logged bytes.Buffer
			prev := log.Writer()
			log.SetOutput(&logged)
			t.Cleanup(func() { log.SetOutput(prev) })

			err := Check("example.com", strings.NewReader(tt.zone))
			if logged.Len() > 0 {
				t.Errorf("Check logged %q", logged.String())
			}

			var errs []error
			if err != nil {
				joined, ok := err.(interface{ Unwrap() []error })
				if !ok {
					t.Fatalf("expected an errors.Join error, got %T: %v", err, err)
				}
				errs = joined.Unwrap()
			}
			assertProblems(t, errs, tt.want)

			fileName := filepath.Join(t.TempDir(), "example.com.json")
			if err := os.WriteFile(fileName, []byte(tt.zone), 0o644); err != nil {
				t.Fatal(err)
			}
			err = NewZone("example.com").ReadZoneFile(fileName)
			if tt.serverLoads && err != nil {
				t.Errorf("ReadZoneFile: unexpected error: %v", err)
			}
			if tt.serverLoads {
				// the server logs what Check returns
				for _, w := range tt.want {
					if !strings.Contains(logged.String(), w) {
						t.Errorf("ReadZoneFile didn't log %q; logged %q", w, logged.String())
					}
				}
			}
			if !tt.serverLoads && err == nil {
				t.Errorf("ReadZoneFile: expected an error")
			}
		})
	}
}

func TestCheckReadError(t *testing.T) {
	readErr := errors.New("read failed")
	err := Check("example.com", iotest.ErrReader(readErr))
	if !errors.Is(err, readErr) {
		t.Fatalf("expected the read error, got %v", err)
	}
}

// assertProblems checks that there is one problem for each string in want,
// in order, and that it contains that string.
func assertProblems(t *testing.T, errs []error, want []string) {
	t.Helper()
	if len(errs) != len(want) {
		t.Fatalf("got %d problems, want %d: %v", len(errs), len(want), errs)
	}
	for i, w := range want {
		if !strings.Contains(errs[i].Error(), w) {
			t.Errorf("problem %d = %q, want it to contain %q", i, errs[i], w)
		}
	}
}

// FuzzCheck makes sure Check reports problems as errors rather than
// panicking. parse recovers from a panic and reports it as errInternal.
func FuzzCheck(f *testing.F) {
	files, err := filepath.Glob("../dns/*.json")
	if err != nil {
		f.Fatal(err)
	}
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Add([]byte(`{"data": {"": {"ns": []}, "www": {"a": [[]], "mx": [{}], "srv": [{"target": 1}]}}}`))

	f.Fuzz(func(t *testing.T, b []byte) {
		err := Check("example.com", bytes.NewReader(b))
		if errors.Is(err, errInternal) {
			t.Fatalf("Check panicked: %v", err)
		}
	})
}
