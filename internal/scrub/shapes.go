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

// The shapes of the M17 brief (steps 6 and 7), which the earlier rules did
// not see: a place written as one string or as an array of two numbers,
// Bing's request identifiers after a dot and in a data element, Bing's
// serving-site code, and two counts for the report: coordinate pairs
// under other names, and ads.

// geoNameParts are the parts of a field name, in any case and without _
// and -, whose field can hold a place written as one string, as Brave's
// geoLocation does.
var geoNameParts = []string{"geo", "coord", "latlng", "latlon"}

var nameDashes = strings.NewReplacer("_", "", "-", "")

func isGeoName(name string) bool {
	n := nameDashes.Replace(strings.ToLower(name))
	for _, p := range geoNameParts {
		if strings.Contains(n, p) {
			return true
		}
	}
	return false
}

// Parts of the pair patterns. A geo field's numbers may be whole or
// decimal; a pair in the report has two or more decimals each. Between
// the two numbers stands x, a comma, a semicolon, |, ~, /, _, : or +, with
// spaces round it or not, spaces alone, or %2C, %7C or %20 in either case.
const (
	geoNum      = `[-+]?\d+(?:\.\d+)?`
	reportNum   = `[-+]?\d{1,3}\.\d{2,}`
	pairSep     = `\s*[xX,;|~/_:+]\s*|\s+|%(?i:2C|7C|20)`
	urlPairSep  = `[xX,;|~/_:+]|%(?i:2C|7C|20)`
	maxGeoValue = 180 // the most either number of a geo field's pair may be
)

// geoPairRe is a whole value of two numbers joined by a separator. Its
// groups are the first number, the separator and the second number.
var geoPairRe = regexp.MustCompile(`^(` + geoNum + `)(` + pairSep + `)(` + geoNum + `)$`)

// geoArrayRe is an array of exactly two numbers at the start of a text. Its
// groups are the two numbers.
var geoArrayRe = regexp.MustCompile(`^\[\s*(` + geoNum + `)\s*,\s*(` + geoNum + `)\s*\]`)

// eachGeoPairFix calls fn with every place written as one string in a geo
// field, which becomes the coordinate value twice with the same separator:
// geoLocation:"12.345x-67.890" becomes geoLocation:"0x0". Both numbers must
// be at most maxGeoValue in size, so a size such as 1920x1080 stays.
func eachGeoPairFix(s string, fn func(fix)) {
	eachField(s, isGeoName, func(_ string, v span) {
		m := geoPairRe.FindStringSubmatch(v.text(s))
		if m != nil && within(m[1], maxGeoValue) && within(m[3], maxGeoValue) {
			fn(fix{v, CoordValue + m[2] + CoordValue})
		}
	})
}

// eachGeoArrayFix calls fn with each number of every array of exactly two
// numbers in a geo field, each of which becomes the coordinate value:
// geoLocation:[12.345,-67.890] becomes geoLocation:[0,0]. The limit of
// eachGeoPairFix holds here too.
func eachGeoArrayFix(s string, fn func(fix)) {
	for _, m := range fieldRe.FindAllStringSubmatchIndex(s, -1) {
		if group(s, m, 1) != group(s, m, 3) || !isGeoName(group(s, m, 2)) {
			continue
		}
		a := geoArrayRe.FindStringSubmatchIndex(s[m[1]:])
		if a == nil || !within(s[m[1]+a[2]:m[1]+a[3]], maxGeoValue) || !within(s[m[1]+a[4]:m[1]+a[5]], maxGeoValue) {
			continue
		}
		fn(fix{span{m[1] + a[2], m[1] + a[3]}, CoordValue})
		fn(fix{span{m[1] + a[4], m[1] + a[5]}, CoordValue})
	}
}

// ServingSiteValue replaces Bing's serving-site code.
const ServingSiteValue = "XXXX00"

// servingSiteRe is the value of Bing's serving-site code: 3 to 8 capital
// letters and digits.
var servingSiteRe = regexp.MustCompile(`^[A-Z0-9]{3,8}$`)

