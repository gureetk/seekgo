// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"context"
	"encoding/xml"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/web"
)

func newTestServer(t *testing.T, mutate func(*config.Config)) *Server {
	t.Helper()
	cfg := config.Defaults()
	cfg.Imgproxy.CacheDir = t.TempDir() // never the host's /var/cache/seekgo
	// Every test request comes from one address: the limit tests turn
	// the limits on.
	cfg.Limits = config.LimitsConfig{Search: "off", Images: "off"}
	if mutate != nil {
		mutate(cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	if err != nil {
		t.Fatal(err)
	}
	// Never a live engine: a fake that always has one result.
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")})
	return s
}

func get(t *testing.T, h http.Handler, target string, mod func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, target, nil)
	if mod != nil {
		mod(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func checkSecurityHeaders(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	checkSecurityHeadersWith(t, w, "no-referrer")
}

// checkSecurityHeadersWith is checkSecurityHeaders for a page with this
// Referrer-Policy.
func checkSecurityHeadersWith(t *testing.T, w *httptest.ResponseRecorder, referrer string) {
	t.Helper()
	want := map[string]string{
		"Content-Security-Policy": ContentSecurityPolicy,
		"Referrer-Policy":         referrer,
		"X-Content-Type-Options":  "nosniff",
	}
	for k, v := range want {
		if got := w.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
}

func TestHealthz(t *testing.T) {
	w := get(t, newTestServer(t, nil).Handler(), "/healthz", nil)
	if w.Code != http.StatusOK || w.Body.String() != "ok\n" {
		t.Errorf("got %d %q", w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("healthz is cacheable")
	}
	checkSecurityHeaders(t, w)
}

func TestHome(t *testing.T) {
	w := get(t, newTestServer(t, nil).Handler(), "/", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	body := w.Body.String()
	if !strings.HasPrefix(body, "<!doctype html>\n") {
		t.Errorf("home page does not start with the doctype: %.40q", body)
	}
	for _, want := range []string{
		`<html lang="en">`,
		"<title>Seekgo</title>",
		`<meta name="color-scheme" content="light dark">`,
		`href="/static/style.css"`,
		`href="/opensearch.xml"`,
		`<a class="skip" href="#main">Skip to main content</a>`,
		`<main id="main">`,
		`<a href="/preferences">preferences</a>`,
		`<h1 class="logo">Seekgo</h1>`,
		`<form class="search" action="/search" method="get" role="search">`,
		`name="q"`,
		`aria-label="Search the web"`,
		`placeholder="Search the web..."`,
		`maxlength="500"`,
		`<button type="submit">Search</button>`,
		"<span>self-hosted</span>",
		"<span>no javascript</span>",
		`rel="noreferrer noopener"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("home page lacks %q", want)
		}
	}
	checkNoScriptOrInlineStyle(t, body)
	checkSecurityHeaders(t, w)
}

// checkNoScriptOrInlineStyle fails on anything the CSP would block: scripts,
// inline styles and event handler attributes.
func checkNoScriptOrInlineStyle(t *testing.T, body string) {
	t.Helper()
	lower := strings.ToLower(body)
	for _, bad := range []string{"<script", "style=", "<style", " onclick=", " onerror=", " onload=", "javascript:"} {
		if strings.Contains(lower, bad) {
			t.Errorf("page contains %q, which the CSP blocks or the plan forbids", bad)
		}
	}
}

// TestTemplateMessagesExist checks every {{t "key"}} in the templates
// against the English catalog, including keys in branches a test does not
// render.
func TestTemplateMessagesExist(t *testing.T) {
	s := newTestServer(t, nil)
	files, err := fs.Glob(web.FS, "templates/*.html")
	if err != nil || len(files) == 0 {
		t.Fatalf("templates: %v %v", files, err)
	}
	re := regexp.MustCompile(`\bt "([^"]+)"`)
	seen := 0
	for _, f := range files {
		b, err := fs.ReadFile(web.FS, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			seen++
			if _, err := s.cat.T(m[1]); err != nil {
				t.Errorf("%s uses %q, which en.toml lacks", f, m[1])
			}
		}
	}
	if seen == 0 {
		t.Error("no messages found in the templates")
	}
}

func TestStylesheetLookB(t *testing.T) {
	b, err := fs.ReadFile(web.FS, "static/style.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, want := range []string{
		"@media (prefers-color-scheme: dark)",
		"ui-monospace",
		"--bg: #f5f1ea", // light mono background
		"--bg: #242424", // dark mono background
		"--accent: #f0806a",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css lacks %q", want)
		}
	}
	// System fonts only and nothing fetched from elsewhere.
	for _, bad := range []string{"@import", "@font-face", "url(", "http:", "https:"} {
		if strings.Contains(css, bad) {
			t.Errorf("style.css contains %q", bad)
		}
	}
}

func TestNotFoundHasSecurityHeaders(t *testing.T) {
	h := newTestServer(t, nil).Handler()
	for _, p := range []string{"/nope", "/static/", "/static/missing.css"} {
		w := get(t, h, p, nil)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", p, w.Code)
		}
		checkSecurityHeaders(t, w)
	}
}

func TestStatic(t *testing.T) {
	w := get(t, newTestServer(t, nil).Handler(), "/static/style.css", nil)
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") {
		t.Errorf("got %d %q", w.Code, w.Header().Get("Content-Type"))
	}
}

func TestPostToHomeIsRejected(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	w := httptest.NewRecorder()
	newTestServer(t, nil).Handler().ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("status %d, want 405", w.Code)
	}
}

func TestOpenSearch(t *testing.T) {
	w := get(t, newTestServer(t, nil).Handler(), "http://seek.example:8087/opensearch.xml", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/opensearchdescription+xml") {
		t.Errorf("Content-Type = %q", ct)
	}
	var doc openSearchDescription
	if err := xml.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("not valid XML: %v\n%s", err, w.Body.String())
	}
	if doc.ShortName != "Seekgo" || len(doc.URLs) != 2 {
		t.Fatalf("unexpected document: %+v", doc)
	}
	if got, want := doc.URLs[0].Template, "http://seek.example:8087/search?q={searchTerms}"; got != want {
		t.Errorf("template = %q, want %q", got, want)
	}
}

func TestOpenSearchForwardedHeaders(t *testing.T) {
	fwd := func(r *http.Request) {
		r.RemoteAddr = "10.0.0.5:4000"
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-Host", "search.example")
	}
	tests := []struct {
		name    string
		trusted []string
		want    string
	}{
		{"untrusted peer is ignored", nil, "http://example.com/search?q={searchTerms}"},
		{"trusted peer is used", []string{"10.0.0.0/8"}, "https://search.example/search?q={searchTerms}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestServer(t, func(c *config.Config) { c.Server.TrustedProxies = tt.trusted })
			w := get(t, s.Handler(), "/opensearch.xml", fwd)
			var doc openSearchDescription
			if err := xml.Unmarshal(w.Body.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
			if doc.URLs[0].Template != tt.want {
				t.Errorf("template = %q, want %q", doc.URLs[0].Template, tt.want)
			}
		})
	}
}

func TestOpenSearchBadHost(t *testing.T) {
	w := get(t, newTestServer(t, nil).Handler(), "/opensearch.xml", func(r *http.Request) {
		r.Host = `evil"><x`
	})
	if strings.Contains(w.Body.String(), "evil") {
		t.Errorf("bad Host reflected:\n%s", w.Body.String())
	}
}

func TestPanicBecomes500(t *testing.T) {
	s := newTestServer(t, nil)
	h := s.recoverPanics(s.securityHeaders(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	})))
	w := get(t, h, "/", nil)
	if w.Code != http.StatusInternalServerError {
		t.Errorf("status %d, want 500", w.Code)
	}
	checkSecurityHeaders(t, w)
}

