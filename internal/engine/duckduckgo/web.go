// SPDX-License-Identifier: AGPL-3.0-or-later
package duckduckgo

import (
	"bytes"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/gureetk/seekgo/internal/engine"
)

// ParseWeb reads a DuckDuckGo HTML results page. The results are the
// div.web-result items of div#links, without the ads (result--ad). A page
// that holds form#challenge-form is DuckDuckGo's challenge page and gives
// engine.ErrCaptcha. Any other page without a result is an
// *engine.ParseError.
//
// There is no no-results page to recognise: DuckDuckGo answers a query
// without results with a 303, which Search handles before it parses. The
// one no-results capture, testdata/duckduckgo/web_none-failed.plain.html,
// is the challenge page.
//
// The selectors are the ones in the plan's engine notes for DuckDuckGo web,
// checked against testdata/duckduckgo/web_results.plain.html and
// web_none-failed.plain.html. Each result is a div.web-result with h2 a
// (title and link) and a.result__snippet (text).
func ParseWeb(body []byte) ([]engine.Result, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, engine.NewParseError(Name, err.Error(), body)
	}
	if doc.Find("form#challenge-form").Length() > 0 {
		return nil, engine.ErrCaptcha
	}
	var out []engine.Result
	doc.Find(`div#links > div[class*="web-result"]`).Each(func(_ int, div *goquery.Selection) {
		if div.HasClass("result--ad") {
			return
		}
		link := div.Find("h2 a").First()
		if link.Length() == 0 {
			return
		}
		href, _ := link.Attr("href")
		target := UnwrapLink(href)
		if target == "" {
			return
		}
		out = append(out, engine.Result{
			URL:     target,
			Title:   clean(link.Text()),
			Snippet: clean(div.Find(`a[class*="result__snippet"]`).First().Text()),
		})
	})
	if len(out) > 0 {
		return out, nil
	}
	return nil, engine.NewParseError(Name, "neither div#links > div.web-result with a link nor form#challenge-form", body)
}

// redirectPrefixes start a DuckDuckGo redirect link, whose uddg parameter
// holds the target. Older pages wrapped every result this way; the
// protocol-relative form is the one they used.
var redirectPrefixes = []string{
	"//duckduckgo.com/l/?",
	"https://duckduckgo.com/l/?",
	"http://duckduckgo.com/l/?",
}

// UnwrapLink returns the address a result link points to. A
// //duckduckgo.com/l/?uddg= link holds it in its uddg parameter; any other
// link is returned as it is. It returns "" for a redirect link that has no
// uddg parameter or cannot be read.
func UnwrapLink(href string) string {
	href = strings.TrimSpace(href)
	redirect := false
	for _, p := range redirectPrefixes {
		if strings.HasPrefix(href, p) {
			redirect = true
			break
		}
	}
	if !redirect {
		return href
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(u.Query().Get("uddg"))
}

// clean collapses runs of white space, non-breaking spaces included, into
// single spaces.
func clean(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
