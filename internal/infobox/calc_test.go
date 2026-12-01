// SPDX-License-Identifier: AGPL-3.0-or-later

package infobox

import (
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestCalculate(t *testing.T) {
	for _, c := range []struct{ query, want string }{
		{"2+2", "2 + 2 = 4"},
		{"  2 +   2  ", "2 + 2 = 4"},
		{"10/4", "10 / 4 = 2.5"},
		{"0.1+0.2", "0.1 + 0.2 = 0.3"},
		{"1/3", "1 / 3 = 0.333333333333"},
		{"2*3+4", "2 * 3 + 4 = 10"},
		{"2+3*4", "2 + 3 * 4 = 14"},
		{"(1+2)*3", "(1 + 2) * 3 = 9"},
		{"10 - 4 - 3", "10 - 4 - 3 = 3"},
		{"100 / 10 / 5", "100 / 10 / 5 = 2"},
		{"17 % 5", "17 % 5 = 2"},
		{"2^10", "2^10 = 1024"},
		{"2^3^2", "2^3^2 = 512"},
		{"-2^2", "-2^2 = -4"},
		{"2^-1", "2^-1 = 0.5"},
		{"2 * -3", "2 * -3 = -6"},
		{"--3+1", "--3 + 1 = 4"},
		{"+5+3", "+5 + 3 = 8"},
		{".5+.5", ".5 + .5 = 1"},
		{"sqrt(16)", "sqrt(16) = 4"},
		{"SQRT(16)*2", "sqrt(16) * 2 = 8"},
		{"abs(-3.5)", "abs(-3.5) = 3.5"},
		{"pi*2", "pi * 2 = 6.28318530718"},
		{"e^2", "e^2 = 7.38905609893"},
		{"ln(e)", "ln(e) = 1"},
		{"log(1000)", "log(1000) = 3"},
		{"sin(0)", "sin(0) = 0"},
		{"cos(0)", "cos(0) = 1"},
		{"tan(0)+1", "tan(0) + 1 = 1"},
		{"sqrt(abs(-16))", "sqrt(abs(-16)) = 4"},
		{"2×3", "2 * 3 = 6"},
		{"6 ÷ 3", "6 / 3 = 2"},
		{"5 − 2", "5 - 2 = 3"},
		{"1000000*1000000", "1000000 * 1000000 = 1000000000000"},
		{"123456789*1000000", "123456789 * 1000000 = 123456789000000"},
		{"2^100", "2^100 = 1.26765060023e+30"},
		{"1/8000", "1 / 8000 = 0.000125"},
		{"1/100000", "1 / 100000 = 0.00001"},
		{"1/3000000000", "1 / 3000000000 = 3.33333333333e-10"},
		{"0*5", "0 * 5 = 0"},
		{"-0+0", "-0 + 0 = 0"},
	} {
		b, ok := Calculate(c.query)
		if !ok {
			t.Errorf("Calculate(%q) gave no box, want %q", c.query, c.want)
			continue
		}
		if b.Kind != Calculator || b.Summary != c.want {
			t.Errorf("Calculate(%q) = %s %q, want %q", c.query, b.Kind, b.Summary, c.want)
		}
		if b.Title != "" || b.URL != "" || b.Image != "" || b.Source != "" || len(b.Facts) != 0 {
			t.Errorf("Calculate(%q) set more than Kind and Summary: %+v", c.query, b)
		}
	}
}

// infobox-1: a date or a phone number gets no calculator box. Three or
// more whole numbers joined by the same sign, - or /, with no spaces, used
// to be calculated: 2024-11-30 gave 1983, and 30/11/2024 gave 0.00134.
func TestNoCalculatorBoxForADateOrAPhoneNumber(t *testing.T) {
	for _, q := range []string{
		"2024-11-30", "30/11/2024", "11/30/2024", "2024/11/30", "30-11-2024", "1-2-3", "8/4/2", "10-4-3", "100/10/5",
		"555-123-4567", "1-800-555-0199", "0-0-0", "  2024-11-30  ", "2024-11-30\n", "1/2/3/4/5/6",
	} {
		if b, ok := Calculate(q); ok || b != nil {
			t.Errorf("Calculate(%q) = %+v, want no box", q, b)
		}
		if LooksLikeArithmetic(q) {
			t.Errorf("LooksLikeArithmetic(%q) = true", q)
		}
		if b := Local(q); b != nil {
			t.Errorf("Local(%q) = %+v, want no box", q, b)
		}
		// It is not held back as arithmetic any more, but Wikipedia's own
		// rule still is not met: a topic has a letter, and no slash.
		if TopicLike(q) {
			t.Errorf("TopicLike(%q) = true: numbers alone are no topic", q)
		}
	}
	// With a word beside it, a date is a topic like any other text.
	for _, q := range []string{"2024-11-30 eclipse", "1-2-3 go"} {
		if LooksLikeArithmetic(q) || !TopicLike(q) {
			t.Errorf("%q: arithmetic %v, topic %v; want a topic", q, LooksLikeArithmetic(q), TopicLike(q))
		}
	}
	// Two numbers calculate as before, and so does a longer run with a
	// space, a bracket, a decimal point, a sign in front or two different
	// signs.
	for _, tc := range []struct{ q, want string }{
		{"24/7", "24 / 7 = 3.42857142857"},
		{"10-3", "10 - 3 = 7"},
		{"2024-11", "2024 - 11 = 2013"},
		{"10 - 4 - 3", "10 - 4 - 3 = 3"},
		{"10-4 -3", "10 - 4 - 3 = 3"},
		{"8 / 4 / 2", "8 / 4 / 2 = 1"},
		{"(10-4-3)", "(10 - 4 - 3) = 3"},
		{"10-4-3.5", "10 - 4 - 3.5 = 2.5"},
		{"-10-4-3", "-10 - 4 - 3 = -17"},
		{"10-4/2", "10 - 4 / 2 = 8"},
		{"8/4-2", "8 / 4 - 2 = 0"},
		{"1+2+3", "1 + 2 + 3 = 6"},
		{"2*3*4", "2 * 3 * 4 = 24"},
		{"10-4-3+0", "10 - 4 - 3 + 0 = 3"},
	} {
		b, ok := Calculate(tc.q)
		if !ok || b.Summary != tc.want {
			t.Errorf("Calculate(%q) = %+v, %v; want %q", tc.q, b, ok, tc.want)
		}
		if !LooksLikeArithmetic(tc.q) {
			t.Errorf("LooksLikeArithmetic(%q) = false", tc.q)
		}
	}
}

func TestCalculateNoBox(t *testing.T) {
	for _, q := range []string{
		// Not arithmetic.
		"", "   ", "2", "-5", "(5)", "pi", "e", "hello", "rust programming", "12 km to miles",
		// Not an expression.
		"2+", "+", "*3", "(2+3", "2+3)", "()", "2 3", "sqrt 16", "sqrt()", "sqrt", "foo(2)",
		"2**3", "2pi", "2(3)", "(2)(3)", "1e5+1", "0x10+1", "1,000+1", "1.2.3+1", "2..5+1",
		"2 + two", "２+２", "2+2=4", "2+2;", "2+2\x00", "2 +\n+",
		// Outside a function's domain, or overflow.
		"1/0", "0/0", "10 % 0", "sqrt(-1)", "ln(0)", "ln(-1)", "log(0)", "(-8)^0.5", "0^-1",
		"2^1000000", "10^400", "9^9^9^9", "2^2^2^2^2", "1/(2^2000)", "10^308*10", "tan(pi/2)*10^300",
	} {
		if b, ok := Calculate(q); ok || b != nil {
			t.Errorf("Calculate(%q) = %+v, want no box", q, b)
		}
	}
}

// within fails the test if fn takes longer than limit: a hostile query
// must never hang the search.
func within(t *testing.T, limit time.Duration, name string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("%s: still running after %s", name, limit)
	}
}

