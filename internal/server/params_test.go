// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
)

// keysOf returns m's keys, sorted.
func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// checkKinds checks that m has exactly the keys in want, each holding a
// value of that JSON kind: string, number, bool, array or object.
func checkKinds(t *testing.T, what string, m map[string]any, want map[string]string) {
	t.Helper()
	wantKeys := make([]string, 0, len(want))
	for k := range want {
		wantKeys = append(wantKeys, k)
	}
	sort.Strings(wantKeys)
	if got := keysOf(m); !reflect.DeepEqual(got, wantKeys) {
		t.Errorf("%s: keys %v, want %v", what, got, wantKeys)
	}
	for k, kind := range want {
		v, ok := m[k]
		if !ok {
			continue
		}
		var got string
		switch v.(type) {
		case string:
			got = "string"
		case float64:
			got = "number"
		case bool:
			got = "bool"
		case []any:
			got = "array"
		case map[string]any:
			got = "object"
		default:
			got = "null"
		}
		if got != kind {
			t.Errorf("%s: %s is %s, want %s", what, k, got, kind)
		}
	}
}

var topLevelSchema = map[string]string{
	"query": "string", "number_of_results": "number", "results": "array",
	"infoboxes": "array", "suggestions": "array", "unresponsive_engines": "array",
}

var webResultSchema = map[string]string{
	"url": "string", "title": "string", "content": "string", "engine": "string",
	"engines": "array", "positions": "array", "score": "number", "category": "string",
}

// TestJSONSchema checks the shape of a web and an images answer: every
// key, and nothing else, with the right kind of value.
func TestJSONSchema(t *testing.T) {
	s := newTestServer(t, apiOn)
	broken := &staticEngine{id: "mojeek", name: "Mojeek", err: engine.ErrTimeout}
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/", "https://b.example/")}, broken)

	var web map[string]any
	if w := getJSON(t, s.Handler(), "/search?q=2*21&format=json", &web); w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	checkKinds(t, "web answer", web, topLevelSchema)
	res := web["results"].([]any)
	if len(res) != 2 {
		t.Fatalf("%d results", len(res))
	}
	for i, r := range res {
		checkKinds(t, "web result", r.(map[string]any), webResultSchema)
		if p := r.(map[string]any)["positions"].([]any); len(p) != 1 || p[0].(float64) != float64(i+1) {
			t.Errorf("result %d positions %v", i, p)
		}
	}
	boxes := web["infoboxes"].([]any)
	if len(boxes) != 1 {
		t.Fatalf("%d infoboxes", len(boxes))
	}
	checkKinds(t, "infobox", boxes[0].(map[string]any), map[string]string{
		"infobox": "string", "id": "string", "content": "string", "urls": "array",
		"attributes": "array", "relatedTopics": "array", "engine": "string", "engines": "array",
	})
	un := web["unresponsive_engines"].([]any)
	if len(un) != 1 || !reflect.DeepEqual(un[0], []any{"mojeek", "timeout"}) {
		t.Errorf("unresponsive_engines %v", un)
	}

	useEngines(t, s, &imageEngine{id: "bing", name: "Bing", results: images("a", 2)})
	var img map[string]any
	if w := getJSON(t, s.Handler(), "/search?q=red+panda&categories=images&format=json", &img); w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	checkKinds(t, "images answer", img, topLevelSchema)
	imageSchema := map[string]string{"img_src": "string", "thumbnail_src": "string"}
	for k, v := range webResultSchema {
		imageSchema[k] = v
	}
	res = img["results"].([]any)
	if len(res) != 2 {
		t.Fatalf("%d image results", len(res))
	}
	for _, r := range res {
		checkKinds(t, "image result", r.(map[string]any), imageSchema)
		if c := r.(map[string]any)["category"]; c != "images" {
			t.Errorf("category %v", c)
		}
	}
	if n := len(img["infoboxes"].([]any)); n != 0 {
		t.Errorf("%d infoboxes on an image search", n)
	}
}

