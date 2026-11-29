// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
)

// letterRun builds a run whose results are https://<letter>.example/ pages.
func letterRun(id string, letters ...string) Run {
	urls := make([]string, len(letters))
	for i, l := range letters {
		urls[i] = "https://" + l + ".example/"
	}
	return runOf(id, urls...)
}

// letters writes results as their letters, such as "b a c".
func letters(rs []engine.Result) string {
	var s []string
	for _, r := range rs {
		s = append(s, strings.TrimSuffix(strings.TrimPrefix(r.URL, "https://"), ".example/"))
	}
	return strings.Join(s, " ")
}

// sameResults checks that got holds the same results as ref, each with the
// same link, title, Score and Hits: the methods differ in order only.
func sameResults(t *testing.T, got, ref []engine.Result) {
	t.Helper()
	if len(got) != len(ref) {
		t.Errorf("%d results, score has %d", len(got), len(ref))
		return
	}
	byURL := map[string]engine.Result{}
	for _, r := range ref {
		byURL[r.URL] = r
	}
	for _, r := range got {
		want, ok := byURL[r.URL]
		if !ok || !reflect.DeepEqual(r, want) {
			t.Errorf("%s:\n got  %+v\n want %+v (as score has it)", r.URL, r, want)
		}
	}
}

func TestRankingMethods(t *testing.T) {
	for _, tc := range []struct {
		name string
		runs []Run
		rk   Ranking
		// want is the order of each method, as letters.
		score, interleave, sequential string
	}{
		{
			// Results returned by two or three engines, at other
			// positions in each. Brave: b e a. Bing: a b c d. DuckDuckGo
			// (weight 0.5): f a.
			//
			// interleave: round 1 is b (brave), a (bing), f (duckduckgo);
			// round 2 is e (brave), b and a are seen; round 3 is c (bing),
			// a is seen; round 4 is d.
			// sequential: brave's b e a, then bing's new c d, then
			// duckduckgo's new f.
			// score: a 1/3 + 1 + 0.25 = 1.58, b 1 + 0.5 = 1.5, e 0.5 and
			// f 0.5 (brave is earlier in Order), c 0.33, d 0.25.
			name: "duplicates across engines",
			runs: []Run{
				letterRun("brave", "b", "e", "a"),
				letterRun("bing", "a", "b", "c", "d"),
				letterRun("duckduckgo", "f", "a"),
			},
			rk:         Ranking{Weights: map[string]float64{"duckduckgo": 0.5}, Order: []string{"brave", "bing", "duckduckgo"}},
			score:      "a b e f c d",
			interleave: "b a f e c d",
			sequential: "b e a c d f",
		},
		{
			// zeta is not in search.order, so it comes after bing and
			// mojeek whatever its place in the runs.
			// interleave: round 1 is r (bing), q (mojeek), p (zeta); round 2
			// is s (bing), r and q are seen; round 3 is t (zeta), p is seen.
			// sequential: bing's r s p, then mojeek's new q, then zeta's new
			// t.
			// score: q 1.5 and r 1.5 tie, and r's lead is bing, earlier in
			// Order than mojeek; p 1.33, s 0.5, t 0.33.
			name: "an engine missing from search.order",
			runs: []Run{
				letterRun("zeta", "p", "q", "t"),
				letterRun("mojeek", "q", "r"),
				letterRun("bing", "r", "s", "p"),
			},
			rk:         Ranking{Order: []string{"bing", "mojeek"}},
			score:      "r q p s t",
			interleave: "r q p s t",
			sequential: "r s p q t",
		},
		{
			// The engines come in another order than search.order, and
			// brave, which is in it, is not among the runs.
			// interleave: round 1 is y (bing), x (mojeek); round 2 is z.
			// sequential: bing's y z, then mojeek's new x.
			// score: y 1/2 + 1 = 1.5, x 1, z 0.5.
			name: "the runs in another order than search.order",
			runs: []Run{
				letterRun("mojeek", "x", "y"),
				letterRun("bing", "y", "z"),
			},
			rk:         Ranking{Order: []string{"brave", "bing", "mojeek"}},
			score:      "y x z",
			interleave: "y x z",
			sequential: "y z x",
		},
		{
			// Two engines with the same results in the same order: every
			// method keeps that order.
			name: "the same list from two engines",
			runs: []Run{
				letterRun("bing", "a", "b", "c"),
				letterRun("brave", "a", "b", "c"),
			},
			rk:         Ranking{Order: []string{"brave", "bing"}},
			score:      "a b c",
			interleave: "a b c",
			sequential: "a b c",
		},
		{
			// An engine that returned nothing, and one that failed.
			name: "an empty and a failed run",
			runs: []Run{
				letterRun("bing", "a", "b"),
				{Engine: "brave", Outcome: engine.NoResults},
				{Engine: "mojeek", Outcome: engine.Timeout, Err: engine.ErrTimeout},
			},
			rk:         Ranking{Order: []string{"brave", "bing", "mojeek"}},
			score:      "a b",
			interleave: "a b",
			sequential: "a b",
		},
		{
			name:       "no runs",
			rk:         Ranking{Order: []string{"bing"}},
			score:      "",
			interleave: "",
			sequential: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := Merge(tc.runs, withMethod(tc.rk, RankScore))
			for _, m := range []struct{ method, want string }{
				{RankScore, tc.score},
				{RankInterleave, tc.interleave},
				{RankSequential, tc.sequential},
			} {
				got := Merge(tc.runs, withMethod(tc.rk, m.method))
				if letters(got) != m.want {
					t.Errorf("%s:\n got  %s\n want %s", m.method, letters(got), m.want)
				}
				sameResults(t, got, ref)
			}
		})
	}
}