func TestCalculateHostileInput(t *testing.T) {
	var cases = map[string]string{
		"tower of powers":      "9^9^9^9",
		"huge exponent":        "9^999999999999",
		"huge base and power":  "99999999999999999999^99999999999999999999",
		"deep brackets":        strings.Repeat("(", 150) + "1" + strings.Repeat(")", 150),
		"unclosed brackets":    strings.Repeat("(", 199),
		"long power chain":     strings.Repeat("2^", 90) + "2",
		"long function chain":  strings.Repeat("sqrt(", 30) + "16" + strings.Repeat(")", 30),
		"deep function chain":  strings.Repeat("abs(", 51) + "1" + strings.Repeat(")", 51),
		"too long":             strings.Repeat("1+", 150) + "1",
		"long digits":          strings.Repeat("9", 400),
		"long digits product":  strings.Repeat("9", 90) + "*" + strings.Repeat("9", 90),
		"signs only":           strings.Repeat("-", 5000),
		"operators only":       strings.Repeat("+*/^%", 100),
		"many open and close":  strings.Repeat("()", 100),
		"non-ASCII":            strings.Repeat("é", 300),
		"invalid UTF-8":        "\xff\xfe2+2\xc0",
		"long unary and power": strings.Repeat("-", 80) + "2^" + strings.Repeat("-", 80) + "3",
	}
	for name, q := range cases {
		within(t, 2*time.Second, name, func() {
			if b, ok := Calculate(q); ok && b == nil {
				t.Errorf("%s: ok with no box", name)
			} else if ok && !strings.Contains(b.Summary, " = ") {
				t.Errorf("%s: odd answer %q", name, b.Summary)
			}
			LooksLikeArithmetic(q)
		})
	}
	for _, q := range []string{
		"9^9^9^9", "9^999999999999", "deep", "2^2^2^2^2",
		strings.Repeat("(", 150) + "1" + strings.Repeat(")", 150),
		strings.Repeat("(", 51) + "1" + strings.Repeat(")", 51),
		strings.Repeat("2^", 90) + "2",
		strings.Repeat("1+", 150) + "1",
	} {
		if b, ok := Calculate(q); ok {
			t.Errorf("Calculate(%.30q… %d chars) = %q, want no box", q, utf8.RuneCountInString(q), b.Summary)
		}
	}
}

