package zones

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"math"
	"net/netip"
	"os"
	"runtime/debug"
	"slices"
	"sort"
	"strings"

	"github.com/abh/geodns/v3/health"
	"github.com/abh/geodns/v3/targeting"
	"github.com/abh/geodns/v3/targeting/geo"
	"github.com/abh/geodns/v3/typeutil"

	dns "codeberg.org/miekg/dns"
	"codeberg.org/miekg/dns/dnsutil"
	"codeberg.org/miekg/dns/rdata"
	"github.com/abh/errorutil"
)

// ZoneList maps domain names to zone data
type ZoneList map[string]*Zone

var recordTypes = map[string]uint16{
	"a":     dns.TypeA,
	"aaaa":  dns.TypeAAAA,
	"alias": dns.TypeMF,
	"cname": dns.TypeCNAME,
	"mx":    dns.TypeMX,
	"ns":    dns.TypeNS,
	"txt":   dns.TypeTXT,
	"spf":   dns.TypeSPF,
	"srv":   dns.TypeSRV,
	"ptr":   dns.TypePTR,
}

// Check reads JSON zone data for origin from r and returns every problem
// it finds, joined with errors.Join, or nil if there are none.
//
// Check doesn't log and doesn't use the geo provider, so it can run
// outside the server. It doesn't check whether the server's geo provider
// supports the zone's targeting. It is stricter than the server: problems
// that ReadZoneFile only logs (an unsupported record type, a zone without
// NS records, and so on) are errors here, too. Within one record, only the
// first bad field is reported.
//
// origin is the zone name without a trailing dot, as ReadZoneFile's caller
// derives it from the file name ("example.com" for example.com.json).
func Check(origin string, r io.Reader) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("reading zone data: %w", err)
	}
	problems := NewZone(origin).parse(b)
	errs := make([]error, 0, len(problems))
	for _, p := range problems {
		errs = append(errs, p.err)
	}
	return errors.Join(errs...)
}

// ReadZoneFile reads the zone from fileName. It returns an error if the
// zone can't be loaded. Problems that don't stop the zone from loading are
// logged; Check returns those as errors.
func (zone *Zone) ReadZoneFile(fileName string) (zerr error) {
	// parse recovers from its own panics; this covers the geo provider
	// calls below, so a reload can't take the server down.
	defer func() {
		if r := recover(); r != nil {
			zerr = fmt.Errorf("reading %s failed: %v\n%s", fileName, r, debug.Stack())
		}
	}()

	fh, err := os.Open(fileName)
	if err != nil {
		return err
	}
	defer fh.Close()

	fileInfo, err := fh.Stat()
	if err != nil {
		log.Printf("Could not stat '%s': %s", fileName, err)
	} else {
		zone.Options.Serial = int(fileInfo.ModTime().Unix())
	}

	b, err := io.ReadAll(fh)
	if err != nil {
		return fmt.Errorf("reading %s: %w", fileName, err)
	}

	var errs []error
	for _, p := range zone.parse(b) {
		if p.fatal {
			errs = append(errs, p.err)
			continue
		}
		log.Printf("zone '%s': %s", zone.Origin, p.err)
	}
	if len(errs) > 0 {
		return fmt.Errorf("reading %s: %w", fileName, errors.Join(errs...))
	}

	if zone.Options.Targeting == 0 && !zone.HasClosest {
		// no targeting requested
		return nil
	}

	g := targeting.Geo()
	if g == nil {
		log.Printf("zone '%s': no geo provider configured", zone.Origin)
		return nil
	}

	for _, err := range zone.checkGeo(g) {
		log.Printf("zone '%s': %s", zone.Origin, err)
	}

	if zone.HasClosest {
		zone.SetLocations()
	}

	return nil
}

