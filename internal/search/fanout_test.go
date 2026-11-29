// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
	"github.com/gureetk/seekgo/internal/netx"
)

// fanOut returns a FanOut whose engines all use one plain client.
func fanOut(t *testing.T, timeout time.Duration) *FanOut {
	c := enginetest.Client(t)
	return &FanOut{Timeout: timeout, Client: func(string) netx.Client { return c }}
}

func runByID(t *testing.T, r *Response, id string) Run {
	t.Helper()
	for _, run := range r.Runs {
		if run.Engine == id {
			return run
		}
	}
	t.Fatalf("no run for %s", id)
	return Run{}
}

func unresponsive(r *Response) string {
	var s []string
	for _, u := range r.Unresponsive() {
		s = append(s, u.Engine+"="+string(u.Reason))
	}
	return strings.Join(s, " ")
}

var q = engine.Query{Text: "rust programming"}

func TestFanOutTimeout(t *testing.T) {
	fast := enginetest.New(t, "fast", enginetest.Results("https://a.example/", "https://b.example/"))
	slow := enginetest.New(t, "slow", enginetest.Slow(5*time.Second, enginetest.Results("https://c.example/")))
	start := time.Now()
	r := fanOut(t, 300*time.Millisecond).Search(context.Background(), []engine.Engine{fast, slow}, q)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the search took %s: it waited for the slow engine", took)
	}
	if got := unresponsive(r); got != "slow=timeout" {
		t.Errorf("unresponsive: %s", got)
	}
	f := runByID(t, r, "fast")
	if f.Outcome != engine.OK || len(f.Results) != 2 {
		t.Fatalf("fast: %s, %d results, %v", f.Outcome, len(f.Results), f.Err)
	}
	if h := f.Results[1].Hits; len(h) != 1 || h[0] != (engine.Hit{Engine: "fast", Position: 2}) {
		t.Errorf("hits of the second result: %+v", h)
	}
	if s := runByID(t, r, "slow"); !errors.Is(s.Err, engine.ErrTimeout) || s.Results != nil {
		t.Errorf("slow: %v, %d results", s.Err, len(s.Results))
	}
}

func TestFanOutOverallDeadline(t *testing.T) {
	// Each engine may take 5 s, but the search as a whole has 300 ms.
	fast := enginetest.New(t, "fast", enginetest.Results("https://a.example/"))
	slow := enginetest.New(t, "slow", enginetest.Slow(5*time.Second, enginetest.NoResults()))
	f := fanOut(t, 5*time.Second)
	f.Deadline = 300 * time.Millisecond
	start := time.Now()
	r := f.Search(context.Background(), []engine.Engine{slow, fast}, q)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the search took %s", took)
	}
	if got := unresponsive(r); got != "slow=timeout" {
		t.Errorf("unresponsive: %s", got)
	}
	if runByID(t, r, "fast").Outcome != engine.OK {
		t.Errorf("fast: %+v", runByID(t, r, "fast"))
	}

	// The context's own deadline counts too.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start = time.Now()
	r = fanOut(t, 5*time.Second).Search(ctx, []engine.Engine{slow}, q)
	if took := time.Since(start); took > 2*time.Second || unresponsive(r) != "slow=timeout" {
		t.Errorf("took %s, unresponsive %s", took, unresponsive(r))
	}
}

func TestFanOutPartialFailure(t *testing.T) {
	engines := []engine.Engine{
		enginetest.New(t, "ok", enginetest.Results("https://a.example/")),
		enginetest.New(t, "forbidden", enginetest.Status(http.StatusForbidden)),
		enginetest.New(t, "limited", enginetest.Status(http.StatusTooManyRequests)),
		enginetest.New(t, "broken", enginetest.Status(http.StatusBadGateway)),
		enginetest.New(t, "changed", enginetest.Garbage()),
		&enginetest.Engine{ID: "down", URL: "http://127.0.0.1:1"},
	}
	r := fanOut(t, 2*time.Second).Search(context.Background(), engines, q)
	want := "forbidden=blocked limited=rate limited broken=HTTP error changed=parse error down=error"
	if got := unresponsive(r); got != want {
		t.Errorf("unresponsive:\n got  %s\n want %s", got, want)
	}
	if ok := runByID(t, r, "ok"); ok.Outcome != engine.OK || len(ok.Results) != 1 {
		t.Errorf("ok: %+v", ok)
	}
	var pe *engine.ParseError
	if !errors.As(runByID(t, r, "changed").Err, &pe) || !strings.Contains(string(pe.Body), "A new layout") {
		t.Errorf("changed: %v", runByID(t, r, "changed").Err)
	}
	if len(r.Runs) != len(engines) {
		t.Errorf("%d runs for %d engines", len(r.Runs), len(engines))
	}
	for i, run := range r.Runs {
		if run.Engine != engines[i].Info().ID {
			t.Errorf("run %d is %s, want the engines' order", i, run.Engine)
		}
	}
}

