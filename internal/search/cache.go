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
// makes identical searches in flight share one run. It is safe for
// concurrent use.
type Cache[V any] struct {
	ttl time.Duration
	max int
	now func() time.Time

	mu      sync.Mutex
	lru     *list.List // of *entry[V], most recent first
	entries map[Key]*list.Element
	flights map[Key]*flight[V]
}

type entry[V any] struct {
	key     Key
	val     V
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

// Len returns the number of values kept, expired ones included until
// they are next looked at.
func (c *Cache[V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lru.Len()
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
		c.lru.Remove(el)
		delete(c.entries, k)
		return v, false
	}
	c.lru.MoveToFront(el)
	return e.val, true
}

func (c *Cache[V]) put(k Key, v V) {
	if c.max <= 0 || c.ttl <= 0 {
		return
	}
	if el, ok := c.entries[k]; ok {
		e := el.Value.(*entry[V])
		e.val, e.expires = v, c.now().Add(c.ttl)
		c.lru.MoveToFront(el)
		return
	}
	c.entries[k] = c.lru.PushFront(&entry[V]{key: k, val: v, expires: c.now().Add(c.ttl)})
	for c.lru.Len() > c.max {
		old := c.lru.Back()
		c.lru.Remove(old)
		delete(c.entries, old.Value.(*entry[V]).key)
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
		c.mu.Lock()
		delete(c.flights, k)
		if keep {
			c.put(k, f.val)
		}
		c.mu.Unlock()
		close(f.done)
	}()
	f.val, keep = fn(ctx)
}