func TestCalculateLimits(t *testing.T) {
	// 50 brackets deep is the most that is allowed; 51 is too many.
	for depth, want := range map[int]bool{1: true, 49: true, 50: true, 51: false, 100: false} {
		q := strings.Repeat("(", depth) + "1+1" + strings.Repeat(")", depth)
		if _, ok := Calculate(q); ok != want {
			t.Errorf("%d brackets deep: ok = %v, want %v", depth, ok, want)
		}
	}
	// Chains of ^ count the same way.
	for n, want := range map[int]bool{2: true, 50: true, 51: false} {
		q := "1" + strings.Repeat("^1", n)
		if _, ok := Calculate(q); ok != want {
			t.Errorf("%d carets: ok = %v, want %v", n, ok, want)
		}
	}
	// 200 characters is the longest query, in characters, not bytes.
	long := strings.Repeat("1+", 99) + "11" // 200 characters
	if b, ok := Calculate(long); !ok || !strings.HasSuffix(b.Summary, " = 110") {
		t.Errorf("200 characters: %v %+v", ok, b)
	}
	if _, ok := Calculate(long + "1"); ok {
		t.Error("201 characters gave a box")
	}
	if _, ok := Calculate(strings.Repeat("×", 101)); ok {
		t.Error("101 multiplication signs gave a box")
	}
	if b, ok := Calculate(strings.Repeat("2×", 99) + "2"); !ok || utf8.RuneCountInString(strings.Repeat("2×", 99)+"2") != 199 || !strings.HasPrefix(b.Summary, "2 * 2 * 2") {
		t.Errorf("199 characters with multibyte signs: %v %+v", ok, b)
	}
	// A long run of signs is not nesting.
	if b, ok := Calculate(strings.Repeat("-", 194) + "1+1"); !ok || !strings.HasSuffix(b.Summary, " = 2") {
		t.Errorf("many signs: %v %+v", ok, b)
	}
}