// checkGeo returns a problem for each kind of targeting the zone uses
// that g can't do.
func (zone *Zone) checkGeo(g geo.Provider) []error {
	var errs []error
	t := zone.Options.Targeting

	switch {
	case t.NeedsLocation(zone.HasClosest):
		if ok, err := g.HasLocation(); !ok {
			errs = append(errs, fmt.Errorf("requested location/city targeting but geo provider isn't available: %v", err))
		}
	case t.NeedsCountry():
		if ok, err := g.HasCountry(); !ok {
			errs = append(errs, fmt.Errorf("requested country targeting but geo provider isn't available: %v", err))
		}
	}
	if t.NeedsASN() {
		if ok, err := g.HasASN(); !ok {
			errs = append(errs, fmt.Errorf("requested ASN targeting but geo provider isn't available: %v", err))
		}
	}

	return errs
}

// errInternal marks a panic in the parser, which is a bug.
var errInternal = errors.New("internal error reading zone")

// problem is something wrong in a zone file. The server won't load a
// zone with a fatal problem; it logs the others.
type problem struct {
	err   error
	fatal bool
}

// zoneReader collects the problems found while parsing zone data.
type zoneReader struct {
	zone     *Zone
	problems []problem
}

func (zr *zoneReader) errorf(format string, a ...any) {
	zr.check(fmt.Errorf(format, a...))
}

func (zr *zoneReader) warnf(format string, a ...any) {
	zr.problems = append(zr.problems, problem{err: fmt.Errorf(format, a...)})
}

// check adds err, if it isn't nil, as a fatal problem. It reports whether
// err was nil.
func (zr *zoneReader) check(err error) bool {
	if err != nil {
		zr.problems = append(zr.problems, problem{err: err, fatal: true})
		return false
	}
	return true
}

// at says where in the zone data a problem is: a label, and optionally a
// key in the label (a record type, for example) and a record number. It
// is formatted only when there is a problem to report.
type at struct {
	label string
	key   string
	n     int
}

func (a at) String() string {
	switch {
	case a.n > 0:
		return fmt.Sprintf("label '%s': %s record %d", a.label, a.key, a.n)
	case a.key != "":
		return fmt.Sprintf("label '%s': %s", a.label, a.key)
	default:
		return fmt.Sprintf("label '%s'", a.label)
	}
}

// checkAt is like check, with a as the prefix of the problem.
func (zr *zoneReader) checkAt(a at, err error) bool {
	if err != nil {
		return zr.check(fmt.Errorf("%s: %w", a, err))
	}
	return true
}

// warnAt is like warnf, with a as the prefix of the problem.
func (zr *zoneReader) warnAt(a at, format string, args ...any) {
	zr.warnf("%s: %w", a, fmt.Errorf(format, args...))
}

// parse reads the JSON zone data in b into zone. It doesn't log or use the
// geo provider. Problems are returned in the order they were found, with
// object keys processed in sorted order.
func (zone *Zone) parse(b []byte) []problem {
	zr := &zoneReader{zone: zone}
	zr.parse(b)
	return zr.problems
}

