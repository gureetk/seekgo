// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
	"github.com/gureetk/seekgo/internal/netx"
)

func TestSearcherMergesAndCaches(t *testing.T) {
	bing := enginetest.New(t, "bing", enginetest.Results("https://www.rust-lang.org/", "https://doc.rust-lang.org/book/"))
	brave := enginetest.New(t, "brave", enginetest.Results("https://doc.rust-lang.org/book/?utm_source=brave", "https://en.wikipedia.org/wiki/Rust"))
	ddg := enginetest.New(t, "duckduckgo", enginetest.NoResults())
	s := &Searcher{
		FanOut:  fanOut(t, 2*time.Second),
		Ranking: Ranking{Weights: map[string]float64{"duckduckgo": 0.5}, Order: []string{"brave", "bing", "duckduckgo"}},
		Cache:   NewCache[*Results](10*time.Minute, 500),
	}
	engines := []engine.Engine{brave, bing, ddg}
	res, shared, err := s.Search(context.Background(), engines, q)
	if err != nil || shared {
		t.Fatalf("first search: shared %v, %v", shared, err)
	}
	want := "https://doc.rust-lang.org/book/ https://www.rust-lang.org/ https://en.wikipedia.org/wiki/Rust"
	if urls(res.Results) != want {
		t.Errorf("results:\n got  %s\n want %s", urls(res.Results), want)
	}
	if len(res.Unresponsive) != 0 || len(res.Engines) != 3 || res.Engines[2].Outcome != engine.NoResults || res.Engines[0].Count != 2 {
		t.Errorf("unresponsive %v, engines %+v", res.Unresponsive, res.Engines)
	}

	again, shared, err := s.Search(context.Background(), engines, q)
	if err != nil || !shared || again != res {
		t.Errorf("second search: shared %v, same %v, %v", shared, again == res, err)
	}
	if bing.Calls.Load() != 1 || brave.Calls.Load() != 1 {
		t.Errorf("the second search reached the engines: bing %d, brave %d", bing.Calls.Load(), brave.Calls.Load())
	}
	// Another page or engine set is another search.
	s.Search(context.Background(), engines[:2], q)
	if bing.Calls.Load() != 2 {
		t.Errorf("a different engine set came from the cache")
	}
}

func TestSearcherDoesNotCacheFailures(t *testing.T) {
	ok := enginetest.New(t, "ok", enginetest.Results("https://a.example/"))
	limited := enginetest.New(t, "limited", enginetest.Status(http.StatusTooManyRequests))
	s := &Searcher{FanOut: fanOut(t, 2*time.Second), Cache: NewCache[*Results](time.Hour, 10)}
	engines := []engine.Engine{ok, limited}
	res, _, _ := s.Search(context.Background(), engines, q)
	if len(res.Results) != 1 || len(res.Unresponsive) != 1 || res.Unresponsive[0] != (Unresponsive{"limited", engine.RateLimited}) {
		t.Fatalf("%+v", res)
	}
	s.Search(context.Background(), engines, q)
	if ok.Calls.Load() != 2 || s.Cache.Len() != 0 {
		t.Errorf("a search with an unresponsive engine was cached: %d calls, %d kept", ok.Calls.Load(), s.Cache.Len())
	}
}

// warmingUp is an engine that is not ready yet, as Mojeek before its
// first token.
type warmingUp struct{ calls atomic.Int64 }

func (*warmingUp) Info() engine.Info {
	return engine.Info{ID: "warm", Name: "Warm", Categories: []engine.Category{engine.Web}}
}

func (w *warmingUp) Search(context.Context, netx.Client, engine.Query) ([]engine.Result, error) {
	w.calls.Add(1)
	return nil, fmt.Errorf("warm: no token yet: %w", engine.ErrNotReady)
}

// An engine that is warming up is listed as such, and the search is not
// cached, so the next one asks it again.
func TestSearcherDoesNotCacheWarmUp(t *testing.T) {
	ok := enginetest.New(t, "ok", enginetest.Results("https://a.example/"))
	warm := &warmingUp{}
	s := &Searcher{FanOut: fanOut(t, 2*time.Second), Cache: NewCache[*Results](time.Hour, 10)}
	engines := []engine.Engine{ok, warm}
	res, _, _ := s.Search(context.Background(), engines, q)
	if len(res.Results) != 1 || len(res.Unresponsive) != 1 || res.Unresponsive[0] != (Unresponsive{"warm", engine.NotReady}) {
		t.Fatalf("%+v", res)
	}
	s.Search(context.Background(), engines, q)
	if warm.calls.Load() != 2 || s.Cache.Len() != 0 {
		t.Errorf("a search with an engine warming up was cached: %d calls, %d kept", warm.calls.Load(), s.Cache.Len())
	}
}

func TestSearcherSharesIdenticalSearches(t *testing.T) {
	slow := enginetest.New(t, "slow", enginetest.Slow(300*time.Millisecond, enginetest.Results("https://a.example/")))
	s := &Searcher{FanOut: fanOut(t, 2*time.Second), Cache: NewCache[*Results](time.Hour, 10)}
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if res, _, err := s.Search(context.Background(), []engine.Engine{slow}, q); err != nil || len(res.Results) != 1 {
				t.Errorf("%v %+v", err, res)
			}
		}()
	}
	wg.Wait()
	if slow.Calls.Load() != 1 {
		t.Errorf("5 identical searches made %d upstream requests", slow.Calls.Load())
	}
}

func TestSearcherFirstCallerDisconnects(t *testing.T) {
	slow := enginetest.New(t, "slow", enginetest.Slow(300*time.Millisecond, enginetest.Results("https://a.example/")))
	s := &Searcher{FanOut: fanOut(t, 2*time.Second), Cache: NewCache[*Results](time.Hour, 10)}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, _, err := s.Search(ctx, []engine.Engine{slow}, q); err == nil {
		t.Fatal("the caller who left got results")
	}
	// The upstream request kept going and its answer was cached.
	res, shared, err := s.Search(context.Background(), []engine.Engine{slow}, q)
	if err != nil || !shared || len(res.Results) != 1 || slow.Calls.Load() != 1 {
		t.Errorf("shared %v, %d results, %d calls, %v", shared, len(res.Results), slow.Calls.Load(), err)
	}
}

func TestSearcherWithoutCache(t *testing.T) {
	e := enginetest.New(t, "e", enginetest.Results("https://a.example/"))
	s := &Searcher{FanOut: fanOut(t, 2*time.Second)}
	for range 2 {
		if res, shared, err := s.Search(context.Background(), []engine.Engine{e}, q); err != nil || shared || len(res.Results) != 1 {
			t.Errorf("%v %v %+v", err, shared, res)
		}
	}
	if e.Calls.Load() != 2 {
		t.Errorf("%d calls", e.Calls.Load())
	}
}
