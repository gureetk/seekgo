// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"bytes"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// The shapes of the M17 brief (step 6), which the earlier rules did not
// see: a place written as one string, Bing's request identifiers after a
// dot and in a data element, and two counts for the report: coordinate
// pairs under other names, and ads.

// geoNameParts are the parts of a field name, in any case, whose field can
// hold a place written as one string, as Brave's geoLocation does.
var geoNameParts = []string{"geo", "coord", "latlng", "latlon"}

func isGeoName(name string) bool {
	n := strings.ToLower(name)
	for _, p := range geoNameParts {
		if strings.Contains(n, p) {
			return true
		}
	}
	return false
}

// geoPairRe is a whole value of two decimal numbers joined by x, a comma,
// a semicolon, | or a space. Its group is the separator, with the spaces
// round it.
var geoPairRe = regexp.MustCompile(`^[-+]?\d+\.\d+(\s*[xX,;|]\s*|\s+)[-+]?\d+\.\d+$`)

// eachGeoPairFix calls fn with every place written as one string in a geo
// field, which becomes the coordinate value twice with the same separator:
// geoLocation:"12.345x-67.890" becomes geoLocation:"0x0".
func eachGeoPairFix(s string, fn func(fix)) {
	eachField(s, isGeoName, func(_ string, v span) {
		if m := geoPairRe.FindStringSubmatch(v.text(s)); m != nil {
			fn(fix{v, CoordValue + m[1] + CoordValue})
		}
	})
}

// coordPairRe is a quoted value that is nothing but two decimal numbers of
// two or more decimals each, joined as in geoPairRe. Its groups are the
// opening quote, the two numbers and the closing quote.
var coordPairRe = regexp.MustCompile(`(\\?["'])([-+]?\d{1,3}\.\d{2,})(?:\s*[xX,;|]\s*|\s+)([-+]?\d{1,3}\.\d{2,})(\\?["'])`)

// CoordPairs lists the quoted values in body that look like a place
// written as one string, by the name that stands before them ("?" when
// there is none): two decimal numbers of two or more decimals each, the
// first within 90 and the second within 180, joined as a geo field's are.
// Sizes and ratios can look the same, so they are reported, not masked: a
// person decides. Kinds come with the most frequent first.
func CoordPairs(body []byte) []OpaqueKind {
	s := string(body)
	counts := map[string]int{}
	for _, m := range coordPairRe.FindAllStringSubmatchIndex(s, -1) {
		if group(s, m, 1) != group(s, m, 4) || !within(group(s, m, 2), 90) || !within(group(s, m, 3), 180) {
			continue
		}
		// The name before the value, with the backslashes of escaped
		// quotes left out.
		before := strings.ReplaceAll(s[max(0, m[3]-40):m[3]], `\`, "")
		name := "?"
		if k := nameBeforeRe.FindStringSubmatch(before); k != nil {
			name = k[1]
		}
		counts[name]++
	}
	return sortedKinds(counts)
}

// within reports a number whose size is at most limit.
func within(v string, limit float64) bool {
	f, err := strconv.ParseFloat(v, 64)
	return err == nil && -limit <= f && f <= limit
}

// dottedFieldRe is the last part of a dotted name that is assigned, as in
// _G.RGUID="…" or CopilotSearchInitParams.convId = "…". Its group is that
// part.
var dottedFieldRe = regexp.MustCompile(`[A-Za-z0-9_$\])]\.([A-Za-z_$][A-Za-z0-9_$]*)\s*=\s*`)

// eachDottedToken calls fn with the quoted value assigned to every dotted
// name whose last part is a token name, when the value looks opaque (see
// opaque): Bing's scripts also assign words, as in
// n.Conversation="conversation". A bare value is code, and == is a
// comparison: neither has a quote where the value starts.
func eachDottedToken(s string, fn func(span)) {
	for _, m := range dottedFieldRe.FindAllStringSubmatchIndex(s, -1) {
		if !isTokenName(group(s, m, 1)) || m[1] >= len(s) || !strings.ContainsRune(`"'\`, rune(s[m[1]])) {
			continue
		}
		if v, ok := valueAt(s, m[1]); ok && opaque(v.text(s)) {
			fn(v)
		}
	}
}

var (
	tagRe      = regexp.MustCompile(`<[A-Za-z][A-Za-z0-9-]*\s[^<>]*>`)
	tagIDRe    = regexp.MustCompile(`(?i)\sid\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	tagValueRe = regexp.MustCompile(`(?i)\svalue\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
)

// eachElementToken calls fn with the value attribute of every element
// whose id is a token name, as in <data id="convId" value="…">, when the
// value looks opaque, as in eachDottedToken.
func eachElementToken(s string, fn func(span)) {
	for _, m := range tagRe.FindAllStringIndex(s, -1) {
		tag := s[m[0]:m[1]]
		id := firstGroup(tagIDRe.FindStringSubmatchIndex(tag))
		if id == nil || !isTokenName(tag[id[0]:id[1]]) {
			continue
		}
		if v := firstGroup(tagValueRe.FindStringSubmatchIndex(tag)); v != nil && opaque(tag[v[0]:v[1]]) {
			fn(span{m[0] + v[0], m[0] + v[1]})
		}
	}
}

// firstGroup returns the start and end of the first group of m that took
// part in the match, or nil.
func firstGroup(m []int) []int {
	for g := 2; g+1 < len(m); g += 2 {
		if m[g] >= 0 {
			return m[g : g+2]
		}
	}
	return nil
}

// Bing's ad block, and one inside another, which counts once.
const (
	adBlockSel  = "li.b_ad"
	adNestedSel = "li.b_ad li.b_ad"
)

// Ads counts the ads of a page: each ad block of Bing's (li.b_ad), and
// each link to bing.com/aclk? outside one. An ad is chosen by where the
// request comes from, so a page with one is not shared. The scrub does not
// cut ads out.
func Ads(body []byte) int {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return 0
	}
	n := doc.Find(adBlockSel).Not(adNestedSel).Length()
	doc.Find("a[href]").Each(func(_ int, a *goquery.Selection) {
		if href, _ := a.Attr("href"); isAdLink(href) && a.Closest(adBlockSel).Length() == 0 {
			n++
		}
	})
	return n
}

// isAdLink reports a link to Bing's ad redirect, /aclk on bing.com or on
// the page's own host.
func isAdLink(href string) bool {
	u, err := url.Parse(href)
	if err != nil || u.Path != "/aclk" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "" && u.Scheme == "" || host == "bing.com" || strings.HasSuffix(host, ".bing.com")
}
