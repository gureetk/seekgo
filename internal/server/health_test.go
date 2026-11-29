// SPDX-License-Identifier: AGPL-3.0-or-later
package server

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/health"
)

// testClock is a settable clock for the health layer.
type testClock struct{ t time.Time }

func (c *testClock) now() time.Time { return c.t }

// useHealth gives s a fresh health layer on clock c. Call it before
// useEngines, which hands it to the search core.
func useHealth(s *Server, c *testClock) {
	s.health = health.New(healthRules(s.cfg.Health), c.now)
}

func TestSuspendedEngineIsLeftOut(t *testing.T) {
	s := newTestServer(t, apiOn)
	c := &testClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
	useHealth(s, c)
	blocked := &staticEngine{id: "bing", name: "Bing", err: engine.ErrCaptcha}
	other := &staticEngine{id: "other", name: "Other", results: results("https://a.example/")}
	useEngines(t, s, blocked, other)

	w := get(t, s.Handler(), "/search?q=first", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "No answer from Bing.") {
		t.Fatalf("status %d:\n%s", w.Code, w.Body.String())
	}
	until, ok := s.health.Suspended("bing")
	if !ok || !until.Equal(c.t.Add(30*time.Minute)) {
		t.Fatalf("after a captcha: suspended %v until %v", ok, until)
	}

	// Suspended, Bing is not asked, and the page still names it.
	for range 2 {
		w = get(t, s.Handler(), "/search?q=second", nil)
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, "No answer from Bing.") || !strings.Contains(body, `href="https://a.example/"`) {
			t.Fatalf("status %d:\n%s", w.Code, body)
		}
	}
	if n := len(blocked.queries()); n != 1 {
		t.Errorf("a suspended engine was asked: %d queries", n)
	}
	// The other engine's results were cached without it.
	if n := len(other.queries()); n != 2 {
		t.Errorf("other was asked %d times, want 2 (first, then second once)", n)
	}

	var out jsonResponse
	getJSON(t, s.Handler(), "/search?q=second&format=json", &out)
	if want := [][2]string{{"bing", "suspended"}}; !reflect.DeepEqual(out.UnresponsiveEngines, want) || out.NumberOfResults != 1 {
		t.Errorf("JSON: unresponsive %v, %d results", out.UnresponsiveEngines, out.NumberOfResults)
	}

	// When the suspension ends, Bing is asked again.
	c.t = until
	get(t, s.Handler(), "/search?q=second", nil)
	if n := len(blocked.queries()); n != 2 {
		t.Errorf("after the suspension ended: %d queries, want 2", n)
	}
}

func TestEveryEngineSuspended(t *testing.T) {
	s := newTestServer(t, apiOn)
	useHealth(s, &testClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)})
	a := &staticEngine{id: "bing", name: "Bing", err: engine.ErrBlocked}
	b := &staticEngine{id: "other", name: "Other", err: engine.ErrRateLimited}
	useEngines(t, s, a, b)
	get(t, s.Handler(), "/search?q=rust", nil)

	w := get(t, s.Handler(), "/search?q=go", nil)
	body := w.Body.String()
	if w.Code != http.StatusBadGateway || !strings.Contains(body, "No search engine answered.") ||
		!strings.Contains(body, `<p class="notice" role="status">No answer from Bing, Other. <a href="/engines">engine status</a></p>`) {
		t.Fatalf("status %d:\n%s", w.Code, body)
	}
	if len(a.queries()) != 1 || len(b.queries()) != 1 {
		t.Errorf("suspended engines were asked: %d, %d", len(a.queries()), len(b.queries()))
	}
	checkSecurityHeaders(t, w)

	// The JSON answer is still a 200, as for any search in which every
	// engine failed.
	var out jsonResponse
	jw := getJSON(t, s.Handler(), "/search?q=go&format=json", &out)
	if want := [][2]string{{"bing", "suspended"}, {"other", "suspended"}}; jw.Code != http.StatusOK || !reflect.DeepEqual(out.UnresponsiveEngines, want) {
		t.Errorf("JSON %d: %v", jw.Code, out.UnresponsiveEngines)
	}
}

func TestSuspensionKeepsSearchOrder(t *testing.T) {
	s := newTestServer(t, nil)
	useHealth(s, &testClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)})
	first := &staticEngine{id: "first", name: "First", err: engine.ErrTimeout}
	second := &staticEngine{id: "second", name: "Second", err: engine.ErrCaptcha}
	third := &staticEngine{id: "third", name: "Third", results: results("https://a.example/")}
	useEngines(t, s, first, second, third)
	get(t, s.Handler(), "/search?q=one", nil)
	// second is suspended now and first is not: the notice keeps the
	// engines' order.
	w := get(t, s.Handler(), "/search?q=two", nil)
	if !strings.Contains(w.Body.String(), "No answer from First, Second.") {
		t.Errorf("notice:\n%s", w.Body.String())
	}
}

func TestSuspendedEngineOffItsPageIsNotListed(t *testing.T) {
	s := newTestServer(t, nil)
	useHealth(s, &testClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)})
	onePage := &staticEngine{id: "bing", name: "Bing", maxPage: 1, err: engine.ErrCaptcha}
	other := &staticEngine{id: "other", name: "Other", results: results("https://a.example/")}
	useEngines(t, s, onePage, other)
	get(t, s.Handler(), "/search?q=rust", nil)
	// Page 2 would skip Bing anyway, so the page does not name it.
	w := get(t, s.Handler(), "/search?q=rust&pageno=2", nil)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `class="notice"`) {
		t.Errorf("status %d:\n%s", w.Code, w.Body.String())
	}
}
