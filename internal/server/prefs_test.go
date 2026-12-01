// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
)

// withPrefs sends the preferences cookie with this value.
func withPrefs(v string) func(*http.Request) {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: prefsCookie, Value: v}) }
}

// postPrefs posts the Preferences form from this server's own page.
func postPrefs(t *testing.T, h http.Handler, form url.Values, mod func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/preferences", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if mod != nil {
		mod(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// prefsCookieOf returns the Set-Cookie of the preferences cookie.
func prefsCookieOf(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == prefsCookie {
			return c
		}
	}
	return nil
}

// fullForm is what the page posts with every value away from its default.
func fullForm() url.Values {
	return url.Values{
		"action":         {"save"},
		"theme":          {"dark"},
		"safesearch":     {"2"},
		"engines_listed": {"1"},
		"engine":         {"bing"},
		"method":         {"post"},
		"image_proxy":    {"off"},
		"infobox":        {"off"},
	}
}

func prefsServer(t *testing.T, mutate func(*config.Config)) (*Server, *staticEngine, *staticEngine) {
	t.Helper()
	s := newTestServer(t, mutate)
	a := &staticEngine{id: "bing", name: "Bing", maxPage: maxPage, results: results("https://a.example/")}
	b := &staticEngine{id: "mojeek", name: "Mojeek", maxPage: maxPage, results: results("https://b.example/")}
	useEngines(t, s, a, b)
	return s, a, b
}

func TestPrefsEncodeDecode(t *testing.T) {
	enabled := []string{"bing", "duckduckgo", "mojeek"}
	for _, p := range []prefs{
		defaultPrefs(),
		{Theme: "dark", Safe: engine.SafeStrict, Off: []string{"bing", "mojeek"}, Post: true, DirectImages: true, NoInfobox: true},
		{Theme: "light", Safe: engine.SafeOff},
		{Safe: engine.SafeModerate, Off: []string{"duckduckgo"}},
	} {
		v := p.encode()
		if got := decodePrefs(v, enabled); !reflect.DeepEqual(got, p) {
			t.Errorf("%q decodes to %+v, want %+v", v, got, p)
		}
		if len(v) > maxPrefsCookie || strings.ContainsAny(v, " ,;\"\\") {
			t.Errorf("%q is no good cookie value", v)
		}
	}
	if v := defaultPrefs().encode(); v != "v=1" {
		t.Errorf("defaults encode to %q", v)
	}
}

// Hostile cookie values are ignored, value by value.
func TestPrefsHostileCookie(t *testing.T) {
	enabled := []string{"bing", "mojeek"}
	def := defaultPrefs()
	for v, want := range map[string]prefs{
		"":               def,
		"v=2&theme=dark": def,
		"theme=dark":     def,
		"v=1&theme=dark&" + strings.Repeat("x", maxPrefsCookie): def,
		"v=1&theme=<script>":                def,
		"v=1&theme=dark<b>":                 def,
		"v=1&safe=9":                        def,
		"v=1&safe=2;":                       def,
		"v=1&off=google.startpage":          def,
		"v=1&off=<b>bing</b>":               def,
		"v=1&off=mojeek.zzz.bing":           {Safe: 1, Off: []string{"bing", "mojeek"}},
		"v=1&method=put&proxy=no&infobox=1": def,
		"v=1&what=ever&theme=light":         {Theme: "light", Safe: 1},
		"v=1&theme":                         def,
		"v=1&&&":                            def,
	} {
		if got := decodePrefs(v, enabled); !reflect.DeepEqual(got, want) {
			t.Errorf("%.60q: %+v, want %+v", v, got, want)
		}
	}

	// Through a page: nothing of the cookie is written unescaped.
	s, _, _ := prefsServer(t, nil)
	for _, v := range []string{"v=1&theme=<b>x</b>", "v=1&off=<b>x</b>", "v=1&theme=dark'onload", strings.Repeat("v=1&theme=dark", 60)} {
		for _, target := range []string{"/", "/preferences", "/search?q=x", "/engines"} {
			body := get(t, s.Handler(), target, withPrefs(v)).Body.String()
			if strings.Contains(body, "<b>") || strings.Contains(body, "onload") || strings.Contains(body, "data-theme") {
				t.Errorf("%s with cookie %.40q:\n%s", target, v, body)
			}
		}
	}
}

func TestPrefsRoundTrip(t *testing.T) {
	s, a, b := prefsServer(t, nil)
	h := s.Handler()
	w := postPrefs(t, h, fullForm(), nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/preferences" {
		t.Fatalf("save: status %d, Location %q", w.Code, w.Header().Get("Location"))
	}
	c := prefsCookieOf(t, w)
	if c == nil {
		t.Fatal("no cookie")
	}
	if c.Path != "/" || c.MaxAge != 365*24*60*60 || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Secure {
		t.Errorf("cookie attributes %+v", c)
	}
	want := "v=1&theme=dark&safe=2&off=mojeek&method=post&proxy=off&infobox=off"
	if c.Value != want {
		t.Errorf("cookie %q, want %q", c.Value, want)
	}

	// The page shows the saved values.
	body := get(t, h, "/preferences", withPrefs(c.Value)).Body.String()
	for _, want := range []string{
		`data-theme="dark"`,
		`name="theme" value="dark" checked`,
		`name="safesearch" value="2" checked`,
		`name="engine" value="bing" aria-label="Use Bing" checked`,
		`name="method" value="post" checked`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("preferences page lacks %q", want)
		}
	}
	for _, bad := range []string{
		`name="engine" value="mojeek" aria-label="Use Mojeek" checked`,
		`name="image_proxy" value="on" checked`,
		`name="infobox" value="on" checked`,
	} {
		if strings.Contains(body, bad) {
			t.Errorf("preferences page has %q", bad)
		}
	}

	// A search with the cookie: safe search strict, Mojeek off.
	get(t, h, "/search?q=x", withPrefs(c.Value))
	if len(b.queries()) != 0 || len(a.queries()) != 1 || a.queries()[0].SafeSearch != engine.SafeStrict {
		t.Errorf("bing asked %v, mojeek %d times", a.queries(), len(b.queries()))
	}

	// Reset deletes the cookie.
	w = postPrefs(t, h, url.Values{"action": {"reset"}}, withPrefs(c.Value))
	if c := prefsCookieOf(t, w); w.Code != http.StatusSeeOther || c == nil || c.MaxAge >= 0 || c.Value != "" {
		t.Errorf("reset: status %d, cookie %+v", w.Code, c)
	}
	// So does a save with every value at its default.
	w = postPrefs(t, h, url.Values{"action": {"save"}, "theme": {"system"}, "safesearch": {"1"}, "engines_listed": {"1"},
		"engine": {"bing", "mojeek"}, "method": {"get"}, "image_proxy": {"off", "on"}, "infobox": {"off", "on"}}, nil)
	if c := prefsCookieOf(t, w); c == nil || c.MaxAge >= 0 {
		t.Errorf("save of the defaults: cookie %+v", c)
	}
	// Fields missing from a post keep their defaults; bad values are
	// ignored.
	w = postPrefs(t, h, url.Values{"action": {"save"}, "theme": {"<b>"}, "safesearch": {"7"}, "engine": {"zzz"}}, nil)
	if c := prefsCookieOf(t, w); c == nil || c.MaxAge >= 0 {
		t.Errorf("save of missing and bad fields: cookie %+v", c)
	}
	// An unknown action changes nothing.
	w = postPrefs(t, h, url.Values{"action": {"delete"}}, nil)
	if c := prefsCookieOf(t, w); w.Code != http.StatusSeeOther || c != nil {
		t.Errorf("unknown action: status %d, cookie %+v", w.Code, c)
	}
}