func TestParseLanguage(t *testing.T) {
	for in, want := range map[string][2]string{
		"de": {"de", ""}, "en-GB": {"en", "GB"}, "EN-gb": {"en", "GB"}, " fr ": {"fr", ""},
		"fil": {"fil", ""}, "fil-PH": {"fil", "PH"},
		"": {}, "all": {}, "auto": {}, "ALL": {}, "Auto": {}, "english": {}, "en_GB": {}, "e": {}, "en-GBR": {},
		"en-": {}, "<b>": {}, "de,fr": {}, "zh-Hans": {}, "1e": {},
	} {
		lang, region := parseLanguage(in)
		if [2]string{lang, region} != want {
			t.Errorf("parseLanguage(%q) = %q, %q, want %q", in, lang, region, want)
		}
	}
}

func TestParseSafeSearch(t *testing.T) {
	for in, want := range map[string]int{
		"0": engine.SafeOff, "1": engine.SafeModerate, "2": engine.SafeStrict, " 2 ": engine.SafeStrict,
		"": 1, "3": 1, "-1": 1, "strict": 1, "02": 1, "1.0": 1,
	} {
		if got := parseSafeSearch(in, 1); got != want {
			t.Errorf("parseSafeSearch(%q) = %d, want %d", in, got, want)
		}
	}
}

// paramServer has two web engines that record what they were asked.
func paramServer(t *testing.T) (*Server, *staticEngine, *staticEngine) {
	t.Helper()
	s := newTestServer(t, apiOn)
	a := &staticEngine{id: "bing", name: "Bing", maxPage: maxPage, results: results("https://a.example/")}
	b := &staticEngine{id: "mojeek", name: "Mojeek", maxPage: maxPage, results: results("https://b.example/")}
	useEngines(t, s, a, b)
	return s, a, b
}

// TestSearchParams sends each parameter with good, bad and unknown values
// and checks what the engines were asked. A bad value is ignored: the
// search still runs, with the default.
func TestSearchParams(t *testing.T) {
	type asked struct {
		page        int
		safe        int
		lang, reg   string
		bing, mojek bool
	}
	both := asked{page: 1, safe: engine.SafeModerate, bing: true, mojek: true}
	with := func(f func(*asked)) asked { a := both; f(&a); return a }
	for _, tc := range []struct {
		params string
		want   asked
	}{
		{"", both},
		{"pageno=3", with(func(a *asked) { a.page = 3 })},
		{"pageno=99", with(func(a *asked) { a.page = maxPage })},
		{"pageno=0", both},
		{"pageno=-2", both},
		{"pageno=two", both},
		{"language=de", with(func(a *asked) { a.lang = "de" })},
		{"language=en-GB", with(func(a *asked) { a.lang, a.reg = "en", "GB" })},
		{"language=all", both},
		{"language=auto", both},
		{"language=", both},
		{"language=english", both},
		{"language=%3Cscript%3E", both},
		{"safesearch=0", with(func(a *asked) { a.safe = engine.SafeOff })},
		{"safesearch=1", both},
		{"safesearch=2", with(func(a *asked) { a.safe = engine.SafeStrict })},
		{"safesearch=3", both},
		{"safesearch=on", both},
		{"engines=mojeek", with(func(a *asked) { a.bing = false })},
		{"engines=BING,%20zzz", with(func(a *asked) { a.mojek = false })},
		{"engines=bing,mojeek", both},
		{"engines=zzz", both},
		{"engines=,,", both},
		{"engines=brave", both}, // enabled in the config, but not one of these engines
		{"categories=general", both},
		{"categories=news", both},
		{"time_range=day&theme=simple&image_proxy=true", both},
		{"pageno=2&language=fr-CA&safesearch=0&engines=mojeek", asked{page: 2, safe: engine.SafeOff, lang: "fr", reg: "CA", mojek: true}},
	} {
		for _, form := range []string{"get", "post", "json"} {
			s, a, b := paramServer(t)
			body := "q=test"
			if tc.params != "" {
				body += "&" + tc.params
			}
			var r *http.Request
			switch form {
			case "get":
				r = httptest.NewRequest(http.MethodGet, "/search?"+body, nil)
			case "post":
				r = httptest.NewRequest(http.MethodPost, "/search", strings.NewReader(body))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			case "json":
				r = httptest.NewRequest(http.MethodGet, "/search?"+body+"&format=json", nil)
			}
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Errorf("%s %q: status %d", form, tc.params, w.Code)
				continue
			}
			var q engine.Query
			switch qa, qb := a.queries(), b.queries(); {
			case len(qa) > 0:
				q = qa[0]
			case len(qb) > 0:
				q = qb[0]
			}
			got := asked{page: q.PageNumber(), safe: q.SafeSearch, lang: q.Language, reg: q.Region,
				bing: len(a.queries()) > 0, mojek: len(b.queries()) > 0}
			if got != tc.want {
				t.Errorf("%s %q: asked %+v, want %+v", form, tc.params, got, tc.want)
			}
		}
	}
}

