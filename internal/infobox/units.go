// SPDX-License-Identifier: AGPL-3.0-or-later

package infobox

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Limits on a conversion query.
const (
	// MaxUnitsLen is the longest query, in characters, that is read.
	MaxUnitsLen = 100
	// maxNumberLen is the longest number, in characters.
	maxNumberLen = 30
)

type category int

const (
	catLength category = iota
	catMass
	catVolume
	catTime
	catData
	catTemperature
)

// unit is one unit of measure. For every category except temperature,
// factor is the size of the unit in the category's base unit: meters,
// grams, liters, seconds and bytes.
type unit struct {
	cat    category
	symbol string
	factor float64
}

// Temperature units go through kelvin.
const (
	symC = "°C"
	symF = "°F"
	symK = "K"
)

// unitRows is the table of units: the symbol shown, the size in the base
// unit, and the names a query may use for it, in lower case. Imperial
// volumes are the US customary ones. Months and years are left out: their
// length is not one number. "ton" is left out because a short, a long and
// a metric ton differ.
var unitRows = []struct {
	cat     category
	symbol  string
	factor  float64
	aliases []string
}{
	// Length, in meters.
	{catLength, "mm", 0.001, []string{"mm", "millimeter", "millimeters", "millimetre", "millimetres"}},
	{catLength, "cm", 0.01, []string{"cm", "centimeter", "centimeters", "centimetre", "centimetres"}},
	{catLength, "m", 1, []string{"m", "meter", "meters", "metre", "metres"}},
	{catLength, "km", 1000, []string{"km", "kilometer", "kilometers", "kilometre", "kilometres"}},
	{catLength, "in", 0.0254, []string{"in", "inch", "inches"}},
	{catLength, "ft", 0.3048, []string{"ft", "foot", "feet"}},
	{catLength, "yd", 0.9144, []string{"yd", "yds", "yard", "yards"}},
	{catLength, "mi", 1609.344, []string{"mi", "mile", "miles"}},
	{catLength, "nmi", 1852, []string{"nmi", "nautical mile", "nautical miles"}},

	// Mass, in grams.
	{catMass, "mg", 0.001, []string{"mg", "milligram", "milligrams"}},
	{catMass, "g", 1, []string{"g", "gram", "grams", "gramme", "grammes"}},
	{catMass, "kg", 1000, []string{"kg", "kilogram", "kilograms", "kilogramme", "kilogrammes", "kilo", "kilos"}},
	{catMass, "t", 1e6, []string{"t", "tonne", "tonnes", "metric ton", "metric tons"}},
	{catMass, "oz", 28.349523125, []string{"oz", "ounce", "ounces"}},
	{catMass, "lb", 453.59237, []string{"lb", "lbs", "pound", "pounds"}},
	{catMass, "st", 6350.29318, []string{"st", "stone", "stones"}},

	// Volume, in liters.
	{catVolume, "ml", 0.001, []string{"ml", "milliliter", "milliliters", "millilitre", "millilitres"}},
	{catVolume, "l", 1, []string{"l", "liter", "liters", "litre", "litres"}},
	{catVolume, "tsp", 0.00492892159375, []string{"tsp", "teaspoon", "teaspoons"}},
	{catVolume, "tbsp", 0.01478676478125, []string{"tbsp", "tablespoon", "tablespoons"}},
	{catVolume, "fl oz", 0.0295735295625, []string{"fl oz", "floz", "fluid ounce", "fluid ounces"}},
	{catVolume, "cup", 0.2365882365, []string{"cup", "cups"}},
	{catVolume, "pt", 0.473176473, []string{"pt", "pint", "pints"}},
	{catVolume, "qt", 0.946352946, []string{"qt", "quart", "quarts"}},
	{catVolume, "gal", 3.785411784, []string{"gal", "gallon", "gallons"}},

	// Time, in seconds.
	{catTime, "ms", 0.001, []string{"ms", "millisecond", "milliseconds"}},
	{catTime, "s", 1, []string{"s", "sec", "secs", "second", "seconds"}},
	{catTime, "min", 60, []string{"min", "mins", "minute", "minutes"}},
	{catTime, "h", 3600, []string{"h", "hr", "hrs", "hour", "hours"}},
	{catTime, "d", 86400, []string{"d", "day", "days"}},
	{catTime, "wk", 604800, []string{"wk", "wks", "week", "weeks"}},

	// Data size, in bytes. kB, MB and the like are powers of 1000, and
	// KiB, MiB and the like powers of 1024. Names are matched in lower
	// case, so mb is megabytes and Mbit has to be spelled mbit.
	{catData, "bit", 0.125, []string{"bit", "bits"}},
	{catData, "B", 1, []string{"byte", "bytes"}},
	{catData, "kB", 1e3, []string{"kb", "kilobyte", "kilobytes"}},
	{catData, "MB", 1e6, []string{"mb", "megabyte", "megabytes"}},
	{catData, "GB", 1e9, []string{"gb", "gigabyte", "gigabytes"}},
	{catData, "TB", 1e12, []string{"tb", "terabyte", "terabytes"}},
	{catData, "PB", 1e15, []string{"pb", "petabyte", "petabytes"}},
	{catData, "KiB", 1 << 10, []string{"kib", "kibibyte", "kibibytes"}},
	{catData, "MiB", 1 << 20, []string{"mib", "mebibyte", "mebibytes"}},
	{catData, "GiB", 1 << 30, []string{"gib", "gibibyte", "gibibytes"}},
	{catData, "TiB", 1 << 40, []string{"tib", "tebibyte", "tebibytes"}},
	{catData, "PiB", 1 << 50, []string{"pib", "pebibyte", "pebibytes"}},
	{catData, "kbit", 125, []string{"kbit", "kilobit", "kilobits"}},
	{catData, "Mbit", 125e3, []string{"mbit", "megabit", "megabits"}},
	{catData, "Gbit", 125e6, []string{"gbit", "gigabit", "gigabits"}},

	// Temperature. The degree sign is dropped from a query before it is
	// matched, so °c is c.
	{catTemperature, symC, 0, []string{"c", "celsius", "centigrade", "degrees celsius", "degree celsius", "degrees c", "degree c", "deg c", "degc"}},
	{catTemperature, symF, 0, []string{"f", "fahrenheit", "degrees fahrenheit", "degree fahrenheit", "degrees f", "degree f", "deg f", "degf"}},
	{catTemperature, symK, 0, []string{"k", "kelvin", "kelvins"}},
}

