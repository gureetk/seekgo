// SPDX-License-Identifier: AGPL-3.0-or-later

// Package scrub removes what identifies the capturing host from fixture
// bodies: IP addresses, cookie values, session tokens and places. It
// follows the scrub rules of the M3 brief (the director's capture tool,
// version 0.4), the additions of the M4 brief (version 0.6), those of the
// M8 brief (version 0.7), rules 11 to 18 of the M8b brief and the
// Startpage rules of the M15 brief (version 0.8, see startpage.go).
//
// Use it in two passes over all the pages of one run: Learn every page
// (and AddCookieValues for every Set-Cookie value seen), then Scrub each.
// Scrub checks its result again and returns an error, and no body, if an
// IP address, a cookie value or a token value is still there.
//
// A token replacement keeps the length and the character classes of what
// it replaces (see Mask), so parsers see the same shape. IP addresses are
// the exception: they become 203.0.113.1 and 2001:db8::1. So are places,
// which get fixed values (see places.go), because a mask would keep the
// shape of a city name or a postal code.
//
// A value that equals its own mask, such as an all-zero id or a value
// from a page that was scrubbed before, is not a secret, and the fixed
// values are never learned as places: Learn and Check skip them, so
// scrubbing a scrubbed page is allowed and changes nothing.
package scrub

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Replacement addresses, from the documentation ranges.
const (
	IPv4Replacement = "203.0.113.1"
	IPv6Replacement = "2001:db8::1"
)

// Thresholds from the rules.
const (
	minCookieWhole = 12 // a whole cookie value this long is replaced
	minCookiePart  = 16 // and so is each part of it this long
	minTokenGlobal = 8  // a token value this long is replaced in every page
	minPlaceGlobal = 3  // a place name this long is blanked in every page
)

// Options configure a Scrubber.
type Options struct {
	// HostIPs are the host's own public addresses. Besides every public
	// address, which is always replaced, the /64 prefix of an IPv6 one is
	// replaced wherever its text stands, and so is the dashed spelling of
	// an IPv4 one (and of its /24).
	HostIPs []netip.Addr
	// Hide lists extra words to blank in every page, such as a city or a
	// provider name.
	Hide []string
}

// Page is one fixture body.
type Page struct {
	Name string
	Body []byte
}

// Scrubber holds what was learned from all the pages of a run.
type Scrubber struct {
	opts      Options
	cookies   map[string]bool
	tokens    map[string]bool
	places    map[string]bool
	countries map[string]bool
	blocks    map[string][2]int // per page: encoded blocks found, changed
}

// New returns an empty Scrubber.
func New(opts Options) *Scrubber {
	return &Scrubber{
		opts:      opts,
		cookies:   map[string]bool{},
		tokens:    map[string]bool{},
		places:    map[string]bool{},
		countries: map[string]bool{},
		blocks:    map[string][2]int{},
	}
}

// EncodedBlocks returns how many base64 blocks that decode to JSON the
// last Scrub of the page named name found, and how many it changed.
func (s *Scrubber) EncodedBlocks(name string) (found, changed int) {
	b := s.blocks[name]
	return b[0], b[1]
}

