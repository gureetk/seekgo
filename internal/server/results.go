// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/imgproxy"
	ibox "github.com/gureetk/seekgo/internal/infobox"
)

// Limits from the plan's Security section.
const (
	maxQueryLen  = 500 // characters
	maxPage      = 10
	maxFormBytes = 8 << 10
	// maxImageSrcLen bounds a proxied address: the longest signed URL is
	// about 5.5 KB (imgproxy.MaxTargetLen, base64url encoded, and the MAC).
	maxImageSrcLen = 8 << 10
)

// webResult is one web result as a search returns it.
type webResult struct {
	URL     string
	Title   string
	Content string
}

// infobox is the box beside the results.
type infobox struct {
	// Kind is "calculator", "units" or "wikipedia"; the answers of the
	// first two are shown larger.
	Kind    string
	Title   string
	Summary string
	Facts   []fact
	URL     string
	// Image is a thumbnail the image proxy serves: a signed /img path.
	// Anything else is not shown.
	Image  string
	Source string
}

type fact struct{ Label, Value string }

// webPage is one page of web results.
type webPage struct {
	Results []webResult
	// Infobox is the calculator, units or Wikipedia box, or nil.
	Infobox *infobox
	// Last is the last page an enabled engine serves: later pages get no
	// link.
	Last int
	// Unresponsive names the engines that gave no answer.
	Unresponsive []string
}

// webSearchFunc runs a web search for one page. The server uses
// liveSearch; tests can put a stub in its place. An *errNoAnswer means no
// engine answered.
type webSearchFunc func(ctx context.Context, q engine.Query) (webPage, error)

// resultsView is what results.html renders. Every URL in it has passed
// safeURL.
type resultsView struct {
	Query   string
	Results []resultItem
	Infobox *infoboxView
	Pages   pager
	// Notice names the engines that gave no answer, or is empty.
	Notice string
}

// errorView is what error.html renders.
type errorView struct {
	Code    int
	Query   string
	Message string
	Notice  string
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
	// Answer shows the summary as an answer: for the calculator and the
	// unit converter.
	Answer bool
	Facts  []fact
	URL    string // empty when the source link was unsafe
	// Image is a signed /img path, or empty.
	Image  string
	Source string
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
	asJSON := r.URL.Query().Get("format") == "json"
	// fail answers a bad request as JSON or as the 400 page.
	fail := func(code int, msg string) {
		if asJSON {
			s.jsonError(w, code, msg)
			return
		}
		s.errorPage(w, code, "", msg, "")
	}
	if err := r.ParseForm(); err != nil {
		fail(http.StatusBadRequest, s.msg("errors.bad_request"))
		return
	}
	switch r.Form.Get("format") {
	case "", "html":
		asJSON = false
	case "json":
		asJSON = true
		if !s.cfg.API.Enabled {
			fail(http.StatusForbidden, s.msg("errors.api_disabled"))
			return
		}
	default:
		asJSON = false
		fail(http.StatusBadRequest, s.msg("errors.bad_format"))
		return
	}
	text := normalizeQuery(r.Form.Get("q"))
	if text == "" {
		fail(http.StatusBadRequest, s.msg("errors.empty_query"))
		return
	}
	if utf8.RuneCountInString(text) > maxQueryLen {
		fail(http.StatusBadRequest, s.msg("errors.query_too_long", maxQueryLen))
		return
	}
	q := engine.Query{
		Text:       text,
		Category:   engine.Web,
		Page:       parsePage(r.Form.Get("pageno")),
		SafeSearch: engine.SafeModerate,
	}
	if asJSON {
		s.searchJSON(w, r, q)
		return
	}

	res, err := s.webSearch(r.Context(), q)
	if err != nil {
		var none *errNoAnswer
		if errors.As(err, &none) {
			s.log.Warn("search failed", "err", err)
			s.errorPage(w, http.StatusBadGateway, text, s.msg("errors.search_failed"), s.notice(none.names))
			return
		}
		// The visitor went away before the engines answered.
		s.log.Debug("search abandoned", "err", err)
		s.errorPage(w, http.StatusBadGateway, text, s.msg("errors.search_failed"), "")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	v := buildResultsView(text, q.PageNumber(), res)
	v.Notice = s.notice(res.Unresponsive)
	s.render(w, "results.html", v)
}

// normalizeQuery trims the search text and collapses each run of white
// space into one space, so that the cache key is stable.
func normalizeQuery(q string) string {
	return strings.Join(strings.Fields(q), " ")
}

// errorPage renders error.html, in the look B frame, with this status.
func (s *Server) errorPage(w http.ResponseWriter, code int, query, message, notice string) {
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "error.html", errorView{Code: code, Query: query, Message: message, Notice: notice}); err != nil {
		s.log.Error("template", "name", "error.html", "err", err)
		http.Error(w, http.StatusText(code), code)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = buf.WriteTo(w)
}

// msg returns a catalog message, or the key if the catalog lacks it.
func (s *Server) msg(key string, args ...any) string {
	m, err := s.cat.T(key, args...)
	if err != nil {
		s.log.Error("catalog", "key", key, "err", err)
		return key
	}
	return m
}

// notice is the line that names the engines that gave no answer, or "".
func (s *Server) notice(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return s.msg("results.unresponsive", strings.Join(names, ", "))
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
	last := res.Last
	if len(res.Results) == 0 {
		last = page
	}
	v := resultsView{Query: q, Pages: makePager(page, last)}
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
		box := &infoboxView{
			Title: ib.Title, Summary: ib.Summary, Facts: ib.Facts, Source: ib.Source,
			Answer: ib.Kind == string(ibox.Calculator) || ib.Kind == string(ibox.Units),
		}
		if u, ok := safeURL(ib.URL); ok {
			box.URL = u.String()
		}
		if proxiedImage(ib.Image) {
			box.Image = ib.Image
		}
		v.Infobox = box
	}
	return v
}

// proxiedImage reports whether src is an address of the image proxy, as
// imgproxy.Signer.Sign makes it: /img?u=<base64url>&s=<base64url>. The page
// links no image host, only these, so anything else is dropped.
func proxiedImage(src string) bool {
	rest, ok := strings.CutPrefix(src, imgproxy.Path+"?")
	if !ok || rest == "" || len(src) > maxImageSrcLen {
		return false
	}
	for i := 0; i < len(rest); i++ {
		switch c := rest[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '=', c == '&':
		default:
			return false
		}
	}
	return true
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
// "prev" link after page 1 and a "next" link up to last: the last page an
// enabled engine serves, within maxPage.
func makePager(cur, last int) pager {
	var p pager
	last = min(max(last, cur), maxPage)
	if cur > 1 {
		p.Prev = cur - 1
	}
	if cur < last {
		p.Next = cur + 1
	}
	start := max(1, cur-1)
	end := min(start+2, last)
	if end == maxPage {
		start = max(1, end-2)
	}
	for n := start; n <= end; n++ {
		p.Numbers = append(p.Numbers, pageNumber{N: n, Current: n == cur})
	}
	return p
}
