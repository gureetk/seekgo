// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"fmt"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
)

// titled builds a run of web results, each a URL and its title.
func titled(id string, pairs ...string) Run {
	r := Run{Engine: id, Outcome: engine.OK}
	for i := 0; i+1 < len(pairs); i += 2 {
		r.Results = append(r.Results, engine.Result{URL: pairs[i], Title: pairs[i+1]})
	}
	return r
}

var allMethods = []string{RankScore, RankInterleave, RankSequential}

// Two links that differ only in the case of their path are one page when
// their titles are the same but for case and runs of spaces: Wikipedia's
// Hello,_world and Hello,_World. Hits and scores add up, and the lead
// engine's link and text are shown, for each ranking method.
func TestMergeSamePageInAnotherCase(t *testing.T) {
	rk := Ranking{Order: []string{"brave", "bing"}}
	for _, method := range allMethods {
		// As one engine and another returned them.
		got := Merge([]Run{
			titled("bing", "https://en.wikipedia.org/wiki/Hello,_world", "Hello, world - Wikipedia"),
			titled("brave", "https://en.wikipedia.org/wiki/Hello,_World", "Hello, world - Wikipedia"),
		}, withMethod(rk, method))
		if len(got) != 1 {
			t.Fatalf("%s: %d results: %s", method, len(got), urls(got))
		}
		// Equal shares: brave, first in Order, leads.
		if r := got[0]; r.URL != "https://en.wikipedia.org/wiki/Hello,_World" || r.Score != 2 ||
			fmt.Sprint(r.Hits) != "[{bing 1} {brave 1}]" {
			t.Errorf("%s: %s, score %v, hits %v", method, r.URL, r.Score, r.Hits)
		}

		// The titles differ in case and spaces; the lead is the engine
		// that saw the page second, and its link and title are shown.
		got = Merge([]Run{
			titled("bing",
				"https://other.example/", "Other",
				"https://en.wikipedia.org/wiki/Hello,_world", "Hello, world - Wikipedia"),
			titled("brave",
				"https://en.wikipedia.org/wiki/Hello,_World", " HELLO,  World -\tWikipedia ",
				"https://third.example/", "Third"),
		}, withMethod(rk, method))
		if len(got) != 3 {
			t.Fatalf("%s: %d results: %s", method, len(got), urls(got))
		}
		ref := Merge([]Run{
			titled("bing",
				"https://other.example/", "Other",
				"https://en.wikipedia.org/wiki/Hello,_World", "Hello, world - Wikipedia"),
			titled("brave",
				"https://en.wikipedia.org/wiki/Hello,_World", " HELLO,  World -\tWikipedia ",
				"https://third.example/", "Third"),
		}, withMethod(rk, method))
		sameResults(t, got, ref)
		if r := got[0]; r.URL != "https://en.wikipedia.org/wiki/Hello,_World" || r.Title != " HELLO,  World -\tWikipedia " ||
			r.Score != 1.5 || fmt.Sprint(r.Hits) != "[{bing 2} {brave 1}]" {
			t.Errorf("%s: first %s %q, score %v, hits %v", method, r.URL, r.Title, r.Score, r.Hits)
		}
	}
}

// Links that differ in the case of their path stay apart when the titles
// differ, or when there is no title to compare; links that differ in the
// case of their query stay apart whatever the titles. Image results are
// not touched.
func TestMergeAnotherCaseStaysApart(t *testing.T) {
	for _, tc := range []struct {
		name string
		runs []Run
	}{
		{"different titles", []Run{
			titled("bing", "https://en.wikipedia.org/wiki/Hello,_world", "Hello, world - Wikipedia"),
			titled("brave", "https://en.wikipedia.org/wiki/Hello,_World", "Hello World (album) - Wikipedia"),
		}},
		{"no titles", []Run{
			titled("bing", "https://youtu.be/AbC", ""),
			titled("brave", "https://youtu.be/aBc", " "),
		}},
		{"the query's case", []Run{
			titled("bing", "https://www.youtube.com/watch?v=AbC", "A video - YouTube"),
			titled("brave", "https://www.youtube.com/watch?v=aBc", "A video - YouTube"),
		}},
		{"images", []Run{
			{Engine: "bing", Outcome: engine.OK, Results: []engine.Result{{
				URL: "https://a.example/Page", Title: "Picture", ImageURL: "https://img.example/Cat.jpg",
			}}},
			{Engine: "brave", Outcome: engine.OK, Results: []engine.Result{{
				URL: "https://a.example/page", Title: "picture", ImageURL: "https://img.example/cat.jpg",
			}}},
		}},
	} {
		for _, method := range allMethods {
			got := Merge(tc.runs, Ranking{Method: method, Order: []string{"bing", "brave"}})
			if len(got) != 2 {
				t.Errorf("%s, %s: %d results: %s", tc.name, method, len(got), urls(got))
			}
		}
	}
}
