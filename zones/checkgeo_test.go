package zones

import (
	"errors"
	"net/netip"
	"testing"

	"github.com/abh/geodns/v3/targeting"
	"github.com/abh/geodns/v3/targeting/geo"
)

// fakeGeo is a geo.Provider with only some of its databases available.
type fakeGeo struct {
	country, asn, location bool
}

func has(ok bool) (bool, error) {
	if ok {
		return true, nil
	}
	return false, errors.New("not available")
}

func (g fakeGeo) HasCountry() (bool, error)  { return has(g.country) }
func (g fakeGeo) HasASN() (bool, error)      { return has(g.asn) }
func (g fakeGeo) HasLocation() (bool, error) { return has(g.location) }

func (g fakeGeo) GetCountry(netip.Addr) (string, string, int)   { return "", "", 0 }
func (g fakeGeo) GetASN(netip.Addr) (string, int, error)        { return "", 0, nil }
func (g fakeGeo) GetLocation(netip.Addr) (*geo.Location, error) { return nil, nil }

func TestCheckGeo(t *testing.T) {
	tests := []struct {
		name      string
		targeting string
		closest   bool
		provider  fakeGeo
		want      []string
	}{
		{name: "asn only", targeting: "@ asn", provider: fakeGeo{asn: true}},
		{name: "no asn data", targeting: "@ asn", provider: fakeGeo{}, want: []string{"ASN targeting"}},
		{name: "country", targeting: "@ country", provider: fakeGeo{country: true}},
		{name: "ip only", targeting: "@ ip", provider: fakeGeo{}},
		{name: "no country data", targeting: "@ continent", provider: fakeGeo{}, want: []string{"country targeting"}},
		{name: "region", targeting: "@ region", provider: fakeGeo{country: true}, want: []string{"location/city targeting"}},
		{name: "closest", targeting: "@", closest: true, provider: fakeGeo{}, want: []string{"location/city targeting"}},
		{
			name: "location and asn", targeting: "@ regiongroup asn", provider: fakeGeo{},
			want: []string{"location/city targeting", "ASN targeting"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tgt, err := targeting.ParseTargets(tt.targeting)
			if err != nil {
				t.Fatal(err)
			}
			zone := NewZone("example.com")
			zone.Options.Targeting = tgt
			zone.HasClosest = tt.closest

			assertProblems(t, zone.checkGeo(tt.provider), tt.want)
		})
	}
}
