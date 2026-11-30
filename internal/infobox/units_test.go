// SPDX-License-Identifier: AGPL-3.0-or-later

package infobox

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestConvert(t *testing.T) {
	// The expected values were worked out apart from this code, in
	// double-precision arithmetic from the factors in the table, and shown
	// with 10 significant digits.
	for _, c := range []struct{ query, want string }{
		// Length.
		{"12 km to miles", "12 km = 7.456454307 mi"},
		{"12km to miles", "12 km = 7.456454307 mi"},
		{"12 KM TO MILES", "12 km = 7.456454307 mi"},
		{"  12   km   to   miles  ", "12 km = 7.456454307 mi"},
		{"1 mi in km", "1 mi = 1.609344 km"},
		{"5 ft to cm", "5 ft = 152.4 cm"},
		{"100 cm in m", "100 cm = 1 m"},
		{"10 in to cm", "10 in = 25.4 cm"},
		{"10 in in cm", "10 in = 25.4 cm"},
		{"10 inches as centimetres", "10 in = 25.4 cm"},
		{"1 mile into feet", "1 mi = 5280 ft"},
		{"12 nautical miles to km", "12 nmi = 22.224 km"},
		{"5 m to km", "5 m = 0.005 km"},
		{"0.5 km to m", "0.5 km = 500 m"},
		{".5 km to m", "0.5 km = 500 m"},
		{"+5 km to m", "5 km = 5000 m"},
		{"-5 km to m", "-5 km = -5000 m"},
		// Mass.
		{"2.5 kg to lbs", "2.5 kg = 5.511556555 lb"},
		{"16 oz to g", "16 oz = 453.59237 g"},
		{"1 stone to pounds", "1 st = 14 lb"},
		{"1 tonne to kilos", "1 t = 1000 kg"},
		// Volume.
		{"3 l to gal", "3 l = 0.7925161571 gal"},
		{"1 gallon to litres", "1 gal = 3.785411784 l"},
		{"2 cups to ml", "2 cup = 473.176473 ml"},
		{"1 fl oz to ml", "1 fl oz = 29.57352956 ml"},
		{"1 fluid ounce in ml", "1 fl oz = 29.57352956 ml"},
		{"1 tbsp to tsp", "1 tbsp = 3 tsp"},
		// Time.
		{"90 min to h", "90 min = 1.5 h"},
		{"2 hours to seconds", "2 h = 7200 s"},
		{"1 week to days", "1 wk = 7 d"},
		{"36 hours in days", "36 h = 1.5 d"},
		// Data size.
		{"1 gb to mb", "1 GB = 1000 MB"},
		{"1 GB to MB", "1 GB = 1000 MB"},
		{"1 gib to mib", "1 GiB = 1024 MiB"},
		{"1 tb to gib", "1 TB = 931.3225746 GiB"},
		{"8 bits to bytes", "8 bit = 1 B"},
		{"1 mbit to kb", "1 Mbit = 125 kB"},
		// Temperature.
		{"20 c in f", "20 °C = 68 °F"},
		{"20 C IN F", "20 °C = 68 °F"},
		{"20 °C in °F", "20 °C = 68 °F"},
		{"20 degrees celsius to fahrenheit", "20 °C = 68 °F"},
		{"100 c to f", "100 °C = 212 °F"},
		{"-40 f to c", "-40 °F = -40 °C"},
		{"0 k to c", "0 K = -273.15 °C"},
		{"72 f to k", "72 °F = 295.3722222 K"},
		// No number means 1.
		{"km to miles", "1 km = 0.6213711922 mi"},
		{"mb to gb", "1 MB = 0.001 GB"},
		{"c to f", "1 °C = 33.8 °F"},
	} {
		b, ok := Convert(c.query)
		if !ok {
			t.Errorf("Convert(%q) gave no box, want %q", c.query, c.want)
			continue
		}
		if b.Kind != Units || b.Summary != c.want {
			t.Errorf("Convert(%q) = %s %q, want %q", c.query, b.Kind, b.Summary, c.want)
		}
		if b.Title != "" || b.URL != "" || b.Image != "" || b.Source != "" {
			t.Errorf("Convert(%q) set more than Kind, Summary and Facts: %+v", c.query, b)
		}
	}
}

