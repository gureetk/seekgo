// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
)

func TestAllocSize(t *testing.T) {
	for in, want := range map[int]int{
		-1: 0, 0: 0, 1: 16, 16: 16, 17: 32, 1000: 1008, 1024: 1024,
		1025: 1152, 2048: 2048, 2049: 2304, 5000: 5120, 33000: 36864,
	} {
		if got := allocSize(in); got != want {
			t.Errorf("allocSize(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestResultsMemSize(t *testing.T) {
	if n := (*Results)(nil).MemSize(); n != 0 {
		t.Errorf("nil: %d", n)
	}
	empty := (&Results{}).MemSize()
	if empty < 64 || empty > 512 {
		t.Errorf("an empty search: %d bytes", empty)
	}

	text := func(n int) string { return strings.Repeat("x", n) }
	page := text(100)
	r := &Results{
		Query: engine.Query{Text: text(20)},
		Results: []engine.Result{{
			URL: page, SourceURL: page, // one text, as an image result has it
			Title: text(40), Snippet: text(200), ThumbnailURL: text(300), ImageURL: text(150),
			Hits: []engine.Hit{{Engine: "bing", Position: 1}, {Engine: "brave", Position: 2}},
		}},
		Engines: []EngineRun{{Engine: "bing"}, {Engine: "brave"}},
	}
	one := r.MemSize()
	// The texts alone, each rounded up to 16 bytes, and the page once.
	texts := 32 + 112 + 48 + 208 + 304 + 160
	if one < empty+texts || one > empty+texts+1024 {
		t.Errorf("one result: %d bytes, want %d for the texts and up to 1 KB for the rest", one, empty+texts)
	}

	// An equal text that is not the same memory counts again.
	r.Results[0].SourceURL = text(100)
	if got := r.MemSize(); got != one+112 {
		t.Errorf("with a SourceURL of its own: %d, want %d", got, one+112)
	}

	// More results cost in proportion.
	many := &Results{Results: make([]engine.Result, 0, 200)}
	for i := 0; i < 200; i++ {
		many.Results = append(many.Results, engine.Result{URL: text(100), Title: text(40), Snippet: text(200)})
	}
	if got, min := many.MemSize(), 200*(112+48+208); got < min || got > 2*min {
		t.Errorf("200 results: %d bytes, want %d to %d", got, min, 2*min)
	}
}