// Mask returns s with every digit turned into 0, every hex letter into a
// (A when upper case) and every other letter into x (X). Other characters
// stay.
func Mask(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteByte('0')
		case r >= 'a' && r <= 'f':
			b.WriteByte('a')
		case r >= 'A' && r <= 'F':
			b.WriteByte('A')
		case unicode.IsUpper(r):
			b.WriteByte('X')
		case unicode.IsLetter(r):
			b.WriteByte('x')
		case unicode.IsDigit(r):
			b.WriteByte('0')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// isSecret reports whether v can be a secret. A value that equals its own
// mask cannot.
func isSecret(v string) bool { return v != "" && Mask(v) != v }

// AddCookieValues records values that servers set in Set-Cookie headers
// during the run. Each is replaced in every body: the whole value when it
// has minCookieWhole or more characters, and each part with minCookiePart
// or more. URL-decoded forms are covered too.
func (s *Scrubber) AddCookieValues(values ...string) {
	for _, v := range values {
		forms := []string{v}
		if d, err := url.QueryUnescape(v); err == nil && d != v {
			forms = append(forms, d)
		}
		for _, f := range forms {
			if utf8.RuneCountInString(f) >= minCookieWhole && isSecret(f) {
				s.cookies[f] = true
			}
			for _, p := range cookieParts.Split(f, -1) {
				if utf8.RuneCountInString(p) >= minCookiePart && isSecret(p) {
					s.cookies[p] = true
				}
			}
		}
	}
}

var cookieParts = regexp.MustCompile(`[&=|:;,.\s]+`)

// Learn collects token values, place names and countries from a page,
// and from the JSON of its encoded blocks.
func (s *Scrubber) Learn(p Page) {
	body := string(p.Body)
	s.learnText(body, false)
	for _, b := range findBlocks(body) {
		s.learnText(b.json(), true)
	}
}

// learnText is Learn for one text: a page, or the JSON of an encoded block
// (inBlock), where market fields teach countries too.
func (s *Scrubber) learnText(body string, inBlock bool) {
	addToken := func(v string, minLen int) {
		if utf8.RuneCountInString(v) >= minLen && isSecret(v) {
			s.tokens[v] = true
		}
	}
	long := func(v span) { addToken(v.text(body), minTokenGlobal) }
	eachField(body, isTokenName, func(_ string, v span) { long(v) })
	eachURLParam(body, func(name string, v span) {
		if isURLTokenName(name) {
			long(v)
		}
	})
	eachInputValue(body, func(v span) {
		addToken(v.text(body), 1)
	})
	eachChallengeValue(body, long)
	eachClickP(body, long)
	eachGoToken(body, long)
	eachIssuedValue(body, long)
	startpageValues(body, long)
	eachField(body, isPlaceField, func(name string, v span) {
		s.learnPlaceField(name, v.text(body))
	})
	eachEfLocAttr(body, func(name string, v span) {
		if name == "data-disp" {
			s.addLabel(v.text(body))
		}
	})
	s.learnLocale(body)
	s.learnStartpageCountries(body)
	if inBlock {
		s.learnMarkets(body)
	}
}

// addPlace records a place name and each comma-separated part of it. The
// fixed values that the place rules write are not places.
func (s *Scrubber) addPlace(v string) {
	v = strings.TrimSpace(v)
	if v == "" {
		return
	}
	for _, part := range append(strings.Split(v, ","), v) {
		part = strings.TrimSpace(part)
		if utf8.RuneCountInString(part) >= minPlaceGlobal && !isFixed(part) {
			s.places[part] = true
		}
	}
}

// Scrub returns the scrubbed body, or an error if the check after the
// scrub still finds something. The JSON of each encoded block is scrubbed
// first, with the same rules, and encoded again when it changed.
func (s *Scrubber) Scrub(p Page) ([]byte, error) {
	body := string(p.Body)
	blocks := findBlocks(body)
	// Values hunted in this page only: the page's and its blocks'.
	local := pageValues(body)
	for _, b := range blocks {
		local = append(local, pageValues(b.json())...)
	}
	body, found, changed := scrubBlocks(body, blocks, func(j string) string {
		return s.scrubText(j, local, true)
	})
	s.blocks[p.Name] = [2]int{found, changed}
	body = s.scrubText(body, local, false)

	out := []byte(body)
	if err := s.check(p, out, local); err != nil {
		return nil, err
	}
	return out, nil
}

// scrubText applies every rule to one text: a page, or the JSON of an
// encoded block (inBlock), where market fields are places too. local are
// the values hunted in this page only.
func (s *Scrubber) scrubText(body string, local []string, inBlock bool) string {
	// Fields in place: tokens, then places. A token value under
	// minTokenGlobal characters stays, in a field or a URL parameter.
	body = maskSpans(body, func(fn func(span)) {
		long := func(v span) {
			if utf8.RuneCountInString(v.text(body)) >= minTokenGlobal {
				fn(v)
			}
		}
		eachField(body, isTokenName, func(_ string, v span) { long(v) })
		eachURLParam(body, func(name string, v span) {
			if isURLTokenName(name) {
				long(v)
			}
		})
		eachInputValue(body, fn)
		eachChallengeValue(body, fn)
		requestValues(body, fn)
		eachIssuedValue(body, fn)
		eachElementID(body, func(_ string, v span) { fn(v) })
		eachClock(body, fn)
		startpageValues(body, fn)
	})
	body = replaceFixes(body, func(fn func(fix)) {
		eachPlaceFix(body, fn)
		eachAltchaFix(body, fn)
		eachStartpageFix(body, fn)
		if inBlock {
			eachMarketFix(body, fn)
		}
	})
	body = rewriteLocale(body)

	// Values found anywhere, in every page, and this page's own.
	var exact []string
	for v := range s.cookies {
		exact = append(exact, v)
	}
	for v := range s.tokens {
		exact = append(exact, v)
	}
	exact = append(exact, local...)
	body = replaceExact(body, exact)
	words := make([]string, 0, len(s.places)+len(s.opts.Hide))
	for v := range s.places {
		words = append(words, v)
	}
	words = append(words, s.opts.Hide...)
	body = blankWords(body, words)
	body = rewriteMarketTags(body, s.countries)
	body = rewriteCC(body, s.countries)

	// Addresses last, so nothing above can bring one back.
	body = s.replaceHostForms(body)
	return replaceIPs(body)
}

// Check reports what of the scrubbed body still identifies the host.
func (s *Scrubber) Check(p Page, body []byte) error { return s.check(p, body, nil) }

// check is Check, with values of the page itself that must be gone too.
// The JSON of each encoded block is checked as well.
func (s *Scrubber) check(p Page, body []byte, local []string) error {
	b := string(body)
	found := s.leftovers(b, local)
	for _, blk := range findBlocks(b) {
		for _, f := range s.leftovers(blk.json(), local) {
			found = append(found, f+" in a base64 block")
		}
	}
	if len(found) == 0 {
		return nil
	}
	slices.Sort(found)
	found = slices.Compact(found)
	return fmt.Errorf("scrub: %s still holds %s", p.Name, strings.Join(found, ", "))
}

// leftovers describes what of b still identifies the host, without the
// values themselves.
func (s *Scrubber) leftovers(b string, local []string) []string {
	var found []string
	eachIP(b, func(_, _ int, a netip.Addr) {
		found = append(found, "address "+a.String())
	})
	if spans, _ := s.hostFormSpans(b); len(spans) > 0 {
		found = append(found, "host address form "+spans[0].text(b))
	}
	for v := range s.cookies {
		if isSecret(v) && strings.Contains(b, v) {
			found = append(found, fmt.Sprintf("cookie value (%d chars)", len(v)))
		}
	}
	for v := range s.tokens {
		if isSecret(v) && strings.Contains(b, v) {
			found = append(found, fmt.Sprintf("token value (%d chars)", len(v)))
		}
	}
	for _, v := range local {
		if isSecret(v) && strings.Contains(b, v) {
			found = append(found, fmt.Sprintf("page value (%d chars)", len(v)))
		}
	}
	return found
}

// span is a byte range of a body.
type span struct{ start, end int }

func (v span) text(s string) string { return s[v.start:v.end] }

// maskSpans masks the spans that find reports, in one pass.
func maskSpans(s string, find func(func(span))) string {
	var spans []span
	find(func(v span) {
		if v.end > v.start {
			spans = append(spans, v)
		}
	})
	if len(spans) == 0 {
		return s
	}
	slices.SortFunc(spans, func(a, b span) int { return a.start - b.start })
	var b strings.Builder
	last := 0
	for _, v := range spans {
		if v.start < last {
			continue // overlaps one already masked
		}
		b.WriteString(s[last:v.start])
		b.WriteString(Mask(s[v.start:v.end]))
		last = v.end
	}
	b.WriteString(s[last:])
	return b.String()
}

// Session token names. Matched without regard to case.
var tokenNames = map[string]bool{
	"ig": true, "_ig": true, "iid": true, "cid": true, "muid": true, "sid": true,
	"cvid": true, "vqd": true, "sig": true, "fclid": true,
	"eventid": true, "suih": true, "rguid": true, "salt": true,
	"convid": true, "convsig": true, "urlcloaknonce": true, "conversation": true,
}

// isTokenName reports a known session field, or a CSRF, session, trace,
// request or client id name.
func isTokenName(name string) bool {
	if tokenNames[strings.ToLower(name)] {
		return true
	}
	n := strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(name))
	if strings.Contains(n, "csrf") || strings.Contains(n, "xsrf") {
		return true
	}
	switch n {
	case "session", "sessiontoken", "sessionkey", "reqid":
		return true
	}
	for _, suffix := range []string{"sessionid", "traceid", "requestid", "clientid"} {
		if strings.HasSuffix(n, suffix) {
			return true
		}
	}
	return false
}

