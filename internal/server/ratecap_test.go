// SPDX-License-Identifier: AGPL-3.0-or-later
package server

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/health"
	"github.com/gureetk/seekgo/internal/netx"
)

func TestRateCapLeavesAnEngineOut(t *testing.T) {
	s := newTestServer(t, apiOn)
	c := &testClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
	useHealth(s, c)
	capped := &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")}
	other := &staticEngine{id: "other", name: "Other", results: results("https://b.example/")}
	useEngines(t, s, capped, other)
	// Two tokens, then one an hour.
	s.engines.caps = map[string]*netx.RateCap{"bing": netx.NewRateCap(1, time.Hour, 2, c.now)}

	get(t, s.Handler(), "/search?q=a", nil)
	// Searches from the cache take no token.
	for range 3 {
		get(t, s.Handler(), "/search?q=a", nil)
	}
	if !s.engines.caps["bing"].Ready() {
		t.Fatal("cache hits took tokens")
	}
	get(t, s.Handler(), "/search?q=b", nil)
	if n := len(capped.queries()); n != 2 {
		t.Fatalf("bing asked %d times, want 2", n)
	}

	// No token left: Bing is left out and named, the others answer.
	w := get(t, s.Handler(), "/search?q=c", nil)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "No answer from Bing.") || !strings.Contains(body, `href="https://b.example/"`) {
		t.Fatalf("status %d:\n%s", w.Code, body)
	}
	if n := len(capped.queries()); n != 2 {
		t.Errorf("a capped engine was asked: %d queries", n)
	}
	var out jsonResponse
	getJSON(t, s.Handler(), "/search?q=c&format=json", &out)
	if want := [][2]string{{"bing", "rate capped"}}; !reflect.DeepEqual(out.UnresponsiveEngines, want) {
		t.Errorf("JSON unresponsive %v", out.UnresponsiveEngines)
	}
	// The others' results were cached without Bing.
	if n := len(other.queries()); n != 3 {
		t.Errorf("other asked %d times, want 3 (a, b, c)", n)
	}
	// It does not count against Bing's health.
	if st := s.health.Status("bing"); st.State != health.Healthy || st.Searches != 2 || st.SuccessRate != 1 {
		t.Errorf("bing's health: %+v", st)
	}

	// A token comes back after an hour.
	c.t = c.t.Add(time.Hour)
	if w := get(t, s.Handler(), "/search?q=c", nil); strings.Contains(w.Body.String(), "No answer") {
		t.Errorf("still capped after an hour:\n%s", w.Body.String())
	}
	if n := len(capped.queries()); n != 3 {
		t.Errorf("bing asked %d times, want 3", n)
	}
}

func TestRateCapEveryEngine(t *testing.T) {
	s := newTestServer(t, nil)
	c := &testClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")})
	s.engines.caps = map[string]*netx.RateCap{"bing": netx.NewRateCap(1, time.Hour, 1, c.now)}
	get(t, s.Handler(), "/search?q=a", nil)
	w := get(t, s.Handler(), "/search?q=b", nil)
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "No answer from Bing.") {
		t.Errorf("status %d:\n%s", w.Code, w.Body.String())
	}
}

func TestBuildEnginesRateCaps(t *testing.T) {
	s := newTestServer(t, nil)
	es, err := buildEngines(s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer es.close()
	if len(es.caps) != len(es.order) || len(es.order) == 0 {
		t.Fatalf("caps for %d of %d engines", len(es.caps), len(es.order))
	}
	// The default: 20 a minute with a burst of 5.
	id := es.order[0]
	for i := range netx.DefaultRateBurst {
		if !es.takeToken(id) {
			t.Fatalf("token %d refused", i+1)
		}
	}
	if es.capReady(id) || es.takeToken(id) {
		t.Error("a sixth token at once")
	}
	if !es.capReady(es.order[len(es.order)-1]) && len(es.order) > 1 {
		t.Error("engines share a bucket")
	}
}
