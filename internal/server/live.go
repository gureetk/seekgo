// SPDX-License-Identifier: AGPL-3.0-or-later
package server

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/bing"
	"github.com/gureetk/seekgo/internal/engine/brave"
	"github.com/gureetk/seekgo/internal/engine/duckduckgo"
	"github.com/gureetk/seekgo/internal/engine/mojeek"
	"github.com/gureetk/seekgo/internal/engine/startpage"
	"github.com/gureetk/seekgo/internal/health"
	"github.com/gureetk/seekgo/internal/netx"
	"github.com/gureetk/seekgo/internal/search"
)

// builtEngines are the engines this build has, by config name. Each
// engine milestone adds its line. An engine that the config names but
// that is not here is left out without an error.
var builtEngines = map[string]func() engine.Engine{
	bing.Name:       func() engine.Engine { return bing.New() },
	brave.Name:      func() engine.Engine { return brave.New() },
	duckduckgo.Name: func() engine.Engine { return duckduckgo.New() },
	mojeek.Name:     func() engine.Engine { return mojeek.New() },
	startpage.Name:  func() engine.Engine { return startpage.New() },
}

// engineSet is the engines a server searches, with a netx client each.
// Built once in buildEngines and read-only afterwards.
type engineSet struct {
	byID map[string]engine.Engine
	// order lists the enabled engines' IDs in search order.
	order   []string
	clients map[string]netx.Client
	// caps are the engines' outbound rate caps (outbound.rate). An
	// engine with none is not capped.
	caps    map[string]*netx.RateCap
	closers []func()
}

// add stores e by its ID, refusing an empty or repeated ID.
func (es *engineSet) add(e engine.Engine) error {
	id := e.Info().ID
	if id == "" {
		return fmt.Errorf("engine: register: empty ID")
	}
	if _, ok := es.byID[id]; ok {
		return fmt.Errorf("engine: register: %q is already registered", id)
	}
	es.byID[id] = e
	return nil
}

// selectEngines returns the engines in byID named in ids that serve
// category c, in the order of ids. An ID that is unknown or listed twice
// is left out after its first use.
func selectEngines(byID map[string]engine.Engine, c engine.Category, ids []string) []engine.Engine {
	if c == "" {
		c = engine.Web
	}
	seen := map[string]bool{}
	var out []engine.Engine
	for _, id := range ids {
		e, ok := byID[id]
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		if slices.Contains(e.Info().Categories, c) {
			out = append(out, e)
		}
	}
	return out
}

func (es *engineSet) client(id string) netx.Client { return es.clients[id] }

// capReady reports whether the engine has a token for a search now.
func (es *engineSet) capReady(id string) bool {
	c, ok := es.caps[id]
	return !ok || c.Ready()
}

// takeToken takes a token for one request to the engine, if it has one.
func (es *engineSet) takeToken(id string) bool {
	c, ok := es.caps[id]
	return !ok || c.Take()
}

// warm starts the background work of every engine that has some (an
// engine.Warmer, such as Mojeek's handshake), each with its client, logging
// to log. close stops it. Only Serve calls this, so that tests never reach
// a live engine.
func (es *engineSet) warm(log *slog.Logger) {
	for _, id := range es.order {
		e, ok := es.byID[id]
		if !ok {
			continue
		}
		if w, ok := e.(engine.Warmer); ok {
			es.closers = append(es.closers, w.Warm(es.clients[id], log))
		}
	}
}

func (es *engineSet) close() {
	for _, c := range es.closers {
		c()
	}
	es.closers = nil
}

