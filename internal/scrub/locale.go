// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"regexp"
	"strings"
)

// The place rules from the M4 brief, after the director's capture tool,
// version 0.6 (seekgo-probe scrub.go). Like the place fields of places.go,
// these write fixed values: Anytown, US for a place label, US for a
// country code and en-US for a market.

// PlaceLabel replaces the place that Mojeek prints in its footer.
const PlaceLabel = "Anytown, US"

var (
	// Mojeek prints the place it detected in its footer:
	// <span class="js-loc-chooser">Sometown, XX - detected automatically</span>,
	// with data-cc on the link beside it.
	locChooserRe = regexp.MustCompile(`(?i)<span\b[^>]*\bclass\s*=\s*["'](?:[^"']*\s)?js-loc-chooser(?:\s[^"']*)?["'][^>]*>([^<]*)`)
	dataCCRe     = regexp.MustCompile(`(?i)\bdata-cc\s*=\s*["']([A-Za-z]{2})["']`)
	// Bing offers a second language to visitors from some countries.
	langChangeRe = regexp.MustCompile(`(?is)<span\b[^>]*\bid\s*=\s*["']?langChange(?:["'\s/][^>]*)?>`)
	spanTagRe    = regexp.MustCompile(`(?i)<(/?)span\b[^>]*>`)
	// A market in a URL: mkt=en-GB or setmkt=en-GB.
	mktRe = regexp.MustCompile(`((?:[?&;]|&amp;|\\u0026)(?:mkt|setmkt)=)([A-Za-z]{2})-([A-Za-z]{2})\b`)
)

// caseLike returns s in upper case when model is all upper case, and in
// lower case otherwise.
func caseLike(model, s string) string {
	if model == strings.ToUpper(model) {
		return strings.ToUpper(s)
	}
	return strings.ToLower(s)
}

// isLetters2 reports a two-letter ASCII word, such as a country code.
func isLetters2(s string) bool {
	return len(s) == 2 && isASCIILetter(s[0]) && isASCIILetter(s[1])
}

func isASCIILetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// addCountry records a found country code, upper case. The fixed values
// (US, the replacement, and XX) are never recorded.
func (s *Scrubber) addCountry(cc string) {
	cc = strings.ToUpper(cc)
	if isLetters2(cc) && !isFixed(cc) {
		s.countries[cc] = true
	}
}

// addLabel records the parts of a place label such as "Sometown, XX": a
// two-letter part is a country code, a longer one a place name.
func (s *Scrubber) addLabel(label string) {
	for _, part := range strings.FieldsFunc(label, func(r rune) bool { return r == ',' || r == '/' || r == '|' }) {
		part = strings.TrimSpace(part)
		if isLetters2(part) {
			s.addCountry(part)
		} else {
			s.addPlace(part)
		}
	}
}

// locLabel splits the text of Mojeek's js-loc-chooser span into the place
// label and the rest, which starts at " - ". ok is false when there is no
// label or it is already PlaceLabel.
func locLabel(text string) (label, rest string, ok bool) {
	label, rest, found := strings.Cut(text, " - ")
	if found {
		rest = " - " + rest
	}
	t := strings.TrimSpace(label)
	return label, rest, t != "" && t != PlaceLabel
}

// learnLocale collects the place names and country codes that the place
// rules of this file find: Mojeek's footer label and data-cc, and the
// country of a market.
func (s *Scrubber) learnLocale(body string) {
	for _, m := range locChooserRe.FindAllStringSubmatchIndex(body, -1) {
		if label, _, ok := locLabel(body[m[2]:m[3]]); ok {
			s.addLabel(label)
		}
	}
	for _, m := range dataCCRe.FindAllStringSubmatch(body, -1) {
		s.addCountry(m[1])
	}
	for _, m := range mktRe.FindAllStringSubmatch(body, -1) {
		s.addCountry(m[3])
	}
}

// rewriteLocale applies the place rules of this file: Mojeek's footer
// label becomes PlaceLabel and every data-cc US, the contents of Bing's
// span#langChange are emptied, and a market becomes en-US.
func rewriteLocale(body string) string {
	body = replaceGroup(body, locChooserRe, 1, func(text string) string {
		label, rest, ok := locLabel(text)
		if !ok {
			return text
		}
		lead := label[:len(label)-len(strings.TrimLeft(label, " \t\r\n"))]
		trail := label[len(strings.TrimRight(label, " \t\r\n")):]
		return lead + PlaceLabel + trail + rest
	})
	body = replaceGroup(body, dataCCRe, 1, func(cc string) string {
		return caseLike(cc, "us")
	})
	body = emptyLangChange(body)
	return mktRe.ReplaceAllStringFunc(body, func(m string) string {
		sub := mktRe.FindStringSubmatch(m)
		if strings.EqualFold(sub[3], "us") && strings.EqualFold(sub[2], "en") {
			return m
		}
		return sub[1] + "en-" + caseLike(sub[3], "us")
	})
}

// rewriteCC turns cc= that carries a found country code into cc=US,
// keeping the case. Any other cc= value stays, such as DuckDuckGo's cc=sre.
func rewriteCC(body string, countries map[string]bool) string {
	for cc := range countries {
		re := regexp.MustCompile(`(?i)((?:[?&;]|&amp;|\\u0026)cc=)(` + cc + `)\b`)
		body = re.ReplaceAllStringFunc(body, func(m string) string {
			sub := re.FindStringSubmatch(m)
			return sub[1] + caseLike(sub[2], "us")
		})
	}
	return body
}

// emptyLangChange removes what Bing's span#langChange holds, nested spans
// included.
func emptyLangChange(body string) string {
	var b strings.Builder
	last := 0
	for _, m := range langChangeRe.FindAllStringIndex(body, -1) {
		if m[0] < last {
			continue // inside one already emptied
		}
		end := closingSpan(body, m[1])
		if end < 0 {
			continue
		}
		b.WriteString(body[last:m[1]])
		last = end
	}
	b.WriteString(body[last:])
	return b.String()
}

// closingSpan returns the index of the </span> that closes a span whose
// contents start at i, or -1.
func closingSpan(body string, i int) int {
	depth := 1
	for _, t := range spanTagRe.FindAllStringSubmatchIndex(body[i:], -1) {
		if t[3] > t[2] {
			depth--
		} else if !strings.HasSuffix(body[i+t[0]:i+t[1]], "/>") {
			depth++
		}
		if depth == 0 {
			return i + t[0]
		}
	}
	return -1
}

// replaceGroup replaces submatch g of every match of re with what fn
// returns for it.
func replaceGroup(s string, re *regexp.Regexp, g int, fn func(string) string) string {
	var b strings.Builder
	last := 0
	for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
		i, j := m[2*g], m[2*g+1]
		if i < 0 {
			continue
		}
		b.WriteString(s[last:i])
		b.WriteString(fn(s[i:j]))
		last = j
	}
	b.WriteString(s[last:])
	return b.String()
}
