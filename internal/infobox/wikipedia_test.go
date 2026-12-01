// SPDX-License-Identifier: AGPL-3.0-or-later

package infobox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gureetk/seekgo/internal/engine/enginetest"
	"github.com/gureetk/seekgo/internal/netx"
)

// reply is one canned answer of the fake Wikipedia.
type reply struct {
	status int
	body   []byte
	// finalURL, if set, is the URL the response says it came from.
	finalURL string
	err      error
	// block makes the request wait until its context ends.
	block bool
}

// fakeWiki is a netx.Client that plays the opensearch and summary
// endpoints of one Wikipedia and keeps every request it gets.
type fakeWiki struct {
	opensearch reply
	summary    reply

	mu   sync.Mutex
	reqs []*netx.Request
}

func (f *fakeWiki) Mode() string { return netx.ModePlain }

func (f *fakeWiki) Do(ctx context.Context, r *netx.Request) (*netx.Response, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r)
	f.mu.Unlock()
	u, err := url.Parse(r.URL)
	if err != nil {
		return nil, err
	}
	rp := f.summary
	if u.Path == "/w/api.php" {
		rp = f.opensearch
	}
	if rp.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if rp.err != nil {
		return nil, rp.err
	}
	final := rp.finalURL
	if final == "" {
		final = r.URL
	}
	return &netx.Response{StatusCode: rp.status, URL: final, Body: rp.body}, nil
}

func (f *fakeWiki) requests() []*netx.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*netx.Request(nil), f.reqs...)
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	_, b := enginetest.Fixture(t, "wikipedia", name)
	return b
}

// syntheticWiki answers with the hand-made fixtures.
func syntheticWiki(t *testing.T) *fakeWiki {
	t.Helper()
	return &fakeWiki{
		opensearch: reply{status: 200, body: fixture(t, "opensearch_synthetic.json")},
		summary:    reply{status: 200, body: fixture(t, "summary_synthetic.json")},
	}
}

func newClient(t *testing.T, f *fakeWiki, mod func(*WikipediaOptions)) *WikipediaClient {
	t.Helper()
	o := WikipediaOptions{Client: f, Contact: "admin@example.org", Version: "1.2.3"}
	if mod != nil {
		mod(&o)
	}
	w, err := NewWikipediaClient(o)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestTopicLike(t *testing.T) {
	yes := []string{
		"lighthouse", "Eiffel Tower", "alan turing", "marie curie nobel prize", "St. Louis",
		"U.S.A", "H.P. Lovecraft", "c++", "C#", "iphone 15", "Zürich", "東京", "Ада Лавлейс",
		"o'brien", "rock & roll", "who is ada lovelace?", "  padded  ", "AT&T", "bach, johann sebastian",
	}
	for _, q := range yes {
		if !TopicLike(q) {
			t.Errorf("TopicLike(%q) = false, want true", q)
		}
	}
	no := []string{
		"", " ", "2+2", "2 + 2", "(3 + 4) * 5", "sqrt(16)", "12 km to miles", "100 f to c", "5 ft in cm",
		"one two three four five six",       // six words
		strings.Repeat("a", 31),             // a word of 31 characters
		strings.Repeat("abcd ", 17),         // more than 80 characters
		"1984", "42", "...", "!!", "+", "#", // no letter
		"https://example.com", "example.com", "www.example.com", "example.com/login", "node.js",
		"10.0.0.1 router", "192.168.1.1", "3.14 pi", "a..b",
		"user@example.org", "site:example.org", "intitle:cats", `"exact phrase"`, "cats -dogs/x",
		"a|b", "a;b", "a=b", "a<b", "a>b", "a\\b", "a%20b", "a~b", "a^b", "a*b", "a_b", "a[b]", "a{b}", "a`b", "a$b", "a@b",
		"a\x00b", "a\tb\x01", "\xff\xfe", "bad\x7fdel", "a​b", "a‮b",
	}
	for _, q := range no {
		if TopicLike(q) {
			t.Errorf("TopicLike(%q) = true, want false", q)
		}
	}
}

func TestTopicLikeNeverForLocalAnswers(t *testing.T) {
	// Whatever the calculator or the converter can answer must never be a
	// topic, and neither must what looks like either of them.
	for _, q := range []string{"2+2", "2^10", "sqrt(2)", "pi*2", "1 km to miles", "12 c in f", "3 gb to mb", "5 kg to lb"} {
		if Local(q) == nil {
			t.Fatalf("Local(%q) has no box: the case is wrong", q)
		}
		if TopicLike(q) {
			t.Errorf("TopicLike(%q) = true for a query that has a local answer", q)
		}
	}
}

func TestNewWikipediaClientErrors(t *testing.T) {
	f := &fakeWiki{}
	cases := []struct {
		name string
		o    WikipediaOptions
		want string
	}{
		{"no client", WikipediaOptions{Contact: "a@b.c"}, "no client"},
		{"no contact", WikipediaOptions{Client: f}, "no contact"},
		{"blank contact", WikipediaOptions{Client: f, Contact: "  \t "}, "no contact"},
		{"control in contact", WikipediaOptions{Client: f, Contact: "a@b.c\r\nX-Evil: 1"}, "control"},
		{"long contact", WikipediaOptions{Client: f, Contact: strings.Repeat("a", maxContactLen+1)}, "longer"},
		{"bad lang", WikipediaOptions{Client: f, Contact: "a@b.c", Lang: "en.evil.com/"}, "language"},
		{"upper lang", WikipediaOptions{Client: f, Contact: "a@b.c", Lang: "EN"}, "language"},
		{"long lang", WikipediaOptions{Client: f, Contact: "a@b.c", Lang: "engl"}, "language"},
	}
	for _, c := range cases {
		w, err := NewWikipediaClient(c.o)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one with %q", c.name, err, c.want)
		}
		if w != nil {
			t.Errorf("%s: got a client with an error", c.name)
		}
	}
}

