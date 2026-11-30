// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/health"
)

// Searcher runs a whole search: the fan-out, then Merge, through the
// cache. It is safe for concurrent use.
type Searcher struct {
	FanOut  *FanOut
	Ranking Ranking
	// Cache keeps finished searches and shares those in flight. Nil
	// means neither.
	Cache *Cache[*Results]
	// Log receives a panic in a search. Nil means slog.Default().
	Log *slog.Logger
	// LogQueries lets the search text into the log (server.log_queries).
	// Otherwise it is cut out of what is logged.
	LogQueries bool
	// Health, when set, gets each engine's outcome once for each real
	// fan-out: never for an answer from the cache or from a shared run,
	// nor for a skipped engine or a search that the caller cancelled.
	Health *health.Tracker
	// SavePage, when set, gets the page of each ParseError from a real
	// fan-out (search.save_failed_pages) and returns the saved file's
	// name, or "" when it saved none.
	SavePage func(engineID string, page []byte) string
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
//
// A panic in the search is recovered and logged, and gives a result that
// lists every engine as failed and is not kept. The cache runs each search
// in its own goroutine, where an unrecovered panic would stop the server.
func (s *Searcher) Search(ctx context.Context, engines []engine.Engine, q engine.Query) (res *Results, shared bool, err error) {
	ids := engineIDs(engines)
	run := func(ctx context.Context) (r *Results, keep bool) {
		defer func() {
			if p := recover(); p != nil {
				msg := fmt.Sprint(p)
				if !s.LogQueries {
					msg = RedactQuery(msg, q.Text)
				}
				s.log().Error("search panic", "engines", strings.Join(ids, ","), "panic", msg, "stack", string(debug.Stack()))
				r, keep = failed(q, ids, fmt.Errorf("search: panic: %s", msg)), false
			}
		}()
		r = s.run(ctx, engines, q)
		s.report(ctx, q, r)
		return r, len(r.Unresponsive) == 0
	}
	if s.Cache == nil {
		r, _ := run(ctx)
		return r, false, nil
	}
	return s.Cache.Do(ctx, KeyFor(q, ids), run)
}

func (s *Searcher) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// engineIDs returns the engines' IDs. An engine whose Info panics is
// called "#<n>", its 1-based place in engines; the search itself then
// panics and is recovered.
func engineIDs(engines []engine.Engine) []string {
	ids := make([]string, len(engines))
	for i, e := range engines {
		ids[i] = "#" + strconv.Itoa(i+1)
		func() {
			defer func() { _ = recover() }()
			ids[i] = e.Info().ID
		}()
	}
	return ids
}

// failed is the result of a search that panicked: every engine failed
// with err.
func failed(q engine.Query, ids []string, err error) *Results {
	r := &Results{Query: q, Engines: make([]EngineRun, len(ids))}
	for i, id := range ids {
		r.Engines[i] = EngineRun{Engine: id, Outcome: engine.Failed, Err: err}
		r.Unresponsive = append(r.Unresponsive, Unresponsive{Engine: id, Reason: engine.Failed})
	}
	return r
}

// report gives Health each engine's outcome of one real fan-out, and
// SavePage the page of each ParseError. A search that the caller
// cancelled counts neither way. Under the cache the fan-out's context is
// never cancelled, so this holds only without one.
func (s *Searcher) report(ctx context.Context, q engine.Query, r *Results) {
	if (s.Health == nil && s.SavePage == nil) || errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	for _, run := range r.Engines {
		if errors.Is(run.Err, context.Canceled) {
			return
		}
	}
	reports := make([]health.Report, 0, len(r.Engines))
	for _, run := range r.Engines {
		if run.Outcome == engine.Skipped {
			continue
		}
		rep := health.Report{Engine: run.Engine, Outcome: run.Outcome, Took: run.Took}
		if run.Err != nil {
			rep.Error = RedactError(run.Err, q.Text)
		}
		if se := (*engine.StatusError)(nil); errors.As(run.Err, &se) {
			rep.StatusCode = se.StatusCode
		}
		var pe *engine.ParseError
		if s.SavePage != nil && errors.As(run.Err, &pe) {
			rep.SavedPage = s.SavePage(run.Engine, pe.Body)
		}
		reports = append(reports, rep)
	}
	if s.Health != nil {
		s.Health.Record(q.PageNumber(), reports)
	}
}

// RedactError returns err's message without the search text. A
// *url.Error gives "[url]" in place of its URL, which holds the query,
// and RedactQuery cuts the text from the rest.
func RedactError(err error, text string) string {
	msg := err.Error()
	var ue *url.Error
	if errors.As(err, &ue) && ue.URL != "" {
		msg = strings.ReplaceAll(msg, ue.URL, "[url]")
	}
	return RedactQuery(msg, text)
}

// RedactQuery replaces the search text in msg, as typed and as escaped in
// a URL's query or path, with "[query]". Error messages can hold a request
// URL, and the search text is not logged unless server.log_queries is on.
//
// Every spelling is looked for in one pass over msg, so that no "[query]"
// is searched again, and a match that is part of a longer word stays: the
// search text "e" does not cut every e out of "engine".
func RedactQuery(msg, text string) string {
	if strings.TrimSpace(text) == "" {
		return msg
	}
	// The longest first: one spelling can be the start of another.
	forms := []string{text, url.QueryEscape(text), url.PathEscape(text), strings.ReplaceAll(url.QueryEscape(text), "+", "%20")}
	slices.SortFunc(forms, func(a, b string) int {
		if d := len(b) - len(a); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	forms = slices.Compact(forms)
	var b strings.Builder
	for i := 0; i < len(msg); {
		n := 0
		for _, f := range forms {
			if strings.HasPrefix(msg[i:], f) && !insideWord(msg, i, i+len(f)) {
				n = len(f)
				break
			}
		}
		if n == 0 {
			_, n = utf8.DecodeRuneInString(msg[i:])
			b.WriteString(msg[i : i+n])
		} else {
			b.WriteString("[query]")
		}
		i += n
	}
	return b.String()
}

// insideWord reports whether msg[i:j] is part of a longer word: it starts
// with a letter or a digit and one stands before it, or it ends with one
// and one follows.
func insideWord(msg string, i, j int) bool {
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	first, _ := utf8.DecodeRuneInString(msg[i:j])
	last, _ := utf8.DecodeLastRuneInString(msg[i:j])
	before, _ := utf8.DecodeLastRuneInString(msg[:i])
	after, _ := utf8.DecodeRuneInString(msg[j:])
	return i > 0 && word(first) && word(before) || j < len(msg) && word(last) && word(after)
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