func withMethod(rk Ranking, method string) Ranking {
	rk.Method = method
	return rk
}

// The empty method and any unknown one rank by score, which is the default.
func TestRankingDefaultsToScore(t *testing.T) {
	runs := []Run{
		letterRun("brave", "b", "e", "a"),
		letterRun("bing", "a", "b", "c", "d"),
		letterRun("duckduckgo", "f", "a"),
	}
	rk := Ranking{Weights: map[string]float64{"duckduckgo": 0.5}, Order: []string{"brave", "bing", "duckduckgo"}}
	for _, method := range []string{"", RankScore, "random"} {
		if got := letters(Merge(runs, withMethod(rk, method))); got != "a b e f c d" {
			t.Errorf("method %q: %s, want the score order", method, got)
		}
	}
}

// Interleave and sequential dedupe as score does: tracking parameters,
// www, the scheme and the trailing slash do not make a page another page, a
// link that is not http or https is dropped, and an engine counts once per
// page, at its best position. A dropped link still holds its place in the
// engine's list.
func TestRankingMethodsDedupeAsScoreDoes(t *testing.T) {
	runs := []Run{
		runOf("bing",
			"http://www.a.example/p/?utm_source=bing",
			"javascript:alert(1)",
			"https://b.example/",
			"https://a.example/p",
		),
		runOf("brave", "https://A.EXAMPLE/p", "https://c.example/"),
	}
	rk := Ranking{Order: []string{"brave", "bing"}}
	ref := Merge(runs, withMethod(rk, RankScore))
	for _, method := range []string{RankInterleave, RankSequential} {
		got := Merge(runs, withMethod(rk, method))
		if len(got) != 3 {
			t.Fatalf("%s: %d results, want 3", method, len(got))
		}
		sameResults(t, got, ref)
		// a is first: brave has it at position 1, and brave is first in
		// Order. c (brave 2) comes before b (bing 3).
		if a := got[0]; fmt.Sprint(a.Hits) != "[{bing 1} {brave 1}]" || a.Score != 2 {
			t.Errorf("%s: a has hits %v, score %v", method, a.Hits, a.Score)
		}
		if b, c := got[1], got[2]; !strings.Contains(b.URL, "c.example") || !strings.Contains(c.URL, "b.example") {
			t.Errorf("%s: after a came %s then %s, want c then b", method, b.URL, c.URL)
		}
	}
}