func TestUserAgent(t *testing.T) {
	f := &fakeWiki{}
	for _, c := range []struct{ version, contact, want string }{
		{"1.2.3", "admin@example.org", "Seekgo/1.2.3 (admin@example.org)"},
		{"v0.1.0-dev+abc", " https://example.org/about ", "Seekgo/v0.1.0-dev+abc (https://example.org/about)"},
		{"", "a@b.c", "Seekgo/dev (a@b.c)"},
		{"1.0 (x)\n", "a@b.c", "Seekgo/1.0x (a@b.c)"},
	} {
		w, err := NewWikipediaClient(WikipediaOptions{Client: f, Contact: c.contact, Version: c.version})
		if err != nil {
			t.Fatal(err)
		}
		if got := w.UserAgent(); got != c.want {
			t.Errorf("UserAgent() = %q, want %q", got, c.want)
		}
	}
}

func TestDefaults(t *testing.T) {
	w := newClient(t, &fakeWiki{}, nil)
	if w.Timeout() != 1500*time.Millisecond {
		t.Errorf("Timeout() = %v, want 1.5 s", w.Timeout())
	}
	if WikipediaCacheTTL != 24*time.Hour || WikipediaCacheEntries <= 0 {
		t.Errorf("cache: ttl %v, entries %d", WikipediaCacheTTL, WikipediaCacheEntries)
	}
}

// wantSyntheticBox is the box that the hand-made fixtures give.
func wantSyntheticBox() *Box {
	return &Box{
		Kind:  Wikipedia,
		Title: "Example Lighthouse",
		Summary: "Example Lighthouse is an invented article that Seekgo's tests use in place of a real Wikipedia summary. " +
			"It says nothing about any real place. A summary of this kind is one or two short paragraphs of plain text.",
		URL:    "https://en.wikipedia.org/wiki/Example_Lighthouse",
		Image:  "https://upload.wikimedia.org/wikipedia/commons/thumb/0/00/Example_Lighthouse.jpg/320px-Example_Lighthouse.jpg",
		Source: "wikipedia",
	}
}

func TestLookup(t *testing.T) {
	f := syntheticWiki(t)
	w := newClient(t, f, nil)
	box, err := w.Lookup(context.Background(), "Example  Lighthouse")
	if err != nil {
		t.Fatal(err)
	}
	if want := wantSyntheticBox(); !reflect.DeepEqual(box, want) {
		t.Fatalf("box = %+v, want %+v", box, want)
	}

	reqs := f.requests()
	if len(reqs) != 2 {
		t.Fatalf("%d requests, want 2: the title, then the summary", len(reqs))
	}
	u0, _ := url.Parse(reqs[0].URL)
	if u0.Scheme != "https" || u0.Host != "en.wikipedia.org" || u0.Path != "/w/api.php" {
		t.Errorf("first request %s", reqs[0].URL)
	}
	wantQ := url.Values{"action": {"opensearch"}, "search": {"Example Lighthouse"}, "limit": {"1"}, "namespace": {"0"}, "format": {"json"}}
	if got := u0.Query(); got.Encode() != wantQ.Encode() {
		t.Errorf("opensearch query = %v, want %v", got, wantQ)
	}
	if reqs[1].URL != "https://en.wikipedia.org/api/rest_v1/page/summary/Example_Lighthouse" {
		t.Errorf("second request %s", reqs[1].URL)
	}
	for _, r := range reqs {
		if got := r.Header.Get("User-Agent"); got != "Seekgo/1.2.3 (admin@example.org)" {
			t.Errorf("User-Agent = %q", got)
		}
		if r.Method != "" && r.Method != http.MethodGet {
			t.Errorf("method = %q", r.Method)
		}
		if len(r.Cookies) != 0 || len(r.Body) != 0 {
			t.Errorf("request carries cookies or a body: %+v", r)
		}
	}
}

