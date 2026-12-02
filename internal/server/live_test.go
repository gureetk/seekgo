// SPDX-License-Identifier: AGPL-3.0-or-later
package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/netx"
	"github.com/gureetk/seekgo/internal/netx/netxtest"
)

// staticEngine is a fake engine that answers at once, with its results or
// its error, and records the queries it was asked.
type staticEngine struct {
	id, name string
	cats     []engine.Category
	// maxPage is the last web page it serves; 0 means no limit.
	maxPage int
	results []engine.Result
	err     error
	// panicFrom makes Info panic from that call on; 0 never.
	panicFrom int64

	infoCalls atomic.Int64
	mu        sync.Mutex
	asked     []engine.Query
}

func (e *staticEngine) Info() engine.Info {
	if n := e.infoCalls.Add(1); e.panicFrom > 0 && n >= e.panicFrom {
		panic("staticEngine: Info panics")
	}
	cats := e.cats
	if cats == nil {
		cats = []engine.Category{engine.Web}
	}
	i := engine.Info{ID: e.id, Name: e.name, Categories: cats}
	if e.maxPage > 0 {
		i.MaxPage = map[engine.Category]int{engine.Web: e.maxPage}
	}
	return i
}

func (e *staticEngine) Search(_ context.Context, _ netx.Client, q engine.Query) ([]engine.Result, error) {
	e.mu.Lock()
	e.asked = append(e.asked, q)
	e.mu.Unlock()
	return append([]engine.Result(nil), e.results...), e.err
}

func (e *staticEngine) queries() []engine.Query {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]engine.Query(nil), e.asked...)
}

// useEngines replaces s's engines with these, in this order, and gives it
// a fresh search core. Tests never reach a live engine.
func useEngines(t *testing.T, s *Server, engines ...engine.Engine) {
	t.Helper()
	s.engines.close()
	es := &engineSet{byID: map[string]engine.Engine{}, clients: map[string]netx.Client{}}
	for _, e := range engines {
		if err := es.add(e); err != nil {
			t.Fatal(err)
		}
		id := safeInfo(e).ID
		es.order = append(es.order, id)
	}
	s.engines = es
	s.searcher = newSearcher(s.cfg, func() *engineSet { return s.engines }, s)
}

func results(urls ...string) []engine.Result {
	var out []engine.Result
	for i, u := range urls {
		out = append(out, engine.Result{URL: u, Title: fmt.Sprintf("Title %d", i+1), Snippet: fmt.Sprintf("Snippet %d", i+1)})
	}
	return out
}

func TestLiveSearchResults(t *testing.T) {
	s := newTestServer(t, nil)
	a := &staticEngine{id: "bing", name: "Bing", maxPage: 1, results: results("https://a.example/one", "https://b.example/two")}
	b := &staticEngine{id: "other", name: "Other", maxPage: 1, results: results("https://b.example/two", "https://c.example/")}
	useEngines(t, s, a, b)
	w := get(t, s.Handler(), "/search?q=rust", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	body := w.Body.String()
	if n := strings.Count(body, `<article class="result">`); n != 3 {
		t.Errorf("%d results, want 3 after dedupe", n)
	}
	if !strings.Contains(body, `<h2><a href="https://b.example/two" rel="noreferrer noopener">`) {
		t.Error("the result both engines returned is missing")
	}
	first := strings.Index(body, `href="https://b.example/two"`)
	if first < 0 || first > strings.Index(body, `href="https://a.example/one"`) {
		t.Error("the result both engines returned does not rank first")
	}
	for _, bad := range []string{`class="notice"`, `class="pages"`, "Bing", "Other"} {
		if strings.Contains(body, bad) {
			t.Errorf("page shows %q: no notice, no pager past page 1, and no engine names per result", bad)
		}
	}
	checkSecurityHeaders(t, w)
	checkNoScriptOrInlineStyle(t, body)
}

func TestLiveSearchEmpty(t *testing.T) {
	s := newTestServer(t, nil)
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing"})
	w := get(t, s.Handler(), "/search?q=zqxj", nil)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, `<p class="none">No results for “zqxj”.</p>`) {
		t.Fatalf("status %d, body lacks the empty state:\n%s", w.Code, body)
	}
	if strings.Contains(body, `class="notice"`) || strings.Contains(body, `class="pages"`) {
		t.Error("notice or pager on an empty page whose engine answered")
	}
}

