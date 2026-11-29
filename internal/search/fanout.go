// SPDX-License-Identifier: AGPL-3.0-or-later

// Package search is the search core: it asks every engine of a search in
// parallel (the fan-out), then merges what came back into one ranked list
// and caches it.
package search

import (
	"context"
	"fmt"
	"runtime/debug"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/netx"
)

// DefaultTimeout is an engine's own timeout when FanOut.Timeout is 0.
const DefaultTimeout = 4 * time.Second

// FanOut asks engines in parallel. The zero value is ready to use, with
// the default timeout and no clients.
type FanOut struct {
	// Timeout is each engine's own timeout. 0 means DefaultTimeout.
	Timeout time.Duration
	// Deadline is the overall deadline of one search, counted from its
	// start, on top of any deadline the context has. 0 means Timeout:
	// the engines run in parallel, so none needs longer.
	Deadline time.Duration
	// Client returns the netx client an engine uses, by engine ID. Nil
	// passes a nil client.
	Client func(id string) netx.Client
	// Take, when set, takes a token from the engine's rate cap just
	// before the engine is asked. An engine with none is left out as
	// RateCapped, without being asked.
	Take func(id string) bool
}

// Run is how one engine's part of a search went.
type Run struct {
	// Engine is the engine's ID.
	Engine  string
	Outcome engine.Outcome
	// Results are the engine's results in its own order, each with one
	// Hit: this engine and its 1-based position.
	Results []engine.Result
	// Err is what the engine returned, or the timeout. Nil for OK and
	// NoResults.
	Err error
	// Took is how long the engine had until it answered or was given up.
	Took time.Duration
}

// Unresponsive is an engine that took part in a search and gave no
// answer, with the reason.
type Unresponsive struct {
	Engine string
	Reason engine.Outcome
}

// Response is the outcome of one fan-out.
type Response struct {
	// Runs has one entry for each engine asked, in the order given.
	Runs []Run
}

// Unresponsive lists the engines whose outcome makes them unresponsive,
// in Runs order.
func (r *Response) Unresponsive() []Unresponsive {
	var out []Unresponsive
	for _, run := range r.Runs {
		if run.Outcome.Unresponsive() {
			out = append(out, Unresponsive{Engine: run.Engine, Reason: run.Outcome})
		}
	}
	return out
}

func (f *FanOut) timeout() time.Duration {
	if f.Timeout > 0 {
		return f.Timeout
	}
	return DefaultTimeout
}

// Search asks every engine in engines for q, in parallel, and returns
// what each did. An engine that does not serve q (its category, or a page
// past its last) is Skipped without being asked, and one that Take
// refuses is RateCapped. Each engine has its own
// timeout under the overall deadline. Search returns when every engine
// has answered or the deadline passes; an engine still running then is
// given up as a Timeout, even one that ignores its context.
func (f *FanOut) Search(ctx context.Context, engines []engine.Engine, q engine.Query) *Response {
	start := time.Now()
	deadline := f.Deadline
	if deadline <= 0 {
		deadline = f.timeout()
	}
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	resp := &Response{Runs: make([]Run, len(engines))}
	type done struct {
		i   int
		run Run
	}
	ch := make(chan done, len(engines))
	pending := 0
	for i, e := range engines {
		info := e.Info()
		resp.Runs[i] = Run{Engine: info.ID}
		if !info.Serves(q) {
			resp.Runs[i].Outcome = engine.Skipped
			continue
		}
		if f.Take != nil && !f.Take(info.ID) {
			resp.Runs[i].Outcome = engine.RateCapped
			continue
		}
		var c netx.Client
		if f.Client != nil {
			c = f.Client(info.ID)
		}
		pending++
		go func() {
			ch <- done{i, f.one(ctx, e, info.ID, c, q)}
		}()
	}

	for pending > 0 {
		select {
		case d := <-ch:
			resp.Runs[d.i] = d.run
			pending--
		case <-ctx.Done():
			// The overall deadline, or the caller went away. Give up on
			// every engine still running.
			for i := range resp.Runs {
				if r := &resp.Runs[i]; r.Outcome == "" {
					r.Err = fmt.Errorf("search: %s: %w after %s", r.Engine, engine.ErrTimeout, time.Since(start).Round(time.Millisecond))
					if ctx.Err() == context.Canceled {
						r.Err = fmt.Errorf("search: %s: %w", r.Engine, context.Canceled)
					}
					r.Outcome = engine.Classify(nil, r.Err)
					r.Took = time.Since(start)
				}
			}
			return resp
		}
	}
	return resp
}

// one runs one engine under its own timeout. It returns at the timeout
// even if the engine has not.
func (f *FanOut) one(ctx context.Context, e engine.Engine, id string, c netx.Client, q engine.Query) Run {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, f.timeout())
	defer cancel()

	type answer struct {
		results []engine.Result
		err     error
	}
	ch := make(chan answer, 1) // buffered: a late answer does not block
	go func() {
		defer func() {
			if p := recover(); p != nil {
				ch <- answer{err: fmt.Errorf("search: %s: panic: %v\n%s", id, p, debug.Stack())}
			}
		}()
		results, err := e.Search(ctx, c, q)
		ch <- answer{results, err}
	}()

	run := Run{Engine: id}
	select {
	case a := <-ch:
		// A copy, so setting Hits below never writes to the engine's own
		// slice.
		run.Results, run.Err = append([]engine.Result(nil), a.results...), a.err
		if run.Err != nil && ctx.Err() == context.DeadlineExceeded {
			// The engine failed because its time ran out: the error may
			// say so only as a closed connection.
			run.Err = fmt.Errorf("search: %s: %w: %w", id, engine.ErrTimeout, run.Err)
		}
	case <-ctx.Done():
		run.Err = fmt.Errorf("search: %s: %w after %s", id, engine.ErrTimeout, time.Since(start).Round(time.Millisecond))
		if ctx.Err() == context.Canceled {
			run.Err = fmt.Errorf("search: %s: %w", id, context.Canceled)
		}
	}
	run.Took = time.Since(start)
	if run.Err != nil {
		run.Results = nil
	}
	run.Outcome = engine.Classify(run.Results, run.Err)
	for i := range run.Results {
		run.Results[i].Hits = []engine.Hit{{Engine: id, Position: i + 1}}
	}
	return run
}