func TestConvertFacts(t *testing.T) {
	for _, c := range []struct {
		query string
		want  []Fact
	}{
		{"12 km to miles", []Fact{{"1 km", "0.6213711922 mi"}}},
		{"5 ft to cm", []Fact{{"1 ft", "30.48 cm"}}},
		{"10 in to cm", []Fact{{"1 in", "2.54 cm"}}},
		{"1 km to miles", nil}, // the answer is the unit rate
		{"km to miles", nil},   // the same, with the 1 left out
		{"20 c in f", nil},     // scales with offsets have no unit rate
		{"2 k to c", nil},
	} {
		b, ok := Convert(c.query)
		if !ok {
			t.Errorf("Convert(%q) gave no box", c.query)
			continue
		}
		if !reflect.DeepEqual(b.Facts, c.want) {
			t.Errorf("Convert(%q) facts %v, want %v", c.query, b.Facts, c.want)
		}
	}
}

func TestConvertNoBox(t *testing.T) {
	for _, q := range []string{
		"", "   ", "12", "12 km", "12 km to", "to miles", "12 to miles", "km", "km to", "km miles",
		"12 km to kg", "12 kg to km", "1 l to s", "1 c to m", "1 gb to g", // different kinds
		"12 foo to bar", "12 km to bar", "foo to bar", "12 km into", // not units
		"12 km to km", "1 mile to miles", "km to kilometers", // the same unit
		"-500 c to k", "-1 k to c", "-460 f to c", "-273.16 c to f", // below absolute zero
		"12 km vs miles", "how many km in a mile", "12 km → miles",
		"1e3 m to km", "1,000 m to km", "1.2.3 km to m", "5 km to m to ft",
		"two km to m", "２ km to m",
		strings.Repeat("9", 40) + " km to m",                 // number too long
		strings.Repeat("1 km to m ", 20),                     // too long
		"12 ton to kg", "2 years to days", "1 month to days", // left out on purpose
		"2+2", "sqrt(16)", "rust programming",
	} {
		if b, ok := Convert(q); ok || b != nil {
			t.Errorf("Convert(%q) = %+v, want no box", q, b)
		}
	}
}

func TestConvertAbsoluteZeroEdge(t *testing.T) {
	for q, want := range map[string]string{
		"-273.15 c to k": "-273.15 °C = 0 K",
		"-459.67 f to k": "-459.67 °F = 0 K",
		"0 k to f":       "0 K = -459.67 °F",
	} {
		b, ok := Convert(q)
		if !ok || b.Summary != want {
			t.Errorf("Convert(%q) = %+v, %v, want %q", q, b, ok, want)
		}
	}
}

func TestConvertLimits(t *testing.T) {
	// 100 characters is the longest query.
	q := "12 km to miles" + strings.Repeat(" ", 100-len("12 km to miles")) // spaces collapse, but length counts
	if utf8.RuneCountInString(q) != MaxUnitsLen {
		t.Fatalf("test query has %d characters", utf8.RuneCountInString(q))
	}
	if _, ok := Convert(q); !ok {
		t.Error("a query of 100 characters gave no box")
	}
	if _, ok := Convert(q + " "); ok {
		t.Error("a query of 101 characters gave a box")
	}
	// 30 digits are the most a number may have, point and sign included.
	n := strings.Repeat("9", 29)
	if b, ok := Convert(n + " m to km"); !ok || !strings.Contains(b.Summary, "e+") {
		t.Errorf("29 digits: %v %+v", ok, b)
	}
	if _, ok := Convert(n + "9 m to km"); !ok {
		t.Error("30 digits gave no box")
	}
	if _, ok := Convert(n + "99 m to km"); ok {
		t.Error("31 digits gave a box")
	}
}