// fieldRe finds a field name in JavaScript or JSON: right after {, ",",
// ; or (, optionally quoted (also with escaped quotes, as in JSON inside a
// string), then : or =. A name anywhere else, such as the last word of a
// quoted phrase, is not a field. Its groups are the quote before the name,
// the name and the quote after it; eachField wants the two quotes to pair.
var fieldRe = regexp.MustCompile(`[{,;(]\s*(\\?["'])?([A-Za-z_$][A-Za-z0-9_$-]*)(\\?["'])?\s*[:=]\s*`)

// eachField calls fn with the value span of every field whose name match
// accepts. A value counts only when it is a quoted string or a bare
// number: a bare word such as t.cid is code, and objects, arrays and empty
// values are skipped too.
//
// The quotes round a name must pair: the same quote on both sides, or none.
// A name with a quote before it and none after, as in ("IG="+u+"&x"), stands
// inside a string, where the = is text: what follows is the quote that ends
// that string, and reading a value from it would take the code between two
// strings for one.
func eachField(s string, match func(string) bool, fn func(name string, v span)) {
	for _, m := range fieldRe.FindAllStringSubmatchIndex(s, -1) {
		if group(s, m, 1) != group(s, m, 3) {
			continue
		}
		name := group(s, m, 2)
		if !match(name) {
			continue
		}
		if v, ok := valueAt(s, m[1]); ok {
			fn(name, v)
		}
	}
}

