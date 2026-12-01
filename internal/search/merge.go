// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"slices"
	"strings"

	"github.com/gureetk/seekgo/internal/engine"
)

// The ranking methods, as search.ranking names them.
const (
	// RankScore orders by score. It is the default.
	RankScore = "score"
	// RankInterleave takes rank 1 from each engine in Order, then rank 2,
	// and so on.
	RankInterleave = "interleave"
	// RankSequential lists the first engine's results first, then the new
	// results of the next engine, and so on.
	RankSequential = "sequential"
)

// Ranking settings for Merge.
type Ranking struct {
	// Method is search.ranking: RankScore, RankInterleave or
	// RankSequential. The empty string, and any other value, means
	// RankScore.
	Method string
	// Weights by engine ID. An engine not listed has weight 1.
	Weights map[string]float64
	// Order is the engine order from the config. Ties go to the engine
	// earlier in it; engines not listed come after, in the runs' order.
	Order []string
}

func (r Ranking) weight(id string) float64 {
	if w, ok := r.Weights[id]; ok {
		return w
	}
	return 1
}

// merged is one result being built.
type merged struct {
	res   engine.Result
	first int // when it was first seen, for a stable order
	// The lead engine gives the link, title and snippet: the hit with the
	// largest share of the score, ties to the earlier engine in Order.
	lead      engine.Hit
	leadShare float64
	leadRank  int
}

// Merge dedupes the results of runs on DedupeKey and ranks them by
// rk.Method. The dedupe, and the Hits and Score of each result, are the same
// for every method; only the order differs.
//
// Two web results are also one page when their keys are equal with the
// path compared without case, and their titles are equal without case and
// with each run of white space as one space: Wikipedia's Hello,_world and
// Hello,_World. The query keeps its case, and a result without a title is
// matched on its key alone.
//
// Each engine counts once per result, at its best position. A result's
// Score is the sum over the engines that returned it of the engine's weight
// divided by its 1-based position. (SearXNG differs: it multiplies the
// engines' weights together and by the number of engines that returned the
// URL.) The link shown is the lead engine's URL with tracking parameters
// removed, and the title, snippet and image fields come from that engine
// too. The lead engine is the one with the largest share of the score, ties
// to the engine earlier in Order.
//
// The order, by method. A position is the 1-based place in the engine's own
// list, as Hit.Position has it, and an engine's place in Order decides every
// tie between engines; engines not in Order come after those that are, in
// the runs' order.
//
//   - score: by Score, highest first. Equal scores go by lead engine in
//     Order, then by its position, then by first appearance.
//   - interleave: rank 1 of each engine in Order, then rank 2, and so on. A
//     result that several engines returned stands where the first of them
//     reaches it.
//   - sequential: the first engine's results in its order, then the
//     results of the next engine that the earlier ones did not return, and
//     so on.
//
// Image results (those with an ImageURL) are deduped on the image's own
// address, not on the page's, so that several pictures from one page stay
// apart and one picture that two engines found on different pages is
// one result.
//
// Results whose URL is not an absolute http or https URL are dropped, and
// so are image results whose ImageURL is not one.
func Merge(runs []Run, rk Ranking) []engine.Result {
	rank := map[string]int{}
	for i, id := range rk.Order {
		if _, ok := rank[id]; !ok {
			rank[id] = i
		}
	}
	for _, run := range runs {
		if _, ok := rank[run.Engine]; !ok {
			rank[run.Engine] = len(rank)
		}
	}

	byKey := map[string]*merged{}
	byTitle := map[titledKey]*merged{}
	var all []*merged
	for _, run := range runs {
		w := rk.weight(run.Engine)
		for i, r := range run.Results {
			key, ok := resultKey(r)
			if !ok {
				continue
			}
			hit := engine.Hit{Engine: run.Engine, Position: i + 1}
			share := w / float64(hit.Position)
			m := byKey[key]
			tk, titled := titledKeyOf(r)
			if m == nil && titled {
				if m = byTitle[tk]; m != nil {
					byKey[key] = m
				}
			}
			if m == nil {
				m = &merged{first: len(all)}
				byKey[key] = m
				all = append(all, m)
			}
			if titled && byTitle[tk] == nil {
				byTitle[tk] = m
			}
			if slices.ContainsFunc(m.res.Hits, func(h engine.Hit) bool { return h.Engine == run.Engine }) {
				continue // the engine counts once, at its best position
			}
			hits, score := m.res.Hits, m.res.Score
			hits = append(hits, hit)
			score += share
			if len(hits) == 1 || share > m.leadShare || share == m.leadShare && rank[run.Engine] < m.leadRank {
				m.res = r
				m.res.URL = StripTracking(r.URL)
				m.lead, m.leadShare, m.leadRank = hit, share, rank[run.Engine]
			}
			m.res.Hits, m.res.Score = hits, score
		}
	}

	switch rk.Method {
	case RankInterleave:
		// Earliest by position, then by engine.
		sortByHit(all, rank, func(h engine.Hit, engineRank int) [2]int { return [2]int{h.Position, engineRank} })
	case RankSequential:
		// Earliest by engine, then by position.
		sortByHit(all, rank, func(h engine.Hit, engineRank int) [2]int { return [2]int{engineRank, h.Position} })
	default:
		sortByScore(all)
	}
	out := make([]engine.Result, len(all))
	for i, m := range all {
		out[i] = m.res
	}
	return out
}

