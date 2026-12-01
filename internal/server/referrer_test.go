// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
)

var reReferrerMeta = regexp.MustCompile(`<meta name="referrer" content="([^"]*)">`)

// Each page says the same Referrer-Policy in its header and in its meta,
// and only the two pages that hold a checked form, /preferences and
// /engines, say same-origin. Their error pages, the redirects after their
// forms and every other page say no-referrer.
func TestReferrerPolicyPerPage(t *testing.T) {
	s := newTestServer(t, nil)
	useHealth(s, &testClock{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)})
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")},
		&imageEngine{id: "brave", name: "Brave"})
	h := s.Handler()
	same := map[string]string{"Sec-Fetch-Site": "same-origin"}
	null := map[string]string{"Origin": "null"}
	for _, tc := range []struct {
		name, method, target string
		form                 url.Values
		headers              map[string]string
		code                 int
		want                 string
	}{
		{"home", http.MethodGet, "/", nil, nil, http.StatusOK, "no-referrer"},
		{"results", http.MethodGet, "/search?q=rust", nil, nil, http.StatusOK, "no-referrer"},
		{"results by POST", http.MethodPost, "/search", url.Values{"q": {"rust"}}, null, http.StatusOK, "no-referrer"},
		{"images", http.MethodGet, "/search?q=rust&categories=images", nil, nil, http.StatusOK, "no-referrer"},
		{"preferences", http.MethodGet, "/preferences", nil, nil, http.StatusOK, "same-origin"},
		{"engines", http.MethodGet, "/engines", nil, nil, http.StatusOK, "same-origin"},
		{"engines after Retry now", http.MethodGet, "/engines?retried=bing", nil, nil, http.StatusOK, "same-origin"},
		{"search error page", http.MethodGet, "/search?q=" + strings.Repeat("a", 501), nil, nil, http.StatusBadRequest, "no-referrer"},
		{"not found", http.MethodGet, "/nope", nil, nil, http.StatusNotFound, "no-referrer"},
		{"preferences saved", http.MethodPost, "/preferences", url.Values{"action": {"save"}}, same, http.StatusSeeOther, "no-referrer"},
		{"preferences refused", http.MethodPost, "/preferences", url.Values{"action": {"save"}}, null, http.StatusForbidden, "no-referrer"},
		{"retry done", http.MethodPost, "/engines", url.Values{"engine": {"bing"}}, same, http.StatusSeeOther, "no-referrer"},
		{"retry refused", http.MethodPost, "/engines", url.Values{"engine": {"bing"}}, null, http.StatusForbidden, "no-referrer"},
		{"retry of an unknown engine", http.MethodPost, "/engines", url.Values{"engine": {"nope"}}, same, http.StatusBadRequest, "no-referrer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r *http.Request
			if tc.method == http.MethodPost {
				r = httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.form.Encode()))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			} else {
				r = httptest.NewRequest(tc.method, tc.target, nil)
			}
			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.code {
				t.Fatalf("status %d, want %d", w.Code, tc.code)
			}
			if got := w.Header().Get("Referrer-Policy"); got != tc.want {
				t.Errorf("Referrer-Policy header %q, want %q", got, tc.want)
			}
			if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
				return
			}
			m := reReferrerMeta.FindAllStringSubmatch(w.Body.String(), -1)
			if len(m) != 1 {
				t.Fatalf("%d referrer metas", len(m))
			}
			if m[0][1] != tc.want {
				t.Errorf("referrer meta %q, want %q", m[0][1], tc.want)
			}
		})
	}
}

// A browser that reaches the server over plain HTTP by an address other
// than localhost sends no Sec-Fetch headers. With Referrer-Policy:
// same-origin on the form's page it sends the page's Origin and Referer,
// which fromThisSite accepts; Origin: null alone, which no-referrer gave,
// and another origin are refused.
func TestFromThisSiteOverPlainHTTP(t *testing.T) {
	s := newTestServer(t, nil)
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing", err: engine.ErrCaptcha})
	for _, tc := range []struct {
		name    string
		headers map[string]string
		want    bool
	}{
		{"own Origin and Referer", map[string]string{"Origin": "http://192.0.2.2:18090", "Referer": "http://192.0.2.2:18090/preferences"}, true},
		{"Origin null alone", map[string]string{"Origin": "null"}, false},
		{"another origin", map[string]string{"Origin": "http://198.51.100.7:18090", "Referer": "http://198.51.100.7:18090/form"}, false},
	} {
		for _, path := range []string{"/preferences", "/engines"} {
			r := httptest.NewRequest(http.MethodPost, "http://192.0.2.2:18090"+path, nil)
			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}
			if got := s.fromThisSite(r); got != tc.want {
				t.Errorf("%s, %s: fromThisSite %v, want %v", tc.name, path, got, tc.want)
			}
		}
	}
}
