// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"regexp"
	"strings"
)

// The rules for values that an engine makes for one answer, or the time of
// that answer, from the M8b brief (step 1, rules 11 to 16). None names the
// user or a place, but only the engine that issued one could tie it to the
// request, so each is masked.

// urlTokenNames are URL parameters that hold a token besides the session
// names of isTokenName (rule 11): Brave's api_url links carry nonce, and
// Bing's next-page link for images carries imgbf. Matched without regard to
// case.
var urlTokenNames = map[string]bool{"nonce": true, "imgbf": true}

// isURLTokenName reports a URL parameter whose value is a token.
func isURLTokenName(name string) bool {
	return isTokenName(name) || urlTokenNames[strings.ToLower(name)]
}

var (
	// Bing's QueryID : <hex>, with : or = and any spaces (rule 12).
	queryIDRe = regexp.MustCompile(`\bQueryID(?:\\?["'])?\s*[:=]\s*(?:\\?["'])?([0-9A-Fa-f]{16,})`)

	// Server clocks (rule 13): Brave's serverTime:<digits> and
	// key:<13 digits>, and Bing's wlc_t = <digits>. A clock is masked in
	// place and not hunted elsewhere.
	serverTimeRe = regexp.MustCompile(`\bserverTime(?:\\?["'])?\s*:\s*([0-9]+)`)
	keyClockRe   = regexp.MustCompile(`key(?:\\?["'])?\s*:\s*([0-9]+)`)
	wlcTimeRe    = regexp.MustCompile(`\bwlc_t\s*=\s*([0-9]+)`)

	// The ids Bing makes for page elements (rule 14), also inside a
	// JavaScript or JSON string.
	elementIDAttrRe = regexp.MustCompile(`(?i)\bdata-(anchor-id|bubbleid)\s*=\s*\\?(["'])`)

	// Mojeek's feedback links: a data-id of 16 or more hex digits (rule 15).
	hexDataIDRe = regexp.MustCompile(`(?i)\bdata-id\s*=\s*\\?["']([0-9a-f]{16,})\\?["']`)

	// An ALTCHA challenge names its key prefix (rule 16).
	altchaRe     = regexp.MustCompile(`\bkeyPrefix\b`)
	expiresAtRe  = regexp.MustCompile(`\bexpiresAt(?:\\?["'])?\s*:\s*([0-9]+)`)
	hexDigitsRe  = regexp.MustCompile(`^[0-9A-Fa-f]+$`)
	altchaFields = map[string]bool{"salt": true, "nonce": true, "keyPrefix": true, "keySignature": true, "signature": true}
)

// Lengths from rules 13 and 14.
const (
	keyClockDigits  = 13 // the length of Brave's key clock
	minBubbleSuffix = 6  // hex digits at the end of a data-bubbleid value
)

// isHexDigit reports a hex digit.
func isHexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func isAlnum(c byte) bool { return c >= '0' && c <= '9' || isASCIILetter(c) }

// eachQueryID calls fn with every QueryID value of 16 or more hex digits. A
// value that goes on in letters or digits is not one.
func eachQueryID(s string, fn func(span)) {
	for _, m := range queryIDRe.FindAllStringSubmatchIndex(s, -1) {
		if m[3] < len(s) && isAlnum(s[m[3]]) {
			continue
		}
		fn(span{m[2], m[3]})
	}
}

// fieldStart reports whether a field name that starts at i stands alone:
// after an optional quote, no letter, digit, _, $ or . comes before it.
func fieldStart(s string, i int) bool {
	if i > 0 && (s[i-1] == '"' || s[i-1] == '\'') {
		i--
		if i > 0 && s[i-1] == '\\' {
			i--
		}
	}
	if i == 0 {
		return true
	}
	c := s[i-1]
	return !isAlnum(c) && c != '_' && c != '$' && c != '.'
}

// anomalyClocks are the anomaly.js parameters that hold the time of
// DuckDuckGo's challenge.
var anomalyClocks = map[string]bool{"ti": true, "st": true}

// eachClock calls fn with the digits of Brave's serverTime and key clocks,
// Bing's wlc_t, and the ti and st parameters of DuckDuckGo's anomaly.js
// links. An ALTCHA expiry is a fix instead (eachAltchaFix).
func eachClock(s string, fn func(span)) {
	for _, m := range anomalyURLRe.FindAllStringSubmatchIndex(s, -1) {
		eachURLParam(s[m[2]:m[3]], func(name string, v span) {
			if v := (span{m[2] + v.start, m[2] + v.end}); anomalyClocks[name] && strings.Trim(v.text(s), "0123456789") == "" {
				fn(v)
			}
		})
	}
	for _, re := range []*regexp.Regexp{serverTimeRe, keyClockRe, wlcTimeRe} {
		for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
			if re == keyClockRe && (m[3]-m[2] != keyClockDigits || !fieldStart(s, m[0])) {
				continue
			}
			fn(span{m[2], m[3]})
		}
	}
}

