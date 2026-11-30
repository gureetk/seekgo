// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
)

// stubSearch returns a server whose /search serves page.
func stubSearch(t *testing.T, page webPage) http.Handler {
	t.Helper()
	s := newTestServer(t, nil)
	s.webSearch = func(context.Context, engine.Query, searchOptions) (webPage, error) { return page, nil }
	return s.Handler()
}

// samplePage is the design canvas's sample results page.
var samplePage = webPage{
	Results: []webResult{
		{
			URL:     "https://pkg.go.dev/embed",
			Title:   "embed package - Go Packages",
			Content: "Standard library package for including files and whole directory trees in a compiled Go program with the go:embed directive, exposed through the embed.FS type.",
		},
		{
			URL:     "https://blog.example/go-embed-static",
			Title:   "Serving static files from an embedded filesystem",
			Content: "Walk through embedding a build output folder and serving it with http.FileServer, including how to strip the path prefix so URLs stay clean.",
		},
		{
			URL:     "https://notes.example/single-binary-assets",
			Title:   "Ship templates and assets inside one Go binary",
			Content: "Why a single static binary is easier to deploy, and how to embed HTML templates, CSS and icons so nothing external is needed at runtime.",
		},
		{
			URL:     "https://forum.example/t/embed-pattern-errors",
			Title:   "go:embed pattern matches no files: what it means",
			Content: "The usual causes of this build error, from hidden files being skipped to patterns that point outside the module directory.",
		},
		{
			URL:     "https://dev.example/static-site-server",
			Title:   "A static file server in under 100 lines of Go",
			Content: "A small server that embeds its assets, sets cache headers from the file hash and falls back to an index page for unknown paths.",
		},
		{
			URL:     "https://tutorials.example/embed-vs-bindata",
			Title:   "embed vs go-bindata: do you still need a code generator?",
			Content: "Compares the standard library approach with older asset generators on build time, binary size and developer workflow.",
		},
	},
	Infobox: &infobox{
		Title:   "Go (programming language)",
		Summary: "A statically typed, compiled language created at Google, known for simple syntax, built-in concurrency and fast builds.",
		Facts: []fact{
			{"first appeared", "2009"},
			{"designed by", "Robert Griesemer, Rob Pike, Ken Thompson"},
			{"typing", "static, strong"},
		},
		URL:    "https://en.wikipedia.org/wiki/Go_(programming_language)",
		Source: "wikipedia",
	},
	Last: maxPage,
}

func TestSearchSamplePage(t *testing.T) {
	w := get(t, stubSearch(t, samplePage), "/search?q=golang+embed+static+files", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	checkSecurityHeaders(t, w)
	body := w.Body.String()
	if !strings.HasPrefix(body, "<!doctype html>\n") {
		t.Errorf("page does not start with the doctype: %.40q", body)
	}
	for _, want := range []string{
		"<title>golang embed static files · Seekgo</title>",
		`<a class="skip" href="#main">Skip to main content</a>`,
		`<a class="brand" href="/">Seekgo</a>`,
		`<form class="bar-search" action="/search" method="get" role="search">`,
		`value="golang embed static files"`,
		`<a class="prefs" href="/preferences">preferences</a>`,
		`<nav class="tabs" aria-label="Search type">`,
		`aria-current="page">All</a>`,
		`categories=images">Images</a>`,
		`<main id="main" class="list">`,
		`<div class="url">pkg.go.dev › embed</div>`,
		`<div class="url">forum.example › t › embed-pattern-errors</div>`,
		`<h2><a href="https://pkg.go.dev/embed" rel="noreferrer noopener">embed package - Go Packages</a></h2>`,
		`<nav class="pages" aria-label="Pages">`,
		`rel="next">next →</a>`,
		`<aside class="infobox" aria-label="Infobox">`,
		"<h2>Go (programming language)</h2>",
		"<dt>first appeared</dt><dd>2009</dd>",
		`<a class="more" href="https://en.wikipedia.org/wiki/Go_%28programming_language%29" rel="noreferrer noopener">Read more →</a>`,
		`<div class="source">source: wikipedia</div>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("results page lacks %q", want)
		}
	}
	if n := strings.Count(body, `<article class="result">`); n != 6 {
		t.Errorf("%d results, want 6", n)
	}
	if strings.Contains(body, `rel="prev"`) {
		t.Error("page 1 has a prev link")
	}
	if got := pageLinks(t, body); !reflect.DeepEqual(got, []string{"1*", "2", "3", "2"}) {
		t.Errorf("page links = %v, want 1 (current), 2, 3 and next to 2", got)
	}
	checkNoScriptOrInlineStyle(t, body)
}

// pageLinks returns the pageno of each link in the pager, with "*" on the
// current page, and checks that each keeps the query.
func pageLinks(t *testing.T, body string) []string {
	t.Helper()
	nav := body[strings.Index(body, `<nav class="pages"`):]
	nav = nav[:strings.Index(nav, "</nav>")]
	var out []string
	for _, m := range regexp.MustCompile(`<a [^>]*href="([^"]+)"([^>]*)>`).FindAllStringSubmatch(nav, -1) {
		u, err := url.Parse(html.UnescapeString(m[1]))
		if err != nil {
			t.Fatal(err)
		}
		if u.Path != "/search" || u.Query().Get("q") == "" {
			t.Errorf("pager link %q lacks the query", m[1])
		}
		p := u.Query().Get("pageno")
		if strings.Contains(m[0], `aria-current="page"`) {
			p += "*"
		}
		out = append(out, p)
	}
	return out
}

