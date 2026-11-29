// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
)

// clock is a fake time source.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func fixed(v string) func(context.Context) (string, bool) {
	return func(context.Context) (string, bool) { return v, true }
}

func TestCacheTTL(t *testing.T) {
	c := NewCache[string](10*time.Minute, 10)
	clk := &clock{t: time.Unix(1_800_000_000, 0)}
	c.now = clk.now
	ctx := context.Background()
	if v, shared, _ := c.Do(ctx, "k", fixed("one")); v != "one" || shared {
		t.Fatalf("first: %q %v", v, shared)
	}
	clk.add(9 * time.Minute)
	if v, shared, _ := c.Do(ctx, "k", fixed("two")); v != "one" || !shared {
		t.Errorf("within the TTL: %q %v", v, shared)
	}
	clk.add(time.Minute)
	if v, shared, _ := c.Do(ctx, "k", fixed("three")); v != "three" || shared {
		t.Errorf("after the TTL: %q %v", v, shared)
	}
}

func TestCacheLRU(t *testing.T) {
	c := NewCache[string](time.Hour, 3)
	ctx := context.Background()
	for _, k := range []Key{"a", "b", "c"} {
		c.Do(ctx, k, fixed(string(k)))
	}
	c.Get("a") // a is now the most recent; b is the oldest
	c.Do(ctx, "d", fixed("d"))
	if c.Len() != 3 {
		t.Errorf("Len() = %d", c.Len())
	}
	if _, ok := c.Get("b"); ok {
		t.Error("b was kept; it was the least recently used")
	}
	for _, k := range []Key{"a", "c", "d"} {
		if _, ok := c.Get(k); !ok {
			t.Errorf("%s was dropped", k)
		}
	}
}

func TestCacheOffAndNotKept(t *testing.T) {
	ctx := context.Background()
	for _, c := range []*Cache[string]{NewCache[string](0, 10), NewCache[string](time.Hour, 0)} {
		c.Do(ctx, "k", fixed("v"))
		if c.Len() != 0 {
			t.Errorf("a cache with ttl %s and max %d kept a value", c.ttl, c.max)
		}
	}
	c := NewCache[string](time.Hour, 10)
	c.Do(ctx, "k", func(context.Context) (string, bool) { return "partial", false })
	if _, ok := c.Get("k"); ok {
		t.Error("kept a value that fn said not to keep")
	}
}

func TestCacheSharesInFlight(t *testing.T) {
	c := NewCache[string](time.Hour, 10)
	var calls atomic.Int32
	release := make(chan struct{})
	fn := func(context.Context) (string, bool) {
		calls.Add(1)
		<-release
		return "v", true
	}
	const n = 8
	var wg sync.WaitGroup
	var sharedCount atomic.Int32
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, shared, err := c.Do(context.Background(), "k", fn)
			if v != "v" || err != nil {
				t.Errorf("%q %v", v, err)
			}
			if shared {
				sharedCount.Add(1)
			}
		}()
	}
	time.Sleep(50 * time.Millisecond) // let them all ask
	close(release)
	wg.Wait()
	if calls.Load() != 1 || sharedCount.Load() != n-1 {
		t.Errorf("fn ran %d times, %d callers shared", calls.Load(), sharedCount.Load())
	}
}

func TestCacheKeepsRunningAfterTheCallerLeaves(t *testing.T) {
	c := NewCache[string](time.Hour, 10)
	release := make(chan struct{})
	finished := make(chan struct{})
	fn := func(ctx context.Context) (string, bool) {
		<-release
		defer close(finished)
		if ctx.Err() != nil {
			return "cancelled", false
		}
		return "done", true
	}
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, _, err := c.Do(ctx, "k", fn); errc <- err }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Errorf("the caller who left got %v", err)
	}
	close(release)
	<-finished
	if v, ok := c.Get("k"); !ok || v != "done" {
		t.Errorf("after the caller left: %q %v", v, ok)
	}
}

func TestKeyFor(t *testing.T) {
	base := engine.Query{Text: "rust", Page: 1, SafeSearch: 1, Language: "en", Region: "GB"}
	ids := []string{"brave", "bing"}
	k := KeyFor(base, ids)
	if KeyFor(engine.Query{Text: "rust", Category: engine.Web, SafeSearch: 1, Language: "en", Region: "GB"}, ids) != k {
		t.Error("an empty category and page 0 should read as web and page 1")
	}
	for name, other := range map[string]Key{
		"text":     KeyFor(engine.Query{Text: "rusty", Page: 1, SafeSearch: 1, Language: "en", Region: "GB"}, ids),
		"category": KeyFor(engine.Query{Text: "rust", Category: engine.Images, SafeSearch: 1, Language: "en", Region: "GB"}, ids),
		"page":     KeyFor(engine.Query{Text: "rust", Page: 2, SafeSearch: 1, Language: "en", Region: "GB"}, ids),
		"safe":     KeyFor(engine.Query{Text: "rust", SafeSearch: 2, Language: "en", Region: "GB"}, ids),
		"language": KeyFor(engine.Query{Text: "rust", SafeSearch: 1, Language: "de", Region: "GB"}, ids),
		"region":   KeyFor(engine.Query{Text: "rust", SafeSearch: 1, Language: "en"}, ids),
		"engines":  KeyFor(base, []string{"brave"}),
		"order":    KeyFor(base, []string{"bing", "brave"}),
		"run-in":   KeyFor(engine.Query{Text: "rust\" \"web", SafeSearch: 1, Language: "en", Region: "GB"}, ids),
	} {
		if other == k {
			t.Errorf("a different %s gives the same key", name)
		}
	}
}