// urlDateClockRe is a whole URL parameter value holding a date and time in
// MM/DD/YYYY HH:MM:SS shape, percent-encoded or plain, as in Bing's
// StartDate and EndDate links (MM%2FDD%2FYYYY+HH%3AMM%3ASS). Its groups are
// the separators, so the replacement keeps the same spelling.
var urlDateClockRe = regexp.MustCompile(`^\d{2}(/|%(?i:2f))\d{2}(/|%(?i:2f))\d{4}(\+|%(?i:20))\d{2}(:|%(?i:3a))\d{2}(:|%(?i:3a))\d{2}$`)

// eachClockFix calls fn with every URL parameter whose whole value is a
// date and time in MM/DD/YYYY HH:MM:SS shape, percent-encoded or plain,
// replacing it with 01/01/2026 00:00:00 in the same spelling.
func eachClockFix(s string, fn func(fix)) {
	eachURLParam(s, func(_ string, v span) {
		if m := urlDateClockRe.FindStringSubmatch(v.text(s)); m != nil {
			fn(fix{v, "01" + m[1] + "01" + m[2] + "2026" + m[3] + "00" + m[4] + "00" + m[5] + "00"})
		}
	})
}

// eachQuotedAttr calls fn with the value of every attribute that re finds.
// re ends at the opening quote, which is its last submatch; the value runs
// to the same quote, without a backslash before it.
func eachQuotedAttr(s string, re *regexp.Regexp, fn func(name string, v span)) {
	for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
		g := len(m) - 2
		q := s[m[g]]
		start := m[1]
		end := strings.IndexByte(s[start:], q)
		if end < 0 {
			continue
		}
		end += start
		if end > start && s[end-1] == '\\' {
			end-- // the closing quote of an escaped value
		}
		name := ""
		if g > 2 && m[2] >= 0 {
			name = strings.ToLower(s[m[2]:m[3]])
		}
		if end > start && !strings.ContainsAny(s[start:end], "\n<>") {
			fn(name, span{start, end})
		}
	}
}

// eachElementID calls fn with the value of every data-anchor-id and
// data-bubbleid attribute.
func eachElementID(s string, fn func(name string, v span)) {
	eachQuotedAttr(s, elementIDAttrRe, fn)
}

// bubbleSuffix returns the part of a data-bubbleid value after its last _
// when that part is minBubbleSuffix or more hex digits, with the _.
func bubbleSuffix(v string) (string, bool) {
	i := strings.LastIndexByte(v, '_')
	if i < 0 {
		return "", false
	}
	last := v[i+1:]
	if len(last) < minBubbleSuffix || !hexDigitsRe.MatchString(last) {
		return "", false
	}
	return v[i:], true
}

// eachHexDataID calls fn with every data-id value of 16 or more hex digits.
func eachHexDataID(s string, fn func(span)) {
	for _, m := range hexDataIDRe.FindAllStringSubmatchIndex(s, -1) {
		fn(span{m[2], m[3]})
	}
}

// isAltcha reports a page that holds an ALTCHA challenge.
func isAltcha(s string) bool { return altchaRe.MatchString(s) }

// eachAltchaValue calls fn with the salt, nonce, keyPrefix, keySignature
// and signature of an ALTCHA challenge, at any length.
func eachAltchaValue(s string, fn func(span)) {
	if !isAltcha(s) {
		return
	}
	eachField(s, func(name string) bool { return altchaFields[name] }, func(_ string, v span) { fn(v) })
}

// eachAltchaFix calls fn with the expiry time of an ALTCHA challenge, which
// becomes 0. A single 0, not zeros of the same length, keeps the challenge
// valid JSON.
func eachAltchaFix(s string, fn func(fix)) {
	if !isAltcha(s) {
		return
	}
	for _, m := range expiresAtRe.FindAllStringSubmatchIndex(s, -1) {
		fn(fix{span{m[2], m[3]}, CoordValue})
	}
}

// eachIssuedValue calls fn with the values of rules 12, 15 and 16, which
// are masked in place and learned like other tokens, so that they are
// hunted in every page: QueryID, the hex data-id and the ALTCHA values.
// The element ids of rule 14 are hunted in their own page only (see
// pageValues).
func eachIssuedValue(s string, fn func(span)) {
	eachQueryID(s, fn)
	eachHexDataID(s, fn)
	eachAltchaValue(s, fn)
}

// pageValues returns the values of a page that are hunted in the rest of
// that page only: every nonce attribute (rule 8) and every element id
// (rule 14) of minTokenGlobal or more characters, and the hex suffix of a
// data-bubbleid value with the _ before it.
func pageValues(s string) []string {
	var out []string
	add := func(v string) {
		if len(v) >= minTokenGlobal && isSecret(v) {
			out = append(out, v)
		}
	}
	eachNonceAttr(s, func(v span) { add(v.text(s)) })
	eachElementID(s, func(name string, v span) {
		val := v.text(s)
		add(val)
		if name != "bubbleid" {
			return
		}
		if suffix, ok := bubbleSuffix(val); ok && isSecret(suffix) {
			out = append(out, suffix)
		}
	})
	return out
}
