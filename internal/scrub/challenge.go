// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"regexp"
	"strings"
)

// The token rules for challenge pages, from the M4 brief. They follow the
// director's capture tool, version 0.6 (seekgo-probe scrub.go).

var (
	// DuckDuckGo's challenge form posts to anomaly.js with the challenge's
	// key and state in the query string.
	anomalyURLRe = regexp.MustCompile(`anomaly\.js(\?[^"'<>\s]*)`)
	// Brave's block page carries a proof-of-work set:
	// challengeSet:{set_token:"…",tokens:["…",…]}.
	challengeSetRe = regexp.MustCompile(`["']?challengeSet["']?\s*:\s*\{[^}]*\}`)
	hexValueRe     = regexp.MustCompile(`\b[0-9a-fA-F]{8,}\b`)
	// DuckDuckGo's challenge names its puzzle pictures with 32-character
	// ids.
	puzzleIDRe = regexp.MustCompile(`(?:image-check_|image-|images/challenge/|data-id\s*=\s*["']\s*)([0-9a-fA-F]{32,})`)
)

// anomalyParams are the query parameters of an anomaly.js URL that hold
// the challenge's key and state.
var anomalyParams = map[string]bool{"gk": true, "p": true, "o": true, "ct": true}

// eachChallengeValue calls fn with every value that the challenge rules
// mask: the gk, p, o and ct values of an anomaly.js URL, every hex value
// in Brave's challengeSet, and DuckDuckGo's puzzle picture ids on a page
// that holds anomaly-modal.
func eachChallengeValue(s string, fn func(span)) {
	for _, m := range anomalyURLRe.FindAllStringSubmatchIndex(s, -1) {
		q := s[m[2]:m[3]]
		eachURLParam(q, func(name string, v span) {
			if anomalyParams[name] {
				fn(span{m[2] + v.start, m[2] + v.end})
			}
		})
	}
	for _, m := range challengeSetRe.FindAllStringIndex(s, -1) {
		for _, h := range hexValueRe.FindAllStringIndex(s[m[0]:m[1]], -1) {
			fn(span{m[0] + h[0], m[0] + h[1]})
		}
	}
	if strings.Contains(s, "anomaly-modal") {
		for _, m := range puzzleIDRe.FindAllStringSubmatchIndex(s, -1) {
			fn(span{m[2], m[3]})
		}
	}
}
