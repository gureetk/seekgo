// SPDX-License-Identifier: AGPL-3.0-or-later
package bing

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/internal/browser"
)

// imageMeta is the JSON in an a.iusc element's m attribute. Bing puts
// more in it; these are the fields the results use.
type imageMeta struct {
	PageURL      string `json:"purl"`
	ImageURL     string `json:"murl"`
	ThumbnailURL string `json:"turl"`
	Title        string `json:"t"`
	Desc         string `json:"desc"`
}

// ParseImages reads the answer to a Bing images request (an HTML fragment
// from /images/async). The page's grid sits in div.dgControl; each image
// is an li of a ul.dgControl_list in it, whose a.iusc holds the image's
// addresses as JSON in its m attribute.
//
// A page with the grid and no image in it is no results and a nil error.
// Bing still answered the made-up words of testdata/bing/images_none with
// 35 images, so that case has no fixture. A page without the grid, or one
// whose images all lack usable addresses, is an *engine.ParseError.
//
// The selectors and fields are ported from SearXNG's
// searx/engines/bing_images.py (response) and checked against
// testdata/bing/images_results.plain.html, images_page2 and images_none.
// The fixtures differ from SearXNG in one place: the size text under the
// picture (div.imgpt > div > span) holds the size alone, such as
// "4535×3004", with no " · format" part.
func ParseImages(body []byte) ([]engine.Result, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, engine.NewParseError(Name, err.Error(), body)
	}
	grid := doc.Find("div.dgControl")
	if grid.Length() == 0 {
		return nil, engine.NewParseError(Name, "no div.dgControl image grid", body)
	}
	var out []engine.Result
	anchors := 0
	grid.Find(`ul[class*="dgControl_list"] > li`).Each(func(_ int, li *goquery.Selection) {
		a := li.Find("a.iusc").First()
		m, ok := a.Attr("m")
		if !ok {
			return
		}
		anchors++
		var meta imageMeta
		if json.Unmarshal([]byte(m), &meta) != nil {
			return
		}
		page, img, thumb := absURL(meta.PageURL), absURL(meta.ImageURL), absURL(meta.ThumbnailURL)
		if page == "" || img == "" || thumb == "" {
			return
		}
		r := engine.Result{
			URL:          page,
			SourceURL:    page,
			ImageURL:     img,
			ThumbnailURL: thumb,
			Title:        imageTitle(li, meta),
		}
		if d := browser.Clean(meta.Desc); d != r.Title {
			r.Snippet = d
		}
		size := browser.Clean(li.Find("div.imgpt > div > span").First().Text())
		size, _, _ = strings.Cut(size, "·")
		r.Width, r.Height = parseSize(size)
		out = append(out, r)
	})
	if len(out) == 0 && anchors > 0 {
		return nil, engine.NewParseError(Name, "no a.iusc in the image grid has usable addresses", body)
	}
	return out, nil
}

// imageTitle is the text of the caption link (div.infnmpt a), else its
// title attribute, else the title in the m attribute.
func imageTitle(li *goquery.Selection, meta imageMeta) string {
	link := li.Find("div.infnmpt a").First()
	if t := browser.Clean(link.Text()); t != "" {
		return t
	}
	if t := browser.Clean(link.AttrOr("title", "")); t != "" {
		return t
	}
	return browser.Clean(meta.Title)
}

// parseSize reads "4535×3004" (or with an x) as a width and a height. It
// returns zeros for anything else.
func parseSize(s string) (w, h int) {
	s = strings.TrimSpace(s)
	sep := "×"
	if !strings.Contains(s, sep) {
		sep = "x"
	}
	ws, hs, ok := strings.Cut(s, sep)
	if !ok {
		return 0, 0
	}
	w, err1 := strconv.Atoi(strings.TrimSpace(ws))
	h, err2 := strconv.Atoi(strings.TrimSpace(hs))
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 0, 0
	}
	return w, h
}

// absURL returns s if it is an absolute http or https address, else "".
func absURL(s string) string {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return s
}