func TestConvertTemperatureRoundTrip(t *testing.T) {
	for _, from := range []string{symC, symF, symK} {
		for _, to := range []string{symC, symF, symK} {
			for _, v := range []float64{0, 1, 37, 100, 1234.5, 1e6} {
				k := toKelvin(v, from)
				back := toKelvin(fromKelvin(k, to), to)
				if math.Abs(back-k) > 1e-9*math.Max(1, math.Abs(k)) {
					t.Errorf("%v %s via %s: %v kelvin, %v back", v, from, to, k, back)
				}
			}
		}
	}
}

func TestLooksLikeConversion(t *testing.T) {
	for _, q := range []string{
		"12 km to miles", "12 foo to bar", "12 km to kg", "12 km into miles", "12 m as ft", "7 days in paris",
		"1 mi in km", "5 c in f", "12km to miles", "-5 c to f", "km to miles", "mb to gb", "c to f", "10 in in cm",
		"12 KM TO MILES", "20 °C in °F",
	} {
		if !LooksLikeConversion(q) {
			t.Errorf("LooksLikeConversion(%q) = false", q)
		}
	}
	for _, q := range []string{
		"", "12", "rust", "km", "to miles", "12 to miles", "12 km to", "3 in 1 charger", "1 in 5 people", "2 to 3 weeks",
		"km vs miles", "how many km in a mile", "golang embed", "foo to bar", "2+2", "new york to paris",
		strings.Repeat("1 km to m ", 20),
	} {
		if LooksLikeConversion(q) {
			t.Errorf("LooksLikeConversion(%q) = true", q)
		}
	}
}

func TestUnitTable(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range unitRows {
		if r.symbol == "" || len(r.aliases) == 0 {
			t.Errorf("unit %+v has no symbol or names", r)
		}
		if r.cat != catTemperature && !(r.factor > 0) {
			t.Errorf("unit %s has no size", r.symbol)
		}
		if seen[r.symbol] {
			t.Errorf("symbol %s is used twice", r.symbol)
		}
		seen[r.symbol] = true
		for _, a := range r.aliases {
			if a != strings.ToLower(a) || a != strings.TrimSpace(a) || strings.Contains(a, "  ") || strings.Contains(a, "°") {
				t.Errorf("name %q of %s is not normalised", a, r.symbol)
			}
		}
	}
	if len(unitIndex) < 100 {
		t.Errorf("%d names in the index", len(unitIndex))
	}
	// Known relations, exact in the units' definitions.
	ratio := func(a, b string) float64 { return unitIndex[a].factor / unitIndex[b].factor }
	for _, c := range []struct {
		a, b string
		want float64
	}{
		{"in", "mm", 25.4}, {"ft", "in", 12}, {"yd", "ft", 3}, {"mi", "ft", 5280}, {"nmi", "m", 1852},
		{"lb", "oz", 16}, {"st", "lb", 14}, {"lb", "g", 453.59237}, {"t", "kg", 1000},
		{"gal", "qt", 4}, {"qt", "pt", 2}, {"pt", "cup", 2}, {"cup", "fl oz", 8}, {"fl oz", "tbsp", 2}, {"tbsp", "tsp", 3},
		{"gal", "l", 3.785411784}, {"d", "h", 24}, {"wk", "d", 7}, {"h", "min", 60},
		{"kib", "byte", 1024}, {"mib", "kib", 1024}, {"pib", "tib", 1024}, {"gb", "mb", 1000}, {"byte", "bit", 8},
		{"mbit", "kbit", 1000}, {"mb", "mbit", 8},
	} {
		if got := ratio(c.a, c.b); math.Abs(got-c.want) > 1e-9*c.want {
			t.Errorf("1 %s = %v %s, want %v", c.a, got, c.b, c.want)
		}
	}
}