// group returns the text of group g of the match m in s, or "" when the
// group took no part in the match.
func group(s string, m []int, g int) string {
	if m[2*g] < 0 {
		return ""
	}
	return s[m[2*g]:m[2*g+1]]
}

// valueAt reads a scalar value starting at i: a quoted string (its
// contents) or a bare number.
func valueAt(s string, i int) (span, bool) {
	if i >= len(s) {
		return span{}, false
	}
	escaped := false
	if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\'') {
		escaped = true
		i++
	}
	if q := s[i]; q == '"' || q == '\'' {
		start := i + 1
		for j := start; j < len(s); j++ {
			switch {
			case escaped && s[j] == '\\' && j+1 < len(s) && s[j+1] == q:
				return span{start, j}, j > start
			case !escaped && s[j] == '\\':
				j++
			case !escaped && s[j] == q:
				return span{start, j}, j > start
			case s[j] == '\n':
				return span{}, false
			}
		}
		return span{}, false
	}
	j := i
	for j < len(s) && isBareChar(s[j]) {
		j++
	}
	if !bareNumberRe.MatchString(s[i:j]) {
		return span{}, false
	}
	return span{i, j}, true
}

// bareNumberRe is the only bare value that counts: a decimal number.
var bareNumberRe = regexp.MustCompile(`^-?[0-9]+(?:\.[0-9]+)?$`)

