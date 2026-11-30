// SPDX-License-Identifier: AGPL-3.0-or-later
package brave

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/gureetk/seekgo/internal/engine"
)

// ParseImages reads a Brave images page. The results sit in the page's
// SvelteKit payload at data[1].data.body.response.results, each with
// title (else source), url (the page the image is on), properties.url (the full
// image), properties.width and height, thumbnail.src and description.
// A response whose results list is empty is no results and a nil error:
// the images page has no noResults flag, unlike the web page
// (testdata/brave/images_none.full-h3.html).
//
// A page whose payload holds a challengeSet is Brave's challenge, an
// engine.ErrCaptcha (Brave sent testdata/brave/web.plain.html with a 429,
// which CheckStatus turns into ErrRateLimited before this runs). Any
// other page without that path is an *engine.ParseError, and so is a page
// whose results all lack usable addresses.
//
// The path and fields are from SearXNG's searx/engines/brave.py
// (_parse_images), checked against testdata/brave/images_results.full-h3.html.
func ParseImages(body []byte) ([]engine.Result, error) {
	data, err := Payload(body)
	if err != nil {
		return nil, engine.NewParseError(Name, err.Error(), body)
	}
	if challenged(data) {
		return nil, fmt.Errorf("brave: challenge page: %w", engine.ErrCaptcha)
	}
	if t, _ := Path(data, 1, "data", "body", "response", "type"); t != nil && t != "images" {
		return nil, engine.NewParseError(Name, fmt.Sprintf("response type %v, not images", t), body)
	}
	v, ok := Path(data, 1, "data", "body", "response", "results")
	items, isList := v.([]any)
	if !ok || !isList {
		return nil, engine.NewParseError(Name, "no data[1].data.body.response.results list", body)
	}
	var out []engine.Result
	for _, it := range items {
		page := absURL(str(it, "url"))
		img := absURL(str(it, "properties", "url"))
		thumb := absURL(str(it, "thumbnail", "src"))
		if page == "" || img == "" || thumb == "" {
			continue
		}
		r := engine.Result{
			URL:          page,
			SourceURL:    page,
			ImageURL:     img,
			ThumbnailURL: thumb,
			Title:        imageTitle(it, page),
			Width:        size(it, "properties", "width"),
			Height:       size(it, "properties", "height"),
		}
		if d := clean(str(it, "description")); d != r.Title {
			r.Snippet = d
		}
		if r.Width == 0 || r.Height == 0 {
			r.Width, r.Height = 0, 0
		}
		out = append(out, r)
	}
	if len(out) == 0 && len(items) > 0 {
		return nil, engine.NewParseError(Name, "no image result has usable addresses", body)
	}
	return out, nil
}

// imageTitle is the result's title, else its source (the site's name,
// such as "stlzoo.org"), else the host of the page: 16 of the 200 images
// in testdata/brave/images_results have an empty title.
func imageTitle(it any, page string) string {
	if t := clean(str(it, "title")); t != "" {
		return t
	}
	if t := clean(str(it, "source")); t != "" {
		return t
	}
	u, _ := url.Parse(page)
	return u.Hostname()
}

// challenged reports whether an element of the payload carries Brave's
// proof-of-work challengeSet.
func challenged(data []any) bool {
	for i := range data {
		if _, ok := Path(data, i, "data", "challengeSet"); ok {
			return true
		}
	}
	return false
}

// str returns the string at path from v, or "".
func str(v any, path ...any) string {
	s, _ := Path(v, path...)
	t, _ := s.(string)
	return t
}

// size returns the positive whole number at path from v, or 0.
func size(v any, path ...any) int {
	n, _ := Path(v, path...)
	f, ok := n.(float64)
	if !ok || f < 1 || f > 1<<20 || f != float64(int(f)) {
		return 0
	}
	return int(f)
}

// absURL returns s if it is an absolute http or https address, else "".
// A Brave /go/v1/ redirect is not a real address, so it counts as none.
func absURL(s string) string {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	if strings.HasPrefix(u.Path, "/go/v1/") && strings.HasSuffix(u.Hostname(), "brave.com") {
		return ""
	}
	return s
}

// clean collapses runs of white space into single spaces.
func clean(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