// goldenBox compares box with testdata/wikipedia/<name>. With -update it
// writes the file instead.
func goldenBox(t *testing.T, name string, box *Box) {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(box); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(enginetest.TestdataDir(t), "wikipedia", name)
	if fl := flag.Lookup("update"); fl != nil && fl.Value.String() == "true" {
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, buf.Bytes()) {
		t.Errorf("%s differs; run go test -update and review the diff\n got: %s\nwant: %s", name, buf.Bytes(), want)
	}
}

func TestLookupGolden(t *testing.T) {
	w := newClient(t, syntheticWiki(t), nil)
	box, err := w.Lookup(context.Background(), "example lighthouse")
	if err != nil {
		t.Fatal(err)
	}
	if box == nil {
		t.Fatal("no box")
	}
	goldenBox(t, "summary_synthetic.golden.json", box)
}

func TestLookupNoBox(t *testing.T) {
	synth := func() *fakeWiki { return syntheticWiki(t) }
	cases := []struct {
		name         string
		f            *fakeWiki
		query        string
		wantRequests int
	}{
		{"disambiguation page", &fakeWiki{
			opensearch: reply{status: 200, body: []byte(`["example",["Example"],[""],["https://en.wikipedia.org/wiki/Example"]]`)},
			summary:    reply{status: 200, body: fixture(t, "summary_disambiguation_synthetic.json")},
		}, "example", 2},
		{"no title matches", &fakeWiki{opensearch: reply{status: 200, body: []byte(`["zzqx",[],[],[]]`)}}, "zzqx", 1},
		{"article is missing", &fakeWiki{
			opensearch: reply{status: 200, body: fixture(t, "opensearch_synthetic.json")},
			summary:    reply{status: 404, body: []byte(`{"type":"https://mediawiki.org/wiki/HyperSwitch/errors/not_found","title":"Not found."}`)},
		}, "example lighthouse", 2},
		{"main page", &fakeWiki{
			opensearch: reply{status: 200, body: fixture(t, "opensearch_synthetic.json")},
			summary:    reply{status: 200, body: []byte(`{"type":"mainpage","title":"Main Page","extract":"Welcome."}`)},
		}, "example lighthouse", 2},
		{"empty extract", &fakeWiki{
			opensearch: reply{status: 200, body: fixture(t, "opensearch_synthetic.json")},
			summary:    reply{status: 200, body: []byte(`{"type":"standard","title":"Example Lighthouse","extract":" \n\t "}`)},
		}, "example lighthouse", 2},
		{"no title in the summary", &fakeWiki{
			opensearch: reply{status: 200, body: fixture(t, "opensearch_synthetic.json")},
			summary:    reply{status: 200, body: []byte(`{"type":"standard","extract":"Text."}`)},
		}, "example lighthouse", 2},
		{"title with a control character", &fakeWiki{opensearch: reply{status: 200, body: []byte(`["x",["Bad\u0000Title"],[""],[""]]`)}}, "example", 1},
		{"blank title", &fakeWiki{opensearch: reply{status: 200, body: []byte(`["x",["  "],[""],[""]]`)}}, "example", 1},
		{"title that is too long", &fakeWiki{opensearch: reply{status: 200, body: []byte(`["x",["` + strings.Repeat("a", maxTitleLen+1) + `"],[""],[""]]`)}}, "example", 1},
		// Not asked at all.
		{"calculation", synth(), "2+2", 0},
		{"conversion", synth(), "12 km to miles", 0},
		{"too many words", synth(), "this is a sentence of six words", 0},
		{"empty", synth(), "", 0},
		{"url", synth(), "https://example.com/a?b=c", 0},
	}
	for _, c := range cases {
		w := newClient(t, c.f, nil)
		box, err := w.Lookup(context.Background(), c.query)
		if box != nil || err != nil {
			t.Errorf("%s: Lookup = %+v, %v; want nothing", c.name, box, err)
		}
		if n := len(c.f.requests()); n != c.wantRequests {
			t.Errorf("%s: %d requests, want %d", c.name, n, c.wantRequests)
		}
	}
}