func TestConvertRoundTrip(t *testing.T) {
	// Every pair of units of one kind converts there and back to the same
	// number, within the 10 digits that are shown.
	for _, a := range unitRows {
		for _, b := range unitRows {
			if a.cat != b.cat || a.symbol == b.symbol || a.cat == catTemperature {
				continue
			}
			ua, ub := unitIndex[a.aliases[0]], unitIndex[b.aliases[0]]
			v, ok := conversion{n: 123.456, from: ua, to: ub}.value()
			if !ok {
				t.Errorf("%s to %s: no value", a.symbol, b.symbol)
				continue
			}
			back, ok := conversion{n: v, from: ub, to: ua}.value()
			if !ok || math.Abs(back-123.456) > 1e-9*123.456 {
				t.Errorf("123.456 %s to %s and back: %v", a.symbol, b.symbol, back)
			}
		}
	}
}

func TestConvertHostileInput(t *testing.T) {
	for name, q := range map[string]string{
		"long digits":    strings.Repeat("9", 5000) + " km to m",
		"long words":     strings.Repeat("to ", 3000),
		"many connector": "1 " + strings.Repeat("in ", 40) + "m",
		"signs":          strings.Repeat("-", 5000) + "5 km to m",
		"non-ASCII":      strings.Repeat("é", 300),
		"invalid UTF-8":  "\xff\xfe5 km to m\xc0",
		"NUL":            "5 km\x00to m",
		"dots":           strings.Repeat(".", 90) + " km to m",
		"degree signs":   strings.Repeat("°", 99),
	} {
		within(t, 2*time.Second, name, func() {
			Convert(q)
			LooksLikeConversion(q)
			Local(q)
		})
	}
}

func TestLocalOrder(t *testing.T) {
	for q, kind := range map[string]Kind{
		"2+2":            Calculator,
		"12 km to miles": Units,
		"20 c in f":      Units,
		"km to miles":    Units,
	} {
		if b := Local(q); b == nil || b.Kind != kind {
			t.Errorf("Local(%q) = %+v, want kind %s", q, b, kind)
		}
	}
	for _, q := range []string{"12 foo to bar", "12 km to kg", "rust"} {
		if b := Local(q); b != nil {
			t.Errorf("Local(%q) = %+v", q, b)
		}
	}
	// A query is one or the other, never both.
	for _, q := range []string{"2+2", "12 km to miles", "sqrt(16)", "20 c in f", "pi*2", "1 in to cm"} {
		_, calc := Calculate(q)
		_, conv := Convert(q)
		if calc && conv {
			t.Errorf("%q is both a calculation and a conversion", q)
		}
	}
}

var unitSeeds = []string{
	"12 km to miles", "20 c in f", "km to miles", "1 fl oz in ml", "10 in in cm", "-500 c to k", "1 gb to gib",
	"12 foo to bar", "7 days in paris", "", "to", "1 to 2", "in in in", "5 to to to m", "+", "-.5 m to km",
	"0 k to f", "99999999999999999999999999999 pb to bit", "°°° c to f", "\xff c to f", "1 c to c", "1e5 m to km",
}

// FuzzConvert checks that no input panics or hangs, that a box has the
// shape the page expects, and that Convert and LooksLikeConversion agree:
// an answered query always looks like a conversion, so the server never
// sends one to Wikipedia. Run it with go test -fuzz=FuzzConvert.
func FuzzConvert(f *testing.F) {
	for _, s := range unitSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, q string) {
		start := time.Now()
		b, ok := Convert(q)
		if d := time.Since(start); d > time.Second {
			t.Fatalf("Convert(%q) took %s", q, d)
		}
		if !ok {
			if b != nil {
				t.Fatalf("Convert(%q) = %+v with ok false", q, b)
			}
			return
		}
		if b == nil || b.Kind != Units || !strings.Contains(b.Summary, " = ") || !utf8.ValidString(b.Summary) {
			t.Fatalf("Convert(%q) = %+v", q, b)
		}
		if strings.Contains(b.Summary, "NaN") || strings.Contains(b.Summary, "Inf") {
			t.Fatalf("Convert(%q) shows a non-number: %q", q, b.Summary)
		}
		if !LooksLikeConversion(q) {
			t.Fatalf("Convert(%q) answered but LooksLikeConversion is false", q)
		}
		if Local(q) == nil {
			t.Fatalf("Convert(%q) answered but Local gave no box", q)
		}
	})
}
