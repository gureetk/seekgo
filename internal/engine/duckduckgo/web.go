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
// div.web-result items of div#links, without the ads (result--ad).
//
//   - A page that holds form#challenge-form is DuckDuckGo's challenge page
//     and gives engine.ErrCaptcha.
//   - A page with div#links and no result in it, ads aside, is a page
//     without results: no results and a nil error.
//   - A page with neither div#links nor the challenge form is an
//     *engine.ParseError, and so is one whose results have no link to read,
//     since that means the layout changed.
//
// No capture shows a no-results page: the one no-results capture,
// testdata/duckduckgo/web_none-failed.plain.html, is the challenge page, and
// DuckDuckGo answers some queries without results with a 303 that Search
// handles before it parses. So the empty list is read from the page's
// structure, and its tests use hand-made markup.
//
// ParseWeb sees no status. An HTTP 202 is the challenge whether or not the
// form is there; Search checks that.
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
	list := doc.Find("div#links")
	if list.Length() == 0 {
		return nil, engine.NewParseError(Name, "neither div#links nor form#challenge-form", body)
	}
	var out []engine.Result
	organic := 0 // results that are not ads, readable or not
	list.ChildrenFiltered(`div[class*="web-result"]`).Each(func(_ int, div *goquery.Selection) {
		if div.HasClass("result--ad") {
			return
		}
		organic++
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
	switch {
	case len(out) > 0:
		return out, nil
	case organic == 0:
		return nil, nil
	}
	return nil, engine.NewParseError(Name, "div.web-result items in div#links, none with a link", body)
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