func TestLiveSearchPartialFailure(t *testing.T) {
	s := newTestServer(t, nil)
	useEngines(t, s,
		&staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")},
		&staticEngine{id: "slow", name: "Slow", err: engine.ErrTimeout},
		&staticEngine{id: "blocked", name: "Blocked", err: engine.ErrBlocked},
	)
	w := get(t, s.Handler(), "/search?q=rust", nil)
	body := w.Body.String()
	if w.Code != http.StatusOK || strings.Count(body, `<article class="result">`) != 1 {
		t.Fatalf("status %d:\n%s", w.Code, body)
	}
	if !strings.Contains(body, `<p class="notice" role="status">No answer from Slow, Blocked. <a href="/engines">engine status</a></p>`) {
		t.Errorf("notice missing or wrong:\n%s", body)
	}
}

func TestLiveSearchPartialFailureEmpty(t *testing.T) {
	s := newTestServer(t, nil)
	useEngines(t, s,
		&staticEngine{id: "bing", name: "Bing"},
		&staticEngine{id: "slow", name: "Slow", err: engine.ErrTimeout},
	)
	body := get(t, s.Handler(), "/search?q=rust", nil).Body.String()
	if !strings.Contains(body, `class="none"`) || !strings.Contains(body, "No answer from Slow.") {
		t.Errorf("want the empty state and the notice:\n%s", body)
	}
}