func (zr *zoneReader) parse(b []byte) {
	zone := zr.zone

	defer func() {
		// The parser checks the data it reads, so this is a bug.
		if r := recover(); r != nil {
			zr.errorf("%w: %v\n%s", errInternal, r, debug.Stack())
		}
	}()

	var objmap map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&objmap); err != nil {
		var serr *json.SyntaxError
		if errors.As(err, &serr) {
			line, col, highlight := errorutil.HighlightBytePosition(bytes.NewReader(b), serr.Offset)
			zr.errorf("parsing JSON: %w at line %d, column %d (offset %d):\n%s",
				err, line, col, serr.Offset, highlight)
		} else {
			zr.errorf("parsing JSON: %w", err)
		}
		return
	}
	if _, err := dec.Token(); err != io.EOF {
		zr.warnf("extra data after the zone's JSON object")
	}

	var data map[string]any

	for _, k := range slices.Sorted(maps.Keys(objmap)) {
		switch k {
		case "ttl":
			if zr.check(setField(&zone.Options.Ttl, objmap, k, typeutil.Int)) {
				if p := ttlProblem(zone.Options.Ttl); p != "" {
					zr.warnf("ttl %s", p)
				}
			}
		case "serial":
			zr.check(setField(&zone.Options.Serial, objmap, k, typeutil.Int))
		case "contact":
			zr.check(setField(&zone.Options.Contact, objmap, k, as[string]))
		case "max_hosts":
			// The server loads negative numbers as they are; for
			// max_hosts and weight they are mistakes.
			if zr.check(setField(&zone.Options.MaxHosts, objmap, k, typeutil.Int)) && zone.Options.MaxHosts < 0 {
				zr.warnf("max_hosts %d is negative", zone.Options.MaxHosts)
			}
		case "closest":
			zr.check(setField(&zone.Options.Closest, objmap, k, as[bool]))
			if zone.Options.Closest {
				zone.HasClosest = true
			}
		case "targeting":
			var s string
			if !zr.check(setField(&s, objmap, k, as[string])) {
				continue
			}
			t, err := targeting.ParseTargets(s)
			if err != nil {
				for _, err := range unjoin(err) {
					zr.errorf("parsing targeting '%s': %w", s, err)
				}
				continue
			}
			zone.Options.Targeting = t
		case "logging":
			zr.readLogging(objmap[k])
		case "data":
			zr.check(setField(&data, objmap, k, as[map[string]any]))
		}
	}

	zr.readData(data)
}

func (zr *zoneReader) readLogging(v any) {
	m, err := as[map[string]any](v)
	if err != nil {
		zr.errorf("logging: %w", err)
		return
	}

	logging := new(ZoneLogging)
	for _, logger := range slices.Sorted(maps.Keys(m)) {
		switch logger {
		case "stathat":
			if err := setField(&logging.StatHat, m, logger, typeutil.Bool); err != nil {
				zr.errorf("logging: %w", err)
			}
		case "stathat_api":
			if err := setField(&logging.StatHatAPI, m, logger, typeutil.String); err != nil {
				zr.errorf("logging: %w", err)
				continue
			}
			logging.StatHat = true
		default:
			zr.warnf("logging: unknown logger option '%s'", logger)
		}
	}
	zr.zone.Logging = logging
}

func normalizeIPv6Target(label string) (string, bool) {
	prefix, target, ok := strings.Cut(label, "[")
	if !ok || (prefix != "" && !strings.HasSuffix(prefix, ".")) || !strings.HasSuffix(target, "]") {
		return label, false
	}
	ip, err := netip.ParseAddr(strings.TrimSuffix(target, "]"))
	if err != nil || !ip.Is6() {
		return label, false
	}
	return prefix + "[" + ip.String() + "]", true
}