func TestLooksLikeArithmetic(t *testing.T) {
	for _, q := range []string{
		"2+2", "2 + 2", "9^9^9^9", "2+", "5 % 3", "2 - 1", "sqrt(16)", "pi*2", "1/0", "sin(pi)",
		"(1+2)*3", "2×3", "1 +", "e^2", "10 ^ 400", "(-5)+1", "2 * -3", "log(0)", "abs(1",
		strings.Repeat("(", 80) + "1+1" + strings.Repeat(")", 80),
	} {
		if !LooksLikeArithmetic(q) {
			t.Errorf("LooksLikeArithmetic(%q) = false", q)
		}
	}
	for _, q := range []string{
		"", "2", "-5", "+5", "(-5)", "(5)", "pi", "e", "log", "2024", "3.14",
		"hello world", "sin city", "log in", "c++", "e commerce", "12 km to miles", "golang embed",
		"2 e 3", "1,000+1", "2+two", "1.2.3+1", "x+1", "2pi", "a*b",
	} {
		if LooksLikeArithmetic(q) {
			t.Errorf("LooksLikeArithmetic(%q) = true", q)
		}
	}
}

func TestFormatNumber(t *testing.T) {
	for _, c := range []struct {
		v    float64
		want string
	}{
		// -0.0 in Go's source is plain 0: the negative zero has to be made.
		{0, "0"}, {math.Copysign(0, -1), "0"}, {4, "4"}, {-4, "-4"}, {2.5, "2.5"}, {0.1 + 0.2, "0.3"},
		{1.0 / 3, "0.333333333333"}, {2.0 / 3, "0.666666666667"}, {100, "100"},
		{999999999999999, "999999999999999"}, {1e15, "1e+15"}, {-1e15, "-1e+15"},
		{12345.6789, "12345.6789"}, {1234567890123.5, "1234567890120"},
		{0.000125, "0.000125"}, {0.00001, "0.00001"}, {1.5e-9, "0.0000000015"}, {5e-10, "5e-10"},
		{1.26765060023e30, "1.26765060023e+30"},
	} {
		if got := formatNumber(c.v); got != c.want {
			t.Errorf("formatNumber(%v) = %q, want %q", c.v, got, c.want)
		}
	}
}

func TestLocal(t *testing.T) {
	if b := Local("2+2"); b == nil || b.Kind != Calculator || b.Summary != "2 + 2 = 4" {
		t.Errorf("Local(2+2) = %+v", b)
	}
	for _, q := range []string{"", "rust", "9^9^9^9", "1/0"} {
		if b := Local(q); b != nil {
			t.Errorf("Local(%q) = %+v, want nil", q, b)
		}
	}
}

// calcSeeds start the fuzzer and run as ordinary tests.
var calcSeeds = []string{
	"2+2", "1/0", "sqrt(-1)", "9^9^9^9", "2^3^2", "-2^2", "((((1))))", "sin(pi/2)", "log(1000)", "17 % 5",
	"", "(", ")", "()", "+", "-", "^", "1e5", "pi", "e", "e^e^e", "sqrt(sqrt(sqrt(2)))", "abs(abs(-1))",
	"2×3÷4−1", "1.2.3", ".", "..", "0.0000001*0.0000001", "10^308*10", "\xff", "２+２", "2 3", "ln(0)",
	strings.Repeat("(", 60) + "1" + strings.Repeat(")", 60), strings.Repeat("2^", 60) + "2",
}

// FuzzCalculate checks that no input panics or hangs, that a box has the
// shape the page expects, and that Calculate and LooksLikeArithmetic agree:
// an answered query always looks like arithmetic, so the server never
// sends one to Wikipedia. Run it with go test -fuzz=FuzzCalculate.
func FuzzCalculate(f *testing.F) {
	for _, s := range calcSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, q string) {
		start := time.Now()
		b, ok := Calculate(q)
		if d := time.Since(start); d > time.Second {
			t.Fatalf("Calculate(%q) took %s", q, d)
		}
		if !ok {
			if b != nil {
				t.Fatalf("Calculate(%q) = %+v with ok false", q, b)
			}
			return
		}
		if b == nil || b.Kind != Calculator || !strings.Contains(b.Summary, " = ") || !utf8.ValidString(b.Summary) {
			t.Fatalf("Calculate(%q) = %+v", q, b)
		}
		if strings.Contains(b.Summary, "NaN") || strings.Contains(b.Summary, "Inf") {
			t.Fatalf("Calculate(%q) shows a non-number: %q", q, b.Summary)
		}
		if !LooksLikeArithmetic(q) {
			t.Fatalf("Calculate(%q) answered but LooksLikeArithmetic is false", q)
		}
	})
}
