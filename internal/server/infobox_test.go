// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
	ibox "github.com/gureetk/seekgo/internal/infobox"
)

// infoboxServer is a server with one fake engine that always has two
// results, so that a box is shown beside real-looking results.
func infoboxServer(t *testing.T, apiOn bool) *Server {
	t.Helper()
	s := newTestServer(t, func(c *config.Config) { c.API.Enabled = apiOn })
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/one", "https://b.example/two")})
	return s
}

// searchBody returns the results page for q with its character references
// resolved: html/template writes + as &#43;, and these checks are about the
// text a visitor reads.
func searchBody(t *testing.T, s *Server, q string, extra string) string {
	t.Helper()
	w := get(t, s.Handler(), "/search?q="+url.QueryEscape(q)+extra, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("q=%q: status %d: %s", q, w.Code, w.Body.String())
	}
	return html.UnescapeString(w.Body.String())
}

func TestSearchCalculatorBox(t *testing.T) {
	s := infoboxServer(t, false)
	body := searchBody(t, s, "2+2", "")
	for _, want := range []string{
		`<aside class="infobox" aria-label="Infobox">`,
		"<h2>Calculator</h2>",
		`<p class="answer">2 + 2 = 4</p>`,
		`<article class="result">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	for _, bad := range []string{`class="source"`, `class="more"`, "<img", "<dl>"} {
		if strings.Contains(body, bad) {
			t.Errorf("the calculator box has %q", bad)
		}
	}
	// The box sits beside the list, in the same wrapper.
	if strings.Index(body, `<main id="main"`) > strings.Index(body, `<aside class="infobox"`) {
		t.Error("the box comes before the results list in the markup")
	}
}

func TestSearchUnitsBox(t *testing.T) {
	s := infoboxServer(t, false)
	body := searchBody(t, s, "12 km to miles", "")
	for _, want := range []string{
		`<aside class="infobox" aria-label="Infobox">`,
		"<h2>Unit converter</h2>",
		`<p class="answer">12 km = 7.456454307 mi</p>`,
		"<dt>1 km</dt><dd>0.6213711922 mi</dd>",
		`<article class="result">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	for _, bad := range []string{`class="source"`, `class="more"`, "<img"} {
		if strings.Contains(body, bad) {
			t.Errorf("the units box has %q", bad)
		}
	}
	// A temperature has no unit rate to list.
	if body := searchBody(t, s, "20 c in f", ""); !strings.Contains(body, `<p class="answer">20 °C = 68 °F</p>`) || strings.Contains(body, "<dl>") {
		t.Errorf("temperature page:\n%s", body)
	}
	// Units after the calculator: a calculation is not read as a conversion.
	if body := searchBody(t, s, "2+2", ""); strings.Contains(body, "Unit converter") {
		t.Error("a calculation got the unit converter")
	}
}

func TestSearchCalculatorBoxIsEscaped(t *testing.T) {
	s := infoboxServer(t, false)
	body := searchBody(t, s, "sqrt(16) * 2", "")
	if !strings.Contains(body, `<p class="answer">sqrt(16) * 2 = 8</p>`) {
		t.Errorf("page lacks the answer:\n%s", body)
	}
}

func TestSearchNoBox(t *testing.T) {
	s := infoboxServer(t, false)
	for name, q := range map[string]string{
		"plain query":     "rust programming",
		"a number":        "2",
		"hostile tower":   "9^9^9^9",
		"division by 0":   "1/0",
		"deep brackets":   strings.Repeat("(", 60) + "1+1" + strings.Repeat(")", 60),
		"outside domain":  "sqrt(-1)",
		"not an equation": "2+",
		"other kinds":     "12 km to kg",
		"unknown units":   "12 foo to bar",
		"below zero":      "-500 c to k",
	} {
		body := searchBody(t, s, q, "")
		if strings.Contains(body, `class="infobox"`) {
			t.Errorf("%s: %q gave a box", name, q)
		}
		if !strings.Contains(body, `<article class="result">`) {
			t.Errorf("%s: %q lost its results", name, q)
		}
	}
}

func TestSearchBoxOnFirstPageOnly(t *testing.T) {
	s := infoboxServer(t, false)
	if body := searchBody(t, s, "2+2", ""); !strings.Contains(body, `class="infobox"`) {
		t.Error("page 1 has no box")
	}
	if body := searchBody(t, s, "2+2", "&pageno=2"); strings.Contains(body, `class="infobox"`) {
		t.Error("page 2 has a box")
	}
}

func TestJSONInfobox(t *testing.T) {
	s := infoboxServer(t, true)
	var got jsonResponse
	w := getJSON(t, s.Handler(), "/search?q=2%2B2&format=json", &got)
	want := []jsonInfobox{{
		Infobox: "Calculator", Content: "2 + 2 = 4",
		URLs: []jsonInfoURL{}, Attributes: []jsonAttribute{}, RelatedTopics: []any{},
		Engine: "calculator", Engines: []string{"calculator"},
	}}
	if !reflect.DeepEqual(got.Infoboxes, want) {
		t.Errorf("infoboxes %+v, want %+v", got.Infoboxes, want)
	}
	// Lists are empty, never null, and the keys are SearXNG's.
	var raw struct {
		Infoboxes []map[string]any `json:"infoboxes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil || len(raw.Infoboxes) != 1 {
		t.Fatalf("%v: %s", err, w.Body.String())
	}
	box := raw.Infoboxes[0]
	for _, k := range []string{"infobox", "id", "content", "urls", "attributes", "relatedTopics", "engine", "engines"} {
		if v, ok := box[k]; !ok || v == nil {
			t.Errorf("infobox field %q missing or null", k)
		}
	}
	if _, ok := box["img_src"]; ok {
		t.Error("img_src is present with no image")
	}

	var units jsonResponse
	getJSON(t, s.Handler(), "/search?q=12+km+to+miles&format=json", &units)
	wantUnits := []jsonInfobox{{
		Infobox: "Unit converter", Content: "12 km = 7.456454307 mi",
		URLs: []jsonInfoURL{}, Attributes: []jsonAttribute{{Label: "1 km", Value: "0.6213711922 mi"}}, RelatedTopics: []any{},
		Engine: "units", Engines: []string{"units"},
	}}
	if !reflect.DeepEqual(units.Infoboxes, wantUnits) {
		t.Errorf("units infoboxes %+v, want %+v", units.Infoboxes, wantUnits)
	}

	for _, q := range []string{"rust", "9^9^9^9", "12 km to kg"} {
		var none jsonResponse
		w := getJSON(t, s.Handler(), "/search?q="+url.QueryEscape(q)+"&format=json", &none)
		if none.Infoboxes == nil || len(none.Infoboxes) != 0 || !strings.Contains(w.Body.String(), `"infoboxes":[]`) {
			t.Errorf("q=%q: infoboxes %v, want []", q, none.Infoboxes)
		}
	}
	var page2 jsonResponse
	getJSON(t, s.Handler(), "/search?q=2%2B2&format=json&pageno=2", &page2)
	if len(page2.Infoboxes) != 0 {
		t.Errorf("page 2 has infoboxes %+v", page2.Infoboxes)
	}
}

func TestMakeInfobox(t *testing.T) {
	s := newTestServer(t, nil)
	if got := s.makeInfobox(nil, false); got != nil {
		t.Errorf("makeInfobox(nil) = %+v", got)
	}
	got := s.makeInfobox(&ibox.Box{Kind: ibox.Calculator, Summary: "1 + 1 = 2"}, false)
	want := &infobox{Kind: "calculator", Title: "Calculator", Summary: "1 + 1 = 2"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	got = s.makeInfobox(&ibox.Box{Kind: ibox.Wikipedia, Title: "Go", Summary: "s", Facts: []ibox.Fact{{Label: "a", Value: "b"}}, URL: "https://x.example/", Source: "wikipedia"}, false)
	want = &infobox{Kind: "wikipedia", Title: "Go", Summary: "s", Facts: []fact{{"a", "b"}}, URL: "https://x.example/", Source: "wikipedia"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestStartInfoboxSkipsOtherCategoriesAndPages(t *testing.T) {
	s := newTestServer(t, nil)
	for name, q := range map[string]engine.Query{
		"page 2": {Text: "2+2", Category: engine.Web, Page: 2},
		"images": {Text: "2+2", Category: engine.Images},
	} {
		if got := s.startInfobox(t.Context(), q, searchOptions{})(); got != nil {
			t.Errorf("%s: box %+v", name, got)
		}
	}
	if got := s.startInfobox(t.Context(), engine.Query{Text: "2+2"}, searchOptions{})(); got == nil || got.Summary != "2 + 2 = 4" {
		t.Errorf("page 1 of a web search: %+v", got)
	}
}

func TestProxiedImage(t *testing.T) {
	for src, want := range map[string]bool{
		"/img?u=abc&s=def":                         true,
		"/img?u=abc":                               true,
		"":                                         false,
		"/img":                                     false,
		"/img?":                                    false,
		"/imgx?u=abc&s=def":                        false,
		"//evil.example/img?u=a":                   false,
		"https://upload.wikimedia.org/a.jpg":       false,
		"http://127.0.0.1/img?u=a":                 false,
		"javascript:alert(1)":                      false,
		"data:image/png;base64,AAAA":               false,
		"/img?u=a b":                               false,
		"/img?u=a\nonerror=alert(1)":               false,
		"/img?u=a\"onerror=\"alert(1)":             false,
		"/img?u=a<script>&s=b":                     false,
		"/img?u=a%2Fb&s=c":                         false,
		"img?u=abc&s=def":                          false,
		"/IMG?u=abc&s=def":                         false,
		"/img?u=abc&s=def\x7f":                     false,
		"/img?u=abc&s=def\u2028":                   false,
		"/img?u=a-_Z09=&s=b-_":                     true,
		"/img/../admin?u=abc&s=def":                false,
		"/img?u=" + strings.Repeat("a", 5000) + "": true,
		"/img?u=" + strings.Repeat("a", 9000) + "": false,
	} {
		if got := proxiedImage(src); got != want {
			t.Errorf("proxiedImage(%.40q) = %v, want %v", src, got, want)
		}
	}
}

func TestInfoboxImageRendersOnlyThroughTheProxy(t *testing.T) {
	page := webPage{
		Results: []webResult{{URL: "https://a.example/", Title: "A"}},
		Infobox: &infobox{Kind: "wikipedia", Title: "Box", Summary: "text", Image: "/img?u=abc&s=def", Source: "wikipedia", URL: "https://en.wikipedia.org/wiki/Box"},
		Last:    1,
	}
	body := get(t, stubSearch(t, page), "/search?q=box", nil).Body.String()
	if !strings.Contains(body, `<img src="/img?u=abc&amp;s=def" alt="" loading="lazy">`) {
		t.Errorf("no proxied thumbnail in:\n%s", body)
	}
	page.Infobox = &infobox{Kind: "wikipedia", Title: "Box", Summary: "text", Image: "https://upload.wikimedia.org/a.jpg"}
	body = get(t, stubSearch(t, page), "/search?q=box", nil).Body.String()
	if strings.Contains(body, "<img") || strings.Contains(body, "upload.wikimedia.org") {
		t.Errorf("a direct image link reached the page:\n%s", body)
	}
	if !strings.Contains(body, "<h2>Box</h2>") {
		t.Error("the box went with its image")
	}
}

func TestJSONInfoboxOf(t *testing.T) {
	got := jsonInfoboxOf(&infobox{
		Kind: "wikipedia", Title: "Go", Summary: "A language.", Facts: []fact{{"first appeared", "2009"}},
		URL: "https://en.wikipedia.org/wiki/Go", Image: "/img?u=abc&s=def", Source: "wikipedia",
	})
	want := jsonInfobox{
		Infobox: "Go", ID: "https://en.wikipedia.org/wiki/Go", Content: "A language.", ImgSrc: "/img?u=abc&s=def",
		URLs:       []jsonInfoURL{{Title: "Wikipedia", URL: "https://en.wikipedia.org/wiki/Go"}},
		Attributes: []jsonAttribute{{Label: "first appeared", Value: "2009"}}, RelatedTopics: []any{},
		Engine: "wikipedia", Engines: []string{"wikipedia"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	got = jsonInfoboxOf(&infobox{Title: "T", URL: "javascript:alert(1)", Image: "https://upload.wikimedia.org/a.jpg"})
	if got.ID != "" || len(got.URLs) != 0 || got.ImgSrc != "" || got.Engine != "" || got.Engines == nil || len(got.Engines) != 0 {
		t.Errorf("unsafe link or image kept, or lists null: %+v", got)
	}
	got = jsonInfoboxOf(&infobox{Title: "T", URL: "https://éxample.test/page"})
	if len(got.URLs) != 1 || got.URLs[0].Title != "Éxample.test" {
		t.Errorf("urls %+v", got.URLs)
	}
}
