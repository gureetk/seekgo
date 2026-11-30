// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"slices"
)

// The report of long random values that the rules left in a page, from the
// M8 brief (step 0), after opaqueKinds in the director's capture tool,
// version 0.7. Nothing is refused for it: the list is there so that a person
// looks at each kind before a page is shared.

var (
	// A run of 40 or more characters of letters, digits, -, _, +, / or =.
	longRunRe = regexp.MustCompile(`[A-Za-z0-9+/=_-]{40,}`)
	// The name that stands before a value: key=, key:, "key":, key( or key/.
	nameBeforeRe = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_-]{0,23})["']?\s*[=:(/]\s*["']?$`)
)

// minOpaqueEntropy is the least Shannon entropy, in bits per character, of a
// run that looks random. English words and repeated patterns stay below it.
const minOpaqueEntropy = 4.2

// OpaqueKind is one kind of long random value left in a page: the name that
// stands before it ("?" when there is none) and how many there are.
type OpaqueKind struct {
	Name  string
	Count int
}

func (k OpaqueKind) String() string { return fmt.Sprintf("%dx %s", k.Count, k.Name) }

// OpaqueKinds lists the long random-looking values in body that are not a
// mask: 40 or more characters of letters, digits, -, _, +, / or =, with
// both letters and digits, and spread over many characters. Kinds come
// with the most frequent first.
func OpaqueKinds(body []byte) []OpaqueKind {
	counts := map[string]int{}
	for _, m := range longRunRe.FindAllIndex(body, -1) {
		v := string(body[m[0]:m[1]])
		if !isSecret(v) || !mixedClasses(v) || entropy(v) < minOpaqueEntropy {
			continue
		}
		name := "?"
		if k := nameBeforeRe.FindSubmatch(body[max(0, m[0]-40):m[0]]); k != nil {
			name = string(k[1])
		}
		counts[name]++
	}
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