func (zr *zoneReader) readData(data map[string]any) {
	zone := zr.zone

	for _, dk := range slices.Sorted(maps.Keys(data)) {
		lat := at{label: dk}
		dv, err := as[map[string]any](data[dk])
		if !zr.checkAt(lat, err) {
			continue
		}

		key := strings.ToLower(dk)
		var ipv6 bool
		if zone.Options.Targeting&targeting.TargetIP != 0 {
			key, ipv6 = normalizeIPv6Target(key)
		}
		if _, ok := zone.Labels[key]; ok {
			if ipv6 {
				zr.warnAt(lat, "replaces another label with the same IPv6 target")
			} else {
				zr.warnAt(lat, "replaces another label that differs only in case")
			}
		}
		label := zone.AddLabel(key)

		name := zone.Origin + "."
		if len(dk) > 0 {
			name = label.Label + "." + zone.Origin + "."
		}

		for _, key := range slices.Sorted(maps.Keys(dv)) {
			v := dv[key]
			kat := at{label: dk, key: key}

			switch key {
			case "max_hosts":
				if zr.checkAt(lat, setField(&label.MaxHosts, dv, key, typeutil.Int)) && label.MaxHosts < 0 {
					zr.warnAt(kat, "%d is negative", label.MaxHosts)
				}
			case "closest":
				zr.checkAt(lat, setField(&label.Closest, dv, key, as[bool]))
				if label.Closest {
					zone.HasClosest = true
				}
			case "ttl":
				if zr.checkAt(lat, setField(&label.Ttl, dv, key, typeutil.Int)) {
					if p := ttlProblem(label.Ttl); p != "" {
						zr.warnAt(kat, "%s", p)
					}
				}
			case "health":
				zr.readHealth(kat, label, v)
			default:
				dnsType, ok := recordTypes[key]
				if !ok {
					zr.warnAt(lat, "unsupported record type '%s'", key)
					continue
				}
				if v != nil {
					zr.readRecords(kat, label, name, dnsType, v)
				}
			}
		}
	}

	// Loop over exisiting labels, create zone records for missing sub-domains
	// and set TTLs
	for k, l := range zone.Labels {
		if strings.Contains(k, ".") {
			subLabels := strings.Split(k, ".")
			for i := 1; i < len(subLabels); i++ {
				subSubLabel := strings.Join(subLabels[i:], ".")
				if _, ok := zone.Labels[subSubLabel]; !ok {
					zone.AddLabel(subSubLabel)
				}
			}
		}

		for qtype, records := range l.Records {

			setWeight := false

			if _, ok := alwaysWeighted[qtype]; ok && l.Weight[qtype] == 0 {
				setWeight = true
			}

			for _, r := range records {
				// We add the TTL as a last pass because we might not have
				// processed it yet when we process the record data.

				if setWeight {
					r.Weight = 1
					l.Weight[qtype] += r.Weight
				}

				var defaultTtl uint32 = 86400
				if dns.RRToType(r.RR) != dns.TypeNS {
					// NS records have special treatment. If they are not specified, they default to 86400 rather than
					// defaulting to the zone ttl option. The label TTL option always works though
					defaultTtl = uint32(zone.Options.Ttl)
				}
				if zone.Labels[k].Ttl > 0 {
					defaultTtl = uint32(zone.Labels[k].Ttl)
				}
				if r.RR.Header().TTL == 0 {
					r.RR.Header().TTL = defaultTtl
				}
			}
		}
	}

	if root, ok := zone.Labels[""]; !ok || len(root.Records[dns.TypeNS]) == 0 {
		zr.warnf("no NS records for the zone apex (label '')")
	}

	zone.addSOA()
}

// readHealth sets the label's health check reference from the "health"
// value v. Only a name or type that isn't a string or number is fatal, as
// it has always been; the server ignores other problems and the label gets
// no health check.
func (zr *zoneReader) readHealth(a at, label *Label, v any) {
	if v == nil {
		return
	}

	m, err := as[map[string]any](v)
	if err != nil {
		zr.warnAt(a, "%w", err)
		return
	}

	tester, err := health.NewReferenceFromMap(m)
	if err != nil {
		err = fmt.Errorf("could not setup reference to health check: %w", err)
		if errors.Is(err, health.ErrNameRequired) {
			zr.warnAt(a, "%w", err)
		} else {
			zr.checkAt(a, err)
		}
		return
	}
	label.Test = tester
}

// readRecords reads the records of one type for a label with the owner
// name. a.key is the record type. v is the value from the zone file: a
// list of records, a single string, or an object with the names as keys
// (meant for NS records).
func (zr *zoneReader) readRecords(a at, label *Label, name string, dnsType uint16, v any) {
	var list []any

	switch rd := v.(type) {
	case map[string]any:
		// Handle NS map syntax, map[ns2.example.net:<nil> ns1.example.net:<nil>]
		for _, rdataK := range slices.Sorted(maps.Keys(rd)) {
			rdataV := rd[rdataK]
			if rdataV == nil {
				rdataV = ""
			}
			s, ok := rdataV.(string)
			if !ok {
				zr.checkAt(a, fmt.Errorf("value for '%s' must be a string or null, got %s",
					rdataK, jsonType(rdataV)))
				continue
			}
			list = append(list, nameValue{rdataK, s})
		}
	case string:
		list = []any{rd}
	case []any:
		list = rd
	default:
		zr.checkAt(a, fmt.Errorf("expected array, got %s", jsonType(v)))
		return
	}

	records := make(Records, 0, len(list))

	for i, rec := range list {
		rat := at{label: a.label, key: a.key, n: i + 1}
		record, err := zr.readRecord(rat, name, dnsType, rec)
		if !zr.checkAt(rat, err) {
			continue
		}
		if record.Weight < 0 {
			zr.warnAt(rat, "weight %d is negative", record.Weight)
		}
		label.Weight[dnsType] += record.Weight
		records = append(records, record)
	}

	label.Records[dnsType] = records

	if label.Weight[dnsType] > 0 {
		sort.Sort(RecordsByWeight{records})
	}
}