func TestLookupErrors(t *testing.T) {
	ok := func(t *testing.T) reply { return reply{status: 200, body: fixture(t, "opensearch_synthetic.json")} }
	cases := []struct {
		name string
		f    func(t *testing.T) *fakeWiki
	}{
		{"connection error", func(*testing.T) *fakeWiki { return &fakeWiki{opensearch: reply{err: errors.New("boom")}} }},
		{"opensearch 429", func(*testing.T) *fakeWiki { return &fakeWiki{opensearch: reply{status: 429}} }},
		{"opensearch 500", func(*testing.T) *fakeWiki { return &fakeWiki{opensearch: reply{status: 500}} }},
		{"opensearch not JSON", func(*testing.T) *fakeWiki {
			return &fakeWiki{opensearch: reply{status: 200, body: []byte("<html>blocked</html>")}}
		}},
		{"opensearch empty array", func(*testing.T) *fakeWiki { return &fakeWiki{opensearch: reply{status: 200, body: []byte(`[]`)}} }},
		{"opensearch titles not a list", func(*testing.T) *fakeWiki {
			return &fakeWiki{opensearch: reply{status: 200, body: []byte(`["x","y"]`)}}
		}},
		{"summary 500", func(t *testing.T) *fakeWiki { return &fakeWiki{opensearch: ok(t), summary: reply{status: 500}} }},
		{"summary 429", func(t *testing.T) *fakeWiki { return &fakeWiki{opensearch: ok(t), summary: reply{status: 429}} }},
		{"summary not JSON", func(t *testing.T) *fakeWiki {
			return &fakeWiki{opensearch: ok(t), summary: reply{status: 200, body: []byte("nope")}}
		}},
		{"summary connection error", func(t *testing.T) *fakeWiki {
			return &fakeWiki{opensearch: ok(t), summary: reply{err: errors.New("reset")}}
		}},
		{"redirected away", func(t *testing.T) *fakeWiki {
			return &fakeWiki{opensearch: reply{status: 200, body: fixture(t, "opensearch_synthetic.json"), finalURL: "https://evil.example/w/api.php"}}
		}},
	}
	for _, c := range cases {
		f := c.f(t)
		w := newClient(t, f, nil)
		box, err := w.Lookup(context.Background(), "example lighthouse")
		if err == nil || box != nil {
			t.Errorf("%s: Lookup = %+v, %v; want an error", c.name, box, err)
		}
		if err != nil && strings.Contains(err.Error(), "example lighthouse") {
			t.Errorf("%s: the error holds the search text: %v", c.name, err)
		}
	}
}

func TestLookupCache(t *testing.T) {
	f := syntheticWiki(t)
	now := time.Unix(1_000_000, 0)
	w := newClient(t, f, func(o *WikipediaOptions) { o.Now = func() time.Time { return now } })
	ctx := context.Background()
	first, err := w.Lookup(ctx, "example lighthouse")
	if err != nil || first == nil {
		t.Fatalf("first: %+v, %v", first, err)
	}
	for _, q := range []string{"example lighthouse", "EXAMPLE LIGHTHOUSE", "  Example \t Lighthouse "} {
		again, err := w.Lookup(ctx, q)
		if err != nil || again != first {
			t.Errorf("Lookup(%q) = %p, %v; want the cached box %p", q, again, err, first)
		}
	}
	if n := len(f.requests()); n != 2 {
		t.Errorf("%d requests, want 2: the rest come from the cache", n)
	}
}

func TestLookupCachesMissing(t *testing.T) {
	f := &fakeWiki{opensearch: reply{status: 200, body: []byte(`["zzqx",[],[],[]]`)}}
	w := newClient(t, f, nil)
	for range 3 {
		if box, err := w.Lookup(context.Background(), "zzqx"); box != nil || err != nil {
			t.Fatalf("Lookup = %+v, %v", box, err)
		}
	}
	if n := len(f.requests()); n != 1 {
		t.Errorf("%d requests, want 1: a missing article is cached too", n)
	}
}

