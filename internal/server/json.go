// SPDX-License-Identifier: AGPL-3.0-or-later
package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"unicode"
	"unicode/utf8"

	"github.com/gureetk/seekgo/internal/engine"
)

// jsonResponse is /search?format=json. Its shape mirrors SearXNG's where
// that is cheap, so existing clients work: the plan wrote it from memory,
// so compare it with a real SearXNG answer when one is at hand.
type jsonResponse struct {
	Query           string       `json:"query"`
	NumberOfResults int          `json:"number_of_results"`
	Results         []jsonResult `json:"results"`
	// Infoboxes holds at most one box. Suggestions stays empty until its
	// milestone.
	Infoboxes   []jsonInfobox `json:"infoboxes"`
	Suggestions []string      `json:"suggestions"`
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
	Category string `json:"category"`
	// ImgSrc and ThumbnailSrc are an image result's full image and
	// thumbnail, at their original addresses, as in SearXNG. The page
	// shows thumbnails through the image proxy instead.
	ImgSrc       string `json:"img_src,omitempty"`
	ThumbnailSrc string `json:"thumbnail_src,omitempty"`
}

// jsonInfobox is an infobox in SearXNG's shape: infobox is the title, id
// the source page, content the text, img_src the thumbnail, and attributes
// and urls the labelled values and links. engine names the box's kind:
// calculator, units or wikipedia. relatedTopics is always empty. The
// plan's field list came from memory, and SearXNG's docs name only
// infobox, content, img_src, attributes, urls and relatedTopics, so id,
// engine and engines follow what clients read.
type jsonInfobox struct {
	Infobox       string          `json:"infobox"`
	ID            string          `json:"id"`
	Content       string          `json:"content"`
	ImgSrc        string          `json:"img_src,omitempty"`
	URLs          []jsonInfoURL   `json:"urls"`
	Attributes    []jsonAttribute `json:"attributes"`
	RelatedTopics []any           `json:"relatedTopics"`
	Engine        string          `json:"engine"`
	Engines       []string        `json:"engines"`
}

type jsonInfoURL struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

type jsonAttribute struct {
	Label string `json:"label"`
	Value string `json:"value"`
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
func (s *Server) searchJSON(w http.ResponseWriter, r *http.Request, q engine.Query, opts searchOptions) {
	wait := s.startInfobox(r.Context(), q, opts)
	run, err := s.runSearch(r.Context(), q, opts)
	if err != nil {
		if errors.As(err, new(errBusy)) {
			s.busy(w, func(code int, msg string) { s.jsonError(w, code, msg) })
			return
		}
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
		Infoboxes:           []jsonInfobox{},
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
		if q.IsImages() {
			img, ok1 := safeURL(rr.ImageURL)
			thumb, ok2 := safeURL(rr.ThumbnailURL)
			if !ok1 || !ok2 {
				continue
			}
			jr.ImgSrc, jr.ThumbnailSrc = img.String(), thumb.String()
		}
		if len(jr.Engines) > 0 {
			jr.Engine = jr.Engines[0]
		}
		out.Results = append(out.Results, jr)
	}
	out.NumberOfResults = len(out.Results)
	if ib := wait(); ib != nil {
		out.Infoboxes = append(out.Infoboxes, jsonInfoboxOf(ib))
	}
	for _, u := range run.unresponsive(s.engines.order) {
		out.UnresponsiveEngines = append(out.UnresponsiveEngines, [2]string{u.Engine, string(u.Reason)})
	}
	s.writeJSON(w, http.StatusOK, out)
}

// jsonInfoboxOf renders the page's box as the API's. Its image is the
// proxy's signed path, as on the page, and its source link is dropped unless
// it is a safe http or https URL.
func jsonInfoboxOf(ib *infobox) jsonInfobox {
	out := jsonInfobox{
		Infobox:       ib.Title,
		Content:       ib.Summary,
		URLs:          []jsonInfoURL{},
		Attributes:    []jsonAttribute{},
		RelatedTopics: []any{},
		Engine:        ib.Kind,
	}
	if out.Engine == "" {
		out.Engine = ib.Source
	}
	if out.Engine != "" {
		out.Engines = []string{out.Engine}
	} else {
		out.Engines = []string{}
	}
	for _, f := range ib.Facts {
		out.Attributes = append(out.Attributes, jsonAttribute{Label: f.Label, Value: f.Value})
	}
	if u, ok := safeURL(ib.URL); ok {
		out.ID = u.String()
		name := ib.Source
		if name == "" {
			name = u.Host
		}
		out.URLs = append(out.URLs, jsonInfoURL{Title: capitalize(name), URL: u.String()})
	}
	if proxiedImage(ib.Image) {
		out.ImgSrc = ib.Image
	}
	return out
}

// capitalize upper-cases the first letter of s.
func capitalize(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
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
