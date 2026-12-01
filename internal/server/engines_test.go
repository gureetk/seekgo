// SPDX-License-Identifier: AGPL-3.0-or-later
package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
)

// engineSection returns the /engines section of one engine.
func engineSection(t *testing.T, body, id string) string {
	t.Helper()
	start := strings.Index(body, `<section class="engine" aria-labelledby="engine-`+id+`">`)
	if start < 0 {
		t.Fatalf("no section for %s:\n%s", id, body)
	}
	end := strings.Index(body[start:], "</section>")
	return body[start : start+end]
}

// useFakeEngines is useEngines for enginetest engines, which search
// their httptest servers through a real plain client.
func useFakeEngines(t *testing.T, s *Server, engines ...*enginetest.Engine) {
	t.Helper()
	var es []engine.Engine
	for _, e := range engines {
		es = append(es, e)
	}
	useEngines(t, s, es...)
	c := enginetest.Client(t)
	for _, e := range engines {
		s.engines.clients[e.ID] = c
	}
}

func TestEnginesPageShowsSuspensions(t *testing.T) {
	s := newTestServer(t, nil)
	c := &testClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
	useHealth(s, c)
	useFakeEngines(t, s,
		enginetest.New(t, "blocked", enginetest.Status(http.StatusForbidden)),
		enginetest.New(t, "captcha", enginetest.Captcha()),
		enginetest.New(t, "limited", enginetest.Status(http.StatusTooManyRequests)),
		enginetest.New(t, "ok", enginetest.Results("https://a.example/")),
	)
	if w := get(t, s.Handler(), "/search?q=secret+words", nil); w.Code != http.StatusOK {
		t.Fatalf("search: %d", w.Code)
	}
	c.t = c.t.Add(time.Minute)

	w := get(t, s.Handler(), "/engines", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	body := w.Body.String()
	for _, tc := range []struct{ id, state, until string }{
		{"blocked", "suspended: blocked", "2026-11-29 12:05:00 UTC (in 4m)"},
		{"captcha", "suspended: captcha", "2026-11-29 12:30:00 UTC (in 29m)"},
		{"limited", "suspended: rate limited", "2026-11-29 12:05:00 UTC (in 4m)"},
	} {
		sec := engineSection(t, body, tc.id)
		for _, want := range []string{
			`<span class="state state-suspended">` + tc.state + `</span>`,
			"<dt>suspended until</dt><dd>" + tc.until + "</dd>",
			"(2026-11-29 12:00:00 UTC)</dd>", // the last error's time
			"<dd>0% of the last 1 searches</dd>",
			`<input type="hidden" name="engine" value="` + tc.id + `">`,
			`<button type="submit">Retry now</button>`,
		} {
			if !strings.Contains(sec, want) {
				t.Errorf("%s lacks %q:\n%s", tc.id, want, sec)
			}
		}
	}
	ok := engineSection(t, body, "ok")
	for _, want := range []string{`<span class="state state-healthy">healthy</span>`, "<dt>last error</dt><dd>none</dd>", "<dd>100% of the last 1 searches</dd>", " ms</dd>"} {
		if !strings.Contains(ok, want) {
			t.Errorf("ok lacks %q:\n%s", want, ok)
		}
	}
	if strings.Contains(ok, "<form") || strings.Contains(ok, "suspended until") {
		t.Errorf("a healthy engine has a Retry button or an end time:\n%s", ok)
	}
	if strings.Contains(body, "secret") {
		t.Error("the page shows the search text")
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
	for _, want := range []string{"<title>Engines · Seekgo</title>", `<a class="brand" href="/">Seekgo</a>`, `<h1 class="page-title">Engines</h1>`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	checkSecurityHeadersWith(t, w, "same-origin")
	checkNoScriptOrInlineStyle(t, body)
}

func TestEnginesPageDegradedAndSoftBlock(t *testing.T) {
	s := newTestServer(t, nil)
	useHealth(s, &testClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)})
	slow := &staticEngine{id: "slow", name: "Slow", err: engine.ErrTimeout}
	empty := &staticEngine{id: "empty", name: "Empty"}
	other := &staticEngine{id: "other", name: "Other", results: results("https://a.example/")}
	useEngines(t, s, slow, empty, other)
	for i := range 5 {
		get(t, s.Handler(), "/search?q=q"+string(rune('a'+i)), nil)
	}
	body := get(t, s.Handler(), "/engines", nil).Body.String()
	// Three timeouts suspend; two leave the engine degraded.
	if sec := engineSection(t, body, "slow"); !strings.Contains(sec, `state-suspended">suspended: timeout<`) {
		t.Errorf("slow:\n%s", sec)
	}
	sec := engineSection(t, body, "empty")
	if !strings.Contains(sec, `state-healthy">healthy<`) || !strings.Contains(sec, `<p class="notice warn">Found nothing in 5 page-1 searches in a row`) {
		t.Errorf("empty:\n%s", sec)
	}
	if strings.Contains(engineSection(t, body, "other"), "warn") {
		t.Error("other has a warning")
	}

	s2 := newTestServer(t, nil)
	useHealth(s2, &testClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)})
	useEngines(t, s2, &staticEngine{id: "slow", name: "Slow", err: engine.ErrTimeout}, other)
	get(t, s2.Handler(), "/search?q=one", nil)
	if sec := engineSection(t, get(t, s2.Handler(), "/engines", nil).Body.String(), "slow"); !strings.Contains(sec, `state-degraded">degraded<`) {
		t.Errorf("after one timeout:\n%s", sec)
	}
}

