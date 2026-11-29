// SPDX-License-Identifier: AGPL-3.0-or-later
package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gureetk/seekgo/internal/engine"
)

// jsonResponse is /search?format=json. Its shape mirrors SearXNG's where
// that is cheap, so existing clients work: the plan wrote it from memory,
// so compare it with a real SearXNG answer when one is at hand.
type jsonResponse struct {
	Query           string       `json:"query"`
	NumberOfResults int          `json:"number_of_results"`
	Results         []jsonResult `json:"results"`
	// Infoboxes and Suggestions stay empty until their milestones.
	Infoboxes   []any    `json:"infoboxes"`
	Suggestions []string `json:"suggestions"`
	// UnresponsiveEngines are [engine, reason] pairs.
	UnresponsiveEngines [][2]string `json:"unresponsive_engines"`
}

type jsonResult struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Content string `json:"content"`
	// Engine is the first engine, in search order, that returned the
	// result; Engines lists all of them, with their Positions.
	Engine    string   `json:"engine"`
	Engines   []string `json:"engines"`
	Positions []int    `json:"positions"`
	Score     float64  `json:"score"`
	// Category is SearXNG's name: general for web, or images.
	Category     string `json:"category"`
	ImgSrc       string `json:"img_src,omitempty"`
	ThumbnailSrc string `json:"thumbnail_src,omitempty"`
}

type jsonErrorBody struct {
	Error string `json:"error"`
}

// searchCategory returns SearXNG's name for a category.
func searchCategory(c engine.Category) string {
	if c == engine.Images {
		return "images"
	}
	return "general"
}

// searchJSON answers /search?format=json. A search in which every engine
// failed is still a 200, with the engines in unresponsive_engines, as in
// SearXNG.
func (s *Server) searchJSON(w http.ResponseWriter, r *http.Request, q engine.Query) {
	run, err := s.runSearch(r.Context(), q)
	if err != nil {
		var none *errNoAnswer
		if errors.As(err, &none) {
			s.log.Warn("search failed", "err", err)
			s.jsonError(w, http.StatusBadGateway, s.msg("errors.no_engines"))
			return
		}
		s.log.Debug("search abandoned", "err", err)
		s.jsonError(w, http.StatusBadGateway, s.msg("errors.search_failed"))
		return
	}
	out := jsonResponse{
		Query:               q.Text,
		Results:             []jsonResult{},
		Infoboxes:           []any{},
		Suggestions:         []string{},
		UnresponsiveEngines: [][2]string{},
	}
	for _, rr := range run.res.Results {
		u, ok := safeURL(rr.URL)
		if !ok {
			continue
		}
		jr := jsonResult{
			URL:       u.String(),
			Title:     rr.Title,
			Content:   rr.Snippet,
			Engines:   rr.Engines(),
			Positions: make([]int, len(rr.Hits)),
			Score:     rr.Score,
			Category:  searchCategory(q.CategoryOrWeb()),
		}
		for i, h := range rr.Hits {
			jr.Positions[i] = h.Position
		}
		if len(jr.Engines) > 0 {
			jr.Engine = jr.Engines[0]
		}
		out.Results = append(out.Results, jr)
	}
	out.NumberOfResults = len(out.Results)
	for _, u := range run.unresponsive(s.engines.order) {
		out.UnresponsiveEngines = append(out.UnresponsiveEngines, [2]string{u.Engine, string(u.Reason)})
	}
	s.writeJSON(w, http.StatusOK, out)
}

func (s *Server) jsonError(w http.ResponseWriter, code int, msg string) {
	s.writeJSON(w, code, jsonErrorBody{Error: msg})
}

// writeJSON encodes v into a buffer first, so an error gives a clean 500.
func (s *Server) writeJSON(w http.ResponseWriter, code int, v any) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		s.log.Error("json", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = buf.WriteTo(w)
}
