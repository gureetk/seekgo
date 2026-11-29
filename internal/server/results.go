// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Limits from the plan's Security section.
const (
	maxQueryLen  = 500 // characters
	maxPage      = 10
	maxFormBytes = 8 << 10
)

// webResult is one web result as a search returns it.
type webResult struct {
	URL     string
	Title   string
	Content string
}

// infobox is the box beside the results.
type infobox struct {
	Title   string
	Summary string
	Facts   []fact
	URL     string
	Source  string
}

type fact struct{ Label, Value string }

// webPage is one page of web results.
type webPage struct {
	Results []webResult
	Infobox *infobox
	More    bool // a next page may have results
}

// webSearchFunc runs a web search for one page. Until M5 wires in the
// engines, the server uses sampleSearch.
type webSearchFunc func(ctx context.Context, query string, page int) (webPage, error)

// resultsView is what results.html renders. Every URL in it has passed
// safeURL.
type resultsView struct {
	Query   string
	Results []resultItem
	Infobox *infoboxView
	Pages   pager
}

type resultItem struct {
	URL     string
	Display string // host › path › segments
	Title   string
	Content string
}

type infoboxView struct {
	Title   string
	Summary string
	Facts   []fact
	URL     string // empty when the source link was unsafe
	Source  string
}

type pager struct {
	Prev, Next int // 0 when there is none
	Numbers    []pageNumber
}

type pageNumber struct {
	N       int
	Current bool
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		s.plainError(w, http.StatusBadRequest, "errors.bad_request")
		return
	}
	q := strings.TrimSpace(r.Form.Get("q"))
	if q == "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if utf8.RuneCountInString(q) > maxQueryLen {
		s.plainError(w, http.StatusBadRequest, "errors.query_too_long", maxQueryLen)
		return
	}
	page := parsePage(r.Form.Get("pageno"))

	res, err := s.webSearch(r.Context(), q, page)
	if err != nil {
		s.log.Warn("search failed", "err", err)
		s.plainError(w, http.StatusBadGateway, "errors.search_failed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "results.html", buildResultsView(q, page, res))
}

// plainError sends a plain-text error with a catalog message.
func (s *Server) plainError(w http.ResponseWriter, code int, key string, args ...any) {
	msg, err := s.cat.T(key, args...)
	if err != nil {
		msg = http.StatusText(code)
	}
	http.Error(w, msg, code)
}

// parsePage reads pageno: 1 when missing or invalid, at most maxPage.
func parsePage(v string) int {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 1
	}
	return min(n, maxPage)
}

func buildResultsView(q string, page int, res webPage) resultsView {
	v := resultsView{Query: q, Pages: makePager(page, res.More)}
	for _, r := range res.Results {
		u, ok := safeURL(r.URL)
		if !ok {
			continue // no link, no result
		}
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = u.String()
		}
		v.Results = append(v.Results, resultItem{
			URL:     u.String(),
			Display: displayURL(u),
			Title:   title,
			Content: strings.TrimSpace(r.Content),
		})
	}
	if ib := res.Infobox; ib != nil && strings.TrimSpace(ib.Title) != "" {
		box := &infoboxView{Title: ib.Title, Summary: ib.Summary, Facts: ib.Facts, Source: ib.Source}
		if u, ok := safeURL(ib.URL); ok {
			box.URL = u.String()
		}
		v.Infobox = box
	}
	return v
}

// safeURL accepts only absolute http and https URLs with a host. Pages
// render no other link from an engine, so javascript:, data: and
// relative links never reach an href.
func safeURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Opaque != "" || u.Host == "" {
		return nil, false
	}
	if u.Scheme != "http" && u.Scheme != "https" { // url.Parse lower-cases it
		return nil, false
	}
	return u, true
}

// displayURL shows a result's address as "host › path › segments", as on
// the design canvas. The query string and fragment are left out.
func displayURL(u *url.URL) string {
	parts := []string{u.Host}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg != "" {
			parts = append(parts, seg)
		}
	}
	return strings.Join(parts, " › ")
}

// makePager shows up to three page numbers around the current page, a
// "prev" link after page 1 and a "next" link while more results may
// follow, within maxPage.
func makePager(cur int, more bool) pager {
	var p pager
	if cur > 1 {
		p.Prev = cur - 1
	}
	if more && cur < maxPage {
		p.Next = cur + 1
	}
	start := max(1, cur-1)
	end := start + 2
	if !more {
		end = cur
	}
	if end > maxPage {
		end = maxPage
		start = max(1, end-2)
	}
	for n := start; n <= end; n++ {
		p.Numbers = append(p.Numbers, pageNumber{N: n, Current: n == cur})
	}
	return p
}
