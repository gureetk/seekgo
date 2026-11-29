// SPDX-License-Identifier: AGPL-3.0-or-later
package bing

import (
	"bytes"
	"encoding/base64"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/gureetk/seekgo/internal/engine"
)

// ckPrefix starts a Bing redirect link, whose u parameter holds the
// target.
const ckPrefix = "https://www.bing.com/ck/a?"

// ParseWeb reads a Bing web results page. The results are the li.b_algo
// items of ol#b_results; a page whose list holds li.b_no instead is Bing's
// no-results page and gives no results and a nil error. A page with
// neither is an *engine.ParseError.
//
// The selectors and the link decoding are ported from SearXNG's
// searx/engines/bing.py (response), and checked against
// testdata/bing/web_results.plain.html and web_none.plain.html. The
// fixtures add one thing: each snippet ends in a "Read more" link
// (a.b_algoReadMore), which is left out like span.algoSlug_icon.
//
// No-results is a marker, not proof: Bing also answers a Chrome-like
// client with li.b_no for an ordinary query (testdata/bing/web.full.html).
// That is why Bing uses the plain client.
func ParseWeb(body []byte) ([]engine.Result, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, engine.NewParseError(Name, err.Error(), body)
	}
	list := doc.Find("ol#b_results")
	var out []engine.Result
	list.ChildrenFiltered("li.b_algo").Each(func(_ int, li *goquery.Selection) {
		link := li.Find("h2 a").First()
		if link.Length() == 0 {
			return
		}
		href, _ := link.Attr("href")
		target := UnwrapLink(href)
		if target == "" {
			return
		}
		li.Find("p span.algoSlug_icon, p a.b_algoReadMore").Remove()
		var parts []string
		li.Find("p").Each(func(_ int, p *goquery.Selection) {
			parts = append(parts, p.Text())
		})
		out = append(out, engine.Result{
			URL:     target,
			Title:   clean(link.Text()),
			Snippet: clean(strings.Join(parts, " ")),
		})
	})
	if len(out) > 0 {
		return out, nil
	}
	if list.ChildrenFiltered("li.b_no").Length() > 0 {
		return nil, nil
	}
	return nil, engine.NewParseError(Name, "neither ol#b_results > li.b_algo with a link nor li.b_no", body)
}

// UnwrapLink returns the address a result link points to. A
// https://www.bing.com/ck/a? link holds it in its u parameter: when u
// starts with "a1", the rest is unpadded base64url. Any other link is
// returned as it is. It returns "" for a redirect link it cannot decode.
// Ported from SearXNG's searx/engines/bing.py.
func UnwrapLink(href string) string {
	href = strings.TrimSpace(href)
	if !strings.HasPrefix(href, ckPrefix) {
		return href
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	v := u.Query().Get("u")
	if !strings.HasPrefix(v, "a1") {
		return v
	}
	enc := v[2:]
	if n := len(enc) % 4; n != 0 {
		enc += strings.Repeat("=", 4-n)
	}
	dec, err := base64.URLEncoding.DecodeString(enc)
	if err != nil {
		return ""
	}
	return string(dec)
}

// clean collapses runs of white space, non-breaking spaces included, into
// single spaces.
func clean(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