// server-4: the write timeout covers the longest search: the wait for a
// place, search.timeout and a margin. It used to be 30 s whatever
// search.timeout said, and search.timeout may be a minute. With the
// default, and with any search.timeout that 30 s covers, it is 30 s still.
func TestWriteTimeoutCoversTheSearch(t *testing.T) {
	for _, tc := range []struct{ search, want time.Duration }{
		{4 * time.Second, 30 * time.Second}, // the default
		{time.Millisecond, 30 * time.Second},
		{23 * time.Second, 30 * time.Second},
		{24 * time.Second, 31 * time.Second},
		{45 * time.Second, 52 * time.Second},
		{time.Minute, 67 * time.Second}, // the longest the config takes
	} {
		s := newTestServer(t, func(c *config.Config) { c.Search.Timeout = config.Duration(tc.search) })
		srv := s.httpServer()
		if srv.WriteTimeout != tc.want {
			t.Errorf("search.timeout %v: write timeout %v, want %v", tc.search, srv.WriteTimeout, tc.want)
		}
		if srv.WriteTimeout < slotWait+tc.search+writeMargin {
			t.Errorf("search.timeout %v: the write timeout %v does not cover the search", tc.search, srv.WriteTimeout)
		}
		// The other limits stay as they were.
		if srv.ReadHeaderTimeout != 5*time.Second || srv.ReadTimeout != 15*time.Second || srv.IdleTimeout != 120*time.Second || srv.MaxHeaderBytes != 64<<10 || srv.Handler == nil {
			t.Errorf("search.timeout %v: the server's other limits changed: %+v", tc.search, srv)
		}
	}
	if d := config.Defaults().Search.Timeout.Std(); writeTimeout(config.Defaults()) != 30*time.Second || d != 4*time.Second {
		t.Errorf("the default search.timeout is %v and its write timeout %v", d, writeTimeout(config.Defaults()))
	}
}

func TestServeShutsDownGracefully(t *testing.T) {
	s := newTestServer(t, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, ln) }()

	resp, err := http.Get("http://" + ln.Addr().String() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz status %d", resp.StatusCode)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve returned %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after cancel")
	}
	if _, err := http.Get("http://" + ln.Addr().String() + "/healthz"); err == nil {
		t.Error("server still answers after shutdown")
	}
}
