// SPDX-License-Identifier: AGPL-3.0-or-later
package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
)

func apiOn(c *config.Config) { c.API.Enabled = true }

// getJSON asks for target and decodes the answer into v.
func getJSON(t *testing.T, h http.Handler, target string, v any) *httptest.ResponseRecorder {
	t.Helper()
	w := get(t, h, target, nil)
	if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("%s: Content-Type %q, status %d: %s", target, ct, w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
		t.Fatalf("%s: %v\n%s", target, err, w.Body.String())
	}
	return w
}

func TestJSONResults(t *testing.T) {
	s := newTestServer(t, apiOn)
	useEngines(t, s,
		&staticEngine{id: "bing", name: "Bing", results: results("https://a.example/one", "https://b.example/two", "javascript:alert(1)")},
		&staticEngine{id: "other", name: "Other", results: results("https://b.example/two")},
		&staticEngine{id: "slow", name: "Slow", err: engine.ErrTimeout},
	)
	var got jsonResponse
	w := getJSON(t, s.Handler(), "/search?q=%20rust%20%20lang&format=json", &got)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d, Cache-Control %q", w.Code, w.Header().Get("Cache-Control"))
	}
	checkSecurityHeaders(t, w)
	if got.Query != "rust lang" || got.NumberOfResults != 2 || len(got.Results) != 2 {
		t.Fatalf("got %+v", got)
	}
	top := got.Results[0]
	want := jsonResult{
		// The title and snippet come from the lead engine, other (1/1 beats 1/2).
		URL: "https://b.example/two", Title: "Title 1", Content: "Snippet 1",
		Engine: "bing", Engines: []string{"bing", "other"}, Positions: []int{2, 1},
		Score: top.Score, Category: "general",
	}
	if !reflect.DeepEqual(top, want) || top.Score <= got.Results[1].Score {
		t.Errorf("top result %+v, want %+v ranked first", top, want)
	}
	if !reflect.DeepEqual(got.UnresponsiveEngines, [][2]string{{"slow", "timeout"}}) {
		t.Errorf("unresponsive_engines %v", got.UnresponsiveEngines)
	}
	// The SearXNG field names, with empty lists rather than null.
	var raw map[string]any
	json.Unmarshal(w.Body.Bytes(), &raw)
	for _, k := range []string{"query", "number_of_results", "results", "infoboxes", "suggestions", "unresponsive_engines"} {
		if v, ok := raw[k]; !ok || v == nil {
			t.Errorf("field %q missing or null", k)
		}
	}
}

func TestJSONEveryEngineFailed(t *testing.T) {
	s := newTestServer(t, apiOn)
	useEngines(t, s,
		&staticEngine{id: "bing", name: "Bing", err: engine.ErrCaptcha},
		&staticEngine{id: "slow", name: "Slow", err: engine.ErrTimeout},
	)
	var got jsonResponse
	w := getJSON(t, s.Handler(), "/search?q=rust&format=json", &got)
	if w.Code != http.StatusOK || len(got.Results) != 0 || got.Results == nil {
		t.Fatalf("status %d, %+v", w.Code, got)
	}
	if !reflect.DeepEqual(got.UnresponsiveEngines, [][2]string{{"bing", "captcha"}, {"slow", "timeout"}}) {
		t.Errorf("unresponsive_engines %v", got.UnresponsiveEngines)
	}
}

func TestJSONEmpty(t *testing.T) {
	s := newTestServer(t, apiOn)
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing"})
	var got jsonResponse
	if w := getJSON(t, s.Handler(), "/search?q=zqxj&format=json", &got); w.Code != http.StatusOK || got.NumberOfResults != 0 || len(got.UnresponsiveEngines) != 0 {
		t.Errorf("status %d, %+v", w.Code, got)
	}
}

func TestJSONOff(t *testing.T) {
	s := newTestServer(t, nil)
	e := &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")}
	useEngines(t, s, e)
	var got jsonErrorBody
	w := getJSON(t, s.Handler(), "/search?q=rust&format=json", &got)
	if w.Code != http.StatusForbidden || !strings.Contains(got.Error, "[api] enabled = true") {
		t.Errorf("status %d, %+v", w.Code, got)
	}
	if n := len(e.queries()); n != 0 {
		t.Errorf("the engine was asked %d times with the API off", n)
	}
	// The results page still works.
	if w := get(t, s.Handler(), "/search?q=rust", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `class="result"`) {
		t.Errorf("HTML search: status %d", w.Code)
	}
}

func TestJSONErrors(t *testing.T) {
	s := newTestServer(t, apiOn)
	for target, code := range map[string]int{
		"/search?format=json":       http.StatusBadRequest,
		"/search?q=%20&format=json": http.StatusBadRequest,
		"/search?format=json&q=" + strings.Repeat("x", maxQueryLen+1): http.StatusBadRequest,
	} {
		var got jsonErrorBody
		if w := getJSON(t, s.Handler(), target, &got); w.Code != code || got.Error == "" {
			t.Errorf("%.40s: status %d, %+v", target, w.Code, got)
		}
	}
	useEngines(t, s)
	var got jsonErrorBody
	if w := getJSON(t, s.Handler(), "/search?q=rust&format=json", &got); w.Code != http.StatusBadGateway || got.Error != "No search engine is enabled." {
		t.Errorf("no engines: status %d, %+v", w.Code, got)
	}
}

func TestSearchFormats(t *testing.T) {
	s := newTestServer(t, apiOn)
	// A format that is neither json nor html is ignored: the page.
	w := get(t, s.Handler(), "/search?q=rust&format=csv", nil)
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Errorf("format=csv: status %d", w.Code)
	}
	if w := get(t, s.Handler(), "/search?q=rust&format=html", nil); w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Errorf("format=html: status %d", w.Code)
	}
	r := httptest.NewRequest(http.MethodPost, "/search", strings.NewReader("q=posted&format=json"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pw := httptest.NewRecorder()
	s.Handler().ServeHTTP(pw, r)
	var got jsonResponse
	if err := json.Unmarshal(pw.Body.Bytes(), &got); err != nil || pw.Code != http.StatusOK || got.Query != "posted" {
		t.Errorf("POST format=json: status %d, %v, %+v", pw.Code, err, got)
	}
}