func TestLookupCacheExpiresAndIsBounded(t *testing.T) {
	f := syntheticWiki(t)
	w := newClient(t, f, func(o *WikipediaOptions) { o.TTL = 20 * time.Millisecond; o.MaxEntries = 2 })
	ctx := context.Background()
	if _, err := w.Lookup(ctx, "example lighthouse"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	if _, err := w.Lookup(ctx, "example lighthouse"); err != nil {
		t.Fatal(err)
	}
	if n := len(f.requests()); n != 4 {
		t.Errorf("%d requests, want 4: the entry expired", n)
	}

	f2 := syntheticWiki(t)
	w2 := newClient(t, f2, func(o *WikipediaOptions) { o.MaxEntries = 2 })
	for _, q := range []string{"aaa", "bbb", "ccc", "ddd"} {
		if _, err := w2.Lookup(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if n := w2.cache.Len(); n > 2 {
		t.Errorf("cache holds %d entries, want at most 2", n)
	}
}

func TestLookupBackoff(t *testing.T) {
	f := &fakeWiki{opensearch: reply{status: 500}}
	var mu sync.Mutex
	now := time.Unix(1_000_000, 0)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	w := newClient(t, f, func(o *WikipediaOptions) { o.Now = clock; o.Backoff = time.Minute })
	ctx := context.Background()

	if _, err := w.Lookup(ctx, "alpha"); err == nil || errors.Is(err, ErrWikipediaSuspended) {
		t.Fatalf("first: err = %v, want the failure", err)
	}
	if n := len(f.requests()); n != 1 {
		t.Fatalf("%d requests after the first, want 1", n)
	}
	// While suspended, another topic is not even asked.
	if _, err := w.Lookup(ctx, "beta"); !errors.Is(err, ErrWikipediaSuspended) {
		t.Fatalf("second: err = %v, want ErrWikipediaSuspended", err)
	}
	if n := len(f.requests()); n != 1 {
		t.Fatalf("%d requests while suspended, want 1", n)
	}
	// A query that is no topic is not an error even then.
	if box, err := w.Lookup(ctx, "2+2"); box != nil || err != nil {
		t.Errorf("non-topic while suspended: %+v, %v", box, err)
	}
	// After the pause it asks again.
	mu.Lock()
	now = now.Add(time.Minute + time.Second)
	mu.Unlock()
	f.opensearch = reply{status: 200, body: []byte(`["gamma",[],[],[]]`)}
	if box, err := w.Lookup(ctx, "gamma"); box != nil || err != nil {
		t.Fatalf("after the pause: %+v, %v", box, err)
	}
	if n := len(f.requests()); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
}

func TestLookupSuspendedStillServesCache(t *testing.T) {
	f := syntheticWiki(t)
	now := time.Unix(1_000_000, 0)
	w := newClient(t, f, func(o *WikipediaOptions) { o.Now = func() time.Time { return now } })
	ctx := context.Background()
	if _, err := w.Lookup(ctx, "example lighthouse"); err != nil {
		t.Fatal(err)
	}
	f.opensearch = reply{status: 500}
	if _, err := w.Lookup(ctx, "other topic"); err == nil {
		t.Fatal("want an error")
	}
	if box, err := w.Lookup(ctx, "example lighthouse"); err != nil || box == nil {
		t.Errorf("cached answer while suspended: %+v, %v", box, err)
	}
}

func TestLookupTimeout(t *testing.T) {
	for _, stage := range []string{"opensearch", "summary"} {
		f := syntheticWiki(t)
		if stage == "opensearch" {
			f.opensearch = reply{block: true}
		} else {
			f.summary = reply{block: true}
		}
		w := newClient(t, f, func(o *WikipediaOptions) { o.Timeout = 80 * time.Millisecond })
		start := time.Now()
		box, err := w.Lookup(context.Background(), "example lighthouse")
		took := time.Since(start)
		if err == nil || box != nil {
			t.Errorf("%s: Lookup = %+v, %v; want a timeout", stage, box, err)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: err = %v, want a deadline error", stage, err)
		}
		if took < 60*time.Millisecond || took > 2*time.Second {
			t.Errorf("%s: took %v, want about 80 ms", stage, took)
		}
	}
}

func TestLookupTimeoutCoversBothRequests(t *testing.T) {
	// The budget is for the pair: a slow title leaves less for the summary.
	f := syntheticWiki(t)
	slow := &slowClient{Client: f, delay: 70 * time.Millisecond}
	w, err := NewWikipediaClient(WikipediaOptions{Client: slow, Contact: "a@b.c", Timeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if box, err := w.Lookup(context.Background(), "example lighthouse"); err == nil || box != nil {
		t.Errorf("Lookup = %+v, %v; want a timeout of the pair", box, err)
	}
}

// slowClient waits delay before every request, or until ctx ends.
type slowClient struct {
	netx.Client
	delay time.Duration
}

func (c *slowClient) Do(ctx context.Context, r *netx.Request) (*netx.Response, error) {
	select {
	case <-time.After(c.delay):
		return c.Client.Do(ctx, r)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestLookupCallerGivesUp(t *testing.T) {
	// A caller whose context ends gets its error at once, and the lookup
	// goes on for the cache.
	f := syntheticWiki(t)
	w := newClient(t, f, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := w.Lookup(ctx, "example lighthouse"); err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for w.cache.Len() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the lookup did not go on for the cache")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestLookupSharesRunningRequests(t *testing.T) {
	f := syntheticWiki(t)
	w := newClient(t, f, nil)
	var wg sync.WaitGroup
	boxes := make([]*Box, 16)
	for i := range boxes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := w.Lookup(context.Background(), "example lighthouse")
			if err != nil {
				t.Error(err)
			}
			boxes[i] = b
		}()
	}
	wg.Wait()
	for i, b := range boxes {
		if b == nil || b != boxes[0] {
			t.Errorf("caller %d got %p, want %p", i, b, boxes[0])
		}
	}
	if n := len(f.requests()); n != 2 {
		t.Errorf("%d requests for 16 callers, want 2", n)
	}
}

// Wikipedia's page summaries name their thumbnails on thumb.wikimedia.org,
// with a query. The box keeps the address as given.
func TestLookupThumbnailOnThumbHost(t *testing.T) {
	const want = "https://thumb.wikimedia.org/wikipedia/commons/thumb/e/e6/Red_Panda_%2824986761703%29.jpg/330px-Red_Panda_%2824986761703%29.jpg?utm_source=en.wikipedia.org&utm_campaign=api&utm_content=thumbnail"
	f := &fakeWiki{
		opensearch: reply{status: 200, body: fixture(t, "opensearch_synthetic.json")},
		summary:    reply{status: 200, body: fixture(t, "summary_thumb_host_synthetic.json")},
	}
	box, err := newClient(t, f, nil).Lookup(context.Background(), "red panda")
	if err != nil || box == nil {
		t.Fatalf("%+v, %v", box, err)
	}
	if box.Image != want || box.RefusedImageHost != "" {
		t.Errorf("Image %q, RefusedImageHost %q; want Image %q", box.Image, box.RefusedImageHost, want)
	}
}

func TestLookupThumbnailHosts(t *testing.T) {
	const base = `{"type":"standard","title":"Example Lighthouse","extract":"Text.","thumbnail":{"source":%q}}`
	// refused is the host the box names for the server's log when it
	// refuses a thumbnail: the host only, never the address.
	for _, c := range []struct{ src, want, refused string }{
		{"https://upload.wikimedia.org/a/b.jpg", "https://upload.wikimedia.org/a/b.jpg", ""},
		{"https://thumb.wikimedia.org/a/b.jpg/330px-b.jpg?utm_source=x&utm_content=thumbnail", "https://thumb.wikimedia.org/a/b.jpg/330px-b.jpg?utm_source=x&utm_content=thumbnail", ""},
		{"http://upload.wikimedia.org/a/b.jpg", "", "upload.wikimedia.org"},
		{"http://thumb.wikimedia.org/a/b.jpg", "", "thumb.wikimedia.org"},
		{"https://thumb.wikimedia.org:443/a/b.jpg", "", "thumb.wikimedia.org:443"},
		{"https://upload.wikimedia.org:8443/a/b.jpg", "", "upload.wikimedia.org:8443"},
		{"https://example.org/a.jpg", "", "example.org"},
		{"https://upload.wikimedia.org.evil.example/a.jpg", "", "upload.wikimedia.org.evil.example"},
		{"https://thumb.wikimedia.org.example/a.jpg", "", "thumb.wikimedia.org.example"},
		{"https://evil.example/upload.wikimedia.org/a.jpg", "", "evil.example"},
		{"https://user:pw@upload.wikimedia.org/a.jpg", "", "upload.wikimedia.org"},
		{"https://user@thumb.wikimedia.org/a.jpg", "", "thumb.wikimedia.org"},
		{"//upload.wikimedia.org/a.jpg", "", "upload.wikimedia.org"},
		{"data:image/png;base64,AAAA", "", ""},
		{"javascript:alert(1)", "", ""},
		{"", "", ""},
		{"https://upload.wikimedia.org/" + strings.Repeat("a", maxImageLen), "", "upload.wikimedia.org"},
	} {
		body := []byte(strings.Replace(base, "%q", jsonString(c.src), 1))
		f := &fakeWiki{
			opensearch: reply{status: 200, body: fixture(t, "opensearch_synthetic.json")},
			summary:    reply{status: 200, body: body},
		}
		box, err := newClient(t, f, nil).Lookup(context.Background(), "example lighthouse")
		if err != nil || box == nil {
			t.Fatalf("%q: %+v, %v", c.src, box, err)
		}
		if box.Image != c.want || box.RefusedImageHost != c.refused {
			t.Errorf("thumbnail %q gave Image %q, RefusedImageHost %q; want %q, %q",
				c.src, box.Image, box.RefusedImageHost, c.want, c.refused)
		}
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestLookupArticleURL(t *testing.T) {
	for _, c := range []struct{ page, want string }{
		{"https://en.wikipedia.org/wiki/Example_Lighthouse", "https://en.wikipedia.org/wiki/Example_Lighthouse"},
		{"https://en.wikipedia.org/wiki/Caf%C3%A9", "https://en.wikipedia.org/wiki/Caf%C3%A9"},
		{"", "https://en.wikipedia.org/wiki/Example_Lighthouse"},
		{"http://en.wikipedia.org/wiki/Example_Lighthouse", "https://en.wikipedia.org/wiki/Example_Lighthouse"},
		{"https://evil.example/wiki/Example_Lighthouse", "https://en.wikipedia.org/wiki/Example_Lighthouse"},
		{"https://en.wikipedia.org.evil.example/x", "https://en.wikipedia.org/wiki/Example_Lighthouse"},
		{"https://u@en.wikipedia.org/x", "https://en.wikipedia.org/wiki/Example_Lighthouse"},
		{"javascript:alert(1)", "https://en.wikipedia.org/wiki/Example_Lighthouse"},
	} {
		body := `{"type":"standard","title":"Example Lighthouse","extract":"Text.","content_urls":{"desktop":{"page":` + jsonString(c.page) + `}}}`
		f := &fakeWiki{
			opensearch: reply{status: 200, body: fixture(t, "opensearch_synthetic.json")},
			summary:    reply{status: 200, body: []byte(body)},
		}
		box, err := newClient(t, f, nil).Lookup(context.Background(), "example lighthouse")
		if err != nil || box == nil {
			t.Fatalf("%q: %+v, %v", c.page, box, err)
		}
		if box.URL != c.want {
			t.Errorf("page %q gave URL %q, want %q", c.page, box.URL, c.want)
		}
	}
}

func TestLookupTitleEscaping(t *testing.T) {
	// A title goes into the path as one segment: a slash, a question mark
	// or a hash in it cannot change the request.
	f := &fakeWiki{
		opensearch: reply{status: 200, body: []byte(`["x",["AC/DC? #1 100%"],[""],[""]]`)},
		summary:    reply{status: 404},
	}
	w := newClient(t, f, nil)
	if _, err := w.Lookup(context.Background(), "ac dc"); err != nil {
		t.Fatal(err)
	}
	reqs := f.requests()
	if len(reqs) != 2 {
		t.Fatalf("%d requests", len(reqs))
	}
	u, err := url.Parse(reqs[1].URL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "en.wikipedia.org" || u.RawQuery != "" || u.Fragment != "" {
		t.Errorf("summary request %s", reqs[1].URL)
	}
	if want := "/api/rest_v1/page/summary/AC%2FDC%3F_%231_100%25"; u.EscapedPath() != want {
		t.Errorf("path = %s, want %s", u.EscapedPath(), want)
	}
}

func TestLookupLanguage(t *testing.T) {
	f := &fakeWiki{
		opensearch: reply{status: 200, body: []byte(`["x",["Leuchtturm"],[""],[""]]`)},
		summary: reply{status: 200, body: []byte(`{"type":"standard","title":"Leuchtturm","extract":"Text.",` +
			`"content_urls":{"desktop":{"page":"https://de.wikipedia.org/wiki/Leuchtturm"}}}`)},
	}
	w := newClient(t, f, func(o *WikipediaOptions) { o.Lang = "de" })
	box, err := w.Lookup(context.Background(), "leuchtturm")
	if err != nil || box == nil {
		t.Fatalf("%+v, %v", box, err)
	}
	if box.URL != "https://de.wikipedia.org/wiki/Leuchtturm" {
		t.Errorf("URL = %q", box.URL)
	}
	for _, r := range f.requests() {
		if u, _ := url.Parse(r.URL); u.Host != "de.wikipedia.org" {
			t.Errorf("request to %s", r.URL)
		}
	}
}

func TestLookupSummaryText(t *testing.T) {
	// The summary is plain text: markup in it stays text, and the page's
	// template escapes it. Control characters and runs of white space go.
	body, _ := json.Marshal(map[string]any{
		"type": "standard", "title": "T\u0000itle\n", "extract": "  A <b>bold</b>\r\n claim\x00 &amp; more\t\tspace. ",
	})
	f := &fakeWiki{
		opensearch: reply{status: 200, body: fixture(t, "opensearch_synthetic.json")},
		summary:    reply{status: 200, body: body},
	}
	box, err := newClient(t, f, nil).Lookup(context.Background(), "example lighthouse")
	if err != nil || box == nil {
		t.Fatalf("%+v, %v", box, err)
	}
	if box.Title != "Title" {
		t.Errorf("Title = %q", box.Title)
	}
	if want := "A <b>bold</b> claim &amp; more space."; box.Summary != want {
		t.Errorf("Summary = %q, want %q", box.Summary, want)
	}
}

func TestTidySummary(t *testing.T) {
	sentence := func(n int) string { return strings.Repeat("a", n-1) + "." }
	long := strings.Join([]string{sentence(300), sentence(250), sentence(200)}, " ") // 752 characters
	cases := []struct {
		name, in, want string
	}{
		{"short", "Short text.", "Short text."},
		{"white space", " a \n b\t\tc ", "a b c"},
		{"control characters", "a\x00b\x1bc", "abc"},
		{"empty", "", ""},
		{"exactly 600", strings.Repeat("é", 600), strings.Repeat("é", 600)},
		{"cuts after a sentence", long, sentence(300) + " " + sentence(250)},
	}
	for _, c := range cases {
		got := tidySummary(c.in)
		if c.want != "" && got != c.want {
			t.Errorf("%s: tidySummary = %q, want %q", c.name, got, c.want)
		}
		if n := utf8.RuneCountInString(got); n > maxSummaryLen+1 {
			t.Errorf("%s: %d characters", c.name, n)
		}
		if !utf8.ValidString(got) {
			t.Errorf("%s: invalid UTF-8", c.name)
		}
	}

	// One long sentence is cut at a word, with an ellipsis.
	words := strings.TrimSpace(strings.Repeat("lorem ipsum ", 100))
	got := tidySummary(words)
	if !strings.HasSuffix(got, "ipsum…") && !strings.HasSuffix(got, "lorem…") {
		t.Errorf("long text ends %q, want a whole word and an ellipsis", got[len(got)-12:])
	}
	if n := utf8.RuneCountInString(got); n > maxSummaryLen {
		t.Errorf("%d characters, want at most %d", n, maxSummaryLen)
	}
	// With no space at all it is cut hard.
	hard := tidySummary(strings.Repeat("x", 1000))
	if utf8.RuneCountInString(hard) != maxSummaryLen+1 || !strings.HasSuffix(hard, "…") {
		t.Errorf("unbroken text: %d characters", utf8.RuneCountInString(hard))
	}
	// A cut keeps multi-byte characters whole.
	if g := tidySummary(strings.Repeat("日本 ", 400)); !utf8.ValidString(g) {
		t.Error("cut inside a character")
	}
}

func TestTidySummaryAbbreviation(t *testing.T) {
	// "Dr." is not a sentence end: the cut goes back to the real one.
	head := strings.Repeat("b", 249) + "."
	in := head + " " + strings.Repeat("word ", 40) + "Dr. " + strings.Repeat("word ", 60)
	if got := tidySummary(in); got != head {
		t.Errorf("tidySummary = %q, want the first sentence only", got)
	}
}

func FuzzTopicLike(f *testing.F) {
	for _, s := range []string{"lighthouse", "2+2", "example.com", "a b c d e f", "\x00", "日本語", "U.S.A", "12 km to miles"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !TopicLike(s) {
			return
		}
		// Whatever is let through is short, valid text without the
		// characters of a URL or an operator.
		if !utf8.ValidString(s) || utf8.RuneCountInString(strings.TrimSpace(s)) > MaxTopicLen {
			t.Fatalf("TopicLike(%q) let through a bad query", s)
		}
		if strings.ContainsAny(s, "/\\:@\"<>|;=%~^*_[]{}`$\x00") {
			t.Fatalf("TopicLike(%q) let through an operator character", s)
		}
		if Local(s) != nil {
			t.Fatalf("TopicLike(%q) is true for a query with a local answer", s)
		}
	})
}

func FuzzTidySummary(f *testing.F) {
	for _, s := range []string{"", "a. b. c.", strings.Repeat("x", 700), strings.Repeat("日 ", 400), "Dr. " + strings.Repeat("a ", 400)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := tidySummary(s)
		if !utf8.ValidString(got) && utf8.ValidString(s) {
			t.Fatalf("invalid UTF-8 from valid input %q", s)
		}
		if n := utf8.RuneCountInString(got); n > maxSummaryLen+1 {
			t.Fatalf("%d characters", n)
		}
		if strings.ContainsAny(got, "\x00\n\r\t") {
			t.Fatalf("control character left in %q", got)
		}
	})
}

// panicClient panics on every request.
type panicClient struct{}

func (panicClient) Do(context.Context, *netx.Request) (*netx.Response, error) {
	panic("boom: example lighthouse")
}
func (panicClient) Mode() string { return netx.ModePlain }

func TestLookupSurvivesAPanic(t *testing.T) {
	w, err := NewWikipediaClient(WikipediaOptions{Client: panicClient{}, Contact: "a@b.c"})
	if err != nil {
		t.Fatal(err)
	}
	box, err := w.Lookup(context.Background(), "example lighthouse")
	if box != nil || err == nil {
		t.Fatalf("Lookup = %+v, %v; want an error", box, err)
	}
	if strings.Contains(err.Error(), "example lighthouse") || strings.Contains(err.Error(), "boom") {
		t.Errorf("the panic's value reached the error: %v", err)
	}
}

func TestLookupAllow(t *testing.T) {
	f := syntheticWiki(t)
	var mu sync.Mutex
	asked, yes := 0, true
	w := newClient(t, f, func(o *WikipediaOptions) {
		o.Allow = func() bool {
			mu.Lock()
			defer mu.Unlock()
			asked++
			return yes
		}
	})
	ctx := context.Background()
	if _, err := w.Lookup(ctx, "example lighthouse"); err != nil {
		t.Fatal(err)
	}
	// A cached answer asks nobody.
	if _, err := w.Lookup(ctx, "Example Lighthouse"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if asked != 1 {
		t.Errorf("Allow asked %d times, want once: the second answer came from the cache", asked)
	}
	yes = false
	mu.Unlock()

	reqs := len(f.requests())
	if box, err := w.Lookup(ctx, "another topic"); box != nil || !errors.Is(err, ErrWikipediaLimited) {
		t.Fatalf("Lookup = %+v, %v; want ErrWikipediaLimited", box, err)
	}
	if n := len(f.requests()); n != reqs {
		t.Errorf("%d requests while held back, want %d", n, reqs)
	}
	// Being held back is no failure of Wikipedia: nothing is suspended, and
	// the next topic is asked as soon as the limit allows.
	mu.Lock()
	yes = true
	mu.Unlock()
	if box, err := w.Lookup(ctx, "third topic"); err != nil || box == nil {
		t.Errorf("after the limit: %+v, %v", box, err)
	}
}