// An engine that the engines parameter leaves out is not asked, and so is
// not named in the notice even when it would have failed.
func TestEnginesParamNotice(t *testing.T) {
	s := newTestServer(t, apiOn)
	good := &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")}
	bad := &staticEngine{id: "mojeek", name: "Mojeek", err: engine.ErrBlocked}
	useEngines(t, s, good, bad)
	body := get(t, s.Handler(), "/search?q=x&engines=bing", nil).Body.String()
	if strings.Contains(body, "No answer from") || len(bad.queries()) != 0 {
		t.Errorf("mojeek asked %d times, page names it: %v", len(bad.queries()), strings.Contains(body, "Mojeek"))
	}
	var out jsonResponse
	getJSON(t, s.Handler(), "/search?q=x&engines=bing&format=json", &out)
	if len(out.UnresponsiveEngines) != 0 {
		t.Errorf("unresponsive %v", out.UnresponsiveEngines)
	}
	// Without the parameter the failing engine is asked and named.
	if body := get(t, s.Handler(), "/search?q=y", nil).Body.String(); !strings.Contains(body, "No answer from Mojeek") {
		t.Error("no notice without the engines parameter")
	}
}

// A choice of engines that serve none of the category is ignored for it.
func TestEnginesParamCategory(t *testing.T) {
	s := newTestServer(t, nil)
	web := &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")}
	img := &imageEngine{id: "brave", name: "Brave", results: images("a", 3)}
	useEngines(t, s, web, img)
	w := get(t, s.Handler(), "/search?q=x&categories=images&engines=bing", nil)
	img.mu.Lock()
	n := len(img.asked)
	img.mu.Unlock()
	if w.Code != http.StatusOK || n != 1 {
		t.Errorf("status %d, the image engine was asked %d times", w.Code, n)
	}
	if !strings.Contains(w.Body.String(), `class="grid"`) {
		t.Error("no image grid")
	}
	// categories picks the first of general and images.
	if body := get(t, s.Handler(), "/search?q=y&categories=videos,images,general", nil).Body.String(); !strings.Contains(body, `class="grid"`) {
		t.Error("categories=videos,images,general is not an image search")
	}
}

const testKey = "k3y-0123456789abcdef"

func httpBody(s string) io.ReadCloser { return io.NopCloser(strings.NewReader(s)) }