// readRecord reads one record for the owner name; a.key is the record
// type. Problems that don't stop the zone from loading are added to zr.
func (zr *zoneReader) readRecord(a at, name string, dnsType uint16, rec any) (*Record, error) {
	record := new(Record)

	h := dns.Header{Name: name, Class: dns.ClassINET}

	// Allow for individual health test name overrides. This covers MX, SRV,
	// TXT and SPF records; A, AAAA, PTR and CNAME records read "health"
	// again below and reject a value that isn't a string or a number.
	if m, ok := rec.(map[string]any); ok {
		if t, ok := m["health"].(string); ok {
			record.Test = t
		}
	}

	switch dnsType {
	case dns.TypeA, dns.TypeAAAA, dns.TypePTR:
		var ip string
		badForm := false

		switch r := rec.(type) {
		case []any:
			str, weight, err := zr.stringWeight(a, r)
			if err != nil {
				return nil, err
			}
			ip = str
			record.Weight = weight

		case map[string]any:
			if err := setField(&ip, r, "ip", as[string]); err != nil {
				return nil, err
			}

			if len(ip) == 0 || dnsType == dns.TypePTR {
				// the record type is also the key: "a", "aaaa" or "ptr"
				s, err := stringField(r, a.key)
				if err != nil {
					return nil, err
				}
				ip = s
			}

			if err := setField(&record.Weight, r, "weight", typeutil.Int); err != nil {
				return nil, err
			}
			if err := setField(&record.Test, r, "health", typeutil.String); err != nil {
				return nil, err
			}

		default:
			if dnsType != dns.TypePTR {
				return nil, fmt.Errorf("expected array or object, got %s", jsonType(rec))
			}
			// the server has always loaded this as a PTR record without
			// a target
			zr.warnAt(a, "expected array or object, got %s; the record has no target", jsonType(rec))
			badForm = true
		}

		if dnsType == dns.TypePTR {
			if len(ip) == 0 && !badForm {
				zr.warnAt(a, "PTR record without a target")
			}
			record.RR = &dns.PTR{Hdr: h, PTR: rdata.PTR{Ptr: ip}}
			break
		}

		addr, err := netip.ParseAddr(ip)
		if err != nil {
			return nil, fmt.Errorf("bad %s record %q: %v", strings.ToUpper(a.key), ip, err)
		}
		if dnsType == dns.TypeA {
			if !addr.Is4() {
				return nil, fmt.Errorf("bad A record %q (not IPv4)", ip)
			}
			record.RR = &dns.A{Hdr: h, A: rdata.A{Addr: addr}}
		} else {
			if !addr.Is6() {
				return nil, fmt.Errorf("bad AAAA record %q (not IPv6)", ip)
			}
			record.RR = &dns.AAAA{Hdr: h, AAAA: rdata.AAAA{Addr: addr}}
		}

	case dns.TypeMX:
		r, err := as[map[string]any](rec)
		if err != nil {
			return nil, err
		}
		mx, err := stringField(r, "mx")
		if err != nil {
			return nil, err
		}
		mx = dnsutil.Fqdn(mx)
		// MX records have always allowed a null weight
		if r["weight"] != nil {
			if err := setField(&record.Weight, r, "weight", typeutil.Int); err != nil {
				return nil, err
			}
		}
		pref, err := zr.uint16Field(a, r, "preference")
		if err != nil {
			return nil, err
		}
		record.RR = &dns.MX{
			Hdr: h,
			MX: rdata.MX{
				Mx:         mx,
				Preference: pref,
			},
		}

	case dns.TypeSRV:
		r, err := as[map[string]any](rec)
		if err != nil {
			return nil, err
		}
		target, err := stringField(r, "target")
		if err != nil {
			return nil, err
		}

		if !dnsutil.IsFqdn(target) {
			target = target + "." + zr.zone.Origin
		}

		srvWeight, err := zr.uint16Field(a, r, "srv_weight")
		if err != nil {
			return nil, err
		}
		port, err := zr.uint16Field(a, r, "port")
		if err != nil {
			return nil, err
		}
		priority, err := zr.uint16Field(a, r, "priority")
		if err != nil {
			return nil, err
		}
		record.RR = &dns.SRV{
			Hdr: h,
			SRV: rdata.SRV{
				Priority: priority,
				Weight:   srvWeight,
				Port:     port,
				Target:   target,
			},
		}

	case dns.TypeCNAME:
		var target string
		badForm := false
		switch r := rec.(type) {
		case string:
			target = r
		case []any:
			var err error
			target, record.Weight, err = zr.stringWeight(a, r)
			if err != nil {
				return nil, err
			}
		case map[string]any:
			if err := setField(&target, r, "cname", typeutil.String); err != nil {
				return nil, err
			}
			if err := setField(&record.Weight, r, "weight", typeutil.Int); err != nil {
				return nil, err
			}
			if err := setField(&record.Test, r, "health", typeutil.String); err != nil {
				return nil, err
			}
		default:
			// the server has always loaded this as a CNAME to the origin
			zr.warnAt(a, "expected string, array or object, got %s; the record has no target", jsonType(rec))
			badForm = true
		}
		if len(target) == 0 && !badForm {
			zr.warnAt(a, "CNAME record without a target")
		}
		if !dnsutil.IsFqdn(target) {
			target = target + "." + zr.zone.Origin
		}
		record.RR = &dns.CNAME{Hdr: h, CNAME: rdata.CNAME{Target: dnsutil.Fqdn(target)}}

	case dns.TypeMF:
		// MF records (how we store aliases) are not FQDNs
		mf, err := as[string](rec)
		if err != nil {
			return nil, err
		}
		record.RR = &dns.MF{Hdr: h, MF: rdata.MF{Mf: mf}}

	case dns.TypeNS:
		var ns string

		switch r := rec.(type) {
		case string:
			ns = r
		case nameValue:
			ns = r[0]
			if len(r[1]) > 0 {
				zr.warnAt(a, "values in the NS names syntax are not supported; '%s' for '%s' is ignored", r[1], r[0])
			}
		default:
			return nil, fmt.Errorf("unrecognized NS format: expected string, got %s", jsonType(rec))
		}

		if len(ns) == 0 {
			// Fqdn turns this into the root, which the server has always
			// loaded as the name server.
			zr.warnAt(a, "NS record without a target")
		}
		record.RR = &dns.NS{Hdr: h, NS: rdata.NS{Ns: dnsutil.Fqdn(ns)}}

	case dns.TypeTXT, dns.TypeSPF:
		// SPF records are handled the same way as TXT records
		var txt string

		switch r := rec.(type) {
		case string:
			txt = r
		case map[string]any:
			if err := setField(&record.Weight, r, "weight", typeutil.Int); err != nil {
				return nil, err
			}
			// the record type is also the key: "txt" or "spf"
			if err := setField(&txt, r, a.key, as[string]); err != nil {
				return nil, err
			}
		}
		if len(txt) == 0 {
			return nil, fmt.Errorf("zero length %s record", strings.ToUpper(a.key))
		}

		if dnsType == dns.TypeSPF {
			record.RR = &dns.SPF{TXT: dns.TXT{Hdr: h, TXT: rdata.TXT{Txt: []string{txt}}}}
		} else {
			record.RR = &dns.TXT{Hdr: h, TXT: rdata.TXT{Txt: []string{txt}}}
		}

	default:
		return nil, fmt.Errorf("don't know how to handle record type %d", dnsType)
	}

	return record, nil
}

