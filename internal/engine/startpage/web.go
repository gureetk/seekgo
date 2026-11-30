// SPDX-License-Identifier: AGPL-3.0-or-later

package startpage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/internal/browser"
)

// The parsers, from the saved pages in testdata/startpage (M15 brief): the
// results are JSON inside the page, given to the AppSerpWeb component. The
// web results are the results of the mainline entry whose display_type is
// web-google, under render.presenter.regions; the other entries are ads
// and extras. An empty search has a mainline entry whose display_type
// starts with notice-noresults (notice-noresults-empty in web_none).

// appSerpWeb comes right before the page data, in a script of the page.
const appSerpWeb = "React.createElement(UIStartpage.AppSerpWeb, "

const (
	webDisplayType = "web-google"
	noResultsType  = "notice-noresults"
)

// pageData is what the parser reads of the page data.
type pageData struct {
	Render struct {
		Presenter struct {
			Regions struct {
				Mainline []struct {
					DisplayType string `json:"display_type"`
					Results     []struct {
						ClickURL    string `json:"clickUrl"`
						Title       string `json:"title"`
						Description string `json:"description"`
					} `json:"results"`
				} `json:"mainline"`
			} `json:"regions"`
		} `json:"presenter"`
	} `json:"render"`
}

// ParseWeb reads the web results of a search page. A page with the
// no-results notice gives no results and a nil error; an Anubis page gives
// engine.ErrCaptcha; any other page without web results is a
// *engine.ParseError.
func ParseWeb(body []byte) ([]engine.Result, error) {
	if IsAnubis(body) {
		return nil, fmt.Errorf("startpage: proof-of-work page: %w", engine.ErrCaptcha)
	}
	raw, ok := objectAfter(body, appSerpWeb)
	if !ok {
		return nil, engine.NewParseError(Name, "no page data after AppSerpWeb", body)
	}
	var d pageData
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, engine.NewParseError(Name, "page data is not JSON: "+err.Error(), body)
	}
	var out []engine.Result
	web, empty := false, false
	for _, m := range d.Render.Presenter.Regions.Mainline {
		switch {
		case m.DisplayType == webDisplayType:
			web = true
			for _, r := range m.Results {
				if !strings.HasPrefix(r.ClickURL, "https://") && !strings.HasPrefix(r.ClickURL, "http://") {
					continue
				}
				out = append(out, engine.Result{URL: r.ClickURL, Title: text(r.Title), Snippet: text(r.Description)})
			}
		case strings.HasPrefix(m.DisplayType, noResultsType):
			empty = true
		}
	}
	switch {
	case len(out) > 0:
		return out, nil
	case empty:
		return nil, nil
	case web:
		return nil, engine.NewParseError(Name, "web-google entry without links", body)
	}
	return nil, engine.NewParseError(Name, "neither web-google results nor a no-results notice", body)
}

// objectAfter returns the JSON object that starts right after marker,
// read by matching braces outside strings.
//
// The marker is looked for in the page's script elements only, and in the
// first script that holds it at its first place there: the page repeats
// the search text in the fields of its forms, where the marker's text can
// stand as it is (see browser.ScriptFrom). The scripts repeat the search
// text too, but as a URL writes it, with %20 for the marker's space, and
// in the page data, which comes after the marker.
func objectAfter(page []byte, marker string) ([]byte, bool) {
	body, ok := browser.ScriptFrom(page, []byte(marker))
	if !ok {
		return nil, false
	}
	start := len(marker)
	if start >= len(body) || body[start] != '{' {
		return nil, false
	}
	depth, inString, escaped := 0, false, false
	for j := start; j < len(body); j++ {
		c := body[j]
		switch {
		case inString && escaped:
			escaped = false
		case inString && c == '\\':
			escaped = true
		case inString && c == '"':
			inString = false
		case inString:
		case c == '"':
			inString = true
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				return body[start : j+1], true
			}
		}
	}
	return nil, false
}

var (
	tagRe   = regexp.MustCompile(`<[^>]*>`)
	spaceRe = regexp.MustCompile(`\s+`)
)

// text turns a title or description, which hold markup, into plain text.
func text(s string) string {
	s = html.UnescapeString(tagRe.ReplaceAllString(s, ""))
	return strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
}

// errNoSC is a home page without an sc code.
var errNoSC = errors.New("startpage: home page has no sc code")

// ParseHome returns the sc code of the home page's search form
// (form#search). A page without one gives an error wrapping
// engine.ErrCaptcha, as does an Anubis page.
func ParseHome(body []byte) (string, error) {
	if IsAnubis(body) {
		return "", fmt.Errorf("startpage: proof-of-work page: %w", engine.ErrCaptcha)
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("%w: %w", errNoSC, engine.ErrCaptcha)
	}
	sc, _ := doc.Find(`form#search input[name="sc"]`).First().Attr("value")
	if sc == "" {
		return "", fmt.Errorf("%w: %w", errNoSC, engine.ErrCaptcha)
	}
	return sc, nil
}