func TestFanOutCaptcha(t *testing.T) {
	page := enginetest.New(t, "page", enginetest.Captcha())
	solver := stub{id: "solver", err: fmt.Errorf("mojeek: token: %w", netx.ErrChallengeFailed)}
	other := enginetest.New(t, "other", enginetest.Results("https://a.example/"))
	r := fanOut(t, 2*time.Second).Search(context.Background(), []engine.Engine{page, solver, other}, q)
	if got := unresponsive(r); got != "page=captcha solver=captcha" {
		t.Errorf("unresponsive: %s", got)
	}
	if !errors.Is(runByID(t, r, "page").Err, engine.ErrCaptcha) {
		t.Errorf("page: %v", runByID(t, r, "page").Err)
	}
	if runByID(t, r, "other").Outcome != engine.OK {
		t.Error("other engine lost its results")
	}
}

func TestFanOutEmptyResult(t *testing.T) {
	none := enginetest.New(t, "none", enginetest.NoResults())
	some := enginetest.New(t, "some", enginetest.Results("https://a.example/"))
	r := fanOut(t, 2*time.Second).Search(context.Background(), []engine.Engine{none, some}, q)
	if got := unresponsive(r); got != "" {
		t.Errorf("an empty result made an engine unresponsive: %s", got)
	}
	n := runByID(t, r, "none")
	if n.Outcome != engine.NoResults || n.Err != nil || len(n.Results) != 0 {
		t.Errorf("none: %+v", n)
	}
	r = fanOut(t, 2*time.Second).Search(context.Background(), []engine.Engine{none}, q)
	if len(r.Unresponsive()) != 0 || r.Runs[0].Outcome != engine.NoResults {
		t.Errorf("alone: %+v", r.Runs)
	}
}

func TestFanOutSkips(t *testing.T) {
	web := enginetest.New(t, "web", enginetest.Results("https://a.example/"))
	page1 := enginetest.New(t, "page1", enginetest.Results("https://b.example/"))
	page1.MaxPage = map[engine.Category]int{engine.Web: 1}
	builder := stub{id: "builder", err: engine.ErrSkip}
	r := fanOut(t, 2*time.Second).Search(context.Background(), []engine.Engine{web, page1, builder},
		engine.Query{Text: "x", Page: 2})
	if got := unresponsive(r); got != "" {
		t.Errorf("unresponsive: %s", got)
	}
	if runByID(t, r, "page1").Outcome != engine.Skipped || page1.Calls.Load() != 0 {
		t.Errorf("page1 was asked for page 2: %+v", runByID(t, r, "page1"))
	}
	if runByID(t, r, "builder").Outcome != engine.Skipped {
		t.Errorf("builder: %+v", runByID(t, r, "builder"))
	}
	r = fanOut(t, 2*time.Second).Search(context.Background(), []engine.Engine{web}, engine.Query{Text: "x", Category: engine.Images})
	if r.Runs[0].Outcome != engine.Skipped || web.Calls.Load() != 1 {
		t.Errorf("images: %+v, %d calls", r.Runs[0], web.Calls.Load())
	}
}

func TestFanOutEngineIgnoresContext(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	stuck := stub{id: "stuck", block: release}
	start := time.Now()
	r := (&FanOut{Timeout: 200 * time.Millisecond}).Search(context.Background(), []engine.Engine{stuck}, q)
	if took := time.Since(start); took > 2*time.Second || unresponsive(r) != "stuck=timeout" {
		t.Errorf("took %s, unresponsive %s", took, unresponsive(r))
	}
}

func TestFanOutPanic(t *testing.T) {
	r := (&FanOut{}).Search(context.Background(), []engine.Engine{stub{id: "bad", panics: true}}, q)
	if got := unresponsive(r); got != "bad=error" || !strings.Contains(r.Runs[0].Err.Error(), "panic") {
		t.Errorf("unresponsive %s, err %v", got, r.Runs[0].Err)
	}
}

func TestFanOutCallerGoesAway(t *testing.T) {
	slow := enginetest.New(t, "slow", enginetest.Slow(5*time.Second, enginetest.NoResults()))
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	r := fanOut(t, 5*time.Second).Search(ctx, []engine.Engine{slow}, q)
	if !errors.Is(r.Runs[0].Err, context.Canceled) || r.Runs[0].Outcome != engine.Failed {
		t.Errorf("%+v", r.Runs[0])
	}
}

func TestFanOutSharedResults(t *testing.T) {
	// One engine value returning the same slice to concurrent searches:
	// the fan-out must not write to it (run with -race).
	shared := stub{id: "shared", results: []engine.Result{{URL: "https://a.example/"}}}
	f := &FanOut{}
	done := make(chan *Response, 4)
	for range 4 {
		go func() { done <- f.Search(context.Background(), []engine.Engine{shared}, q) }()
	}
	for range 4 {
		if r := <-done; r.Runs[0].Results[0].Hits[0].Position != 1 {
			t.Errorf("%+v", r.Runs[0])
		}
	}
	if shared.results[0].Hits != nil {
		t.Error("the fan-out wrote to the engine's slice")
	}
}

// stub is an engine without a server.
type stub struct {
	id      string
	results []engine.Result
	err     error
	block   chan struct{} // Search waits for it, ignoring its context
	panics  bool
}

func (s stub) Info() engine.Info {
	return engine.Info{ID: s.id, Categories: []engine.Category{engine.Web}}
}

func (s stub) Search(context.Context, netx.Client, engine.Query) ([]engine.Result, error) {
	if s.panics {
		panic("parser bug")
	}
	if s.block != nil {
		<-s.block
	}
	return s.results, s.err
}