// ttlProblem describes a ttl the server loads but that resolvers can't use
// as given, or returns "" when there is nothing wrong with it. RFC 2181
// section 8 limits TTLs to 2^31-1 and says to treat larger values as zero;
// values from 2^32 also wrap when they are converted to uint32.
func ttlProblem(ttl int) string {
	switch {
	case ttl < 0:
		return fmt.Sprintf("%d is negative", ttl)
	case ttl > math.MaxInt32:
		return fmt.Sprintf("%d is larger than %d", ttl, math.MaxInt32)
	}
	return ""
}

// nameValue is an entry of the {name: value} object syntax for records,
// which readRecords turns into a list of these.
type nameValue [2]string

// jsonType is typeutil.JSONType, but names a nameValue as the object entry
// it came from.
func jsonType(v any) string {
	if _, ok := v.(nameValue); ok {
		return "object entry"
	}
	return typeutil.JSONType(v)
}

// unjoin returns the errors joined in err with errors.Join, or err itself.
func unjoin(err error) []error {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		return j.Unwrap()
	}
	return []error{err}
}

// as returns v as a T, which should be the Go type encoding/json decodes
// a kind of JSON value to (string, bool, map[string]any or []any).
func as[T any](v any) (T, error) {
	t, ok := v.(T)
	if !ok {
		return t, fmt.Errorf("expected %s, got %s", jsonType(t), jsonType(v))
	}
	return t, nil
}