// unitIndex maps each name to its unit. A name used twice is a mistake in
// the table above and stops every test run.
var unitIndex = func() map[string]*unit {
	idx := map[string]*unit{}
	for _, r := range unitRows {
		u := &unit{cat: r.cat, symbol: r.symbol, factor: r.factor}
		for _, a := range r.aliases {
			if _, dup := idx[a]; dup {
				panic("infobox: unit name used twice: " + a)
			}
			idx[a] = u
		}
	}
	return idx
}()

// connectors join the two units of a conversion.
var connectors = map[string]bool{"to": true, "in": true, "into": true, "as": true}

// Convert answers a conversion such as "12 km to miles", "20 c in f" or
// "5 ft as cm": a number and a unit, to, in, into or as, and another unit
// of the same kind. The number may be left out for 1 ("km to miles"). It
// reads length, mass, volume, time, data size and temperature. ok is false
// for any other query, for two units of different kinds or one unit twice,
// a result that is not a finite number, and a temperature below absolute
// zero: such input gets no box.
func Convert(query string) (b *Box, ok bool) {
	defer func() {
		if recover() != nil {
			b, ok = nil, false
		}
	}()
	c, ok := parseConversion(query)
	if !ok || c.from == c.to {
		return nil, false
	}
	v, ok := c.value()
	if !ok {
		return nil, false
	}
	box := &Box{
		Kind:    Units,
		Summary: formatSig(c.n, unitDigits) + " " + c.from.symbol + " = " + formatSig(v, unitDigits) + " " + c.to.symbol,
	}
	// One unit of the first kind in the second, unless that is the answer
	// already or the units are temperatures, whose scales have no ratio.
	if c.from.cat != catTemperature && c.n != 1 {
		if one, ok := (conversion{n: 1, from: c.from, to: c.to}).value(); ok {
			box.Facts = []Fact{{Label: "1 " + c.from.symbol, Value: formatSig(one, unitDigits) + " " + c.to.symbol}}
		}
	}
	return box, true
}

