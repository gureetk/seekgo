// SPDX-License-Identifier: AGPL-3.0-or-later
package search

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
	"github.com/gureetk/seekgo/internal/netx"
)

// panicky is a fake engine whose Info panics from call number from on (1
// panics at once).
type panicky struct {
	from  int64
	calls atomic.Int64
}

func (p *panicky) Info() engine.Info {
	if p.calls.Add(1) >= p.from {
		panic("panicky: secret query text")
	}
	return engine.Info{ID: "panicky", Name: "Panicky", Categories: []engine.Category{engine.Web}}
}

func (p *panicky) Search(context.Context, netx.Client, engine.Query) ([]engine.Result, error) {
	return nil, nil
}

// syncBuffer is a log buffer that the cache's goroutine may write to.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestSearcherRecoversPanic(t *testing.T) {
	for _, from := range []int64{1, 2} { // in the caller, then in the cache's goroutine
		good := enginetest.New(t, "good", enginetest.Results("https://good.example/"))
		bad := &panicky{from: from}
		var logs syncBuffer
		s := &Searcher{
			FanOut: &FanOut{Timeout: time.Second, Client: func(string) netx.Client { return enginetest.Client(t) }},
			Cache:  NewCache[*Results](time.Minute, 10),
			Log:    slog.New(slog.NewTextHandler(&logs, nil)),
		}
		q := engine.Query{Text: "secret query text"}
		for i := range 2 {
			res, shared, err := s.Search(context.Background(), []engine.Engine{good, bad}, q)
			if err != nil || shared {
				t.Fatalf("from %d, search %d: shared %v, %v", from, i+1, shared, err)
			}
			if len(res.Results) != 0 || len(res.Unresponsive) != 2 || len(res.Engines) != 2 {
				t.Fatalf("from %d: %+v", from, res)
			}
			for _, u := range res.Unresponsive {
				if u.Reason != engine.Failed {
					t.Errorf("from %d: %s is %q, want %q", from, u.Engine, u.Reason, engine.Failed)
				}
			}
			if res.Engines[0].Engine != "good" {
				t.Errorf("from %d: engines %+v", from, res.Engines)
			}
		}
		if n := s.Cache.Len(); n != 0 {
			t.Errorf("from %d: %d searches kept after a panic", from, n)
		}
		out := logs.String()
		if !strings.Contains(out, "search panic") || strings.Contains(out, "secret query text") {
			t.Errorf("from %d: log %q", from, out)
		}
	}
}

func TestSearcherRecoversPanicWithoutCache(t *testing.T) {
	s := &Searcher{Log: slog.New(slog.NewTextHandler(&syncBuffer{}, nil))}
	res, _, err := s.Search(context.Background(), []engine.Engine{&panicky{from: 2}}, engine.Query{Text: "x"})
	if err != nil || len(res.Unresponsive) != 1 || res.Unresponsive[0].Engine != "panicky" {
		t.Fatalf("%+v, %v", res, err)
	}
}

func TestRedactQuery(t *testing.T) {
	msg := `Get "https://www.bing.com/search?q=rust+programming%3F&adlt=moderate": dial tcp: rust programming? /rust%20programming%3F`
	got := RedactQuery(msg, "rust programming?")
	if strings.Contains(got, "rust") {
		t.Errorf("got %q", got)
	}
	if RedactQuery("keep", " ") != "keep" {
		t.Error("an empty query changed the message")
	}
}