// setField sets *dst to m[key] converted with conv. It leaves *dst alone
// if m has no key, or if the conversion fails.
func setField[T any](dst *T, m map[string]any, key string, conv func(any) (T, error)) error {
	v, ok := m[key]
	if !ok {
		return nil
	}
	t, err := conv(v)
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	*dst = t
	return nil
}

// stringField returns m[key], which must be a string.
func stringField(m map[string]any, key string) (string, error) {
	if _, ok := m[key]; !ok {
		return "", fmt.Errorf("missing '%s'", key)
	}
	var s string
	err := setField(&s, m, key, as[string])
	return s, err
}

// uint16Field returns m[key] as a uint16, or 0 if it's missing or null.
// A value that is out of range or not an integer is truncated, as the
// server has always done, and added to zr as a problem.
func (zr *zoneReader) uint16Field(a at, m map[string]any, key string) (uint16, error) {
	v := m[key]
	if v == nil {
		return 0, nil
	}
	i, err := typeutil.Int(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	if f, ok := v.(float64); ok && f != math.Trunc(f) {
		zr.warnAt(a, "%s %v is not an integer", key, f)
	}
	if i < 0 || i > math.MaxUint16 {
		zr.warnAt(a, "%s %d is out of range (0-%d)", key, i, math.MaxUint16)
	}
	return uint16(i), nil
}

// stringWeight is getStringWeight, and adds a problem for a weight that
// the server ignores.
func (zr *zoneReader) stringWeight(a at, rec []any) (string, int, error) {
	if len(rec) > 1 {
		switch rec[1].(type) {
		case string, float64:
		default:
			zr.warnAt(a, "weight must be a number, got %s; it is ignored", jsonType(rec[1]))
		}
	}
	if len(rec) > 2 {
		zr.warnAt(a, "only the first two array elements are used")
	}
	return getStringWeight(rec)
}

func getStringWeight(rec []any) (string, int, error) {
	if len(rec) == 0 {
		return "", 0, errors.New("empty array")
	}
	str, ok := rec[0].(string)
	if !ok {
		return "", 0, fmt.Errorf("expected string as the first element, got %s", jsonType(rec[0]))
	}

	var weight int

	if len(rec) > 1 {
		// other types (null, for example) have always meant weight 0
		switch rec[1].(type) {
		case string, float64:
			w, err := typeutil.Int(rec[1])
			if err != nil {
				return "", 0, fmt.Errorf("weight: %w", err)
			}
			weight = w
		}
	}

	return str, weight, nil
}
