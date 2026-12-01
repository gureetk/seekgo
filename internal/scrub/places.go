// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"regexp"
	"slices"
	"strings"
)

// The place-field rules of the M8 brief (step 0), after the director's
// capture tool, version 0.7 (seekgo-probe scrub.go). A place field gets a
// fixed value, not a mask: a mask keeps the length of a city name and the
// letter-and-digit pattern of a postal code, and both hint at the country.

// Fixed values that the place rules write.
const (
	CityValue    = "Anytown"
	CountryValue = "US"
	StateValue   = "XX"
	PostalValue  = "00000"
	CoordValue   = "0"
)

// fixedValues are what the scrubber itself writes into places. They are
// never learned as places or countries, so a scrubbed page teaches nothing.
var fixedValues = map[string]bool{
	CityValue: true, PlaceLabel: true, CountryValue: true, StateValue: true,
	PostalValue: true, CoordValue: true,
}

func isFixed(v string) bool {
	v = strings.TrimSpace(v)
	return fixedValues[v] || fixedValues[strings.ToUpper(v)]
}

// placeKind is what a place field holds.
type placeKind int

const (
	placeCity placeKind = iota + 1
	placeLabel
	placeCountry
	placeState
	placePostal
)

// Place fields, by name as written: Brave's, Bing's Region and RevIpCC, and
// the other spellings that the director's tool 0.7 knows.
var placeFields = map[string]placeKind{
	"city":                placeCity,
	"user_location_label": placeLabel, "location_label": placeLabel,
	"header_country": placeCountry, "country_code": placeCountry, "countryCode": placeCountry,
	"Region": placeCountry, "RevIpCC": placeCountry,
	"state": placeState, "province": placeState, "region_code": placeState, "regionCode": placeState,
	"postal_code": placePostal, "postalCode": placePostal,
}

func isPlaceField(name string) bool { return placeFields[name] != 0 }

// reStateCode is the only kind of value a state field counts with: "state"
// has many other meanings in page scripts, such as Bing's state:"success".
var reStateCode = regexp.MustCompile(`^[A-Z]{2,3}$`)

// placeValue returns the fixed value for a place field, and false when the
// field's value does not count: a state that is not 2 or 3 upper-case
// letters, or a country that is not 2 letters.
func placeValue(name, val string) (string, bool) {
	switch placeFields[name] {
	case placeCity:
		return CityValue, true
	case placeLabel:
		return PlaceLabel, true
	case placeCountry:
		if !isLetters2(val) {
			return "", false
		}
		return caseLike(val, CountryValue), true
	case placeState:
		if !reStateCode.MatchString(val) {
			return "", false
		}
		return StateValue, true
	case placePostal:
		return PostalValue, true
	}
	return "", false
}

// learnPlaceField records what a place field gives away. A state is never
// learned: its value is a code, not a name.
func (s *Scrubber) learnPlaceField(name, val string) {
	if _, ok := placeValue(name, val); !ok {
		return
	}
	switch placeFields[name] {
	case placeCity, placePostal:
		s.addPlace(val)
	case placeLabel:
		s.addLabel(val)
	case placeCountry:
		s.addCountry(val)
	}
}

// fix is a span and what it becomes.
type fix struct {
	span
	repl string
}

// replaceFixes writes the replacements that find reports, in one pass. A
// span that overlaps one already written is skipped; of two that start
// together, the longer is written, so a whole geo pair wins over a keyed
// coordinate inside it.
func replaceFixes(s string, find func(func(fix))) string {
	var fixes []fix
	find(func(f fix) {
		if f.end > f.start && s[f.start:f.end] != f.repl {
			fixes = append(fixes, f)
		}
	})
	if len(fixes) == 0 {
		return s
	}
	slices.SortFunc(fixes, func(a, b fix) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return b.end - a.end
	})
	var b strings.Builder
	last := 0
	for _, f := range fixes {
		if f.start < last {
			continue
		}
		b.WriteString(s[last:f.start])
		b.WriteString(f.repl)
		last = f.end
	}
	b.WriteString(s[last:])
	return b.String()
}

// eachPlaceFix calls fn with every place value of s and its fixed value:
// the place fields, the data-lat, data-lon and data-disp of Bing's g_EfLoc,
// every keyed decimal coordinate, a place written as one string or as an
// array of two numbers in a geo field, and Bing's serving-site code (see
// shapes.go). A coordinate becomes 0, without its sign.
func eachPlaceFix(s string, fn func(fix)) {
	eachField(s, isPlaceField, func(name string, v span) {
		if repl, ok := placeValue(name, v.text(s)); ok {
			fn(fix{v, repl})
		}
	})
	eachEfLocAttr(s, func(name string, v span) {
		if name == "data-disp" {
			fn(fix{v, PlaceLabel})
		} else {
			fn(fix{v, CoordValue})
		}
	})
	eachLatLong(s, func(v span) { fn(fix{v, CoordValue}) })
	eachGeoPairFix(s, fn)
	eachGeoArrayFix(s, fn)
	eachServingSiteFix(s, fn)
}