// eachServingSiteFix calls fn with the value of every field named exactly
// DA whose quoted value is a serving-site code. Bing's settings carry the
// code of the data centre that answered (_G={…,DA:"…",…}), which says
// roughly where a request came in; it becomes ServingSiteValue.
func eachServingSiteFix(s string, fn func(fix)) {
	eachField(s, func(name string) bool { return name == "DA" }, func(_ string, v span) {
		if v.start > 0 && (s[v.start-1] == '"' || s[v.start-1] == '\'') && servingSiteRe.MatchString(v.text(s)) {
			fn(fix{v, ServingSiteValue})
		}
	})
}

var (
	// coordPairRe is a quoted value that is nothing but a pair. Its groups
	// are the opening quote, the two numbers and the closing quote.
	coordPairRe = regexp.MustCompile(`(\\?["'])(` + reportNum + `)(?:` + pairSep + `)(` + reportNum + `)(\\?["'])`)
	// coordParamRe is a URL parameter whose value starts with a pair. Its
	// groups are the name and the two numbers; the value must end there.
	coordParamRe = regexp.MustCompile(`[?&;]([A-Za-z_][A-Za-z0-9_.-]*)=(` + reportNum + `)(?:` + urlPairSep + `)(` + reportNum + `)`)
	// coordArrayRe is an array of exactly two numbers. Its groups are the
	// two numbers.
	coordArrayRe = regexp.MustCompile(`\[\s*(` + reportNum + `)\s*,\s*(` + reportNum + `)\s*\]`)
)

// CoordPairs lists the values in body that look like a place written as
// one string, by the name that stands before them ("?" when there is none
// before a quoted value): two decimal numbers of two or more decimals
// each, the first within 90 and the second within 180, as a quoted value
// joined as a geo field's are, as the whole value of a URL parameter, or as
// an array of exactly two numbers under a name that is not a geo name.
// Sizes and ratios can look the same, so they are reported, not masked: a
// person decides. Kinds come with the most frequent first.
func CoordPairs(body []byte) []OpaqueKind {
	s := string(body)
	counts := map[string]int{}
	for _, m := range coordPairRe.FindAllStringSubmatchIndex(s, -1) {
		if group(s, m, 1) == group(s, m, 4) && isPlacePair(group(s, m, 2), group(s, m, 3)) {
			counts[nameBefore(s, m[3])]++
		}
	}
	for _, m := range coordParamRe.FindAllStringSubmatchIndex(s, -1) {
		ends := m[1] == len(s) || strings.IndexByte("&#\"' \t\r\n", s[m[1]]) >= 0
		if ends && isPlacePair(group(s, m, 2), group(s, m, 3)) {
			counts[group(s, m, 1)]++
		}
	}
	for _, m := range coordArrayRe.FindAllStringSubmatchIndex(s, -1) {
		name := nameBefore(s, m[0])
		if name != "?" && !isGeoName(name) && isPlacePair(group(s, m, 1), group(s, m, 2)) {
			counts[name]++
		}
	}
	return sortedKinds(counts)
}

// isPlacePair reports a latitude and a longitude: the first within 90, the
// second within 180.
func isPlacePair(lat, lon string) bool { return within(lat, 90) && within(lon, 180) }

// nameBefore returns the name that stands before s[at:], with the
// backslashes of escaped quotes left out, or "?".
func nameBefore(s string, at int) string {
	before := strings.ReplaceAll(s[max(0, at-40):at], `\`, "")
	if k := nameBeforeRe.FindStringSubmatch(before); k != nil {
		return k[1]
	}
	return "?"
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

// eventTokenRe is a quoted dotted name followed by a comma, as in Bing's
// sj_evt.fire("Predicted.RGuid", "…", false). Its groups are the opening
// quote, the last dotted part and the closing quote; the quotes must pair.
var eventTokenRe = regexp.MustCompile(`(\\?["'])[A-Za-z0-9_$-]+(?:\.[A-Za-z0-9_$-]+)*\.([A-Za-z_$][A-Za-z0-9_$-]*)(\\?["'])\s*,\s*`)

// eachEventToken calls fn with the quoted value after a quoted dotted name
// whose last part is a token name and a comma, when the value looks opaque
// (see eachDottedToken).
func eachEventToken(s string, fn func(span)) {
	for _, m := range eventTokenRe.FindAllStringSubmatchIndex(s, -1) {
		if group(s, m, 1) != group(s, m, 3) || !isTokenName(group(s, m, 2)) ||
			m[1] >= len(s) || !strings.ContainsRune(`"'\`, rune(s[m[1]])) {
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
