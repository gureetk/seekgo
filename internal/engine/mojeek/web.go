// SPDX-License-Identifier: AGPL-3.0-or-later

package mojeek

import (
	"bytes"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/internal/browser"
	"github.com/gureetk/seekgo/internal/netx"
)

// ParseWeb reads a Mojeek results page. The results are the items of
// ul.results-standard that hold an a.ob link: the URL is that link's
// href, the title the text of h2 a, the snippet the text of p.s. These
// are the selectors of SearXNG's searx/engines/mojeek.py and of the plan's
// engine notes, checked against testdata/mojeek/web_results.plain.html.
//
//   - Mojeek's real page for a search without results
//     (testdata/mojeek/web_none.plain.html, captured 2026-12-01) has no
//     list: in div.serp-results it has div.result-col, and in that an empty
//     div.results, where a results page holds the list. A page without the
//     list that has div.serp-results div.result-col > div.results with no
//     element inside has no results: no results and a nil error. The words
//     and the count bar on the page are not read.
//   - A page with ul.results-standard and no item with an a.ob link has no
//     results too. No real page of this kind is known;
//     testdata/mojeek/web_none_synthetic.html is a hand-made stand-in.
//   - Mojeek's 403 page ("Sorry your network appears to be sending
//     automated queries", in testdata/mojeek/web_*-failed.plain.html) gives
//     engine.ErrBlocked, and its challenge gives engine.ErrCaptcha.
//   - Anything else is an *engine.ParseError, and so is a list whose
//     items have no link to read, since that means the layout changed.
func ParseWeb(body []byte) ([]engine.Result, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, engine.NewParseError(Name, err.Error(), body)
	}
	list := doc.Find("ul.results-standard")
	if list.Length() == 0 {
		switch {
		case isBlockPage(doc):
			return nil, engine.ErrBlocked
		case Solver{}.Challenged(&netx.Response{Body: body}):
			return nil, engine.ErrCaptcha
		case isNoResultsPage(doc):
			return nil, nil
		}
		return nil, engine.NewParseError(Name, "no ul.results-standard", body)
	}
	var out []engine.Result
	items := 0 // items with an a.ob link, readable or not
	list.ChildrenFiltered("li").Each(func(_ int, li *goquery.Selection) {
		ob := li.ChildrenFiltered("a.ob").First()
		if ob.Length() == 0 {
			ob = li.Find("a.ob").First()
		}
		if ob.Length() == 0 {
			return
		}
		items++
		href, _ := ob.Attr("href")
		u, err := url.Parse(strings.TrimSpace(href))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return
		}
		out = append(out, engine.Result{
			URL:     u.String(),
			Title:   browser.Clean(li.Find("h2 a").First().Text()),
			Snippet: browser.Clean(li.Find("p.s").First().Text()),
		})
	})
	switch {
	case len(out) > 0:
		return out, nil
	case items == 0:
		return nil, nil
	}
	return nil, engine.NewParseError(Name, "ul.results-standard items with a.ob, none with a link", body)
}

// isNoResultsPage reports Mojeek's page for a search without results: an
// empty div.results in the place of the list.
func isNoResultsPage(doc *goquery.Document) bool {
	results := doc.Find("div.serp-results div.result-col > div.results")
	return results.Length() > 0 && results.Children().Length() == 0
}

// isBlockPage reports Mojeek's 403 page.
func isBlockPage(doc *goquery.Document) bool {
	return strings.Contains(doc.Find("title").Text(), "403") ||
		strings.Contains(doc.Find("h2").Text(), "sending automated queries")
}
