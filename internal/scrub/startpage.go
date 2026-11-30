// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// The Startpage rules, from the M15 brief (step 0), after the director's
// capture tool, version 0.8 (seekgo-probe scrub.go: reSPKey, reSPParam,
// reSPIDKey, reSPTime, reSPCountry, the rule for other long random values
// with its three exceptions, and reSPIssued for an Anubis challenge), and
// two rules that the brief adds for the Anonymous View links. Startpage's
// per-request values run to hundreds of characters, past what the general
// token rules look at, so these rules take them at any length.

// Startpage fixed values.
const (
	// ChallengeTime replaces the time an Anubis challenge was issued.
	ChallengeTime = "2026-01-01T00:00:00.000000000Z"
	// AVLabel replaces the first label of an Anonymous View host, which
	// names a server site.
	AVLabel = "us"
	// RequestTime replaces Startpage's request_time.
	RequestTime = "0"
)

// Lengths from the reference.
const (
	minSPKey      = 8  // a value of spKeyRe, or of a URL parameter in spParams
	minSPID       = 6  // a value of spIDKeyRe
	minSPLong     = 40 // a long random value
	minChalRun    = 16 // a value inside an Anubis challenge
	minSPEntropy  = 4.2
	assetLookAway = 8 // how far after a long value to look for a file extension
)

var (
	// Long per-request values by name (reSPKey): the field or attribute,
	// optionally quoted, then : or =. The value must be quoted.
	spKeyRe = regexp.MustCompile(`\b(?:thash|imp_thash|impressionToken|airfind|ee_token|callback_sc|search_sc)(?:\\?["'])?\s*[:=]\s*`)

	// Ids and tokens in Startpage's page data (reSPIDKey): a JSON key that
	// ends like an id or a token, and a string value.
	spIDKeyRe = regexp.MustCompile(`"[A-Za-z_]*(?:_id|_token|_sc|Token|Id|thash|_nonce|_hash)"\s*:\s*"([^"]{6,})"`)

	// The time of the request (reSPTime), quoted or bare.
	spTimeRe = regexp.MustCompile(`"request_time"\s*:\s*"?([0-9.]+)`)

	// A two-letter country in the page data (reSPCountry).
	spCountryRe = regexp.MustCompile(`"[A-Za-z_]*(?:country|Country)[A-Za-z_]*"\s*:\s*"([A-Za-z]{2})"`)

	// Other long random values, and the three things that look like one but
	// are not: an inline picture, a readable link slug and a static file
	// name.
	spLongRe   = regexp.MustCompile(`[A-Za-z0-9_=-]{40,}`)
	dataURIRe  = regexp.MustCompile(`data:[a-z0-9/+.-]+;base64,[A-Za-z0-9+/=]+`)
	slugRe     = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+){3,}$`)
	assetExtRe = regexp.MustCompile(`^\.(?:woff2?|js|css|png|svg|jpe?g|webp|ico|gif|json|map)\b`)

	// An Anubis challenge (reAnubis, reSPIssued, reOpaqueRun).
	anubisRe    = regexp.MustCompile(`(?s)<script id="anubis_challenge"[^>]*>(.*?)</script>`)
	issuedAtRe  = regexp.MustCompile(`"issuedAt"\s*:\s*"([^"]*)"`)
	chalValueRe = regexp.MustCompile(`[A-Za-z0-9+/=_-]{16,}`)

	// An Anonymous View link, also with escaped slashes in page data: its
	// query runs to a quote, a space or an angle bracket.
	avProxyRe = regexp.MustCompile(`(?:/|\\/)av(?:/|\\/)proxy\?([^"'<>\s]*)`)
	// The host of an Anonymous View link. Its first label is <site>-browse.
	avHostRe = regexp.MustCompile(`(?i)([A-Za-z0-9-]+)-browse\.startpage\.com\b`)
)

// spParams are URL parameters whose values Startpage issues per request
// (reSPParam). They count on a Startpage page only.
var spParams = map[string]bool{"spch": true, "payload": true, "sc": true}

// avParams are the parameters of an Anonymous View link that Startpage
// issues per request.
var avParams = map[string]bool{"ep": true, "ek": true, "ekdata": true}

// plainInputs are hidden inputs whose values are fixed names, not tokens:
// Startpage's hsrc says which search box sent a search (v2-header,
// v2-hero).
var plainInputs = map[string]bool{"hsrc": true}

// isStartpage reports a Startpage page, by its scripts.
func isStartpage(s string) bool {
	return strings.Contains(s, "UIStartpage") || strings.Contains(s, "cdn.startpage.com")
}

