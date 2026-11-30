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

// search-3: a sweep drops the values that have expired, though nobody asks
// for them, and gives their bytes back to the bound. The values that have
// not expired stay, in their order.
func TestCacheSweep(t *testing.T) {
	c := NewCache[string](10*time.Minute, 10)
	c.Bound(1000, func(v string) int { return len(v) })
	clk := &clock{t: time.Unix(1_800_000_000, 0)}
	c.now = clk.now
	ctx := context.Background()
	for _, k := range []Key{"a", "b", "c"} {
		c.Do(ctx, k, fixed("value of "+string(k)))
	}
	clk.add(6 * time.Minute)
	c.Do(ctx, "d", fixed("value of d"))
	c.Get("a") // asking for a value does not make it live longer
	if n := c.Sweep(); n != 0 || c.Len() != 4 {
		t.Fatalf("a sweep before any value expired dropped %d, %d are left", n, c.Len())
	}
	clk.add(4 * time.Minute)
	if c.Len() != 4 || c.Bytes() != 40 {
		t.Fatalf("before the sweep: %d values, %d bytes", c.Len(), c.Bytes())
	}
	if n := c.Sweep(); n != 3 || c.Len() != 1 || c.Bytes() != 10 {
		t.Errorf("the sweep dropped %d; %d values and %d bytes are left, want 3, 1 and 10", n, c.Len(), c.Bytes())
	}
	if v, ok := c.Get("d"); !ok || v != "value of d" {
		t.Errorf("d after the sweep: %q %v", v, ok)
	}
	if _, ok := c.Get("a"); ok {
		t.Error("a is still there after the sweep")
	}
	clk.add(6 * time.Minute)
	if n := c.Sweep(); n != 1 || c.Len() != 0 || c.Bytes() != 0 {
		t.Errorf("the last sweep dropped %d; %d values and %d bytes are left", n, c.Len(), c.Bytes())
	}
}