// resultKey is the dedupe key of r: DedupeKey of its image's address for
// an image result, of its URL otherwise. The two kinds never share a key.
func resultKey(r engine.Result) (string, bool) {
	if _, ok := DedupeKey(r.URL); !ok {
		return "", false
	}
	if r.ImageURL == "" {
		return DedupeKey(r.URL)
	}
	key, ok := DedupeKey(r.ImageURL)
	return "image " + key, ok
}

// titledKey is the second key of a web result: foldedKey of its URL and
// its title in lower case, with each run of white space as one space.
type titledKey struct{ page, title string }

// titledKeyOf returns r's titledKey. ok is false for an image result and
// for a result without a title.
func titledKeyOf(r engine.Result) (k titledKey, ok bool) {
	if r.ImageURL != "" {
		return k, false
	}
	k.title = strings.ToLower(strings.Join(strings.Fields(r.Title), " "))
	if k.title == "" {
		return k, false
	}
	k.page, ok = foldedKey(r.URL)
	return k, ok
}

// sortByScore orders results by Score, highest first, then by lead engine in
// Order, then by the lead's position, then by first appearance.
func sortByScore(all []*merged) {
	slices.SortStableFunc(all, func(a, b *merged) int {
		switch {
		case a.res.Score > b.res.Score:
			return -1
		case a.res.Score < b.res.Score:
			return 1
		case a.leadRank != b.leadRank:
			return a.leadRank - b.leadRank
		case a.lead.Position != b.lead.Position:
			return a.lead.Position - b.lead.Position
		}
		return a.first - b.first
	})
}

// sortByHit orders results by their earliest hit. key turns a hit and its
// engine's place in Order into the pair that is compared, first element
// first; a result stands where the smallest pair among its hits puts it.
// Two results never share a pair, since an engine has one result at each
// position, so first appearance only settles a repeated engine ID.
func sortByHit(all []*merged, rank map[string]int, key func(h engine.Hit, engineRank int) [2]int) {
	less := func(a, b [2]int) bool { return a[0] < b[0] || a[0] == b[0] && a[1] < b[1] }
	keys := make(map[*merged][2]int, len(all))
	for _, m := range all {
		best := key(m.res.Hits[0], rank[m.res.Hits[0].Engine])
		for _, h := range m.res.Hits[1:] {
			if k := key(h, rank[h.Engine]); less(k, best) {
				best = k
			}
		}
		keys[m] = best
	}
	slices.SortStableFunc(all, func(a, b *merged) int {
		ka, kb := keys[a], keys[b]
		switch {
		case less(ka, kb):
			return -1
		case less(kb, ka):
			return 1
		}
		return a.first - b.first
	})
}