// startpageValues calls fn with every value that the Startpage rules mask in
// place and hunt in every page: the long values by name, the values of
// Anonymous View links and an Anubis challenge's values, and on a Startpage
// page its spch, payload and sc parameters, its ids and tokens and any other
// long random value. The parameters count on Startpage's pages only, because
// other engines use the same names for words: Mojeek's links to other search
// engines carry sc=Startpage.
func startpageValues(s string, fn func(span)) {
	for _, m := range spKeyRe.FindAllStringIndex(s, -1) {
		if m[1] >= len(s) || !strings.ContainsRune(`"'\`, rune(s[m[1]])) {
			continue // not a quoted value
		}
		if v, ok := valueAt(s, m[1]); ok && utf8.RuneCountInString(v.text(s)) >= minSPKey {
			fn(v)
		}
	}
	eachAVValue(s, fn)
	eachChallengeRun(s, fn)
	if !isStartpage(s) {
		return
	}
	eachURLParam(s, func(name string, v span) {
		if spParams[name] && utf8.RuneCountInString(v.text(s)) >= minSPKey {
			fn(v)
		}
	})
	for _, m := range spIDKeyRe.FindAllStringSubmatchIndex(s, -1) {
		v := span{m[2], m[3]}
		if t := v.text(s); strings.ToLower(t) == t && !strings.ContainsAny(t, "0123456789") {
			continue // a plain word, such as the name of a kind
		}
		fn(v)
	}
	eachLongValue(s, fn)
}

// eachAVValue calls fn with the values of ep, ek and ekdata in every
// Anonymous View link, at any length.
func eachAVValue(s string, fn func(span)) {
	for _, m := range avProxyRe.FindAllStringSubmatchIndex(s, -1) {
		q := m[2] - 1 // from the ?, so the first parameter counts too
		eachURLParam(s[q:m[3]], func(name string, v span) {
			if avParams[name] {
				fn(span{q + v.start, q + v.end})
			}
		})
	}
}

// eachChallengeRun calls fn with every run of 16 or more token characters,
// with a letter and a digit, inside an Anubis challenge: its id, its random
// data and its hashes.
func eachChallengeRun(s string, fn func(span)) {
	for _, m := range anubisRe.FindAllStringSubmatchIndex(s, -1) {
		for _, r := range chalValueRe.FindAllStringIndex(s[m[2]:m[3]], -1) {
			v := span{m[2] + r[0], m[2] + r[1]}
			if mixedClasses(v.text(s)) {
				fn(v)
			}
		}
	}
}

// eachLongValue calls fn with every long random value of a Startpage page:
// minSPLong or more characters with a letter and a digit and an entropy of
// minSPEntropy or more, outside an inline picture, not a slug of words, and
// not a file name before an extension.
func eachLongValue(s string, fn func(span)) {
	pictures := dataURIRe.FindAllStringIndex(s, -1)
	for _, m := range spLongRe.FindAllStringIndex(s, -1) {
		v := s[m[0]:m[1]]
		if inside(pictures, []int{m[0], m[0] + 1}) || slugRe.MatchString(v) ||
			assetExtRe.MatchString(s[m[1]:min(len(s), m[1]+assetLookAway)]) ||
			!mixedClasses(v) || entropy(v) < minSPEntropy {
			continue
		}
		fn(span{m[0], m[1]})
	}
}

// eachStartpageFix calls fn with the fixed values of the Startpage rules:
// the time an Anubis challenge was issued, the first label of an Anonymous
// View host, and on a Startpage page its request time and every two-letter
// country.
func eachStartpageFix(s string, fn func(fix)) {
	for _, m := range anubisRe.FindAllStringSubmatchIndex(s, -1) {
		for _, t := range issuedAtRe.FindAllStringSubmatchIndex(s[m[2]:m[3]], -1) {
			fn(fix{span{m[2] + t[2], m[2] + t[3]}, ChallengeTime})
		}
	}
	for _, m := range avHostRe.FindAllStringSubmatchIndex(s, -1) {
		fn(fix{span{m[2], m[3]}, AVLabel})
	}
	if !isStartpage(s) {
		return
	}
	for _, m := range spTimeRe.FindAllStringSubmatchIndex(s, -1) {
		fn(fix{span{m[2], m[3]}, RequestTime})
	}
	for _, m := range spCountryRe.FindAllStringSubmatchIndex(s, -1) {
		cc := s[m[2]:m[3]]
		fn(fix{span{m[2], m[3]}, caseLike(cc, "us")})
	}
}

// learnStartpageCountries records every two-letter country of a Startpage
// page, so that its market tags and cc parameters are rewritten in every
// page.
func (s *Scrubber) learnStartpageCountries(body string) {
	if !isStartpage(body) {
		return
	}
	for _, m := range spCountryRe.FindAllStringSubmatch(body, -1) {
		s.addCountry(m[1])
	}
}