// The timer sweeps by itself, and stops when it is told to: stop waits for
// its goroutine, and calling it twice is harmless. A cache that keeps
// nothing starts no timer.
func TestCacheSweepTimer(t *testing.T) {
	c := NewCache[string](10*time.Minute, 10)
	clk := &clock{t: time.Unix(1_800_000_000, 0)}
	c.now = clk.now
	ctx := context.Background()
	c.Do(ctx, "a", fixed("one"))
	c.Do(ctx, "b", fixed("two"))
	stop := c.sweepEvery(2 * time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	if c.Len() != 2 {
		t.Fatalf("the timer dropped values that had not expired: %d are left", c.Len())
	}
	clk.add(10 * time.Minute)
	for deadline := time.Now().Add(5 * time.Second); c.Len() != 0; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the timer did not sweep: %d values are left", c.Len())
		}
	}
	stop()
	stop()
	// After stop nothing sweeps.
	c.Do(ctx, "c", fixed("three"))
	clk.add(10 * time.Minute)
	time.Sleep(20 * time.Millisecond)
	if c.Len() != 1 {
		t.Errorf("a sweep ran after stop: %d values are left", c.Len())
	}

	// The real one: once in every TTL, and never without values to keep.
	stop = NewCache[string](time.Hour, 10).StartSweep()
	stop()
	for _, off := range []*Cache[string]{NewCache[string](0, 10), NewCache[string](time.Hour, 0)} {
		off.StartSweep()() // returns at once: there is no goroutine to wait for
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

// A cache bounded by size drops the least recently used values, and counts
// what it keeps.
func TestCacheBoundBySize(t *testing.T) {
	c := NewCache[string](time.Hour, 100)
	c.Bound(10, func(v string) int { return len(v) })
	clk := &clock{t: time.Unix(1_800_000_000, 0)}
	c.now = clk.now
	ctx := context.Background()
	for _, k := range []Key{"a", "b", "c"} {
		c.Do(ctx, k, fixed("333"))
	}
	if c.Len() != 3 || c.Bytes() != 9 {
		t.Fatalf("three values of 3: Len %d, Bytes %d", c.Len(), c.Bytes())
	}
	c.Get("a") // a is now the most recent; b is the oldest
	c.Do(ctx, "d", fixed("55555"))
	if c.Len() != 2 || c.Bytes() != 8 {
		t.Errorf("after a value of 5: Len %d, Bytes %d, want 2 and 8", c.Len(), c.Bytes())
	}
	for k, want := range map[Key]bool{"a": true, "b": false, "c": false, "d": true} {
		if _, ok := c.Get(k); ok != want {
			t.Errorf("%s kept: %v, want %v", k, ok, want)
		}
	}

	// A value over the bound on its own is not kept, and pushes nothing out.
	if v, shared, _ := c.Do(ctx, "big", fixed("12345678901")); v != "12345678901" || shared {
		t.Errorf("a value over the bound: %q %v", v, shared)
	}
	if _, ok := c.Get("big"); ok || c.Len() != 2 || c.Bytes() != 8 {
		t.Errorf("after a value over the bound: Len %d, Bytes %d", c.Len(), c.Bytes())
	}
	// One of exactly the bound is kept alone.
	c.Do(ctx, "full", fixed("1234567890"))
	if _, ok := c.Get("full"); !ok || c.Len() != 1 || c.Bytes() != 10 {
		t.Errorf("after a value of the bound: Len %d, Bytes %d", c.Len(), c.Bytes())
	}

	// An expired value gives its bytes back when it is looked at, and a
	// new value for a key replaces the old one's count.
	clk.add(2 * time.Hour)
	if _, ok := c.Get("full"); ok || c.Bytes() != 0 || c.Len() != 0 {
		t.Errorf("after the TTL: Len %d, Bytes %d", c.Len(), c.Bytes())
	}
	c.Do(ctx, "k", fixed("55555"))
	clk.add(2 * time.Hour)
	c.Do(ctx, "k", fixed("22"))
	if c.Len() != 1 || c.Bytes() != 2 {
		t.Errorf("after a new value for a key: Len %d, Bytes %d", c.Len(), c.Bytes())
	}
}

// The count still bounds a cache that is bounded by size, and a bound of 0
// is none.
func TestCacheBoundBySizeAndCount(t *testing.T) {
	ctx := context.Background()
	c := NewCache[string](time.Hour, 2)
	c.Bound(1000, func(v string) int { return len(v) })
	for _, k := range []Key{"a", "b", "c"} {
		c.Do(ctx, k, fixed("x"))
	}
	if _, ok := c.Get("a"); ok || c.Len() != 2 || c.Bytes() != 2 {
		t.Errorf("the count: Len %d, Bytes %d", c.Len(), c.Bytes())
	}

	for _, off := range []func(*Cache[string]){
		func(c *Cache[string]) {},
		func(c *Cache[string]) { c.Bound(0, func(v string) int { return len(v) }) },
		func(c *Cache[string]) { c.Bound(-1, func(v string) int { return len(v) }) },
		func(c *Cache[string]) { c.Bound(5, nil) },
	} {
		c := NewCache[string](time.Hour, 10)
		off(c)
		for _, k := range []Key{"a", "b", "c"} {
			c.Do(ctx, k, fixed("a long value"))
		}
		if c.Len() != 3 || c.Bytes() != 0 {
			t.Errorf("no bound by size: Len %d, Bytes %d", c.Len(), c.Bytes())
		}
	}
}

// The searcher's cache counts a search by Results.MemSize.
func TestCacheBoundResults(t *testing.T) {
	page := &Results{Results: make([]engine.Result, 100)}
	size := page.MemSize()
	c := NewCache[*Results](time.Hour, 500)
	c.Bound(int64(3*size+size/2), (*Results).MemSize)
	ctx := context.Background()
	for _, k := range []Key{"a", "b", "c", "d", "e"} {
		c.Do(ctx, k, func(context.Context) (*Results, bool) { return page, true })
	}
	if c.Len() != 3 || c.Bytes() != int64(3*size) {
		t.Errorf("Len %d, Bytes %d, want 3 and %d", c.Len(), c.Bytes(), 3*size)
	}
}
