// SPDX-License-Identifier: AGPL-3.0-or-later

// Package brave is the Brave Search engine, for images (page 1 only).
//
// Brave web is not in this version. Since 2026-11-11 Brave encrypts every
// web result link: a page fetched by a program holds only /go/v1/<token>
// redirects, and a browser asks Brave for a key to each link. The web
// request below stays for a later look, with the payload parser.
package brave

import (
	"strconv"
	"strings"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/internal/browser"
	"github.com/gureetk/seekgo/internal/netx"
)

// Name is the engine's config name.
const Name = "brave"

// Mode and HTTP3 are the client Brave uses: the plain one, without
// HTTP/3, like the other engines. Its image results came back with real
// addresses.
const (
	Mode  = netx.ModePlain
	HTTP3 = false
)

// MaxWebPages is the last web page asked for. SearXNG tested 9; further
// pages return nothing and risk a bot flag.
const MaxWebPages = 9

const (
	webURL    = "https://search.brave.com/search"
	imagesURL = "https://search.brave.com/images"
)

var safeNames = [...]string{engine.SafeOff: "off", engine.SafeModerate: "moderate", engine.SafeStrict: "strict"}

// BuildRequest returns the request for q. Web pages after MaxWebPages and
// images pages after the first give engine.ErrSkip.
func BuildRequest(q engine.Query) (*netx.Request, error) {
	page := q.PageNumber()
	var u string
	switch {
	case q.IsImages():
		if page > 1 {
			return nil, engine.ErrSkip
		}
		u = imagesURL + "?" + browser.Query("q", q.Text, "source", "web")
	case q.Category == "" || q.Category == engine.Web:
		if page > MaxWebPages {
			return nil, engine.ErrSkip
		}
		pairs := []string{"q", q.Text, "source", "web"}
		if page > 1 {
			pairs = append(pairs, "offset", strconv.Itoa(page-1))
		}
		u = webURL + "?" + browser.Query(pairs...)
	default:
		return nil, engine.ErrSkip
	}
	return &netx.Request{
		URL: u,
		// The headers of a Firefox page request, to match the plain
		// client's Firefox User-Agent, as Bing sends them.
		Header:  browser.FirefoxNavigation(browser.AcceptLanguage(q.Language, q.Region)),
		Cookies: Cookies(q),
	}, nil
}

// Cookies returns the cookies Brave gets on every request.
func Cookies(q engine.Query) map[string]string {
	level := q.SafeSearch
	if level < 0 || level >= len(safeNames) {
		level = engine.SafeModerate
	}
	country := strings.ToLower(q.Region)
	if country == "" {
		country = "all"
	}
	return map[string]string{
		"safesearch":  safeNames[level],
		"useLocation": "0",
		"summarizer":  "0",
		"country":     country,
		"ui_lang":     uiLang(q.Language, q.Region),
	}
}

// uiLang is a language-country tag in lowercase, such as en-us or de-de.
func uiLang(lang, region string) string {
	lang = browser.Lang(lang)
	cc := strings.ToLower(region)
	switch {
	case cc != "":
	case lang == "en":
		cc = "us"
	default:
		cc = lang
	}
	return lang + "-" + cc
}