// postRetry posts the Retry now form for id with these headers.
func postRetry(t *testing.T, h http.Handler, id string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "http://seekgo.example:8087/engines", strings.NewReader(url.Values{"engine": {id}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestEngineRetry(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"Sec-Fetch-Site same-origin", map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "null"}, http.StatusSeeOther},
		{"Origin names this host", map[string]string{"Origin": "http://seekgo.example:8087"}, http.StatusSeeOther},
		{"Origin in another case", map[string]string{"Origin": "http://SEEKGO.example:8087"}, http.StatusSeeOther},
		{"Referer names this host", map[string]string{"Referer": "http://seekgo.example:8087/engines"}, http.StatusSeeOther},
		{"no header", nil, http.StatusForbidden},
		{"Origin null", map[string]string{"Origin": "null"}, http.StatusForbidden},
		{"another host", map[string]string{"Origin": "http://evil.example"}, http.StatusForbidden},
		{"another port", map[string]string{"Origin": "http://seekgo.example:9999"}, http.StatusForbidden},
		{"a host that only starts the same", map[string]string{"Origin": "http://seekgo.example:8087.evil.example"}, http.StatusForbidden},
		{"Origin wins over Referer", map[string]string{"Origin": "http://evil.example", "Referer": "http://seekgo.example:8087/engines"}, http.StatusForbidden},
		{"cross-site, whatever Origin says", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "http://seekgo.example:8087"}, http.StatusForbidden},
		{"same-site", map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "http://seekgo.example:8087"}, http.StatusForbidden},
		{"not a URL", map[string]string{"Referer": "seekgo.example:8087"}, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t, nil)
			useHealth(s, &testClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)})
			useEngines(t, s, &staticEngine{id: "bing", name: "Bing", err: engine.ErrCaptcha}, &staticEngine{id: "other", name: "Other", results: results("https://a.example/")})
			get(t, s.Handler(), "/search?q=rust", nil)

			w := postRetry(t, s.Handler(), "bing", tc.headers)
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d:\n%s", w.Code, tc.want, w.Body.String())
			}
			checkSecurityHeaders(t, w)
			_, suspended := s.health.Suspended("bing")
			if tc.want == http.StatusSeeOther {
				if suspended {
					t.Error("still suspended")
				}
				if loc := w.Header().Get("Location"); loc != "/engines?retried=bing" {
					t.Errorf("Location %q", loc)
				}
				body := get(t, s.Handler(), "/engines?retried=bing", nil).Body.String()
				if !strings.Contains(body, `<p class="notice" role="status">Bing will be asked on the next search.</p>`) {
					t.Errorf("no confirmation:\n%s", body)
				}
				return
			}
			if !suspended {
				t.Error("a refused post cleared the suspension")
			}
		})
	}
}

func TestEngineRetryBehindTrustedProxy(t *testing.T) {
	s := newTestServer(t, func(c *config.Config) { c.Server.TrustedProxies = []string{"192.0.2.0/24"} })
	useHealth(s, &testClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)})
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing", err: engine.ErrCaptcha})
	get(t, s.Handler(), "/search?q=rust", nil)
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8087/engines", strings.NewReader("engine=bing"))
	r.RemoteAddr = "192.0.2.10:5000"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-Forwarded-Host", "search.example")
	r.Header.Set("Origin", "https://search.example")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther {
		t.Errorf("status %d", w.Code)
	}
}

func TestEngineRetryBadEngine(t *testing.T) {
	s := newTestServer(t, nil)
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing"})
	same := map[string]string{"Sec-Fetch-Site": "same-origin"}
	for _, id := range []string{"", "brave", "<script>"} {
		if w := postRetry(t, s.Handler(), id, same); w.Code != http.StatusBadRequest {
			t.Errorf("%q: status %d", id, w.Code)
		}
	}
	// A retried= naming no enabled engine shows no notice.
	if body := get(t, s.Handler(), "/engines?retried=%3Cb%3E", nil).Body.String(); strings.Contains(body, `role="status"`) {
		t.Error("notice for an unknown engine")
	}
	// A healthy engine: nothing to clear, still a redirect.
	if w := postRetry(t, s.Handler(), "bing", same); w.Code != http.StatusSeeOther {
		t.Errorf("healthy engine: %d", w.Code)
	}
}

