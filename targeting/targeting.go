package targeting

import (
	"errors"
	"fmt"
	"log"
	"net/netip"
	"strings"

	"github.com/abh/geodns/v3/targeting/geo"
)

type TargetOptions int

const (
	TargetGlobal = 1 << iota
	TargetContinent
	TargetCountry
	TargetRegionGroup
	TargetRegion
	TargetASN
	TargetIP
)

var g geo.Provider

// Setup sets the global geo provider
func Setup(gn geo.Provider) error {
	g = gn
	return nil
}

// Geo returns the global geo provider
func Geo() geo.Provider {
	return g
}

// NeedsLocation reports whether targeting t, or the "closest" option,
// needs location (city) data from the geo provider.
func (t TargetOptions) NeedsLocation(hasClosest bool) bool {
	return t&(TargetRegion|TargetRegionGroup) > 0 || hasClosest
}

// NeedsCountry reports whether targeting t needs country data from the
// geo provider. Location data includes the country, so it's only needed
// when NeedsLocation is false.
func (t TargetOptions) NeedsCountry() bool {
	return t&(TargetCountry|TargetContinent) > 0
}

// NeedsASN reports whether targeting t needs ASN data from the geo
// provider.
func (t TargetOptions) NeedsASN() bool {
	return t&TargetASN > 0
}

func (t TargetOptions) getGeoTargets(ip netip.Addr, hasClosest bool) ([]string, int, *geo.Location) {
	targets := make([]string, 0)

	if t.NeedsASN() {
		asn, _, err := g.GetASN(ip)
		if err != nil {
			log.Printf("GetASN error: %s", err)
		}
		if len(asn) > 0 {
			targets = append(targets, asn)
		}
	}

	var country, continent, region, regionGroup string
	var netmask int
	var location *geo.Location

	if t.NeedsLocation(hasClosest) {
		var err error
		location, err = g.GetLocation(ip)
		if location == nil || err != nil {
			return targets, 0, nil
		}
		// log.Printf("Location for '%s' (err: %s): %+v", ip, err, location)
		country = location.Country
		continent = location.Continent
		region = location.Region
		regionGroup = location.RegionGroup
		// continent, regionGroup, region, netmask,

	} else if t.NeedsCountry() {
		country, continent, netmask = g.GetCountry(ip)
	}

	if t&TargetRegion > 0 && len(region) > 0 {
		targets = append(targets, region)
	}
	if t&TargetRegionGroup > 0 && len(regionGroup) > 0 {
		targets = append(targets, regionGroup)
	}

	if t&TargetCountry > 0 && len(country) > 0 {
		targets = append(targets, country)
	}

	if t&TargetContinent > 0 && len(continent) > 0 {
		targets = append(targets, continent)
	}

	return targets, netmask, location
}

func (t TargetOptions) GetTargets(ip netip.Addr, hasClosest bool) ([]string, int, *geo.Location) {
	targets := make([]string, 0)
	var location *geo.Location
	var netmask int

	if t&TargetIP > 0 {
		ipStr := ip.String()
		targets = append(targets, "["+ipStr+"]")
		if ip.Unmap().Is4() {
			masked := netip.PrefixFrom(ip, 24).Masked().Addr()
			if masked != ip {
				targets = append(targets, "["+masked.String()+"]")
			}
		} else {
			// v6 address, also target the /48 address
			ip48 := netip.PrefixFrom(ip, 48).Masked().Addr()
			targets = append(targets, "["+ip48.String()+"]")
		}
	}

	if g != nil {
		var geotargets []string
		geotargets, netmask, location = t.getGeoTargets(ip, hasClosest)
		targets = append(targets, geotargets...)
	}

	if t&TargetGlobal > 0 {
		targets = append(targets, "@")
	}
	return targets, netmask, location
}

func (t TargetOptions) String() string {
	targets := make([]string, 0)
	if t&TargetGlobal > 0 {
		targets = append(targets, "@")
	}
	if t&TargetContinent > 0 {
		targets = append(targets, "continent")
	}
	if t&TargetCountry > 0 {
		targets = append(targets, "country")
	}
	if t&TargetRegionGroup > 0 {
		targets = append(targets, "regiongroup")
	}
	if t&TargetRegion > 0 {
		targets = append(targets, "region")
	}
	if t&TargetASN > 0 {
		targets = append(targets, "asn")
	}
	if t&TargetIP > 0 {
		targets = append(targets, "ip")
	}
	return strings.Join(targets, " ")
}

// ParseTargets parses a space separated list of targeting options. The
// error reports every unknown option; the known ones are still returned.
func ParseTargets(v string) (tgt TargetOptions, err error) {
	var errs []error
	targets := strings.Split(v, " ")
	for _, t := range targets {
		var x TargetOptions
		switch t {
		case "@":
			x = TargetGlobal
		case "country":
			x = TargetCountry
		case "continent":
			x = TargetContinent
		case "regiongroup":
			x = TargetRegionGroup
		case "region":
			x = TargetRegion
		case "asn":
			x = TargetASN
		case "ip":
			x = TargetIP
		default:
			errs = append(errs, fmt.Errorf("unknown targeting option '%s'", t))
		}
		tgt = tgt | x
	}
	return tgt, errors.Join(errs...)
}