// engineOrder returns the enabled engines in search.order, then any other
// enabled engine in name order.
func engineOrder(cfg *config.Config) []string {
	var ids []string
	for _, id := range cfg.Search.Order {
		if cfg.Engines[id].Enabled && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	var rest []string
	for id, e := range cfg.Engines {
		if e.Enabled && !slices.Contains(ids, id) {
			rest = append(rest, id)
		}
	}
	sort.Strings(rest)
	return append(ids, rest...)
}

// buildEngines registers every enabled engine that this build has, each
// with its own plain client with the [outbound] options.
func buildEngines(cfg *config.Config) (*engineSet, error) {
	es := &engineSet{byID: map[string]engine.Engine{}, clients: map[string]netx.Client{}, caps: map[string]*netx.RateCap{}}
	n, per, err := config.ParseRate(cfg.Outbound.Rate)
	if err != nil {
		return nil, fmt.Errorf("server: outbound.rate: %w", err)
	}
	opts := netx.Options{
		UserAgent: cfg.Outbound.UserAgent,
		Proxy:     cfg.Outbound.Proxy,
		ForceIPv4: cfg.Outbound.ForceIPv4,
	}
	for _, id := range engineOrder(cfg) {
		build, ok := builtEngines[id]
		if !ok {
			continue
		}
		c, err := netx.NewPlain(opts)
		if err != nil {
			es.close()
			return nil, fmt.Errorf("server: engine %s: %w", id, err)
		}
		if err := es.add(build()); err != nil {
			es.close()
			return nil, fmt.Errorf("server: %w", err)
		}
		es.order = append(es.order, id)
		es.clients[id] = c
		es.caps[id] = netx.NewRateCap(n, per, netx.DefaultRateBurst, nil)
	}
	return es, nil
}

// newSearcher returns the search core for the engines, from the config.
// search.ranking picks how the merged results are ordered.
func newSearcher(cfg *config.Config, es func() *engineSet, s *Server) *search.Searcher {
	weights := map[string]float64{}
	for id, e := range cfg.Engines {
		weights[id] = e.Weight
	}
	cache := search.NewCache[*search.Results](cfg.Search.CacheTTL.Std(), cfg.Search.CacheEntries)
	cache.Bound(int64(cfg.Search.CacheMB)<<20, (*search.Results).MemSize)
	return &search.Searcher{
		FanOut: &search.FanOut{
			Timeout: cfg.Search.Timeout.Std(),
			Client:  func(id string) netx.Client { return es().client(id) },
			Take:    func(id string) bool { return es().takeToken(id) },
		},
		Ranking:    search.Ranking{Method: cfg.Search.Ranking, Weights: weights, Order: cfg.Search.Order},
		Cache:      cache,
		Log:        s.log,
		LogQueries: cfg.Server.LogQueries,
		Health:     s.health,
		SavePage:   s.savePage,
	}
}

// healthRules returns the [health] tables as the health layer's rules.
func healthRules(h config.HealthConfig) health.Rules {
	rule := func(r config.HealthRule) health.Rule {
		return health.Rule{After: r.After, First: r.First.Std(), Cap: r.Cap.Std()}
	}
	return health.Rules{
		Captcha:     rule(h.Captcha),
		Blocked:     rule(h.Blocked),
		RateLimited: rule(h.RateLimited),
		Timeout:     rule(h.Timeout),
		Parse:       rule(h.Parse),
	}
}

// errNoAnswer is a search in which every engine asked failed, or no
// engine is enabled.
type errNoAnswer struct {
	// names are the display names of the engines that failed.
	names []string
}

func (e *errNoAnswer) Error() string {
	if len(e.names) == 0 {
		return "no engine is enabled"
	}
	return "no answer from " + strings.Join(e.names, ", ")
}

// searchRun is one search as the server ran it.
type searchRun struct {
	res *search.Results
	// engines are the enabled engines that serve the category, in
	// search order, suspended ones included.
	engines []engine.Engine
	// leftOut are the engines left out before the fan-out, with the
	// reason. They belong to this request and are never cached.
	leftOut []search.Unresponsive
	// infobox waits for the infobox lookup started once the search had a
	// place, or returns a local box.
	infobox func() *infobox
}

// unresponsive lists the engines left out and those that gave no
// answer, in search order.
func (r *searchRun) unresponsive(order []string) []search.Unresponsive {
	out := append(append([]search.Unresponsive(nil), r.leftOut...), r.res.Unresponsive...)
	place := func(id string) int {
		if i := slices.Index(order, id); i >= 0 {
			return i
		}
		return len(order)
	}
	slices.SortStableFunc(out, func(a, b search.Unresponsive) int { return place(a.Engine) - place(b.Engine) })
	return out
}

// everyEngineFailed reports a search in which at least one engine was
// asked or left out, and none answered. Engines skipped for the page or
// the category do not count.
func (r *searchRun) everyEngineFailed() bool {
	asked := len(r.leftOut)
	for _, run := range r.res.Engines {
		if run.Outcome != engine.Skipped {
			asked++
		}
	}
	return asked > 0 && len(r.res.Unresponsive)+len(r.leftOut) == asked
}

// runSearch asks the enabled engines that serve q's category, through
// the search core. A suspended engine that would serve q, or one with no
// token under outbound.rate, is left out before the fan-out, so the
// others' results are still cached. The fan-out takes the tokens, so a
// search answered from the cache or shared with another takes none. An
// *errNoAnswer with no names means that no engine is enabled, and errBusy
// that no place under limits.concurrent came free in time. Any other
// error means ctx ended first. An engine that opts leaves out is not
// asked, and is not named among the unresponsive.
func (s *Server) runSearch(ctx context.Context, q engine.Query, opts searchOptions) (*searchRun, error) {
	engines := chooseEngines(selectEngines(s.engines.byID, q.CategoryOrWeb(), s.engines.order), opts.only)
	if len(engines) == 0 {
		return nil, &errNoAnswer{}
	}
	run := &searchRun{engines: engines}
	asked := make([]engine.Engine, 0, len(engines))
	ids := make([]string, 0, len(engines))
	for _, e := range engines {
		info := safeInfo(e)
		if info.Serves(q) {
			if _, ok := s.health.Suspended(info.ID); ok {
				run.leftOut = append(run.leftOut, search.Unresponsive{Engine: info.ID, Reason: engine.Suspended})
				continue
			}
			if !s.engines.capReady(info.ID) {
				run.leftOut = append(run.leftOut, search.Unresponsive{Engine: info.ID, Reason: engine.RateCapped})
				continue
			}
		}
		asked = append(asked, e)
		ids = append(ids, info.ID)
	}
	if len(asked) == 0 {
		run.res = &search.Results{Query: q}
		if box := s.localInfobox(q, opts); box != nil {
			run.infobox = func() *infobox { return box }
		}
		return run, nil
	}
	release, err := s.searchSlot(ctx, ids, q)
	if err != nil {
		return nil, err
	}
	defer release()
	run.infobox = s.startInfobox(ctx, q, opts)
	start := time.Now()
	res, shared, err := s.searcher.Search(ctx, asked, q)
	if err != nil {
		return nil, err
	}
	run.res = res
	s.logSearch(q, res, shared, time.Since(start))
	return run, nil
}

// searchSlot takes a place under limits.concurrent for a search of the
// engines with these IDs, unless the cache holds its answer: a search
// answered from the cache asks no engine and does not count.
func (s *Server) searchSlot(ctx context.Context, ids []string, q engine.Query) (func(), error) {
	if c := s.searcher.Cache; c != nil {
		if _, ok := c.Get(search.KeyFor(q, ids)); ok {
			return func() {}, nil
		}
	}
	return s.takeSlot(ctx)
}

// liveSearch is the /search search for the results and images pages. An
// image result's thumbnail is signed for the image proxy here; one the
// proxy would not fetch is left without, and the page drops it.
func (s *Server) liveSearch(ctx context.Context, q engine.Query, opts searchOptions) (webPage, error) {
	run, err := s.runSearch(ctx, q, opts)
	if err != nil {
		return webPage{}, err
	}
	page := webPage{Last: q.PageNumber()}
	for _, u := range run.unresponsive(s.engines.order) {
		page.Unresponsive = append(page.Unresponsive, s.engineName(u.Engine))
	}
	if run.everyEngineFailed() {
		return webPage{}, &errNoAnswer{names: page.Unresponsive}
	}
	engines := map[string]bool{}
	for _, r := range run.res.Results {
		wr := webResult{URL: r.URL, Title: r.Title, Content: r.Snippet}
		if q.IsImages() {
			if opts.directImages {
				wr.Thumbnail = r.ThumbnailURL
			} else if signed, err := s.img.Sign(r.ThumbnailURL); err == nil {
				wr.Thumbnail = signed
			}
		}
		page.Results = append(page.Results, wr)
		for _, id := range r.Engines() {
			engines[id] = true
		}
	}
	page.Engines = len(engines)
	if len(page.Results) > 0 {
		page.Last = lastPage(run.engines, q)
	}
	if run.infobox != nil {
		page.Infobox = run.infobox()
	}
	return page, nil
}

// lastPage returns the last page, up to maxPage, that one of engines
// serves for q's category.
func lastPage(engines []engine.Engine, q engine.Query) int {
	last := 1
	for _, e := range engines {
		info := safeInfo(e)
		for p := last + 1; p <= maxPage; p++ {
			next := q
			next.Page = p
			if !info.Serves(next) {
				break
			}
			last = p
		}
	}
	return last
}

// engineName returns an engine's display name, or its ID.
func (s *Server) engineName(id string) string {
	if e, ok := s.engines.byID[id]; ok {
		if n := safeInfo(e).Name; n != "" {
			return n
		}
	}
	return id
}

// safeInfo returns e.Info(), or an empty Info if it panics.
func safeInfo(e engine.Engine) (info engine.Info) {
	defer func() { _ = recover() }()
	return e.Info()
}

// logSearch logs each engine's outcome and latency. The search text is
// logged only with server.log_queries, and cut out of error messages
// otherwise.
func (s *Server) logSearch(q engine.Query, res *search.Results, shared bool, took time.Duration) {
	if s.cfg.Server.LogQueries {
		s.log.Info("search", "q", q.Text, "page", q.PageNumber(), "results", len(res.Results), "shared", shared, "took", took.Round(time.Millisecond))
	} else {
		s.log.Debug("search", "page", q.PageNumber(), "results", len(res.Results), "shared", shared, "took", took.Round(time.Millisecond))
	}
	if shared {
		return
	}
	for _, run := range res.Engines {
		attrs := []any{"engine", run.Engine, "outcome", string(run.Outcome), "count", run.Count, "took", run.Took.Round(time.Millisecond)}
		if !run.Outcome.Unresponsive() {
			s.log.Debug("engine", attrs...)
			continue
		}
		if run.Err != nil {
			attrs = append(attrs, "err", s.errText(run.Err, q.Text))
		}
		s.log.Warn("engine", attrs...)
	}
}

// errText is err's message, without the search text unless
// server.log_queries is on. A *url.Error then has "[url]" in the place of
// its URL, which holds the query (search.RedactError).
func (s *Server) errText(err error, text string) string {
	if s.cfg.Server.LogQueries {
		return err.Error()
	}
	return search.RedactError(err, text)
}