func TestLiveSearchEveryEngineFailed(t *testing.T) {
	s := newTestServer(t, nil)
	useEngines(t, s,
		&staticEngine{id: "bing", name: "Bing", err: engine.ErrCaptcha},
		&staticEngine{id: "slow", name: "Slow", err: engine.ErrTimeout},
	)
	w := get(t, s.Handler(), "/search?q=rust+lang", nil)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status %d, want 502", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		"<title>Error 502 · Seekgo</title>",
		`<a class="brand" href="/">Seekgo</a>`,
		`value="rust lang"`,
		"No search engine answered.",
		`<p class="notice" role="status">No answer from Bing, Slow. <a href="/engines">engine status</a></p>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("502 page lacks %q", want)
		}
	}
	checkSecurityHeaders(t, w)
	checkNoScriptOrInlineStyle(t, body)
}

func TestLiveSearchNoEngines(t *testing.T) {
	s := newTestServer(t, nil)
	useEngines(t, s)
	if w := get(t, s.Handler(), "/search?q=rust", nil); w.Code != http.StatusBadGateway {
		t.Errorf("status %d, want 502", w.Code)
	}
}

func TestLiveSearchPanicGuard(t *testing.T) {
	s := newTestServer(t, nil)
	// Info calls: Register (1) and useEngines (2) here; then, for the
	// search, Registry.Select (3), the suspension check (4) and the
	// Searcher's cache key (5) in the handler, and the fan-out (6) in the
	// cache's goroutine, which panics. Unrecovered there, it would stop
	// the test binary.
	bad := &staticEngine{id: "bad", name: "Bad", panicFrom: 6}
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")}, bad)
	w := get(t, s.Handler(), "/search?q=rust", nil)
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "No answer from Bing, bad.") {
		t.Fatalf("status %d:\n%s", w.Code, w.Body.String())
	}
	if n := s.searcher.Cache.Len(); n != 0 {
		t.Errorf("%d searches kept after a panic", n)
	}
	if w := get(t, s.Handler(), "/healthz", nil); w.Code != http.StatusOK {
		t.Errorf("after the panic, /healthz gives %d", w.Code)
	}
}

func TestLiveSearchPaging(t *testing.T) {
	s := newTestServer(t, nil)
	one := &staticEngine{id: "bing", name: "Bing", maxPage: 1, results: results("https://a.example/")}
	three := &staticEngine{id: "three", name: "Three", maxPage: 3, results: results("https://b.example/")}
	useEngines(t, s, one, three)
	if got := pageLinks(t, get(t, s.Handler(), "/search?q=rust", nil).Body.String()); !reflect.DeepEqual(got, []string{"1*", "2", "3", "2"}) {
		t.Errorf("page 1 links = %v", got)
	}
	if got := pageLinks(t, get(t, s.Handler(), "/search?q=rust&pageno=3", nil).Body.String()); !reflect.DeepEqual(got, []string{"2", "2", "3*"}) {
		t.Errorf("page 3 links = %v", got)
	}
	if n := len(one.queries()); n != 1 {
		t.Errorf("the page-1 engine was asked %d times, want only for page 1", n)
	}
	// Past every engine's last page: everyone is skipped, which is an
	// empty page, not a failure.
	w := get(t, s.Handler(), "/search?q=rust&pageno=4", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `class="none"`) {
		t.Errorf("page 4: status %d", w.Code)
	}
}

func TestLiveSearchNormalizesQuery(t *testing.T) {
	s := newTestServer(t, nil)
	e := &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")}
	useEngines(t, s, e)
	for _, raw := range []string{"%20%20rust%20%20%20programming%09", "rust+programming", "rust%0Aprogramming"} {
		w := get(t, s.Handler(), "/search?q="+raw, nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `value="rust programming"`) {
			t.Errorf("%s: status %d", raw, w.Code)
		}
	}
	q := e.queries()
	if len(q) != 1 || q[0].Text != "rust programming" || q[0].PageNumber() != 1 || q[0].SafeSearch != engine.SafeModerate {
		t.Errorf("engine asked %+v, want one search for %q from the cache key", q, "rust programming")
	}
}

func TestLiveSearchLogQueries(t *testing.T) {
	for _, on := range []bool{false, true} {
		var logs bytes.Buffer
		cfg := config.Defaults()
		cfg.Imgproxy.CacheDir = t.TempDir()
		cfg.Server.LogQueries = on
		s, err := New(cfg, slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})), "test")
		if err != nil {
			t.Fatal(err)
		}
		useEngines(t, s,
			&staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")},
			&staticEngine{id: "slow", name: "Slow", err: fmt.Errorf("asked for zebra+crossing: %w", engine.ErrTimeout)},
		)
		get(t, s.Handler(), "/search?q=zebra+crossing", nil)
		if got := strings.Contains(logs.String(), "zebra"); got != on {
			t.Errorf("log_queries %v: query in log = %v:\n%s", on, got, logs.String())
		}
		if !strings.Contains(logs.String(), "engine=slow") || !strings.Contains(logs.String(), "outcome=timeout") {
			t.Errorf("log_queries %v: the failed engine was not logged:\n%s", on, logs.String())
		}
	}
}

// resultOrder returns the letters of the pages https://<letter>.example/ in
// the order the results page lists them.
func resultOrder(body string, letters ...string) string {
	type at struct {
		letter string
		pos    int
	}
	var found []at
	for _, l := range letters {
		if i := strings.Index(body, `<h2><a href="https://`+l+`.example/"`); i >= 0 {
			found = append(found, at{l, i})
		}
	}
	slices.SortFunc(found, func(a, b at) int { return a.pos - b.pos })
	var out []string
	for _, f := range found {
		out = append(out, f.letter)
	}
	return strings.Join(out, " ")
}

// search.ranking picks how the merged results are ordered.
func TestSearchRankingFromConfig(t *testing.T) {
	// Bing (weight 1) returns a b c and DuckDuckGo (weight 0.5) d c, with
	// bing first in search.order.
	// score: a 1, c 1/3 + 0.5/2 = 0.58, then b and d at 0.5 (bing is
	// earlier in the order).
	// interleave: round 1 is a (bing) and d (duckduckgo), round 2 is b and
	// c (duckduckgo's second, before bing's third).
	// sequential: bing's a b c, then duckduckgo's new d.
	for _, tc := range []struct{ ranking, want string }{
		{"score", "a c b d"},
		{"interleave", "a d b c"},
		{"sequential", "a b c d"},
	} {
		s := newTestServer(t, func(c *config.Config) { c.Search.Ranking = tc.ranking })
		site := func(l string) string { return "https://" + l + ".example/" }
		useEngines(t, s,
			&staticEngine{id: "bing", name: "Bing", results: results(site("a"), site("b"), site("c"))},
			&staticEngine{id: "duckduckgo", name: "DuckDuckGo", results: results(site("d"), site("c"))},
		)
		w := get(t, s.Handler(), "/search?q=rust", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d", tc.ranking, w.Code)
		}
		if got := resultOrder(w.Body.String(), "a", "b", "c", "d"); got != tc.want {
			t.Errorf("search.ranking %q: order %q, want %q", tc.ranking, got, tc.want)
		}
	}
}

func TestBuildEngines(t *testing.T) {
	cfg := config.Defaults()
	es, err := buildEngines(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer es.close()
	// The config names four engines, and this build has all four, in
	// search.order.
	want := []string{"brave", "bing", "duckduckgo", "mojeek"}
	if !reflect.DeepEqual(es.order, want) || len(es.byID) != len(want) {
		t.Errorf("order %v, byID len %d", es.order, len(es.byID))
	}
	for _, id := range want {
		if _, ok := es.byID[id]; !ok {
			t.Errorf("%s missing from byID", id)
		}
		if c, ok := es.client(id).(*netx.Plain); !ok || c == nil {
			t.Errorf("%s client %v", id, c)
		}
	}

	cfg.Engines["bing"] = config.EngineConfig{Enabled: false, Weight: 1}
	es2, err := buildEngines(cfg)
	if err != nil || !reflect.DeepEqual(es2.order, []string{"brave", "duckduckgo", "mojeek"}) {
		t.Errorf("bing disabled: %v, %v", es2.order, err)
	}
	es2.close()

	cfg.Engines["duckduckgo"] = config.EngineConfig{Enabled: false, Weight: 0.5}
	cfg.Engines["mojeek"] = config.EngineConfig{Enabled: false, Weight: 1}
	es3, err := buildEngines(cfg)
	if err != nil || !reflect.DeepEqual(es3.order, []string{"brave"}) {
		t.Errorf("bing, duckduckgo and mojeek disabled: %v, %v", es3.order, err)
	}
	es3.close()

	cfg.Engines["brave"] = config.EngineConfig{Enabled: false, Weight: 1}
	es4, err := buildEngines(cfg)
	if err != nil || len(es4.order) != 0 {
		t.Errorf("all disabled: %v, %v", es4.order, err)
	}

	// Startpage (M15) is off by default. Turned on, it is built too, after
	// the engines that search.order names, on the plain client.
	cfg = config.Defaults()
	if cfg.Engines["startpage"].Enabled {
		t.Error("startpage is on by default")
	}
	cfg.Engines["startpage"] = config.EngineConfig{Enabled: true, Weight: 1}
	es5, err := buildEngines(cfg)
	if err != nil || !reflect.DeepEqual(es5.order, append(want, "startpage")) || es5.client("startpage") == nil {
		t.Errorf("startpage on: %v, %v", es5.order, err)
	}
	es5.close()
}

func TestSelectEngines(t *testing.T) {
	es := &engineSet{byID: map[string]engine.Engine{}}
	both := []engine.Category{engine.Web, engine.Images}
	for _, e := range []*staticEngine{
		{id: "bing", cats: both},
		{id: "duckduckgo", cats: []engine.Category{engine.Web}},
		{id: "brave", cats: both},
	} {
		if err := es.add(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := es.add(&staticEngine{id: "bing"}); err == nil {
		t.Error("registered bing twice")
	}
	if err := es.add(&staticEngine{}); err == nil {
		t.Error("registered an empty ID")
	}
	if e, ok := es.byID["brave"]; !ok || e.Info().ID != "brave" {
		t.Error("byID[brave]")
	}
	if _, ok := es.byID["mojeek"]; ok {
		t.Error("byID[mojeek] found one")
	}
	ids := func(es []engine.Engine) string {
		var s []string
		for _, e := range es {
			s = append(s, e.Info().ID)
		}
		return strings.Join(s, ",")
	}
	order := []string{"brave", "mojeek", "bing", "duckduckgo", "brave"}
	if got := ids(selectEngines(es.byID, "", order)); got != "brave,bing,duckduckgo" {
		t.Errorf("selectEngines(web) = %s", got)
	}
	if got := ids(selectEngines(es.byID, engine.Images, order)); got != "brave,bing" {
		t.Errorf("selectEngines(images) = %s", got)
	}
}

// warmEngine records Warm and its stop.
type warmEngine struct {
	staticEngine
	client  netx.Client
	log     *slog.Logger
	stopped atomic.Bool
}

func (e *warmEngine) Warm(c netx.Client, log *slog.Logger) func() {
	e.client, e.log = c, log
	return func() { e.stopped.Store(true) }
}

// Building the engines starts nothing; warm starts each Warmer with its
// own client and the server's logger, and close stops it. Only Serve calls
// warm.
func TestWarmEngines(t *testing.T) {
	w := &warmEngine{staticEngine: staticEngine{id: "w", name: "W"}}
	es := &engineSet{byID: map[string]engine.Engine{}, clients: map[string]netx.Client{}}
	if err := es.add(w); err != nil {
		t.Fatal(err)
	}
	c, err := netx.NewPlain(netx.Options{})
	if err != nil {
		t.Fatal(err)
	}
	es.order, es.clients["w"] = []string{"w"}, c
	if w.client != nil {
		t.Fatal("warmed before warm")
	}
	log := slog.New(slog.DiscardHandler)
	es.warm(log)
	if w.client != c || w.log != log {
		t.Errorf("Warm got %v and %v, want the engine's client and the logger", w.client, w.log)
	}
	es.close()
	if !w.stopped.Load() {
		t.Error("close did not stop the warm engine")
	}
}

func TestEngineOrder(t *testing.T) {
	cfg := config.Defaults()
	cfg.Search.Order = []string{"mojeek", "bing"}
	cfg.Engines["brave"] = config.EngineConfig{Enabled: false}
	if got := engineOrder(cfg); !reflect.DeepEqual(got, []string{"mojeek", "bing", "duckduckgo"}) {
		t.Errorf("got %v", got)
	}
}

// The engines' clients take the User-Agent and proxy from [outbound].
func TestOutboundOptions(t *testing.T) {
	var mu sync.Mutex
	var ua string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ua = r.Header.Get("User-Agent")
		mu.Unlock()
		io.WriteString(w, "ok")
	}))
	t.Cleanup(target.Close)
	proxyURL, rec := netxtest.HTTPProxy(t, target.URL)

	cfg := config.Defaults()
	cfg.Outbound.UserAgent = "Seekgo-test/2"
	cfg.Outbound.Proxy = proxyURL
	cfg.Outbound.ForceIPv4 = true
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	es, err := buildEngines(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer es.close()
	resp, err := es.client("bing").Do(context.Background(), &netx.Request{URL: "http://engine.example/search"})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("%v, %v", resp, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if ua != "Seekgo-test/2" {
		t.Errorf("User-Agent %q", ua)
	}
	if hosts := rec.Hosts(); len(hosts) != 1 || !strings.HasPrefix(hosts[0], "engine.example") {
		t.Errorf("proxy asked for %v", hosts)
	}
}
