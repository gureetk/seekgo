// SPDX-License-Identifier: AGPL-3.0-or-later

// Package mojeek is the Mojeek engine: web results, up to 10 pages. It
// uses the plain client. Searching needs a token from a proof-of-work
// handshake (an ALTCHA challenge), sent as the TokenCookie cookie. This
// package has the request builders, the ALTCHA solver (altcha.go), the
// handshake (handshake.go), the parser (web.go) and the Engine, which
// keeps its token fresh in the background (engine.go).
package mojeek

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/internal/browser"
	"github.com/gureetk/seekgo/internal/netx"
)

// Name is the engine's config name.
const Name = "mojeek"

// Mode is the client mode Mojeek uses.
const Mode = netx.ModePlain

// MaxPages is the last page asked for.
const MaxPages = 10

// TokenCookie is the cookie the handshake earns. The caller adds it to a
// search request.
const TokenCookie = "chllg"

const (
	base           = "https://www.mojeek.com"
	searchURL      = base + "/search"
	challengeURL   = base + "/captcha/challenge"
	preferencesURL = base + "/preferences"
)

// BuildRequest returns the search request for q, without the token
// cookie. Images and pages after MaxPages give engine.ErrSkip.
func BuildRequest(q engine.Query) (*netx.Request, error) {
	if q.Category != "" && q.Category != engine.Web {
		return nil, engine.ErrSkip
	}
	page := q.PageNumber()
	if page > MaxPages {
		return nil, engine.ErrSkip
	}
	safe := "0"
	if q.SafeSearch > engine.SafeOff {
		safe = "1"
	}
	pairs := []string{"q", q.Text, "safe", safe}
	if page > 1 {
		// s is the 1-based number of the first result: the page links
		// of testdata/mojeek/web_results.plain.html ask for s=11, 21 and
		// so on. Never on page 1: SearXNG notes that it triggers rate
		// limiting.
		pairs = append(pairs, "s", strconv.Itoa(10*(page-1)+1))
	}
	// lb and arc take the values of the /preferences page's options.
	// Confirm them against its fixture; arc is sent only for a region.
	cookies := map[string]string{"lb": browser.Lang(q.Language)}
	if q.Region != "" {
		cookies["arc"] = strings.ToLower(q.Region)
	}
	return &netx.Request{
		URL:     searchURL + "?" + browser.Query(pairs...),
		Header:  browser.FirefoxNavigation(browser.AcceptLanguage(q.Language, q.Region)),
		Cookies: cookies,
	}, nil
}

// ChallengeRequest returns the handshake's first request, which answers
// with the challenge as JSON.
func ChallengeRequest() *netx.Request {
	return &netx.Request{
		URL: challengeURL,
		Header: http.Header{
			"Accept":          {"application/json, */*;q=0.8"},
			"Accept-Language": {browser.AcceptLanguage("", "")},
			"Referer":         {base + "/"},
			"Sec-Fetch-Dest":  {"empty"},
			"Sec-Fetch-Mode":  {"cors"},
			"Sec-Fetch-Site":  {"same-origin"},
		},
	}
}

// PreferencesRequest returns the request for the preferences page, whose
// options give the lb and arc values.
func PreferencesRequest() *netx.Request {
	return &netx.Request{
		URL:    preferencesURL,
		Header: browser.FirefoxNavigation(browser.AcceptLanguage("", "")),
	}
}
