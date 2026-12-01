// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The report of random values that the rules left in a page, from the M8
// brief (step 0), after opaqueKinds in the director's capture tool, version
// 0.7, with the kinds that rule 18 of the M8b brief adds. Nothing is
// refused for it: the list is there so that a person looks at each kind
// before a page is shared.

var (
	// A run of 40 or more characters of letters, digits, -, _, +, / or =.
	longRunRe = regexp.MustCompile(`[A-Za-z0-9+/=_-]{40,}`)
	// A run of letters and digits, for the kinds of rule 18.
	alnumRunRe = regexp.MustCompile(`[A-Za-z0-9]+`)
	// The name that stands before a value: key=, key:, "key":, key( or key/.
	nameBeforeRe = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_-]{0,23})["']?\s*[=:(/]\s*["']?$`)
)

// minOpaqueEntropy is the least Shannon entropy, in bits per character, of a
// run that looks random. English words and repeated patterns stay below it.
// Hex digits carry at most 4 bits, so hex has kinds of its own.
const minOpaqueEntropy = 4.2

// The kinds of rule 18.
const (
	minHexRun       = 16 // hex digits
	minHexDistinct  = 8  // different hex digits in it
	minCaseRun      = 20 // letters and digits, the letters in one case
	minCaseDistinct = 10 // different characters in it
	// clockWindow is how far from the capture a Unix time may be.
	clockWindow = 48 * time.Hour
)

// OpaqueKind is one kind of random value left in a page: the name that
// stands before it ("?" when there is none) and how many there are.
type OpaqueKind struct {
	Name  string
	Count int
}

func (k OpaqueKind) String() string { return fmt.Sprintf("%dx %s", k.Count, k.Name) }

// OpaqueKinds lists the random-looking values in body that are not their
// own mask:
//   - 40 or more characters of letters, digits, -, _, +, / or =, with both
//     letters and digits, and spread over many characters;
//   - 16 or more hex digits with 8 or more different digits;
//   - 20 or more letters and digits, the letters in one case, with both
//     kinds and 10 or more different characters;
//   - numbers of 10, 13 or 16 digits whose first 10 digits are a Unix time
//     within two days of capture. A zero capture time leaves them out.
//
// The last three are runs of letters and digits outside the first kind.
// Kinds come with the most frequent first.
func OpaqueKinds(body []byte, capture time.Time) []OpaqueKind {
	counts := map[string]int{}
	add := func(start int) {
		name := "?"
		if k := nameBeforeRe.FindSubmatch(body[max(0, start-40):start]); k != nil {
			name = string(k[1])
		}
		counts[name]++
	}
	var long [][]int
	for _, m := range longRunRe.FindAllIndex(body, -1) {
		v := string(body[m[0]:m[1]])
		if !isSecret(v) || !mixedClasses(v) || entropy(v) < minOpaqueEntropy {
			continue
		}
		long = append(long, m)
		add(m[0])
	}
	for _, m := range alnumRunRe.FindAllIndex(body, -1) {
		if inside(long, m) {
			continue
		}
		v := string(body[m[0]:m[1]])
		if isSecret(v) && (isHexKind(v) || isCaseKind(v) || isClockKind(v, capture)) {
			add(m[0])
		}
	}
	return sortedKinds(counts)
}

// sortedKinds turns counts by name into kinds, the most frequent first,
// then by name.
func sortedKinds(counts map[string]int) []OpaqueKind {
	kinds := make([]OpaqueKind, 0, len(counts))
	for n, c := range counts {
		kinds = append(kinds, OpaqueKind{n, c})
	}
	slices.SortFunc(kinds, func(a, b OpaqueKind) int {
		if c := cmp.Compare(b.Count, a.Count); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return kinds
}

// inside reports whether m lies within one of the sorted spans.
func inside(spans [][]int, m []int) bool {
	i, _ := slices.BinarySearchFunc(spans, m[0], func(s []int, x int) int {
		if s[1] <= x {
			return -1
		}
		if s[0] > x {
			return 1
		}
		return 0
	})
	return i < len(spans) && spans[i][0] <= m[0] && m[1] <= spans[i][1]
}

// isHexKind reports minHexRun or more hex digits with minHexDistinct or
// more different ones.
func isHexKind(v string) bool {
	if len(v) < minHexRun {
		return false
	}
	seen := map[byte]bool{}
	for i := 0; i < len(v); i++ {
		if !isHexDigit(v[i]) {
			return false
		}
		seen[v[i]|0x20] = true
	}
	return len(seen) >= minHexDistinct
}

// isCaseKind reports minCaseRun or more letters and digits with both kinds,
// the letters all lower case or all upper case, and minCaseDistinct or more
// different characters.
func isCaseKind(v string) bool {
	if len(v) < minCaseRun || !mixedClasses(v) {
		return false
	}
	if v != strings.ToLower(v) && v != strings.ToUpper(v) {
		return false
	}
	seen := map[byte]bool{}
	for i := 0; i < len(v); i++ {
		seen[v[i]] = true
	}
	return len(seen) >= minCaseDistinct
}

// isClockKind reports a number of 10, 13 or 16 digits whose first 10 digits
// are a Unix time within clockWindow of capture.
func isClockKind(v string, capture time.Time) bool {
	if capture.IsZero() || len(v) != 10 && len(v) != 13 && len(v) != 16 {
		return false
	}
	secs, err := strconv.ParseInt(v[:10], 10, 64)
	if err != nil || strings.Trim(v, "0123456789") != "" {
		return false
	}
	d := time.Unix(secs, 0).Sub(capture)
	return -clockWindow <= d && d <= clockWindow
}

// mixedClasses reports a value with both a letter and a digit.
func mixedClasses(v string) bool {
	letter, digit := false, false
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c >= '0' && c <= '9':
			digit = true
		case isASCIILetter(c):
			letter = true
		}
	}
	return letter && digit
}

// entropy is the Shannon entropy of v's bytes, in bits per byte.
func entropy(v string) float64 {
	var n [256]int
	for i := 0; i < len(v); i++ {
		n[v[i]]++
	}
	e := 0.0
	for _, c := range n {
		if c > 0 {
			p := float64(c) / float64(len(v))
			e -= p * math.Log2(p)
		}
	}
	return e
}
