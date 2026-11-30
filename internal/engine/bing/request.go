// SPDX-License-Identifier: AGPL-3.0-or-later

// Package bing is the Bing engine: web results (page 1 only in v1) and
// images. It uses the plain client with the Firefox User-Agent its
// fixtures were captured with: with a Chrome user agent the web page had
// no b_algo blocks.
package bing

import (
	"strconv"
	"strings"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/internal/browser"
	"github.com/gureetk/seekgo/internal/netx"
)

// Name is the engine's config name.
const Name = "bing"

// Mode is the client mode Bing uses.
const Mode = netx.ModePlain

// ImagesPerPage is how many images one images request asks for.
const ImagesPerPage = 35

const (
	webURL    = "https://www.bing.com/search"
	imagesURL = "https://www.bing.com/images/async"
)

// noCountry lists regions for which cc is left out: SearXNG says Bing
// returns junk for them.
var noCountry = map[string]bool{"us": true, "cn": true, "ru": true}

var adlt = [...]string{engine.SafeOff: "off", engine.SafeModerate: "moderate", engine.SafeStrict: "strict"}

// BuildRequest returns the request for q. Web search has page 1 only, so
// a later page gives engine.ErrSkip.
func BuildRequest(q engine.Query) (*netx.Request, error) {
	if q.IsImages() {
		return imagesRequest(q), nil
	}
	if q.Category != "" && q.Category != engine.Web {
		return nil, engine.ErrSkip
	}
	if q.PageNumber() > 1 {
		// Bing's web paging depends on JavaScript. first= is to be tested
		// against a real fixture later.
		return nil, engine.ErrSkip
	}
	pairs := []string{"q", q.Text, "adlt", safe(q.SafeSearch)}
	if q.Language != "" {
		pairs = append(pairs, "setlang", strings.ToLower(q.Language))
	}
	if cc := strings.ToLower(q.Region); cc != "" && !noCountry[cc] {
		pairs = append(pairs, "cc", cc)
	}
	return &netx.Request{
		URL:    webURL + "?" + browser.Query(pairs...),
		Header: browser.FirefoxNavigation(browser.AcceptLanguage(q.Language, q.Region)),
	}, nil
}

func imagesRequest(q engine.Query) *netx.Request {
	first := (q.PageNumber()-1)*ImagesPerPage + 1
	// The fixtures were asked for with mmasync=1 and came back with
	// images (Omnisearch used async=content instead). adlt takes the web
	// search's values; SearXNG sends none here, so its effect is for the
	// live test to show.
	return &netx.Request{
		URL: imagesURL + "?" + browser.Query(
			"q", q.Text,
			"mmasync", "1",
			"first", strconv.Itoa(first),
			"count", strconv.Itoa(ImagesPerPage),
			"adlt", safe(q.SafeSearch)),
		Header: browser.FirefoxNavigation(browser.AcceptLanguage(q.Language, q.Region)),
	}
}

func safe(level int) string {
	if level < 0 || level >= len(adlt) {
		level = engine.SafeModerate
	}
	return adlt[level]
}
