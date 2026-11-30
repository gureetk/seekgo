// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"container/list"
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
)

// Cache defaults, as in the config.
const (
	DefaultCacheTTL     = 10 * time.Minute
	DefaultCacheEntries = 500
)

// Key identifies a search for the cache: the query, category, page,
// safe-search, language, region and engine set.
type Key string

// KeyFor returns the cache key of q asked of the engines with these IDs,
// in this order.
func KeyFor(q engine.Query, engineIDs []string) Key {
	parts := []string{
		q.Text, string(q.CategoryOrWeb()), strconv.Itoa(q.PageNumber()), strconv.Itoa(q.SafeSearch),
		q.Language, q.Region, strings.Join(engineIDs, ","),
	}
	for i, p := range parts {
		parts[i] = strconv.Quote(p) // so no field can run into the next
	}
	return Key(strings.Join(parts, " "))
}

// Cache is a bounded in-memory LRU of searches with a TTL, which also
// makes identical searches in flight share one run. It is bounded by the
// number of values, and by their size as well after Bound. It is safe for
// concurrent use.
type Cache[V any] struct {
	ttl time.Duration
	max int
	now func() time.Time
	// maxBytes and size are Bound's: the most the values may take
	// together, and one value's size. They are set before the cache is
	// used and not changed.
	maxBytes int64
	size     func(V) int

	mu      sync.Mutex
	lru     *list.List // of *entry[V], most recent first
	entries map[Key]*list.Element
	flights map[Key]*flight[V]
	bytes   int64 // the sizes of the values kept, when size is set
}

type entry[V any] struct {
	key     Key
	val     V
	size    int64
	expires time.Time
}

type flight[V any] struct {
	done chan struct{}
	val  V
}

// NewCache returns a cache that keeps up to max values for ttl each. A
// max or ttl of 0 keeps nothing, but searches in flight are still shared.
func NewCache[V any](ttl time.Duration, max int) *Cache[V] {
	return &Cache[V]{
		ttl: ttl, max: max, now: time.Now,
		lru:     list.New(),
		entries: map[Key]*list.Element{},
		flights: map[Key]*flight[V]{},
	}
}

// Bound bounds the cache by size as well as by number: the values kept
// take at most maxBytes together, by size's count of each, and the least
// recently used go first. A value that is larger than maxBytes on its own
// is not kept. A maxBytes of 0 or less means no bound by size. Call it
// before the cache is used.
func (c *Cache[V]) Bound(maxBytes int64, size func(V) int) {
	if maxBytes <= 0 || size == nil {
		c.maxBytes, c.size = 0, nil
		return
	}
	c.maxBytes, c.size = maxBytes, size
}

// Len returns the number of values kept, expired ones included until
// they are next looked at or swept.
func (c *Cache[V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lru.Len()
}

// Bytes returns the size of the values kept, as Bound's size counts them.
// It is 0 for a cache that is not bounded by size.
func (c *Cache[V]) Bytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes
}

// Get returns the value kept for k, if it has not expired.
func (c *Cache[V]) Get(k Key) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.get(k)
}

func (c *Cache[V]) get(k Key) (v V, ok bool) {
	el, ok := c.entries[k]
	if !ok {
		return v, false
	}
	e := el.Value.(*entry[V])
	if !c.now().Before(e.expires) {
		c.remove(el)
		return v, false
	}
	c.lru.MoveToFront(el)
	return e.val, true
}

// minSweep is the shortest time between two sweeps of StartSweep.
const minSweep = time.Second

// Sweep drops the values that have expired and returns how many they
// were. Get and Do drop an expired value only when it is asked for, so
// without a sweep an idle cache keeps values that nobody can get.
func (c *Cache[V]) Sweep() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	now, n := c.now(), 0
	for el := c.lru.Back(); el != nil; {
		prev := el.Prev()
		if !now.Before(el.Value.(*entry[V]).expires) {
			c.remove(el)
			n++
		}
		el = prev
	}
	return n
}

// StartSweep sweeps the cache once in every TTL, and not more often than
// once in minSweep, from a timer. The function it returns stops the timer
// and waits for a sweep that is running; the server calls it at shutdown.
// A cache that keeps nothing gets no timer.
func (c *Cache[V]) StartSweep() (stop func()) {
	if c.max <= 0 || c.ttl <= 0 {
		return func() {}
	}
	return c.sweepEvery(max(c.ttl, minSweep))
}

func (c *Cache[V]) sweepEvery(d time.Duration) (stop func()) {
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(d)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				c.Sweep()
			case <-quit:
				return
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(quit) })
		<-done
	}
}

// remove drops one value. c.mu must be held.
func (c *Cache[V]) remove(el *list.Element) {
	e := c.lru.Remove(el).(*entry[V])
	delete(c.entries, e.key)
	c.bytes -= e.size
}

// put keeps v for k, of the size that Bound's size gave for it (0 without
// one), and drops the least recently used values until the cache is
// within its bounds again. c.mu must be held.
func (c *Cache[V]) put(k Key, v V, size int64) {
	if c.max <= 0 || c.ttl <= 0 {
		return
	}
	if el, ok := c.entries[k]; ok {
		c.remove(el)
	}
	if c.maxBytes > 0 && size > c.maxBytes {
		return
	}
	c.entries[k] = c.lru.PushFront(&entry[V]{key: k, val: v, size: size, expires: c.now().Add(c.ttl)})
	c.bytes += size
	for c.lru.Len() > c.max || c.maxBytes > 0 && c.bytes > c.maxBytes {
		c.remove(c.lru.Back())
	}
}

// Do returns the value kept for k, or runs fn to get it. Callers that ask
// for k while fn runs wait for that same run instead of starting their
// own. fn runs on a context that is not cancelled when the callers go
// away, so a search keeps going for the others, and for the cache, after
// the first caller disconnects; it keeps the values of ctx and should
// bound itself (the fan-out has its own deadline). The value is kept
// when fn says it is worth keeping.
//
// shared reports that the value came from the cache or from another
// caller's run. A caller whose ctx ends first gets ctx's error.
func (c *Cache[V]) Do(ctx context.Context, k Key, fn func(context.Context) (v V, keep bool)) (v V, shared bool, err error) {
	c.mu.Lock()
	if v, ok := c.get(k); ok {
		c.mu.Unlock()
		return v, true, nil
	}
	f, running := c.flights[k]
	if !running {
		f = &flight[V]{done: make(chan struct{})}
		c.flights[k] = f
		go c.run(context.WithoutCancel(ctx), k, f, fn)
	}
	c.mu.Unlock()

	select {
	case <-f.done:
		return f.val, running, nil
	case <-ctx.Done():
		return v, false, ctx.Err()
	}
}

func (c *Cache[V]) run(ctx context.Context, k Key, f *flight[V], fn func(context.Context) (V, bool)) {
	var keep bool
	defer func() {
		// The value is sized outside the lock: it is a walk over a
		// whole page of results.
		var size int64
		if keep && c.size != nil {
			size = int64(c.size(f.val))
		}
		c.mu.Lock()
		delete(c.flights, k)
		if keep {
			c.put(k, f.val, size)
		}
		c.mu.Unlock()
		close(f.done)
	}()
	f.val, keep = fn(ctx)
}