func TestPrefsCookieSecure(t *testing.T) {
	s, _, _ := prefsServer(t, func(c *config.Config) { c.Server.TrustedProxies = []string{"127.0.0.1"} })
	h := s.Handler()
	over := map[string]func(*http.Request){
		"TLS":         func(r *http.Request) { r.TLS = &tls.ConnectionState{} },
		"proxy https": func(r *http.Request) { r.RemoteAddr = "127.0.0.1:4444"; r.Header.Set("X-Forwarded-Proto", "https") },
	}
	for name, mod := range over {
		if c := prefsCookieOf(t, postPrefs(t, h, fullForm(), mod)); c == nil || !c.Secure {
			t.Errorf("%s: cookie %+v", name, c)
		}
	}
	// An untrusted peer's X-Forwarded-Proto does not count.
	mod := func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") }
	if c := prefsCookieOf(t, postPrefs(t, h, fullForm(), mod)); c == nil || c.Secure {
		t.Errorf("untrusted proxy: cookie %+v", c)
	}
}

// The Preferences form passes the same check as Retry now.
func TestPrefsCrossSitePost(t *testing.T) {
	s, _, _ := prefsServer(t, nil)
	h := s.Handler()
	for name, headers := range map[string]map[string]string{
		"cross-site":        {"Sec-Fetch-Site": "cross-site"},
		"same-site":         {"Sec-Fetch-Site": "same-site"},
		"no headers":        {},
		"another Origin":    {"Origin": "https://evil.example"},
		"Origin null":       {"Origin": "null"},
		"another Referer":   {"Referer": "https://evil.example/page"},
		"cross-site Origin": {"Sec-Fetch-Site": "cross-site", "Origin": "http://example.com"},
	} {
		r := httptest.NewRequest(http.MethodPost, "/preferences", strings.NewReader(fullForm().Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || prefsCookieOf(t, w) != nil || !strings.Contains(w.Body.String(), "This form only works from this server") {
			t.Errorf("%s: status %d, cookie %v", name, w.Code, prefsCookieOf(t, w))
		}
	}
	// This server's own Origin is accepted.
	r := httptest.NewRequest(http.MethodPost, "http://seekgo.example:8087/preferences", strings.NewReader(fullForm().Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "http://seekgo.example:8087")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther || prefsCookieOf(t, w) == nil {
		t.Errorf("own Origin: status %d", w.Code)
	}
}

func TestThemeAttribute(t *testing.T) {
	s, _, _ := prefsServer(t, nil)
	for _, target := range []string{"/", "/search?q=x", "/search?q=x&categories=images", "/search?q=", "/engines", "/preferences"} {
		for cookie, want := range map[string]string{
			"":                `<html lang="en">`,
			"v=1&theme=dark":  `<html lang="en" data-theme="dark">`,
			"v=1&theme=light": `<html lang="en" data-theme="light">`,
		} {
			var mod func(*http.Request)
			if cookie != "" {
				mod = withPrefs(cookie)
			}
			if body := get(t, s.Handler(), target, mod).Body.String(); !strings.Contains(body, want) {
				t.Errorf("%s with %q: no %s", target, cookie, want)
			}
		}
	}
}

func TestPostPager(t *testing.T) {
	s := newTestServer(t, nil)
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")},
		&imageEngine{id: "brave", name: "Brave", results: images("a", 3)})
	post := withPrefs("v=1&method=post")
	for _, target := range []string{"/search?q=secret+words&pageno=2", "/search?q=secret+words&categories=images&pageno=2"} {
		body := get(t, s.Handler(), target, post).Body.String()
		for _, want := range []string{
			`<form class="bar-search" action="/search" method="post" role="search">`,
			`<input type="hidden" name="q" value="secret words">`,
			`<button class="step" type="submit" name="pageno" value="1">`,
			`<button type="submit" name="pageno" value="2" aria-current="page">2</button>`,
			`<button class="step" type="submit" name="pageno" value="3">`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: lacks %q", target, want)
			}
		}
		// The search text is in no URL on the page.
		for _, bad := range []string{"q=secret", "secret+words", "secret%20words", `href="/search`} {
			if strings.Contains(body, bad) {
				t.Errorf("%s: has %q", target, bad)
			}
		}
		if n := strings.Count(body, `<form action="/search" method="post">`); n != 3 {
			t.Errorf("%s: %d small forms, want 2 tabs and the pager", target, n)
		}
	}
	if body := get(t, s.Handler(), "/", post).Body.String(); !strings.Contains(body, `<form class="search" action="/search" method="post" role="search">`) {
		t.Error("home form does not post")
	}
	// opensearch.xml stays GET.
	if body := get(t, s.Handler(), "/opensearch.xml", post).Body.String(); !strings.Contains(body, `method="get"`) {
		t.Errorf("opensearch.xml:\n%s", body)
	}
	// A posted page number works.
	r := httptest.NewRequest(http.MethodPost, "/search", strings.NewReader("q=secret+words&pageno=2"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post(r)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `value="2" aria-current="page"`) {
		t.Errorf("posted page 2: status %d", w.Code)
	}
}

func TestDirectImagesPolicy(t *testing.T) {
	s := newTestServer(t, nil)
	res := images("a", 3)
	res[2].ThumbnailURL = "http://thumbs.a.example/plain.jpg" // not https: dropped
	useEngines(t, s, &imageEngine{id: "brave", name: "Brave", results: res})

	w := get(t, s.Handler(), "/search?q=red+panda&categories=images", withPrefs("v=1&proxy=off"))
	if csp := w.Header().Get("Content-Security-Policy"); csp != ContentSecurityPolicyDirectImages || !strings.Contains(csp, "img-src 'self' https:;") {
		t.Errorf("CSP %q", csp)
	}
	body := w.Body.String()
	if !strings.Contains(body, `<img class="thumb" src="https://thumbs.a.example/th?id=0&amp;w=300" alt="" loading="lazy" referrerpolicy="no-referrer">`) {
		t.Errorf("no direct thumbnail:\n%s", body)
	}
	if strings.Contains(body, "/img?") || strings.Contains(body, "plain.jpg") || strings.Count(body, `class="thumb"`) != 2 {
		t.Errorf("proxied or http thumbnails:\n%s", body)
	}
	if !strings.Contains(body, "loaded from the image hosts") {
		t.Error("summary still says the images load through this server")
	}

	// With the proxy on (the default) the strict policy and /img paths.
	w = get(t, s.Handler(), "/search?q=red+panda&categories=images", nil)
	if csp := w.Header().Get("Content-Security-Policy"); csp != ContentSecurityPolicy {
		t.Errorf("default CSP %q", csp)
	}
	checkNoImageHost(t, w.Body.String())
	// Other pages keep the strict policy even with the proxy off.
	for _, target := range []string{"/", "/preferences", "/engines", "/search?q="} {
		if csp := get(t, s.Handler(), target, withPrefs("v=1&proxy=off")).Header().Get("Content-Security-Policy"); csp != ContentSecurityPolicy {
			t.Errorf("%s: CSP %q", target, csp)
		}
	}
	// JSON never reads the cookie.
	s.cfg.API.Enabled = true
	if csp := get(t, s.Handler(), "/search?q=red+panda&categories=images&format=json", withPrefs("v=1&proxy=off")).Header().Get("Content-Security-Policy"); csp != ContentSecurityPolicy {
		t.Errorf("JSON CSP %q", csp)
	}
}

func TestDirectInfoboxImage(t *testing.T) {
	c := newWikiClient(t)
	s := wikiServer(t, c, false, nil)
	w := get(t, s.Handler(), "/search?q=Example+Lighthouse", withPrefs("v=1&proxy=off"))
	body := w.Body.String()
	want := `<img src="` + strings.ReplaceAll(testThumbnail, "&", "&amp;") + `" alt="" loading="lazy" referrerpolicy="no-referrer">`
	if !strings.Contains(body, want) || strings.Contains(body, "/img?") {
		t.Errorf("infobox image:\n%s", body)
	}
	if csp := w.Header().Get("Content-Security-Policy"); csp != ContentSecurityPolicyDirectImages {
		t.Errorf("CSP %q", csp)
	}
}

func TestInfoboxOff(t *testing.T) {
	c := newWikiClient(t)
	s := wikiServer(t, c, false, nil)
	off := withPrefs("v=1&infobox=off")
	for _, q := range []string{"Example+Lighthouse", "2%2B2", "10+km+in+miles"} {
		if body := get(t, s.Handler(), "/search?q="+q, off).Body.String(); strings.Contains(body, `class="infobox"`) {
			t.Errorf("%s: a box with infoboxes off", q)
		}
	}
	if reqs := c.requests(); len(reqs) != 0 {
		t.Errorf("Wikipedia was asked with infoboxes off: %v", reqs)
	}
	// On by default.
	if body := get(t, s.Handler(), "/search?q=2%2B2", nil).Body.String(); !strings.Contains(body, `class="infobox"`) {
		t.Error("no box by default")
	}
}

// The safesearch and engines parameters win over the preferences, a
// choice that leaves no engine is ignored, and JSON never reads the
// cookie.
func TestPrefsAsSearchDefaults(t *testing.T) {
	for _, tc := range []struct {
		cookie, params string
		safe           int
		bing, mojeek   bool
	}{
		{"v=1&safe=2", "", engine.SafeStrict, true, true},
		{"v=1&safe=2", "&safesearch=0", engine.SafeOff, true, true},
		{"v=1&safe=0", "&safesearch=bad", engine.SafeOff, true, true},
		{"v=1&off=mojeek", "", engine.SafeModerate, true, false},
		{"v=1&off=mojeek", "&engines=mojeek", engine.SafeModerate, false, true},
		{"v=1&off=bing.mojeek", "", engine.SafeModerate, true, true},
		{"v=1&safe=2&off=mojeek", "&format=json", engine.SafeModerate, true, true},
	} {
		s, a, b := prefsServer(t, apiOn)
		w := get(t, s.Handler(), "/search?q=x"+tc.params, withPrefs(tc.cookie))
		if w.Code != http.StatusOK {
			t.Errorf("%s %s: status %d", tc.cookie, tc.params, w.Code)
			continue
		}
		q := append(a.queries(), b.queries()...)
		if len(q) == 0 || q[0].SafeSearch != tc.safe || (len(a.queries()) > 0) != tc.bing || (len(b.queries()) > 0) != tc.mojeek {
			t.Errorf("%s %s: bing %v, mojeek %v", tc.cookie, tc.params, a.queries(), b.queries())
		}
	}
}

func TestPreferencesPage(t *testing.T) {
	s := newTestServer(t, nil)
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing"}, &imageEngine{id: "brave", name: "Brave"},
		&staticEngine{id: "duckduckgo", name: "DuckDuckGo"})
	w := get(t, s.Handler(), "/preferences", nil)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d", w.Code)
	}
	checkSecurityHeadersWith(t, w, "same-origin")
	body := w.Body.String()
	checkNoScriptOrInlineStyle(t, body)
	for _, want := range []string{
		`<form method="post" action="/preferences">`,
		"<th scope=\"row\">Bing</th>\n<td>web</td>\n<td class=\"value\">1</td>\n<td class=\"value\">1.0</td>",
		"<th scope=\"row\">Brave</th>\n<td>images</td>\n<td class=\"value\">2</td>",
		"<th scope=\"row\">DuckDuckGo</th>\n<td>web</td>\n<td class=\"value\">3</td>\n<td class=\"value\">0.5</td>",
		`name="theme" value="system" checked`,
		`name="safesearch" value="1" checked`,
		`name="method" value="get" checked`,
		`name="image_proxy" value="on" checked`,
		`name="infobox" value="on" checked`,
		`name="action" value="save"`,
		`name="action" value="reset"`,
		"which then see your address",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	// Order and weight are not inputs, and results per page is left out.
	for _, bad := range []string{`type="number"`, "<select", "per page"} {
		if strings.Contains(body, bad) {
			t.Errorf("page has %q", bad)
		}
	}
}
