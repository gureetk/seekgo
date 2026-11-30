// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/netx"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// limitServer returns a server with these limits, on a fake clock.
func limitServer(t *testing.T, lc config.LimitsConfig, mutate func(*config.Config)) (*Server, *fakeClock) {
	t.Helper()
	s := newTestServer(t, func(c *config.Config) {
		c.Limits = lc
		if mutate != nil {
			mutate(c)
		}
	})
	clock := &fakeClock{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	l, err := newLimits(lc, clock.now)
	if err != nil {
		t.Fatal(err)
	}
	s.limits = l
	return s, clock
}

func from(peer string, xff ...string) func(*http.Request) {
	return func(r *http.Request) {
		r.RemoteAddr = peer
		for _, v := range xff {
			r.Header.Add("X-Forwarded-For", v)
		}
	}
}

func TestClientAddr(t *testing.T) {
	s := newTestServer(t, func(c *config.Config) {
		c.Server.TrustedProxies = []string{"10.0.0.1", "10.0.0.2", "fd00::/8"}
	})
	for _, tc := range []struct {
		name, peer string
		xff        []string
		want       string
	}{
		{"no proxy", "192.0.2.7:5555", nil, "192.0.2.7"},
		{"untrusted peer, spoofed header", "192.0.2.7:5555", []string{"1.2.3.4"}, "192.0.2.7"},
		{"trusted peer, no header", "10.0.0.1:80", nil, "10.0.0.1"},
		{"one proxy", "10.0.0.1:80", []string{"203.0.113.9"}, "203.0.113.9"},
		{"client spoofs a left entry", "10.0.0.1:80", []string{"6.6.6.6, 203.0.113.9"}, "203.0.113.9"},
		{"two proxies, right-most rule", "10.0.0.2:80", []string{"6.6.6.6, 203.0.113.9, 10.0.0.1"}, "203.0.113.9"},
		{"two headers", "10.0.0.2:80", []string{"6.6.6.6, 203.0.113.9", "10.0.0.1"}, "203.0.113.9"},
		{"every entry trusted", "10.0.0.2:80", []string{"10.0.0.1, 10.0.0.2"}, "10.0.0.1"},
		{"not an address ends the walk", "10.0.0.2:80", []string{"203.0.113.9, unknown, 10.0.0.1"}, "10.0.0.1"},
		{"not an address right away", "10.0.0.2:80", []string{"203.0.113.9, _hidden"}, "10.0.0.2"},
		{"address with a port", "10.0.0.1:80", []string{"203.0.113.9:4444"}, "203.0.113.9"},
		{"IPv6 address with a port", "10.0.0.1:80", []string{"[2001:db8::1]:4711"}, "2001:db8::1"},
		{"IPv6 address in brackets", "10.0.0.1:80", []string{"[2001:db8::1]"}, "2001:db8::1"},
		{"mapped IPv4 address with a port", "10.0.0.1:80", []string{"[::ffff:203.0.113.9]:4711"}, "203.0.113.9"},
		{"IPv6 address with a zone and a port", "10.0.0.1:80", []string{"[fe80::1%eth0]:4711"}, "fe80::1"},
		{"proxies with ports, right-most rule", "10.0.0.2:80", []string{"6.6.6.6:1, 203.0.113.9:4444, 10.0.0.1:443"}, "203.0.113.9"},
		{"a trusted IPv6 proxy with a port", "10.0.0.2:80", []string{"203.0.113.9, [fd00::5]:8443"}, "203.0.113.9"},
		{"IPv6 address with a port and no brackets is not an address", "10.0.0.1:80", []string{"2001:db8::1:4711x"}, "10.0.0.1"},
		{"a port that is not one", "10.0.0.1:80", []string{"203.0.113.9:port"}, "10.0.0.1"},
		{"a port out of range", "10.0.0.1:80", []string{"203.0.113.9:70000"}, "10.0.0.1"},
		{"a host name with a port", "10.0.0.1:80", []string{"example.com:80"}, "10.0.0.1"},
		{"empty brackets", "10.0.0.1:80", []string{"[]"}, "10.0.0.1"},
		{"brackets around an IPv4 address with a port", "10.0.0.1:80", []string{"[203.0.113.9]:80"}, "10.0.0.1"},
		{"empty entry", "10.0.0.1:80", []string{"203.0.113.9, "}, "10.0.0.1"},
		{"IPv6 proxy", "[fd00::5]:80", []string{"2001:db8::1"}, "2001:db8::1"},
		{"mapped IPv4 peer", "[::ffff:10.0.0.1]:80", []string{"203.0.113.9"}, "203.0.113.9"},
		{"mapped IPv4 entry", "10.0.0.1:80", []string{"::ffff:203.0.113.9"}, "203.0.113.9"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		from(tc.peer, tc.xff...)(r)
		if got := s.clientAddr(r).String(); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestSearchLimit(t *testing.T) {
	s, clock := limitServer(t, config.LimitsConfig{Search: "3/m", SearchBurst: 2, Images: "off"}, apiOn)
	h := s.Handler()
	peer := from("192.0.2.7:5555")
	for i := 0; i < 2; i++ {
		if w := get(t, h, "/search?q=x", peer); w.Code != http.StatusOK {
			t.Fatalf("search %d: status %d", i+1, w.Code)
		}
	}
	w := get(t, h, "/search?q=x", peer)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "20" {
		t.Fatalf("over the limit: status %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	body := w.Body.String()
	if !strings.Contains(body, `class="bar"`) || !strings.Contains(body, "Too many searches from your address. Try again in 20 seconds.") {
		t.Errorf("429 page:\n%s", body)
	}
	checkSecurityHeaders(t, w)
	// JSON gets the JSON error.
	jw := get(t, h, "/search?q=x&format=json", peer)
	var got jsonErrorBody
	if err := json.Unmarshal(jw.Body.Bytes(), &got); err != nil || jw.Code != http.StatusTooManyRequests || jw.Header().Get("Retry-After") != "20" || got.Error == "" {
		t.Errorf("JSON: status %d, %v, %+v", jw.Code, err, got)
	}
	// Another address is not limited.
	if w := get(t, h, "/search?q=x", from("192.0.2.8:5555")); w.Code != http.StatusOK {
		t.Errorf("another address: status %d", w.Code)
	}
	// A token comes back after 20 s.
	clock.add(19 * time.Second)
	if w := get(t, h, "/search?q=x", peer); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "1" {
		t.Errorf("after 19 s: status %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	clock.add(time.Second)
	if w := get(t, h, "/search?q=x", peer); w.Code != http.StatusOK {
		t.Errorf("after 20 s: status %d", w.Code)
	}
}

// A visitor that is not behind a trusted proxy cannot get more searches by
// sending X-Forwarded-For.
func TestSpoofedForwardedForIgnored(t *testing.T) {
	s, _ := limitServer(t, config.LimitsConfig{Search: "1/h", SearchBurst: 2, Images: "off"}, nil)
	h := s.Handler()
	codes := []int{}
	for _, xff := range []string{"1.1.1.1", "2.2.2.2", "3.3.3.3"} {
		codes = append(codes, get(t, h, "/search?q=x", from("192.0.2.7:5555", xff)).Code)
	}
	if codes[0] != 200 || codes[1] != 200 || codes[2] != http.StatusTooManyRequests {
		t.Errorf("statuses %v, want 200 200 429", codes)
	}
}

// Behind trusted proxies each client has its own bucket, and one that
// spoofs entries to the left of its proxy's shares the bucket of its real
// address.
func TestTrustedProxyBuckets(t *testing.T) {
	s, _ := limitServer(t, config.LimitsConfig{Search: "1/h", SearchBurst: 1, Images: "off"}, func(c *config.Config) {
		c.Server.TrustedProxies = []string{"10.0.0.1", "10.0.0.2"}
	})
	h := s.Handler()
	for _, tc := range []struct {
		xff  string
		code int
	}{
		{"203.0.113.9, 10.0.0.1", http.StatusOK},
		{"9.9.9.9, 203.0.113.9, 10.0.0.1", http.StatusTooManyRequests},
		{"203.0.113.10, 10.0.0.1", http.StatusOK},
		{"2001:db8:1:2::1, 10.0.0.1", http.StatusOK},
		{"2001:db8:1:2::ffff, 10.0.0.1", http.StatusTooManyRequests}, // the same /64
	} {
		if w := get(t, h, "/search?q=x", from("10.0.0.2:443", tc.xff)); w.Code != tc.code {
			t.Errorf("%s: status %d, want %d", tc.xff, w.Code, tc.code)
		}
	}
}

// The limit is checked before the API key is compared, so wrong keys
// cannot be tried faster than searches.
func TestLimitBeforeKey(t *testing.T) {
	s, _ := limitServer(t, config.LimitsConfig{Search: "1/h", SearchBurst: 2, Images: "off"}, func(c *config.Config) {
		c.API.Enabled = true
		c.API.Key = testKey
	})
	h := s.Handler()
	wrong := func(r *http.Request) { r.Header.Set("X-API-Key", "wrong-wrong-wrong-wrong") }
	codes := []int{}
	for i := 0; i < 3; i++ {
		codes = append(codes, get(t, h, "/search?q=x&format=json", wrong).Code)
	}
	if codes[0] != 401 || codes[1] != 401 || codes[2] != 429 {
		t.Errorf("statuses %v, want 401 401 429", codes)
	}
}

func TestImageLimit(t *testing.T) {
	s, _ := limitServer(t, config.LimitsConfig{Search: "off", Images: "1/h", ImagesBurst: 2}, nil)
	h := s.Handler()
	for i := 0; i < 2; i++ {
		if w := get(t, h, "/img?u=x&s=y", nil); w.Code == http.StatusTooManyRequests {
			t.Fatalf("image %d: 429 within the burst", i+1)
		}
	}
	w := get(t, h, "/img?u=x&s=y", nil)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" || w.Body.Len() != 0 {
		t.Errorf("status %d, Retry-After %q, body %q", w.Code, w.Header().Get("Retry-After"), w.Body.String())
	}
	// Searches have their own bucket.
	if w := get(t, h, "/search?q=x", nil); w.Code != http.StatusOK {
		t.Errorf("search after the image limit: status %d", w.Code)
	}
}

// blockingEngine holds every search for "slow" until release is closed.
type blockingEngine struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (e *blockingEngine) Info() engine.Info {
	return engine.Info{ID: "bing", Name: "Bing", Categories: []engine.Category{engine.Web}}
}

func (e *blockingEngine) Search(ctx context.Context, _ netx.Client, q engine.Query) ([]engine.Result, error) {
	if q.Text == "slow" {
		e.once.Do(func() { close(e.started) })
		select {
		case <-e.release:
		case <-ctx.Done():
		}
	}
	return results("https://a.example/"), nil
}

func TestConcurrentCap(t *testing.T) {
	s, _ := limitServer(t, config.LimitsConfig{Search: "off", Images: "off", Concurrent: 1}, apiOn)
	s.limits.slotWait = 50 * time.Millisecond
	e := &blockingEngine{started: make(chan struct{}), release: make(chan struct{})}
	useEngines(t, s, e)
	h := s.Handler()
	// A search that the cache will answer later.
	if w := get(t, h, "/search?q=cached", nil); w.Code != http.StatusOK {
		t.Fatalf("cached: status %d", w.Code)
	}
	done := make(chan int)
	go func() { done <- get(t, h, "/search?q=slow", nil).Code }()
	<-e.started

	start := time.Now()
	w := get(t, h, "/search?q=other", nil)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "1" {
		t.Errorf("no free place: status %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	if d := time.Since(start); d < 50*time.Millisecond {
		t.Errorf("gave up after %s, before the wait", d)
	}
	if !strings.Contains(w.Body.String(), "This server is busy") {
		t.Errorf("503 page:\n%s", w.Body.String())
	}
	var got jsonErrorBody
	if w := getJSON(t, h, "/search?q=other&format=json", &got); w.Code != http.StatusServiceUnavailable || got.Error == "" {
		t.Errorf("JSON: status %d, %+v", w.Code, got)
	}
	// An answer from the cache takes no place.
	if w := get(t, h, "/search?q=cached", nil); w.Code != http.StatusOK {
		t.Errorf("cached while busy: status %d", w.Code)
	}
	close(e.release)
	if code := <-done; code != http.StatusOK {
		t.Errorf("slow search: status %d", code)
	}
	// The place is free again.
	if w := get(t, h, "/search?q=other", nil); w.Code != http.StatusOK {
		t.Errorf("after the release: status %d", w.Code)
	}
}

// The slot wait in the shipped build is 2 s.
func TestSlotWaitDefault(t *testing.T) {
	l, err := newLimits(config.Defaults().Limits, nil)
	if err != nil || l.slotWait != 2*time.Second || l.slots == nil || l.search == nil || l.images == nil {
		t.Errorf("%+v, %v", l, err)
	}
	l, err = newLimits(config.LimitsConfig{Search: "off", Images: "0"}, nil)
	if err != nil || l.slots != nil || l.search != nil || l.images != nil {
		t.Errorf("off: %+v, %v", l, err)
	}
}

// TestForwardedWarning: one warning for each start, naming the peer only
// when it is a loopback or private address. No visitor's address is ever
// logged.
func TestForwardedWarning(t *testing.T) {
	for _, tc := range []struct {
		peer, host string
		named      bool
	}{
		{"203.0.113.7:5555", "203.0.113.7", false},
		{"127.0.0.1:5555", "127.0.0.1", true},
		{"192.168.1.20:5555", "192.168.1.20", true},
		{"[fd12::3]:5555", "fd12::3", true},
	} {
		var logs bytes.Buffer
		s, _ := limitServer(t, config.LimitsConfig{Search: "30/m", SearchBurst: 10, Images: "off"}, nil)
		s.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		h := s.Handler()
		for i := 0; i < 3; i++ {
			get(t, h, "/search?q=x", from(tc.peer, "198.51.100.4"))
		}
		get(t, h, "/healthz", from(tc.peer, "198.51.100.4"))
		out := logs.String()
		if n := strings.Count(out, "trusted_proxies"); n != 1 {
			t.Errorf("%s: %d warnings:\n%s", tc.peer, n, out)
		}
		if got := strings.Contains(out, "peer="+tc.host); got != tc.named {
			t.Errorf("%s: peer named %v, want %v:\n%s", tc.peer, got, tc.named, out)
		}
		if strings.Contains(out, "198.51.100.4") || (!tc.named && strings.Contains(out, tc.host)) {
			t.Errorf("%s: a visitor's address is in the log:\n%s", tc.peer, out)
		}
	}
	// A trusted proxy's header gives no warning.
	var logs bytes.Buffer
	s, _ := limitServer(t, config.LimitsConfig{Search: "off", Images: "off"}, func(c *config.Config) {
		c.Server.TrustedProxies = []string{"127.0.0.1"}
	})
	s.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	get(t, s.Handler(), "/search?q=x", from("127.0.0.1:5555", "198.51.100.4"))
	if out := logs.String(); strings.Contains(out, "trusted_proxies") || strings.Contains(out, "198.51.100.4") {
		t.Errorf("trusted proxy:\n%s", out)
	}
}

// A search refused by a limit asks no engine.
func TestLimitedSearchAsksNoEngine(t *testing.T) {
	s, _ := limitServer(t, config.LimitsConfig{Search: "1/h", SearchBurst: 1, Images: "off"}, nil)
	e := &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")}
	useEngines(t, s, e)
	get(t, s.Handler(), "/search?q=a", nil)
	get(t, s.Handler(), "/search?q=b", nil)
	if n := len(e.queries()); n != 1 {
		t.Errorf("the engine was asked %d times", n)
	}
	// With no token left, even a request the API would refuse gets 429.
	if w := get(t, s.Handler(), "/search?q=c&format=json", nil); w.Code != http.StatusTooManyRequests {
		t.Errorf("JSON with the API off and no tokens: status %d", w.Code)
	}
}