// LooksLikeConversion reports whether query reads as a conversion: a
// number, then something joined by to, in, into or as to something else,
// or two units of one kind with no number. It does not say that the units
// exist, so it also holds for "12 foo to bar" and "7 days in paris", which
// Convert rejects. The server keeps such a query away from Wikipedia: a
// conversion is never sent there.
func LooksLikeConversion(query string) bool {
	s, ok := normalizeConversion(query)
	if !ok {
		return false
	}
	if _, rest, hasNum := splitNumber(s); hasNum {
		return len(splitsAt(rest)) > 0
	}
	_, ok = parseConversion(query)
	return ok
}

// unitDigits is how many significant digits a conversion shows.
const unitDigits = 10

type conversion struct {
	n        float64
	from, to *unit
}

// value converts c.n from c.from to c.to. ok is false when the result is
// not finite or a temperature is below absolute zero.
func (c conversion) value() (float64, bool) {
	var v float64
	if c.from.cat == catTemperature {
		k := toKelvin(c.n, c.from.symbol)
		if k < -1e-9 {
			return 0, false
		}
		v = fromKelvin(math.Max(k, 0), c.to.symbol)
	} else {
		v = c.n * c.from.factor / c.to.factor
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func toKelvin(v float64, symbol string) float64 {
	switch symbol {
	case symC:
		return v + 273.15
	case symF:
		return (v-32)*5/9 + 273.15
	}
	return v
}

func fromKelvin(k float64, symbol string) float64 {
	switch symbol {
	case symC:
		return k - 273.15
	case symF:
		return (k-273.15)*9/5 + 32
	}
	return k
}

// parseConversion reads "<number> <unit> <connector> <unit>". It returns
// the first split of the words around a connector in which both sides are
// units of one kind, so "fl oz in ml" and "12 in in cm" both read as
// intended.
func parseConversion(query string) (conversion, bool) {
	s, ok := normalizeConversion(query)
	if !ok {
		return conversion{}, false
	}
	n, rest, hasNum := splitNumber(s)
	if !hasNum {
		n, rest = 1, s
	}
	for _, sp := range splitsAt(rest) {
		from, to := unitIndex[sp[0]], unitIndex[sp[1]]
		if from != nil && to != nil && from.cat == to.cat {
			return conversion{n: n, from: from, to: to}, true
		}
	}
	return conversion{}, false
}

// normalizeConversion lower-cases s, drops degree signs and collapses white
// space. It reports false for an empty or over-long query.
func normalizeConversion(s string) (string, bool) {
	if utf8.RuneCountInString(s) > MaxUnitsLen {
		return "", false
	}
	s = strings.NewReplacer("°", "", "º", "", "˚", "").Replace(strings.ToLower(s))
	s = strings.Join(strings.Fields(s), " ")
	return s, s != ""
}

// splitNumber takes a leading number off s: an optional sign, digits and
// at most one point. The rest has its leading space removed. hasNum is
// false if s does not start with a number, or the number is too long.
func splitNumber(s string) (n float64, rest string, hasNum bool) {
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	start := i
	digits, dots := 0, 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.') {
		if s[i] == '.' {
			dots++
		} else {
			digits++
		}
		i++
	}
	if digits == 0 || dots > 1 || i > maxNumberLen {
		return 0, s, false
	}
	n, err := strconv.ParseFloat(s[start:i], 64)
	if err != nil {
		return 0, s, false
	}
	if s[0] == '-' {
		n = -n
	}
	return n, strings.TrimLeft(s[i:], " "), true
}

// splitsAt returns every way to cut the words of s around a connector, as
// a pair of the words before it and the words after it, both not empty.
func splitsAt(s string) [][2]string {
	words := strings.Fields(s)
	var out [][2]string
	for i := 1; i < len(words)-1; i++ {
		if connectors[words[i]] {
			out = append(out, [2]string{strings.Join(words[:i], " "), strings.Join(words[i+1:], " ")})
		}
	}
	return out
}
