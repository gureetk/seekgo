// SPDX-License-Identifier: AGPL-3.0-or-later
package server

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/bing"
	"github.com/gureetk/seekgo/internal/engine/duckduckgo"
	"github.com/gureetk/seekgo/internal/netx"
	"github.com/gureetk/seekgo/internal/search"
)

// builtEngines are the engines this build has, by config name. Each
// engine milestone adds its line. An engine that the config names but
// that is not here is left out without an error.
var builtEngines = map[string]func() engine.Engine{
	bing.Name:       func() engine.Engine { return bing.New() },
	duckduckgo.Name: func() engine.Engine { return duckduckgo.New() },
}

// engineSet is the engines a server searches, with a netx client each.
type engineSet struct {
	registry *engine.Registry
	// order lists the enabled engines' IDs in search order.
	order   []string
	clients map[string]netx.Client
	closers []func()
}

func (es *engineSet) client(id string) netx.Client { return es.clients[id] }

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
// with a client in its configured mode and the [outbound] options.
func buildEngines(cfg *config.Config) (*engineSet, error) {
	es := &engineSet{registry: engine.NewRegistry(), clients: map[string]netx.Client{}}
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
		ec := cfg.Engines[id]
		mode := ec.Client
		if mode == "" {
			mode = cfg.Outbound.Client
		}
		c, closeFn, err := newClient(mode, ec.HTTP3, opts)
		if err != nil {
			es.close()
			return nil, fmt.Errorf("server: engine %s: %w", id, err)
		}
		if closeFn != nil {
			es.closers = append(es.closers, closeFn)
		}
		if err := es.registry.Register(build()); err != nil {
			es.close()
			return nil, fmt.Errorf("server: %w", err)
		}
		es.order = append(es.order, id)
		es.clients[id] = c
	}
	return es, nil
}

// newClient returns a client in mode, and a function that closes it or
// nil. The seekgo binary does not link the full mode yet (CI checks
// that): it comes with Brave, the engine that needs it. Until then an
// engine set to full is a startup error.
func newClient(mode string, _ bool, opts netx.Options) (netx.Client, func(), error) {
	switch mode {
	case netx.ModePlain:
		c, err := netx.NewPlain(opts)
		return c, nil, err
	case netx.ModeFull:
		return nil, nil, fmt.Errorf("client mode full is not in this build yet; use plain")
	}
	return nil, nil, fmt.Errorf("unknown client mode %q", mode)
}

// newSearcher returns the search core for the engines, from the config.
// The ranking is score for every value of search.ranking: M6 builds the
// other two.
func newSearcher(cfg *config.Config, es func() *engineSet, s *Server) *search.Searcher {
	weights := map[string]float64{}
	for id, e := range cfg.Engines {
		weights[id] = e.Weight
	}
	return &search.Searcher{
		FanOut: &search.FanOut{
			Timeout: cfg.Search.Timeout.Std(),
			Client:  func(id string) netx.Client { return es().client(id) },
		},
		Ranking:    search.Ranking{Weights: weights, Order: cfg.Search.Order},
		Cache:      search.NewCache[*search.Results](cfg.Search.CacheTTL.Std(), cfg.Search.CacheEntries),
		Log:        s.log,
		LogQueries: cfg.Server.LogQueries,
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

// runSearch asks the enabled engines that serve q's category, through
// the search core, and returns the engines it asked. An *errNoAnswer with
// no names means that no engine is enabled. Any other error means ctx
// ended first.
func (s *Server) runSearch(ctx context.Context, q engine.Query) (*search.Results, []engine.Engine, error) {
	engines := s.engines.registry.Select(q.CategoryOrWeb(), s.engines.order)
	if len(engines) == 0 {
		return nil, nil, &errNoAnswer{}
	}
	start := time.Now()
	res, shared, err := s.searcher.Search(ctx, engines, q)
	if err != nil {
		return nil, nil, err
	}
	s.logSearch(q, res, shared, time.Since(start))
	return res, engines, nil
}

// everyEngineFailed reports a search in which at least one engine was
// asked and none of those answered. Engines skipped for the page or the
// category were not asked.
func everyEngineFailed(res *search.Results) bool {
	asked := 0
	for _, run := range res.Engines {
		if run.Outcome != engine.Skipped {
			asked++
		}
	}
	return asked > 0 && len(res.Unresponsive) == asked
}

// liveSearch is the /search web search for the results page.
func (s *Server) liveSearch(ctx context.Context, q engine.Query) (webPage, error) {
	res, engines, err := s.runSearch(ctx, q)
	if err != nil {
		return webPage{}, err
	}
	page := webPage{Last: q.PageNumber()}
	for _, u := range res.Unresponsive {
		page.Unresponsive = append(page.Unresponsive, s.engineName(u.Engine))
	}
	if everyEngineFailed(res) {
		return webPage{}, &errNoAnswer{names: page.Unresponsive}
	}
	for _, r := range res.Results {
		page.Results = append(page.Results, webResult{URL: r.URL, Title: r.Title, Content: r.Snippet})
	}
	if len(page.Results) > 0 {
		page.Last = lastPage(engines, q)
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
	if e, ok := s.engines.registry.Get(id); ok {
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
// server.log_queries is on. A *url.Error gives only its cause, since its
// URL holds the query.
func (s *Server) errText(err error, text string) string {
	if s.cfg.Server.LogQueries {
		return err.Error()
	}
	msg := err.Error()
	var ue *url.Error
	if errors.As(err, &ue) {
		msg = strings.ReplaceAll(msg, ue.URL, "[url]")
	}
	return search.RedactQuery(msg, text)
}
