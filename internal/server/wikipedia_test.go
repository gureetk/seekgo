// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
	"github.com/gureetk/seekgo/internal/health"
	ibox "github.com/gureetk/seekgo/internal/infobox"
	"github.com/gureetk/seekgo/internal/netx"
)

const (
	testContact   = "admin@example.org"
	testThumbnail = "https://upload.wikimedia.org/wikipedia/commons/thumb/0/00/Example_Lighthouse.jpg/320px-Example_Lighthouse.jpg"
)

// wikiClient plays Wikipedia's two endpoints with the hand-made fixtures
// and keeps the URL of every request.
type wikiClient struct {
	opensearch, summary []byte
	// status is the answer of both; 0 means 200.
	status int
	// delay holds each request back, until ctx ends if that is first.
	delay time.Duration
	fail  error
	boom  bool

	mu   sync.Mutex
	reqs []string
}

func newWikiClient(t *testing.T) *wikiClient {
	t.Helper()
	_, o := enginetest.Fixture(t, "wikipedia", "opensearch_synthetic.json")
	_, s := enginetest.Fixture(t, "wikipedia", "summary_synthetic.json")
	return &wikiClient{opensearch: o, summary: s}
}

func (c *wikiClient) Do(ctx context.Context, r *netx.Request) (*netx.Response, error) {
	c.mu.Lock()
	c.reqs = append(c.reqs, r.URL)
	c.mu.Unlock()
	if c.boom {
		panic("wikiClient: boom")
	}
	if c.delay > 0 {
		select {
		case <-time.After(c.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if c.fail != nil {
		return nil, c.fail
	}
	body := c.summary
	if strings.Contains(r.URL, "/w/api.php") {
		body = c.opensearch
	}
	status := c.status
	if status == 0 {
		status = http.StatusOK
	}
	return &netx.Response{StatusCode: status, URL: r.URL, Body: body}, nil
}

func (c *wikiClient) requests() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.reqs...)
}

// wikiServer is a server with the Wikipedia box on, over the fake client.
func wikiServer(t *testing.T, c netx.Client, apiOn bool, mod func(*config.Config)) *Server {
	t.Helper()
	s := newTestServer(t, func(cfg *config.Config) {
		cfg.API.Enabled = apiOn
		cfg.Infobox.WikipediaContact = testContact
		if mod != nil {
			mod(cfg)
		}
	})
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/one", "https://b.example/two")})
	if s.wiki == nil {
		t.Fatal("the contact is set but there is no Wikipedia lookup")
	}
	w, err := buildWikipedia(s.cfg, "test", c)
	if err != nil {
		t.Fatal(err)
	}
	s.wiki = w
	return s
}

func TestWikipediaIsOffWithoutContact(t *testing.T) {
	for _, contact := range []string{"", "   "} {
		s := newTestServer(t, func(c *config.Config) { c.Infobox.WikipediaContact = contact })
		if s.wiki != nil {
			t.Errorf("contact %q: there is a Wikipedia lookup", contact)
		}
		useEngines(t, s, &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")})
		if body := searchBody(t, s, "example lighthouse", ""); strings.Contains(body, `class="infobox"`) {
			t.Errorf("contact %q: a topic query got a box", contact)
		}
	}
}

func TestWikipediaUserAgent(t *testing.T) {
	s := newTestServer(t, func(c *config.Config) { c.Infobox.WikipediaContact = " " + testContact + " " })
	if s.wiki == nil {
		t.Fatal("no Wikipedia lookup")
	}
	if got, want := s.wiki.UserAgent(), "Seekgo/test ("+testContact+")"; got != want {
		t.Errorf("UserAgent = %q, want %q", got, want)
	}
	if got := s.wiki.Timeout(); got != 1500*time.Millisecond {
		t.Errorf("Timeout = %v, want 1.5 s", got)
	}
}

func TestSearchWikipediaBox(t *testing.T) {
	c := newWikiClient(t)
	s := wikiServer(t, c, false, nil)
	body := searchBody(t, s, "Example Lighthouse", "")
	for _, want := range []string{
		`<aside class="infobox" aria-label="Infobox">`,
		"<h2>Example Lighthouse</h2>",
		"<p>Example Lighthouse is an invented article",
		`<a class="more" href="https://en.wikipedia.org/wiki/Example_Lighthouse"`,
		`<div class="source">source: wikipedia</div>`,
		`<img src="/img?u=`,
		`<article class="result">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(body, `class="answer"`) {
		t.Error("the Wikipedia summary is shown as an answer")
	}
	// The page never links the image host: only the proxy.
	if strings.Contains(body, "wikimedia.org") {
		t.Errorf("the page names an image host:\n%s", body)
	}
	// The signed address carries the thumbnail and nothing else.
	i := strings.Index(body, `<img src="`)
	src := body[i+len(`<img src="`):]
	src = src[:strings.Index(src, `"`)]
	u, err := url.Parse(src)
	if err != nil || u.Path != "/img" {
		t.Fatalf("image address %q: %v", src, err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(u.Query().Get("u"))
	if err != nil || string(raw) != testThumbnail {
		t.Errorf("the signed address holds %q (%v), want the thumbnail", raw, err)
	}
	if u.Query().Get("s") == "" {
		t.Error("the image address is not signed")
	}

	reqs := c.requests()
	if len(reqs) != 2 || !strings.HasPrefix(reqs[0], "https://en.wikipedia.org/w/api.php?") ||
		reqs[1] != "https://en.wikipedia.org/api/rest_v1/page/summary/Example_Lighthouse" {
		t.Errorf("requests: %v", reqs)
	}
	// The same topic again is served from the cache.
	searchBody(t, s, "example   lighthouse", "")
	if n := len(c.requests()); n != 2 {
		t.Errorf("%d requests after a second search, want 2", n)
	}
}

func TestSearchWikipediaNotAskedForOtherQueries(t *testing.T) {
	c := newWikiClient(t)
	s := wikiServer(t, c, false, nil)
	for name, q := range map[string]string{
		"calculation":   "2+2",
		"conversion":    "12 km to miles",
		"temperature":   "20 c in f",
		"six words":     "what is the tallest building here",
		"url":           "https://example.com/path?x=1",
		"domain":        "example.com",
		"address":       "10.0.0.1 router",
		"operator":      "site:example.org lighthouse",
		"quoted":        `"example lighthouse"`,
		"long word":     strings.Repeat("a", 40),
		"no letters":    "1984",
		"too long":      strings.Repeat("abcd ", 20),
		"email address": "me@example.org",
	} {
		body := searchBody(t, s, q, "")
		if strings.Contains(body, `class="infobox"`) && name != "calculation" && name != "conversion" && name != "temperature" {
			t.Errorf("%s: %q gave a box", name, q)
		}
		if !strings.Contains(body, `<article class="result">`) {
			t.Errorf("%s: %q lost its results", name, q)
		}
	}
	if reqs := c.requests(); len(reqs) != 0 {
		t.Errorf("Wikipedia was asked for text that is no topic: %v", reqs)
	}
}

func TestSearchWikipediaFirstWebPageOnly(t *testing.T) {
	c := newWikiClient(t)
	s := wikiServer(t, c, false, nil)
	if body := searchBody(t, s, "example lighthouse", "&pageno=2"); strings.Contains(body, `class="infobox"`) {
		t.Error("page 2 has a box")
	}
	for name, q := range map[string]engine.Query{
		"page 2": {Text: "example lighthouse", Category: engine.Web, Page: 2},
		"images": {Text: "example lighthouse", Category: engine.Images},
	} {
		if got := s.startInfobox(t.Context(), q, searchOptions{})(); got != nil {
			t.Errorf("%s: box %+v", name, got)
		}
	}
	if reqs := c.requests(); len(reqs) != 0 {
		t.Errorf("Wikipedia was asked on a page that has no box: %v", reqs)
	}
	if got := s.startInfobox(t.Context(), engine.Query{Text: "example lighthouse"}, searchOptions{})(); got == nil || got.Title != "Example Lighthouse" {
		t.Errorf("page 1 of a web search: %+v", got)
	}
}

func TestSearchOneBoxAtMost(t *testing.T) {
	// The calculator and the converter come first; Wikipedia is not asked
	// when one of them answers.
	c := newWikiClient(t)
	s := wikiServer(t, c, false, nil)
	body := searchBody(t, s, "2+2", "")
	if strings.Count(body, `class="infobox"`) != 1 || !strings.Contains(body, "<h2>Calculator</h2>") {
		t.Errorf("calculation page:\n%s", body)
	}
	body = searchBody(t, s, "5 km to miles", "")
	if strings.Count(body, `class="infobox"`) != 1 || !strings.Contains(body, "<h2>Unit converter</h2>") {
		t.Errorf("conversion page:\n%s", body)
	}
	if reqs := c.requests(); len(reqs) != 0 {
		t.Errorf("Wikipedia was asked as well: %v", reqs)
	}
}

func TestSearchWikipediaNoArticle(t *testing.T) {
	c := newWikiClient(t)
	c.opensearch = []byte(`["zzqx",[],[],[]]`)
	s := wikiServer(t, c, false, nil)
	body := searchBody(t, s, "zzqx", "")
	if strings.Contains(body, `class="infobox"`) || !strings.Contains(body, `<article class="result">`) {
		t.Errorf("page:\n%s", body)
	}
	_, dis := enginetest.Fixture(t, "wikipedia", "summary_disambiguation_synthetic.json")
	c2 := newWikiClient(t)
	c2.summary = dis
	s = wikiServer(t, c2, false, nil)
	if body := searchBody(t, s, "example", ""); strings.Contains(body, `class="infobox"`) {
		t.Error("a disambiguation page got a box")
	}
}

// A slow or failed Wikipedia leaves the box out and nothing else.
func TestSearchWikipediaSlowOrFailedNeverFailsTheSearch(t *testing.T) {
	cases := map[string]func(*wikiClient){
		"error":       func(c *wikiClient) { c.fail = errors.New("connection reset") },
		"500":         func(c *wikiClient) { c.status = 500 },
		"429":         func(c *wikiClient) { c.status = 429 },
		"not JSON":    func(c *wikiClient) { c.opensearch = []byte("<html>blocked</html>") },
		"panic":       func(c *wikiClient) { c.boom = true },
		"never comes": func(c *wikiClient) { c.delay = time.Hour },
	}
	for name, mod := range cases {
		c := newWikiClient(t)
		mod(c)
		s := wikiServer(t, c, true, nil)
		w, err := ibox.NewWikipediaClient(ibox.WikipediaOptions{Client: c, Contact: testContact, Timeout: 150 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		s.wiki = w

		start := time.Now()
		body := searchBody(t, s, "example lighthouse", "")
		took := time.Since(start)
		if strings.Contains(body, `class="infobox"`) {
			t.Errorf("%s: a box from a failed lookup", name)
		}
		if !strings.Contains(body, `<article class="result">`) {
			t.Errorf("%s: the search lost its results", name)
		}
		if strings.Contains(strings.ToLower(body), "wikipedia") {
			t.Errorf("%s: the page mentions Wikipedia, as a notice would:\n%s", name, body)
		}
		if took > 3*time.Second {
			t.Errorf("%s: the page took %v with a 150 ms budget", name, took)
		}

		// The JSON answer is whole as well, and lists no engine for it.
		w2 := get(t, s.Handler(), "/search?format=json&q=example+lighthouse", nil)
		if w2.Code != http.StatusOK {
			t.Fatalf("%s: JSON status %d", name, w2.Code)
		}
		var out struct {
			Results             []json.RawMessage `json:"results"`
			Infoboxes           []json.RawMessage `json:"infoboxes"`
			UnresponsiveEngines [][]string        `json:"unresponsive_engines"`
		}
		if err := json.Unmarshal(w2.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(out.Results) != 2 || len(out.Infoboxes) != 0 || len(out.UnresponsiveEngines) != 0 {
			t.Errorf("%s: JSON: %d results, %d infoboxes, %d unresponsive engines", name, len(out.Results), len(out.Infoboxes), len(out.UnresponsiveEngines))
		}

		// Wikipedia is not an engine: it is not on /engines.
		eng := get(t, s.Handler(), "/engines", nil)
		if eng.Code != http.StatusOK || strings.Contains(strings.ToLower(eng.Body.String()), "wikipedia") {
			t.Errorf("%s: /engines: status %d, mentions Wikipedia: %v", name, eng.Code, strings.Contains(strings.ToLower(eng.Body.String()), "wikipedia"))
		}
	}
}

// The wait for the box is bounded by the lookup's budget, which starts
// with the search, not after it.
func TestSearchWikipediaWaitIsBounded(t *testing.T) {
	c := newWikiClient(t)
	c.delay = time.Hour
	s := wikiServer(t, c, false, nil)
	w, err := ibox.NewWikipediaClient(ibox.WikipediaOptions{Client: c, Contact: testContact, Timeout: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	s.wiki = w
	start := time.Now()
	wait := s.startInfobox(t.Context(), engine.Query{Text: "example lighthouse"}, searchOptions{})
	time.Sleep(150 * time.Millisecond) // the engines take this long
	if got := wait(); got != nil {
		t.Errorf("box %+v from a request that never answers", got)
	}
	if took := time.Since(start); took < 150*time.Millisecond || took > 2*time.Second {
		t.Errorf("waited %v: the 200 ms budget starts with the search", took)
	}
	// The function can be called again.
	if got := wait(); got != nil {
		t.Errorf("second call: box %+v", got)
	}
}

func TestSearchWikipediaDoesNotWaitWhenCallerGivesUp(t *testing.T) {
	c := newWikiClient(t)
	c.delay = time.Hour
	s := wikiServer(t, c, false, nil)
	ctx, cancel := context.WithCancel(t.Context())
	wait := s.startInfobox(ctx, engine.Query{Text: "example lighthouse"}, searchOptions{})
	cancel()
	done := make(chan *infobox, 1)
	go func() { done <- wait() }()
	select {
	case got := <-done:
		if got != nil {
			t.Errorf("box %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the wait outlived the request")
	}
}

func TestSearchWikipediaRateLimit(t *testing.T) {
	c := newWikiClient(t)
	// One lookup an hour, and the burst of netx.DefaultRateBurst on top.
	s := wikiServer(t, c, false, func(cfg *config.Config) { cfg.Outbound.Rate = "1/h" })
	boxes := 0
	for i := range netx.DefaultRateBurst + 3 {
		q := "topic " + strings.Repeat("x", i+1)
		if body := searchBody(t, s, q, ""); strings.Contains(body, `class="infobox"`) {
			boxes++
		}
	}
	if boxes != netx.DefaultRateBurst {
		t.Errorf("%d boxes from %d topics, want %d: outbound.rate bounds the lookups", boxes, netx.DefaultRateBurst+3, netx.DefaultRateBurst)
	}
	if n := len(c.requests()); n != 2*netx.DefaultRateBurst {
		t.Errorf("%d requests, want %d", n, 2*netx.DefaultRateBurst)
	}
	// A topic that is cached needs no token.
	if body := searchBody(t, s, "topic x", ""); !strings.Contains(body, `class="infobox"`) {
		t.Error("a cached topic lost its box when the limit was spent")
	}
}

func TestJSONWikipediaInfobox(t *testing.T) {
	s := wikiServer(t, newWikiClient(t), true, nil)
	w := get(t, s.Handler(), "/search?format=json&q=example+lighthouse", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		Infoboxes []map[string]any `json:"infoboxes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Infoboxes) != 1 {
		t.Fatalf("%d infoboxes, want 1: %s", len(out.Infoboxes), w.Body.String())
	}
	ib := out.Infoboxes[0]
	if ib["infobox"] != "Example Lighthouse" || ib["engine"] != "wikipedia" || ib["id"] != "https://en.wikipedia.org/wiki/Example_Lighthouse" {
		t.Errorf("infobox = %v", ib)
	}
	if c, _ := ib["content"].(string); !strings.HasPrefix(c, "Example Lighthouse is an invented article") {
		t.Errorf("content = %q", c)
	}
	urls, _ := ib["urls"].([]any)
	if len(urls) != 1 {
		t.Fatalf("urls = %v", ib["urls"])
	}
	if u, _ := urls[0].(map[string]any); u["title"] != "Wikipedia" || u["url"] != "https://en.wikipedia.org/wiki/Example_Lighthouse" {
		t.Errorf("urls[0] = %v", u)
	}
	if img, _ := ib["img_src"].(string); !strings.HasPrefix(img, "/img?u=") || strings.Contains(img, "wikimedia") {
		t.Errorf("img_src = %q, want the proxy's signed path", img)
	}
	for _, k := range []string{"attributes", "relatedTopics", "engines"} {
		if _, ok := ib[k].([]any); !ok {
			t.Errorf("%s = %v, want a list", k, ib[k])
		}
	}
}

func TestMakeInfoboxSignsThumbnail(t *testing.T) {
	s := newTestServer(t, nil)
	got := s.makeInfobox(&ibox.Box{Kind: ibox.Wikipedia, Title: "T", Summary: "s", Image: testThumbnail}, false)
	if !proxiedImage(got.Image) {
		t.Fatalf("Image = %q, want a signed /img path", got.Image)
	}
	if strings.Contains(got.Image, "wikimedia") {
		t.Errorf("Image holds the host in the clear: %q", got.Image)
	}
	if got := s.makeInfobox(&ibox.Box{Kind: ibox.Wikipedia, Title: "T", Summary: "s"}, false); got.Image != "" {
		t.Errorf("Image = %q for a box with none", got.Image)
	}
}

func TestWikipediaConfigErrorsStopTheServer(t *testing.T) {
	cfg := config.Defaults()
	cfg.Imgproxy.CacheDir = t.TempDir()
	cfg.Infobox.WikipediaContact = testContact
	cfg.Outbound.Proxy = "ftp://proxy.example"
	if _, err := newWikipedia(cfg, "test"); err == nil {
		t.Error("a bad proxy was accepted")
	}
	cfg.Outbound.Proxy = ""
	if w, err := newWikipedia(cfg, "test"); err != nil || w == nil {
		t.Errorf("newWikipedia = %v, %v", w, err)
	}
	cfg.Infobox.WikipediaContact = ""
	if w, err := newWikipedia(cfg, "test"); err != nil || w != nil {
		t.Errorf("with no contact: %v, %v; want nothing", w, err)
	}
}

func TestWikipediaWaitsForSearchSlot(t *testing.T) {
	// Busy server (no concurrent search slot free): neither HTML nor JSON asks Wikipedia.
	c := newWikiClient(t)
	s := wikiServer(t, c, true, func(cfg *config.Config) { cfg.Limits.Concurrent = 1 })
	s.limits.slotWait = 20 * time.Millisecond
	release, err := s.takeSlot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if w := get(t, s.Handler(), "/search?q=example+lighthouse", nil); w.Code != http.StatusServiceUnavailable {
		t.Errorf("busy HTML status %d, want 503", w.Code)
	}
	if w := get(t, s.Handler(), "/search?format=json&q=example+lighthouse", nil); w.Code != http.StatusServiceUnavailable {
		t.Errorf("busy JSON status %d, want 503", w.Code)
	}
	if reqs := c.requests(); len(reqs) != 0 {
		t.Errorf("Wikipedia asked while server was busy: %v", reqs)
	}
	release()

	// Populate the search cache without asking Wikipedia (via preferences
	// infobox=off), then occupy the concurrency slot: a cached search still
	// passes searchSlot and asks Wikipedia.
	if w := get(t, s.Handler(), "/search?q=example+lighthouse", func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: prefsCookie, Value: "v=1&infobox=off"})
	}); w.Code != http.StatusOK {
		t.Fatalf("cache fill status %d", w.Code)
	}
	if reqs := c.requests(); len(reqs) != 0 {
		t.Fatalf("Wikipedia asked with infobox=off: %v", reqs)
	}
	release, err = s.takeSlot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if body := searchBody(t, s, "example lighthouse", ""); !strings.Contains(body, "<h2>Example Lighthouse</h2>") {
		t.Error("cached search did not get its Wikipedia box")
	}
	if n := len(c.requests()); n != 2 {
		t.Errorf("cached search made %d Wikipedia requests, want 2", n)
	}

	// No engines enabled: neither HTML nor JSON asks Wikipedia.
	c2 := newWikiClient(t)
	s2 := wikiServer(t, c2, true, nil)
	useEngines(t, s2)
	if w := get(t, s2.Handler(), "/search?q=example+lighthouse", nil); w.Code != http.StatusBadGateway {
		t.Errorf("no-engines HTML status %d, want 502", w.Code)
	}
	if w := get(t, s2.Handler(), "/search?format=json&q=example+lighthouse", nil); w.Code != http.StatusBadGateway {
		t.Errorf("no-engines JSON status %d, want 502", w.Code)
	}
	if reqs := c2.requests(); len(reqs) != 0 {
		t.Errorf("Wikipedia asked with no engines enabled: %v", reqs)
	}

	// Every engine suspended (no engine left to ask): Wikipedia is not asked,
	// while the local calculator box still works for JSON.
	c3 := newWikiClient(t)
	s3 := wikiServer(t, c3, true, nil)
	s3.health.Record(1, []health.Report{{Engine: "bing", Outcome: engine.Captcha}})
	if w := get(t, s3.Handler(), "/search?q=example+lighthouse", nil); w.Code != http.StatusBadGateway {
		t.Errorf("suspended HTML status %d, want 502", w.Code)
	}
	if w := get(t, s3.Handler(), "/search?format=json&q=example+lighthouse", nil); w.Code != http.StatusOK {
		t.Errorf("suspended JSON status %d, want 200", w.Code)
	}
	if reqs := c3.requests(); len(reqs) != 0 {
		t.Errorf("Wikipedia asked with all engines suspended: %v", reqs)
	}
	var calc jsonResponse
	getJSON(t, s3.Handler(), "/search?format=json&q=2%2B2", &calc)
	if len(calc.Infoboxes) != 1 || calc.Infoboxes[0].Engine != "calculator" {
		t.Errorf("local calculator box missing when engines suspended: %+v", calc.Infoboxes)
	}
}
