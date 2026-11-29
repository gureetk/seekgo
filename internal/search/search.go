// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"context"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
)

// Searcher runs a whole search: the fan-out, then Merge, through the
// cache. It is safe for concurrent use.
type Searcher struct {
	FanOut  *FanOut
	Ranking Ranking
	// Cache keeps finished searches and shares those in flight. Nil
	// means neither.
	Cache *Cache[*Results]
}

// Results is a finished search. Callers may share one Results through the
// cache, so none may change it.
type Results struct {
	Query engine.Query
	// Results is the merged, ranked list.
	Results []engine.Result
	// Unresponsive lists the engines that gave no answer, with the
	// reason, in the engines' order.
	Unresponsive []Unresponsive
	// Engines has one entry for each engine asked, in order.
	Engines []EngineRun
}

// EngineRun is how one engine did in a search.
type EngineRun struct {
	Engine  string
	Outcome engine.Outcome
	// Count is the number of results the engine returned.
	Count int
	Err   error
	Took  time.Duration
}

// Search asks engines for q and returns the merged results. shared
// reports that they came from the cache or from an identical search in
// flight. err is set only when ctx ends before the results are ready.
//
// A search is kept in the cache only when every engine answered, with
// results or without, so that a timeout or a block is not repeated from
// the cache.
func (s *Searcher) Search(ctx context.Context, engines []engine.Engine, q engine.Query) (res *Results, shared bool, err error) {
	run := func(ctx context.Context) (*Results, bool) {
		r := s.run(ctx, engines, q)
		return r, len(r.Unresponsive) == 0
	}
	if s.Cache == nil {
		r, _ := run(ctx)
		return r, false, nil
	}
	ids := make([]string, len(engines))
	for i, e := range engines {
		ids[i] = e.Info().ID
	}
	return s.Cache.Do(ctx, KeyFor(q, ids), run)
}

func (s *Searcher) run(ctx context.Context, engines []engine.Engine, q engine.Query) *Results {
	f := s.FanOut
	if f == nil {
		f = &FanOut{}
	}
	resp := f.Search(ctx, engines, q)
	r := &Results{
		Query:        q,
		Results:      Merge(resp.Runs, s.Ranking),
		Unresponsive: resp.Unresponsive(),
		Engines:      make([]EngineRun, len(resp.Runs)),
	}
	for i, run := range resp.Runs {
		r.Engines[i] = EngineRun{Engine: run.Engine, Outcome: run.Outcome, Count: len(run.Results), Err: run.Err, Took: run.Took}
	}
	return r
}