// TestAPIKey sends the key in each of the three places, in the URL, wrong
// and not at all.
func TestAPIKey(t *testing.T) {
	var logs bytes.Buffer
	s := newTestServer(t, func(c *config.Config) {
		c.API.Enabled = true
		c.API.Key = testKey
		c.Server.LogLevel = "debug"
	})
	s.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e := &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")}
	useEngines(t, s, e)
	s.searcher.Cache = nil // so that each good request reaches the engine

	form := func(v url.Values) func(*http.Request) {
		return func(r *http.Request) {
			r.Method = http.MethodPost
			r.Body = http.NoBody
			if v != nil {
				enc := v.Encode()
				r.Body = httpBody(enc)
				r.ContentLength = int64(len(enc))
			}
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	header := func(k, v string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set(k, v) }
	}
	for _, tc := range []struct {
		name   string
		target string
		mod    func(*http.Request)
		code   int
	}{
		{"none", "/search?q=x&format=json", nil, http.StatusUnauthorized},
		{"bearer", "/search?q=x&format=json", header("Authorization", "Bearer "+testKey), http.StatusOK},
		{"bearer lower case", "/search?q=x&format=json", header("Authorization", "bearer "+testKey), http.StatusOK},
		{"x-api-key", "/search?q=x&format=json", header("X-API-Key", testKey), http.StatusOK},
		{"post body", "/search", form(url.Values{"q": {"x"}, "format": {"json"}, "api_key": {testKey}}), http.StatusOK},
		{"wrong bearer", "/search?q=x&format=json", header("Authorization", "Bearer "+testKey+"x"), http.StatusUnauthorized},
		{"basic", "/search?q=x&format=json", header("Authorization", "Basic "+testKey), http.StatusUnauthorized},
		{"wrong x-api-key", "/search?q=x&format=json", header("X-API-Key", testKey[:15]), http.StatusUnauthorized},
		{"wrong post body", "/search", form(url.Values{"q": {"x"}, "format": {"json"}, "api_key": {"nope"}}), http.StatusUnauthorized},
		{"empty post body key", "/search", form(url.Values{"q": {"x"}, "format": {"json"}, "api_key": {""}}), http.StatusUnauthorized},
		{"in the URL", "/search?q=x&format=json&api_key=" + testKey, nil, http.StatusBadRequest},
		{"in the URL and a header", "/search?q=x&format=json&api_key=" + testKey, header("X-API-Key", testKey), http.StatusBadRequest},
		{"in the URL of a post", "/search?api_key=" + testKey, form(url.Values{"q": {"x"}, "format": {"json"}}), http.StatusBadRequest},
		{"no query, no key", "/search?format=json", nil, http.StatusUnauthorized},
	} {
		w := get(t, s.Handler(), tc.target, tc.mod)
		if w.Code != tc.code {
			t.Errorf("%s: status %d, want %d: %s", tc.name, w.Code, tc.code, w.Body.String())
			continue
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
			t.Errorf("%s: Content-Type %q", tc.name, ct)
		}
		var body jsonErrorBody
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		switch tc.code {
		case http.StatusUnauthorized:
			if w.Header().Get("WWW-Authenticate") != "Bearer" || body.Error == "" {
				t.Errorf("%s: WWW-Authenticate %q, error %q", tc.name, w.Header().Get("WWW-Authenticate"), body.Error)
			}
		case http.StatusBadRequest:
			if !strings.Contains(body.Error, "a key in a URL ends up in logs") {
				t.Errorf("%s: error %q", tc.name, body.Error)
			}
		}
	}
	if n := len(e.queries()); n != 4 {
		t.Errorf("the engine was asked %d times, want 4 (once per good key)", n)
	}
	// The page needs no key.
	if w := get(t, s.Handler(), "/search?q=page", nil); w.Code != http.StatusOK {
		t.Errorf("page: status %d", w.Code)
	}
	if strings.Contains(logs.String(), testKey) || strings.Contains(logs.String(), testKey[:15]) {
		t.Errorf("the key is in the log:\n%s", logs.String())
	}
}

// Without a key set, a JSON request needs none, but a key in the URL is
// still refused, so that a client never learns to send one there.
func TestAPIKeyUnset(t *testing.T) {
	s := newTestServer(t, apiOn)
	if w := get(t, s.Handler(), "/search?q=x&format=json", nil); w.Code != http.StatusOK {
		t.Errorf("no key: status %d", w.Code)
	}
	if w := get(t, s.Handler(), "/search?q=x&format=json&api_key=whatever", nil); w.Code != http.StatusBadRequest {
		t.Errorf("key in the URL: status %d", w.Code)
	}
	// The API off answers 403 before anything about a key.
	s = newTestServer(t, func(c *config.Config) { c.API.Key = testKey })
	if w := get(t, s.Handler(), "/search?q=x&format=json&api_key=x", nil); w.Code != http.StatusForbidden {
		t.Errorf("API off: status %d", w.Code)
	}
}

func TestChooseEngines(t *testing.T) {
	a := &staticEngine{id: "a"}
	b := &staticEngine{id: "b"}
	all := []engine.Engine{a, b}
	ids := func(es []engine.Engine) []string {
		var out []string
		for _, e := range es {
			out = append(out, safeInfo(e).ID)
		}
		return out
	}
	for _, tc := range []struct {
		only []string
		want []string
	}{
		{nil, []string{"a", "b"}},
		{[]string{"b"}, []string{"b"}},
		{[]string{"c"}, []string{"a", "b"}},
		{[]string{"b", "a"}, []string{"a", "b"}},
	} {
		if got := ids(chooseEngines(all, tc.only)); !slices.Equal(got, tc.want) {
			t.Errorf("chooseEngines(%v) = %v, want %v", tc.only, got, tc.want)
		}
	}
}
