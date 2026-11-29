// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"slices"

	"github.com/gureetk/seekgo/internal/engine"
)

// Ranking settings for Merge.
type Ranking struct {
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

// Merge dedupes the results of runs on DedupeKey and ranks them with the
// score method: per result, the sum over the engines that returned it of
// the engine's weight divided by its 1-based position. (SearXNG differs:
// it multiplies the engines' weights together and by the number of
// engines that returned the URL.)
//
// Each engine counts once per result, at its best position. The link
// shown is the lead engine's URL with tracking parameters removed, and
// the title, snippet and image fields come from that engine too. The lead
// engine is the one with the largest share of the score, ties to the
// engine earlier in Order. Equal scores are ordered the same way: by lead
// engine in Order, then by its position, then by first appearance.
//
// Results whose URL is not an absolute http or https URL are dropped.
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
	var all []*merged
	for _, run := range runs {
		w := rk.weight(run.Engine)
		for i, r := range run.Results {
			key, ok := DedupeKey(r.URL)
			if !ok {
				continue
			}
			hit := engine.Hit{Engine: run.Engine, Position: i + 1}
			share := w / float64(hit.Position)
			m := byKey[key]
			if m == nil {
				m = &merged{first: len(all)}
				byKey[key] = m
				all = append(all, m)
			} else if slices.ContainsFunc(m.res.Hits, func(h engine.Hit) bool { return h.Engine == run.Engine }) {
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
	out := make([]engine.Result, len(all))
	for i, m := range all {
		out[i] = m.res
	}
	return out
}