func isBareChar(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
		c == '_' || c == '-' || c == '.' || c == '%' || c == '+' || c == '/' || c == '$'
}

// urlParamRe finds name=value after ?, &, &amp; or &.
var urlParamRe = regexp.MustCompile(`(?:[?&;]|&amp;|\\u0026)([A-Za-z_][A-Za-z0-9_-]*)=([^&"'\s<>#\\]+)`)

func eachURLParam(s string, fn func(name string, v span)) {
	for _, m := range urlParamRe.FindAllStringSubmatchIndex(s, -1) {
		fn(s[m[2]:m[3]], span{m[4], m[5]})
	}
}

var (
	inputRe     = regexp.MustCompile(`(?is)<input\b[^>]*>`)
	hiddenRe    = regexp.MustCompile(`(?i)\btype\s*=\s*["']?hidden\b`)
	inputNameRe = regexp.MustCompile(`(?i)\bname\s*=\s*["']?([^"'\s>]+)`)
	valueAttrRe = regexp.MustCompile(`(?i)\bvalue\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
)

// eachInputValue calls fn with the value of every hidden input whose
// value looks opaque, and of every input named like a session token (such
// as vqd). The inputs of plainInputs are left alone.
func eachInputValue(s string, fn func(span)) {
	for _, m := range inputRe.FindAllStringIndex(s, -1) {
		tag := s[m[0]:m[1]]
		named := false
		if n := inputNameRe.FindStringSubmatch(tag); n != nil {
			if plainInputs[strings.ToLower(n[1])] {
				continue
			}
			named = isTokenName(n[1])
		}
		hidden := hiddenRe.MatchString(tag)
		if !named && !hidden {
			continue
		}
		v := valueAttrRe.FindStringSubmatchIndex(tag)
		if v == nil {
			continue
		}
		for g := 2; g < len(v); g += 2 {
			if v[g] >= 0 {
				val := tag[v[g]:v[g+1]]
				if named || opaque(val) {
					fn(span{m[0] + v[g], m[0] + v[g+1]})
				}
				break
			}
		}
	}
}

// opaque reports a value that looks like a token rather than a word:
// 8 or more characters with a digit, or 16 or more, and no spaces.
func opaque(v string) bool {
	if strings.ContainsAny(v, " \t\n") {
		return false
	}
	n := utf8.RuneCountInString(v)
	return n >= 16 || n >= minTokenGlobal && strings.ContainsAny(v, "0123456789")
}

var (
	efLocRe    = regexp.MustCompile(`(?is)<[a-z][a-z0-9]*\b[^>]*\bid\s*=\s*["']?g_EfLoc\b[^>]*>`)
	efLocAttrs = regexp.MustCompile(`(?i)\b(data-lat|data-lon|data-disp)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

// eachEfLocAttr calls fn with the data-lat, data-lon and data-disp values
// of Bing's g_EfLoc element.
func eachEfLocAttr(s string, fn func(name string, v span)) {
	for _, m := range efLocRe.FindAllStringIndex(s, -1) {
		tag := s[m[0]:m[1]]
		for _, a := range efLocAttrs.FindAllStringSubmatchIndex(tag, -1) {
			name := strings.ToLower(tag[a[2]:a[3]])
			for g := 4; g < len(a); g += 2 {
				if a[g] >= 0 {
					fn(name, span{m[0] + a[g], m[0] + a[g+1]})
					break
				}
			}
		}
	}
}

var latLongRe = regexp.MustCompile(`(?i)(?:\\?["'])?(?:data-)?(?:lat|lng|lon|long|latitude|longitude)(?:\\?["'])?\s*[:=]\s*(?:\\?["'])?(-?\d{1,3}\.\d+)`)

// eachLatLong calls fn with every keyed decimal latitude or longitude.
func eachLatLong(s string, fn func(span)) {
	for _, m := range latLongRe.FindAllStringSubmatchIndex(s, -1) {
		if m[0] > 0 && isWordByte(s[m[0]-1]) {
			continue // part of a longer name, such as "plateau"
		}
		fn(span{m[2], m[3]})
	}
}

func isWordByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
}

// replaceExact replaces every exact occurrence of each value with its
// mask, longest values first.
func replaceExact(s string, values []string) string {
	if len(values) == 0 {
		return s
	}
	slices.SortFunc(values, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	pairs := make([]string, 0, 2*len(values))
	for _, v := range values {
		pairs = append(pairs, v, Mask(v))
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

// blankWords masks every whole-word occurrence of each word, without
// regard to case, with and without its accents.
func blankWords(s string, words []string) string {
	seen := map[string]bool{}
	var alts []string
	for _, w := range words {
		w = strings.TrimSpace(w)
		for _, f := range []string{w, Fold(w)} {
			k := strings.ToLower(f)
			if f == "" || seen[k] {
				continue
			}
			seen[k] = true
			alts = append(alts, regexp.QuoteMeta(f))
		}
	}
	if len(alts) == 0 {
		return s
	}
	slices.SortFunc(alts, func(a, b string) int { return len(b) - len(a) })
	re := regexp.MustCompile(`(?i)` + strings.Join(alts, "|"))
	var b strings.Builder
	last := 0
	for _, m := range re.FindAllStringIndex(s, -1) {
		if !wordEdge(s, m[0], m[1]) {
			continue
		}
		b.WriteString(s[last:m[0]])
		b.WriteString(Mask(s[m[0]:m[1]]))
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// wordEdge reports whether s[i:j] is not inside a longer word.
func wordEdge(s string, i, j int) bool {
	if i > 0 {
		r, _ := utf8.DecodeLastRuneInString(s[:i])
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	if j < len(s) {
		r, _ := utf8.DecodeRuneInString(s[j:])
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// Fold removes accents from Latin letters: München becomes Munchen.
func Fold(s string) string {
	var b strings.Builder
	for _, r := range s {
		if f, ok := folds[r]; ok {
			b.WriteString(f)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var folds = func() map[rune]string {
	m := map[rune]string{'ß': "ss", 'æ': "ae", 'Æ': "AE", 'œ': "oe", 'Œ': "OE", 'ø': "o", 'Ø': "O", 'ł': "l", 'Ł': "L", 'đ': "d", 'Đ': "D", 'ı': "i"}
	for base, accented := range map[string]string{
		"a": "àáâãäåāăą", "c": "çćĉċč", "d": "ď", "e": "èéêëēĕėęě", "g": "ĝğġģ",
		"h": "ĥħ", "i": "ìíîïĩīĭį", "j": "ĵ", "k": "ķ", "l": "ĺļľŀ", "n": "ñńņň",
		"o": "òóôõöōŏő", "r": "ŕŗř", "s": "śŝşšș", "t": "ţťŧț", "u": "ùúûüũūŭůűų",
		"w": "ŵ", "y": "ýÿŷ", "z": "źżž",
	} {
		for _, r := range accented {
			m[r] = base
			if u := unicode.ToUpper(r); u != r {
				m[u] = strings.ToUpper(base)
			}
		}
	}
	return m
}()

// rewriteMarketTags turns an English tag for a found country, such as
// en-GB, into en-US, keeping the separator and the case.
func rewriteMarketTags(s string, countries map[string]bool) string {
	for cc := range countries {
		if cc == "US" || len(cc) != 2 {
			continue
		}
		re := regexp.MustCompile(`(?i)\ben([-_])` + cc + `\b`)
		s = re.ReplaceAllStringFunc(s, func(tag string) string {
			if tag[3] >= 'a' && tag[3] <= 'z' {
				return tag[:3] + "us"
			}
			return tag[:3] + "US"
		})
	}
	return s
}

// Non-public ranges besides the private, loopback, link-local, multicast
// and unspecified ones that netip knows.
var nonPublic = func() []netip.Prefix {
	var ps []netip.Prefix
	for _, p := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24",
		"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"2001:db8::/32", "3fff::/20",
	} {
		ps = append(ps, netip.MustParsePrefix(p))
	}
	return ps
}()

var globalUnicast6 = netip.MustParsePrefix("2000::/3")

// IsPublic reports a public address: not private, documentation,
// loopback, link-local, multicast or reserved. For IPv6, only 2000::/3.
func IsPublic(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() ||
		a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast() || a.IsMulticast() || a.IsUnspecified() {
		return false
	}
	if a.Is6() && !globalUnicast6.Contains(a) {
		return false
	}
	for _, p := range nonPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// Browser product tokens: a version after one of these, such as
// Chrome/135.0.0.0, is not an address.
var productTokens = map[string]bool{
	"chrome": true, "chromium": true, "headlesschrome": true, "firefox": true, "safari": true,
	"version": true, "edg": true, "edge": true, "edga": true, "edgios": true, "opr": true,
	"opera": true, "applewebkit": true, "gecko": true, "mobile": true, "crios": true,
	"fxios": true, "samsungbrowser": true, "yabrowser": true, "vivaldi": true,
	"brave": true, "mozilla": true, "electron": true, "ucbrowser": true, "trident": true,
}

var (
	ipv6Re    = regexp.MustCompile(`(?i)[0-9a-f]{4}(?::[0-9a-f]{0,4}){3,7}`)
	ipv6EncRe = regexp.MustCompile(`(?i)[0-9a-f]{4}(?:%3a[0-9a-f]{0,4}){3,7}`)
)

// eachIP calls fn for every public address in s, in plain or URL-encoded
// form, with its byte range.
func eachIP(s string, fn func(start, end int, a netip.Addr)) {
	eachIPv4(s, fn)
	for _, m := range ipv6Re.FindAllStringIndex(s, -1) {
		if !isolated(s, m[0], m[1], isHexOrColon) {
			continue
		}
		if a, err := netip.ParseAddr(s[m[0]:m[1]]); err == nil && a.Is6() && IsPublic(a) {
			fn(m[0], m[1], a)
		}
	}
	for _, m := range ipv6EncRe.FindAllStringIndex(s, -1) {
		if !isolated(s, m[0], m[1], isHexOrPercent) {
			continue
		}
		dec := strings.ReplaceAll(strings.ReplaceAll(s[m[0]:m[1]], "%3a", ":"), "%3A", ":")
		if a, err := netip.ParseAddr(dec); err == nil && a.Is6() && IsPublic(a) {
			fn(m[0], m[1], a)
		}
	}
}

func isHexOrColon(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' || c == ':'
}

func isHexOrPercent(c byte) bool { return isHexOrColon(c) && c != ':' || c == '%' }

func isolated(s string, i, j int, part func(byte) bool) bool {
	return (i == 0 || !part(s[i-1])) && (j == len(s) || !part(s[j]))
}

func isDigitOrDot(c byte) bool { return c >= '0' && c <= '9' || c == '.' }

// eachIPv4 finds runs of digits and dots that hold exactly four numbers.
// Longer runs are SVG path data, and a version after a browser product
// token is not an address.
func eachIPv4(s string, fn func(start, end int, a netip.Addr)) {
	for i := 0; i < len(s); {
		if !isDigitOrDot(s[i]) {
			i++
			continue
		}
		j := i
		for j < len(s) && isDigitOrDot(s[j]) {
			j++
		}
		start, end := i, j
		i = j
		for start < end && s[start] == '.' {
			start++
		}
		for end > start && s[end-1] == '.' {
			end--
		}
		run := s[start:end]
		if strings.Count(run, ".") != 3 || strings.Contains(run, "..") {
			continue
		}
		a, err := netip.ParseAddr(run)
		if err != nil || !a.Is4() || !IsPublic(a) {
			continue
		}
		if afterProduct(s, start) {
			continue
		}
		fn(start, end, a)
	}
}

// afterProduct reports whether s[:i] ends with a browser product token
// and a slash, as in Chrome/135.0.0.0.
func afterProduct(s string, i int) bool {
	if i == 0 || s[i-1] != '/' {
		return false
	}
	j := i - 1
	k := j
	for k > 0 && (s[k-1] >= 'a' && s[k-1] <= 'z' || s[k-1] >= 'A' && s[k-1] <= 'Z') {
		k--
	}
	return productTokens[strings.ToLower(s[k:j])]
}

// replaceIPs replaces every public address.
func replaceIPs(s string) string {
	type hit struct {
		start, end int
		repl       string
	}
	var hits []hit
	eachIP(s, func(i, j int, a netip.Addr) {
		r := IPv4Replacement
		if a.Is6() {
			r = IPv6Replacement
			if strings.Contains(strings.ToLower(s[i:j]), "%3a") {
				r = url.QueryEscape(IPv6Replacement)
			}
		}
		hits = append(hits, hit{i, j, r})
	})
	if len(hits) == 0 {
		return s
	}
	slices.SortFunc(hits, func(a, b hit) int { return a.start - b.start })
	var b strings.Builder
	last := 0
	for _, h := range hits {
		if h.start < last {
			continue
		}
		b.WriteString(s[last:h.start])
		b.WriteString(h.repl)
		last = h.end
	}
	b.WriteString(s[last:])
	return b.String()
}

// hostForms are the spellings of the host's addresses that the general
// rule does not catch: the dashed IPv4 address, its /24 in dashed form,
// and the /64 prefix of an IPv6 address, which is its first four groups
// as text.
func (s *Scrubber) hostForms() []string {
	var out []string
	for _, a := range s.opts.HostIPs {
		a = a.Unmap()
		switch {
		case a.Is4():
			b := a.As4()
			out = append(out, fmt.Sprintf("%d-%d-%d-", b[0], b[1], b[2]))
		case a.Is6():
			b := a.As16()
			out = append(out, fmt.Sprintf("%x:%x:%x:%x",
				uint16(b[0])<<8|uint16(b[1]), uint16(b[2])<<8|uint16(b[3]),
				uint16(b[4])<<8|uint16(b[5]), uint16(b[6])<<8|uint16(b[7])))
		}
	}
	return out
}

// hostFormSpans finds the host forms, each with its replacement.
//
// A dashed IPv4 address in the host's /24 counts as a whole token: after
// another digit it is another number. The text of the host's /64 counts
// wherever it stands, in either case, also right after a hex digit or a
// colon, as in ip:2a02:…, and with or without more of the address after
// it. That masks too much now and then, which costs nothing; missing the
// host's address would. The span runs on to the end of the hex digits and
// colons after it, and what stands before it stays.
func (s *Scrubber) hostFormSpans(body string) (spans []span, repl []string) {
	for _, h := range s.hostForms() {
		dashed := strings.HasSuffix(h, "-")
		re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(h))
		for _, m := range re.FindAllStringIndex(body, -1) {
			end := m[1]
			if dashed {
				if m[0] > 0 && body[m[0]-1] >= '0' && body[m[0]-1] <= '9' {
					continue
				}
				for end < len(body) && body[end] >= '0' && body[end] <= '9' {
					end++
				}
				spans, repl = append(spans, span{m[0], end}), append(repl, "203-0-113-1")
			} else {
				for end < len(body) && isHexOrColon(body[end]) {
					end++
				}
				spans, repl = append(spans, span{m[0], end}), append(repl, IPv6Replacement)
			}
		}
	}
	return spans, repl
}

// replaceHostForms replaces what hostFormSpans finds.
func (s *Scrubber) replaceHostForms(body string) string {
	for {
		spans, repl := s.hostFormSpans(body)
		if len(spans) == 0 {
			return body
		}
		v := spans[0]
		body = body[:v.start] + repl[0] + body[v.end:]
	}
}
