// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"context"
	"encoding/xml"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/config"
)

func newTestServer(t *testing.T, mutate func(*config.Config)) *Server {
	t.Helper()
	cfg := config.Defaults()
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
	want := map[string]string{
		"Content-Security-Policy": ContentSecurityPolicy,
		"Referrer-Policy":         "no-referrer",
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
	body := w.Body.String()
	for _, want := range []string{"<title>Seekgo</title>", `action="/search"`, `href="/opensearch.xml"`, `href="/static/style.css"`} {
		if !strings.Contains(body, want) {
			t.Errorf("home page lacks %q", want)
		}
	}
	if strings.Contains(body, "<script") || strings.Contains(body, "style=") {
		t.Error("home page has a script or an inline style, which the CSP blocks")
	}
	checkSecurityHeaders(t, w)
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