func TestEnginesPageNoEngines(t *testing.T) {
	s := newTestServer(t, nil)
	useEngines(t, s)
	body := get(t, s.Handler(), "/engines", nil).Body.String()
	if !strings.Contains(body, `<p class="none">No search engine is enabled.</p>`) {
		t.Errorf("%s", body)
	}
}

func TestEnginesPageOnlyEnabledEngines(t *testing.T) {
	s := newTestServer(t, nil)
	body := get(t, s.Handler(), "/engines", nil).Body.String()
	got := regexp.MustCompile(`aria-labelledby="engine-([a-z]+)"`).FindAllStringSubmatch(body, -1)
	var ids []string
	for _, m := range got {
		ids = append(ids, m[1])
	}
	// The default config enables every engine; this build has Bing and
	// DuckDuckGo, in search order.
	if strings.Join(ids, " ") != strings.Join(s.engines.order, " ") || len(ids) == 0 {
		t.Errorf("engines %v, want %v", ids, s.engines.order)
	}
}

func TestEngineRetryMethods(t *testing.T) {
	h := newTestServer(t, nil).Handler()
	for _, m := range []string{http.MethodPut, http.MethodDelete} {
		r := httptest.NewRequest(m, "/engines", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d", m, w.Code)
		}
	}
}

func TestShortDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second:                    "0s",
		45 * time.Second:                "45s",
		29*time.Minute + 50*time.Second: "30m",
		3*time.Hour + 12*time.Minute:    "3h12m",
		24 * time.Hour:                  "24h00m",
	} {
		if got := shortDuration(d); got != want {
			t.Errorf("%s: %q, want %q", d, got, want)
		}
	}
	if got := latency(340 * time.Millisecond); got != "340 ms" {
		t.Errorf("latency %q", got)
	}
	if got := latency(1250 * time.Millisecond); got != "1.25 s" {
		t.Errorf("latency %q", got)
	}
}

func TestHostKey(t *testing.T) {
	for _, tc := range []struct{ a, b string }{
		{"example.com", "example.com:443"},
		{"example.com:80", "EXAMPLE.com"},
		{"[::1]:8087", "[::1]:8087"},
		{"[::1]", "[::1]:443"},
	} {
		if hostKey(tc.a) != hostKey(tc.b) {
			t.Errorf("%q and %q differ: %q %q", tc.a, tc.b, hostKey(tc.a), hostKey(tc.b))
		}
	}
	if hostKey("example.com:8087") == hostKey("example.com") {
		t.Error("a port other than the default was dropped")
	}
}

func TestFailedPagesOnEnginesPage(t *testing.T) {
	for _, on := range []bool{false, true} {
		var dir string
		s := newTestServer(t, func(c *config.Config) {
			c.Search.SaveFailedPages = on
			dir = c.Imgproxy.CacheDir
		})
		useHealth(s, &testClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)})
		pe := engine.NewParseError("bing", "no results list", []byte("<html>the page for secret words</html>"))
		useEngines(t, s, &staticEngine{id: "bing", name: "Bing", err: pe}, &staticEngine{id: "other", name: "Other", results: results("https://a.example/")})
		get(t, s.Handler(), "/search?q=secret+words", nil)

		entries, _ := os.ReadDir(filepath.Join(dir, "debug"))
		sec := engineSection(t, get(t, s.Handler(), "/engines", nil).Body.String(), "bing")
		if !on {
			if len(entries) != 0 || strings.Contains(sec, "saved") {
				t.Errorf("off: %d files saved, section:\n%s", len(entries), sec)
			}
			continue
		}
		if len(entries) != 1 {
			t.Fatalf("on: %d files saved", len(entries))
		}
		name := entries[0].Name()
		if !regexp.MustCompile(`^bing-\d{8}T\d{6}\.\d{3}Z\.html$`).MatchString(name) {
			t.Errorf("file name %q", name)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "debug", name)); string(b) != "<html>the page for secret words</html>" {
			t.Errorf("saved %q", b)
		}
		// The outcome and the saved page's name, not the error's text.
		if !strings.Contains(sec, `<dd>parse error (`) || strings.Contains(sec, `not understood`) || !strings.Contains(sec, `<span class="saved">page saved as `+name+`</span>`) {
			t.Errorf("section:\n%s", sec)
		}
	}
}