// The brief's first test: a result titled <script> renders as text.
func TestSearchResultTitleRendersInert(t *testing.T) {
	h := stubSearch(t, webPage{
		Results: []webResult{{
			URL:     "https://ok.example/a",
			Title:   "<script>alert(1)</script>",
			Content: `<img src=x onerror="alert(2)"> & more`,
		}},
		Infobox: &infobox{
			Title:   "<script>alert(3)</script>",
			Summary: "</aside><script>alert(4)</script>",
			Facts:   []fact{{"<b>label</b>", `"><script>alert(5)</script>`}},
			Source:  "<i>src</i>",
		},
	})
	w := get(t, h, "/search?q=%3Cscript%3Ealert(6)%3C%2Fscript%3E", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		`rel="noreferrer noopener">&lt;script&gt;alert(1)&lt;/script&gt;</a>`,
		"<p>&lt;img src=x onerror=&#34;alert(2)&#34;&gt; &amp; more</p>",
		"<h2>&lt;script&gt;alert(3)&lt;/script&gt;</h2>",
		"<title>&lt;script&gt;alert(6)&lt;/script&gt; · Seekgo</title>",
		`value="&lt;script&gt;alert(6)&lt;/script&gt;"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	for _, bad := range []string{"<script", "<img", "<b>", "<i>", "</aside><"} {
		if strings.Contains(body, bad) {
			t.Errorf("page contains raw %q", bad)
		}
	}
}

// The brief's second test: a javascript: link is dropped, with every other
// scheme that is not http or https.
func TestSearchDropsUnsafeLinks(t *testing.T) {
	bad := []string{
		"javascript:alert(1)",
		"JavaScript:alert(1)",
		" javascript:alert(1)",
		"javascript://ok.example/%0aalert(1)",
		"java\tscript:alert(1)",
		"vbscript:msgbox(1)",
		"data:text/html,<script>alert(1)</script>",
		"file:///etc/passwd",
		"ftp://ok.example/x",
		"//evil.example/no-scheme",
		"/relative/path",
		"https://",
		"",
	}
	var results []webResult
	for i, u := range bad {
		results = append(results, webResult{URL: u, Title: fmt.Sprintf("bad %d", i)})
	}
	results = append(results, webResult{URL: "HTTPS://Good.example/ok?x=1", Title: "good"})
	h := stubSearch(t, webPage{
		Results: results,
		Infobox: &infobox{Title: "Box", Summary: "kept", URL: "javascript:alert(2)", Source: "wikipedia"},
	})
	w := get(t, h, "/search?q=x", nil)
	body := w.Body.String()
	if n := strings.Count(body, `<article class="result">`); n != 1 {
		t.Errorf("%d results rendered, want only the https one", n)
	}
	if !strings.Contains(body, `<a href="https://Good.example/ok?x=1" rel="noreferrer noopener">good</a>`) {
		t.Error("the https result is missing")
	}
	if strings.Contains(body, "bad ") {
		t.Error("a result with an unsafe link was rendered")
	}
	lower := strings.ToLower(body)
	for _, s := range []string{"javascript", "vbscript", "data:", "file:", "ftp:", "evil.example", "/relative", "zgotmplz"} {
		if strings.Contains(lower, s) {
			t.Errorf("page contains %q", s)
		}
	}
	if !strings.Contains(body, "<h2>Box</h2>") || strings.Contains(body, `class="more"`) {
		t.Error("infobox should stay, without its unsafe link")
	}
}

func TestSafeURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://pkg.go.dev/embed":        "https://pkg.go.dev/embed",
		"HTTP://Example.com/a b":          "http://Example.com/a%20b",
		"  https://example.com/x  ":       "https://example.com/x",
		"https://example.com/p?q=1#frag":  "https://example.com/p?q=1#frag",
		"javascript:alert(1)":             "",
		"https:example.com":               "",
		"mailto:someone@example.com":      "",
		"https://exa\x00mple.com/":        "",
		"http://[::1]:8080/":              "http://[::1]:8080/",
		"https://user@example.com/":       "https://user@example.com/",
		"//example.com/protocol-relative": "",
	} {
		u, ok := safeURL(raw)
		got := ""
		if ok {
			got = u.String()
		}
		if got != want {
			t.Errorf("safeURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestDisplayURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://pkg.go.dev/embed":                     "pkg.go.dev › embed",
		"https://forum.example/t/embed-pattern-errors": "forum.example › t › embed-pattern-errors",
		"https://example.com/":                         "example.com",
		"https://example.com":                          "example.com",
		"https://example.com:8443//a//b/?q=1#x":        "example.com:8443 › a › b",
		"https://example.com/caf%C3%A9":                "example.com › café",
	} {
		u, _ := url.Parse(raw)
		if got := displayURL(u); got != want {
			t.Errorf("displayURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestParsePage(t *testing.T) {
	for in, want := range map[string]int{"": 1, "1": 1, "2": 2, "10": 10, "11": 10, "999999999999": 10, "99999999999999999999": 1, "0": 1, "-3": 1, "x": 1, "2.5": 1} {
		if got := parsePage(in); got != want {
			t.Errorf("parsePage(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestMakePager(t *testing.T) {
	tests := []struct {
		cur, last  int
		prev, next int
		numbers    []int
	}{
		{1, 10, 0, 2, []int{1, 2, 3}},
		{2, 10, 1, 3, []int{1, 2, 3}},
		{5, 10, 4, 6, []int{4, 5, 6}},
		{9, 10, 8, 10, []int{8, 9, 10}},
		{10, 10, 9, 0, []int{8, 9, 10}},
		{1, 1, 0, 0, []int{1}},
		{4, 4, 3, 0, []int{3, 4}},
		{1, 2, 0, 2, []int{1, 2}},
		{2, 2, 1, 0, []int{1, 2}},
		{3, 5, 2, 4, []int{2, 3, 4}},
		{1, 99, 0, 2, []int{1, 2, 3}},
		{3, 1, 2, 0, []int{2, 3}},
	}
	for _, tt := range tests {
		p := makePager(tt.cur, tt.last)
		var nums []int
		for _, n := range p.Numbers {
			nums = append(nums, n.N)
			if n.Current != (n.N == tt.cur) {
				t.Errorf("cur %d: page %d Current = %v", tt.cur, n.N, n.Current)
			}
		}
		if p.Prev != tt.prev || p.Next != tt.next || !reflect.DeepEqual(nums, tt.numbers) {
			t.Errorf("makePager(%d, %d) = prev %d next %d %v; want prev %d next %d %v",
				tt.cur, tt.last, p.Prev, p.Next, nums, tt.prev, tt.next, tt.numbers)
		}
	}
}

func TestSearchPageParam(t *testing.T) {
	var gotPage int
	s := newTestServer(t, nil)
	s.webSearch = func(_ context.Context, q engine.Query, _ searchOptions) (webPage, error) {
		gotPage = q.PageNumber()
		return webPage{Results: []webResult{{URL: "https://a.example/", Title: "a"}}, Last: maxPage}, nil
	}
	w := get(t, s.Handler(), "/search?q=go&pageno=3", nil)
	if gotPage != 3 {
		t.Errorf("search got page %d, want 3", gotPage)
	}
	if got := pageLinks(t, w.Body.String()); !reflect.DeepEqual(got, []string{"2", "2", "3*", "4", "4"}) {
		t.Errorf("page links = %v, want prev 2, 2, 3 (current), 4, next 4", got)
	}
	get(t, s.Handler(), "/search?q=go&pageno=50", nil)
	if gotPage != maxPage {
		t.Errorf("pageno=50 gave page %d, want %d", gotPage, maxPage)
	}
}

func TestSearchNoResults(t *testing.T) {
	w := get(t, stubSearch(t, webPage{}), "/search?q=nothing+here", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, `<p class="none">No results for “nothing here”.</p>`) {
		t.Error("no-results message missing")
	}
	if strings.Contains(body, `class="pages"`) || strings.Contains(body, `class="infobox"`) {
		t.Error("pager or infobox shown with no results")
	}
}

func TestSearchEmptyQuery(t *testing.T) {
	for _, target := range []string{"/search", "/search?q=", "/search?q=%20%20", "/search?q=%09%0A"} {
		w := get(t, newTestServer(t, nil).Handler(), target, nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", target, w.Code)
		}
		body := w.Body.String()
		for _, want := range []string{"<title>Error 400 · Seekgo</title>", `<a class="brand" href="/">Seekgo</a>`, "Type something to search for."} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: page lacks %q", target, want)
			}
		}
		checkSecurityHeaders(t, w)
		checkNoScriptOrInlineStyle(t, body)
	}
}

func TestSearchQueryLength(t *testing.T) {
	h := newTestServer(t, nil).Handler()
	ok := strings.Repeat("é", maxQueryLen) // 500 characters, 1000 bytes
	if w := get(t, h, "/search?q="+url.QueryEscape(ok), nil); w.Code != http.StatusOK {
		t.Errorf("500 characters: status %d, want 200", w.Code)
	}
	w := get(t, h, "/search?q="+url.QueryEscape(ok+"x"), nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("501 characters: status %d, want 400", w.Code)
	}
	if !strings.Contains(w.Body.String(), "500 characters at most") {
		t.Errorf("body = %q", w.Body.String())
	}
	checkSecurityHeaders(t, w)
}

func TestSearchByPOST(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/search", strings.NewReader("q=posted+query&pageno=2"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	newTestServer(t, nil).Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), `value="posted query"`) {
		t.Error("POSTed query not shown")
	}
}

func TestSearchPOSTBodyLimit(t *testing.T) {
	big := "q=x&pad=" + strings.Repeat("a", maxFormBytes)
	r := httptest.NewRequest(http.MethodPost, "/search", strings.NewReader(big))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	newTestServer(t, nil).Handler().ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Errorf("status %d, want 400", w.Code)
	}
}

func TestSearchFailureAndLogging(t *testing.T) {
	var logs bytes.Buffer
	cfg := config.Defaults()
	cfg.Imgproxy.CacheDir = t.TempDir()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg, slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})), "test")
	if err != nil {
		t.Fatal(err)
	}
	failing := &staticEngine{id: "bing", name: "Bing", err: &url.Error{
		Op: "Get", URL: "https://www.bing.com/search?q=secret+words", Err: errors.New("connection refused")}}
	useEngines(t, s, failing)
	h := s.Handler()

	w := get(t, h, "/search?q=secret+words", nil)
	if w.Code != http.StatusBadGateway {
		t.Errorf("status %d, want 502", w.Code)
	}
	checkSecurityHeaders(t, w)
	if !strings.Contains(logs.String(), "connection refused") || !strings.Contains(logs.String(), "search failed") {
		t.Errorf("the failure was not logged:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), "secret") {
		t.Errorf("query text reached the log:\n%s", logs.String())
	}
}

func TestSearchMethods(t *testing.T) {
	h := newTestServer(t, nil).Handler()
	for _, m := range []string{http.MethodPut, http.MethodDelete} {
		r := httptest.NewRequest(m, "/search?q=x", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: status %d, want 405", m, w.Code)
		}
	}
}
