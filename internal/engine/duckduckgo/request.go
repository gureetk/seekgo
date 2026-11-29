// SPDX-License-Identifier: AGPL-3.0-or-later

// Package duckduckgo is the DuckDuckGo engine, through its HTML-only site:
// web results, page 1 only in v1. It uses the plain client: imitating
// Firefox's TLS drew the challenge page in the transport check. Blocking
// is per IP, and the headers below matter.
package duckduckgo

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/internal/browser"
	"github.com/gureetk/seekgo/internal/netx"
)

// Name is the engine's config name.
const Name = "duckduckgo"

// Mode is the client mode DuckDuckGo uses.
const Mode = netx.ModePlain

// MaxQueryLen is the first query length, in characters, that DuckDuckGo
// refuses.
const MaxQueryLen = 500

const (
	htmlURL = "https://html.duckduckgo.com/html/"
	referer = "https://html.duckduckgo.com/"
	// AllRegions is the kl value for no region.
	AllRegions = "wt-wt"
)

// BuildRequest returns the POST for q. Images, pages after the first and
// texts of MaxQueryLen characters or more give engine.ErrSkip. The request
// does not follow redirects: a 303 means no results.
func BuildRequest(q engine.Query) (*netx.Request, error) {
	if q.Category != "" && q.Category != engine.Web {
		return nil, engine.ErrSkip
	}
	if q.PageNumber() > 1 || utf8.RuneCountInString(q.Text) >= MaxQueryLen {
		// Page 2 needs the vqd value from page 1 (not in v1).
		return nil, engine.ErrSkip
	}
	kl := Region(q.Language, q.Region)
	h := http.Header{
		"Accept":          {browser.FirefoxAccept},
		"Accept-Language": {browser.AcceptLanguage(q.Language, q.Region)},
		"Content-Type":    {"application/x-www-form-urlencoded"},
		"Referer":         {referer},
		"Sec-Fetch-Dest":  {"document"},
		"Sec-Fetch-Mode":  {"navigate"},
		"Sec-Fetch-Site":  {"same-origin"},
		"Sec-Fetch-User":  {"?1"},
	}
	r := &netx.Request{
		Method:      http.MethodPost,
		URL:         htmlURL,
		Header:      h,
		Body:        []byte(browser.Query("q", q.Text, "b", "", "kl", kl)),
		NoRedirects: true,
	}
	// The kl cookie only when a region is set. df (time range) is not in
	// the Query type yet.
	if kl != AllRegions {
		r.Cookies = map[string]string{"kl": kl}
	}
	return r, nil
}

// Region returns DuckDuckGo's kl value: country then language, such as
// us-en or de-de, or AllRegions. The United Kingdom is uk, not gb.
func Region(lang, region string) string {
	cc := strings.ToLower(region)
	if cc == "" {
		return AllRegions
	}
	if cc == "gb" {
		cc = "uk"
	}
	return cc + "-" + browser.Lang(lang)
}
