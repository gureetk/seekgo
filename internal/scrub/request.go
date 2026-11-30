// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"regexp"
	"strings"
)

// The rules for values that an engine issues for one request, from the M8
// brief (step 0), after the director's capture tool, version 0.7
// (seekgo-probe scrub.go: reBingClickP, reNonceAttr and reGoToken).

var (
	// Bing's result links go through /ck/a?…&p=<value>&…; the query part
	// ends at a quote, a space, an angle bracket or a backslash.
	clickURLRe = regexp.MustCompile(`/ck/a\?[^"'<>\s\\]*`)
	// A nonce attribute, also inside a JavaScript or JSON string.
	nonceAttrRe = regexp.MustCompile(`(?i)\bnonce\s*=\s*\\?(["'])`)
	// Brave's encrypted result links: the token after /go/v1/ runs to the
	// next quote, ? or #. A space, an angle bracket or a backslash ends it
	// too.
	goTokenRe = regexp.MustCompile(`(?:/|\\/)go(?:/|\\/)v1(?:/|\\/)([^"'?#\s<>\\]+)`)
)

// eachClickP calls fn with the value of p in every URL that contains
// /ck/a?.
func eachClickP(s string, fn func(span)) {
	for _, m := range clickURLRe.FindAllStringIndex(s, -1) {
		eachURLParam(s[m[0]:m[1]], func(name string, v span) {
			if name == "p" {
				fn(span{m[0] + v.start, m[0] + v.end})
			}
		})
	}
}

// eachGoToken calls fn with the token after every /go/v1/.
func eachGoToken(s string, fn func(span)) {
	for _, m := range goTokenRe.FindAllStringSubmatchIndex(s, -1) {
		fn(span{m[2], m[3]})
	}
}

// eachNonceAttr calls fn with the value of every nonce attribute.
func eachNonceAttr(s string, fn func(span)) {
	for _, m := range nonceAttrRe.FindAllStringSubmatchIndex(s, -1) {
		q := s[m[2]]
		start := m[1]
		end := strings.IndexByte(s[start:], q)
		if end < 0 {
			continue
		}
		end += start
		if end > start && s[end-1] == '\\' {
			end-- // the closing quote of an escaped value
		}
		if end > start && !strings.ContainsAny(s[start:end], "\n<>") {
			fn(span{start, end})
		}
	}
}

// requestValues calls fn with the values that the request rules mask in
// place: p in /ck/a links, the /go/v1/ token and every nonce attribute.
// Short p values stay, as with every other URL parameter.
func requestValues(s string, fn func(span)) {
	eachClickP(s, func(v span) {
		if len(v.text(s)) >= minTokenGlobal {
			fn(v)
		}
	})
	eachGoToken(s, fn)
	eachNonceAttr(s, fn)
}

// pageNonces returns the nonce values of a page that are long enough to be
// hunted in the rest of that page.
func pageNonces(s string) []string {
	var out []string
	eachNonceAttr(s, func(v span) {
		if val := v.text(s); len(val) >= minTokenGlobal && isSecret(val) {
			out = append(out, val)
		}
	})
	return out
}
