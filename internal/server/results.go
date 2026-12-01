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
	"github.com/gureetk/seekgo/internal/limit"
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

// webResult is one result as a search returns it: a web result, or an
// image result with its thumbnail.
type webResult struct {
	URL     string
	Title   string
	Content string
	// Thumbnail is an image result's thumbnail as the image proxy serves
	// it: a signed /img path, never the image host's address. An image
	// result without one is not shown.
	Thumbnail string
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
	// Engines is how many engines returned the results.
	Engines int
}

// webSearchFunc runs a web or image search for one page. The server uses
// liveSearch; tests can put a stub in its place. An *errNoAnswer means no
// engine answered.
type webSearchFunc func(ctx context.Context, q engine.Query, opts searchOptions) (webPage, error)

// resultsView is what results.html renders. Every URL in it has passed
// safeURL.
type resultsView struct {
	Chrome  chrome
	Query   string
	Results []resultItem
	Infobox *infoboxView
	Pages   pager
	// Repeat is what the tab and page links carry on (navParams).
	Repeat []navParam
	// Notice names the engines that gave no answer, or is empty.
	Notice string
}

// errorView is what error.html renders.
type errorView struct {
	Chrome  chrome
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
	// Image is a signed /img path, or empty. With Direct it is the
	// image's own https address instead.
	Image  string
	Direct bool
	Source string
}

// imagesView is what images.html renders. Every link in it has passed
// safeURL, and every thumbnail is a signed /img path.
type imagesView struct {
	Chrome chrome
	// Direct: the thumbnails are the engines' own https addresses, as the
	// visitor switched the image proxy off.
	Direct bool
	Query  string
	Images []imageItem
	// Summary is the line above the grid: how many images, from how many
	// engines, and that they load through this server.
	Summary string
	Pages   pager
	// Repeat is what the tab and page links carry on (navParams).
	Repeat []navParam
	Notice string
}

type imageItem struct {
	URL   string // the page the image is on
	Host  string // that page's host, without www.
	Title string
	Thumb string // a signed /img path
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
	// fail answers a bad request as JSON or as the error page.
	fail := func(code int, msg string) {
		if asJSON {
			s.jsonError(w, code, msg)
			return
		}
		s.errorPage(w, r, code, "", msg, "")
	}
	if err := r.ParseForm(); err != nil {
		fail(http.StatusBadRequest, s.msg("errors.bad_request"))
		return
	}
	// format is json or the page; any other value is ignored.
	asJSON = r.Form.Get("format") == "json"
	// The limit comes before the key is compared and before any engine
	// is asked.
	if ok, after := s.allowSearch(r); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(after))
		fail(http.StatusTooManyRequests, s.msg("errors.too_many", after))
		return
	}
	if asJSON {
		if !s.cfg.API.Enabled {
			fail(http.StatusForbidden, s.msg("errors.api_disabled"))
			return
		}
		if keyInURL(r.URL) {
			fail(http.StatusBadRequest, s.msg("errors.key_in_url"))
			return
		}
		if !s.apiKeyOK(r) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			fail(http.StatusUnauthorized, s.msg("errors.api_key"))
			return
		}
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
	// The visitor's preferences are the defaults of a search for the
	// page, and the parameters win over them. format=json never reads
	// the cookie.
	p := defaultPrefs()
	if !asJSON {
		p = s.prefsFor(r)
	}
	q := engine.Query{
		Text:       text,
		Category:   parseCategories(r.Form.Get("categories")),
		Page:       parsePage(r.Form.Get("pageno")),
		SafeSearch: parseSafeSearch(r.Form.Get("safesearch"), p.Safe),
	}
	q.Language, q.Region = parseLanguage(r.Form.Get("language"))
	opts := searchOptions{
		only:         s.parseEngines(r.Form.Get("engines")),
		directImages: p.DirectImages,
		noInfobox:    p.NoInfobox,
	}
	if opts.only == nil {
		opts.only = s.onEngines(p)
	}
	if asJSON {
		s.searchJSON(w, r, q, opts)
		return
	}

	res, err := s.webSearch(r.Context(), q, opts)
	if err != nil {
		if errors.As(err, new(errBusy)) {
			s.busy(w, fail)
			return
		}
		var none *errNoAnswer
		if errors.As(err, &none) {
			s.log.Warn("search failed", "err", err)
			s.errorPage(w, r, http.StatusBadGateway, text, s.msg("errors.search_failed"), s.notice(none.names))
			return
		}
		// The visitor went away before the engines answered.
		s.log.Debug("search abandoned", "err", err)
		s.errorPage(w, r, http.StatusBadGateway, text, s.msg("errors.search_failed"), "")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if p.DirectImages {
		// Only these pages load pictures from the image hosts.
		w.Header().Set("Content-Security-Policy", ContentSecurityPolicyDirectImages)
	}
	if q.IsImages() {
		v := buildImagesView(text, q.PageNumber(), res, p.DirectImages, s.cfg.Search.ImagesMax)
		v.Chrome = p.chrome()
		v.Repeat = s.navParams(r.Form)
		v.Notice = s.notice(res.Unresponsive)
		if len(v.Images) > 0 {
			v.Summary = s.imagesSummary(len(v.Images), res.Engines, p.DirectImages)
		}
		s.render(w, "images.html", v)
		return
	}
	v := buildResultsView(text, q.PageNumber(), res, p.DirectImages)
	v.Chrome = p.chrome()
	v.Repeat = s.navParams(r.Form)
	v.Notice = s.notice(res.Unresponsive)
	s.render(w, "results.html", v)
}

// busy answers a search that found no free place under
// limits.concurrent: 503 with Retry-After.
func (s *Server) busy(w http.ResponseWriter, fail func(int, string)) {
	w.Header().Set("Retry-After", strconv.Itoa(limit.RetryAfter(s.limits.slotWait)))
	fail(http.StatusServiceUnavailable, s.msg("errors.busy"))
}

// imagesSummary is the line above the image grid, such as "35 images
// from 2 engines · loaded through this server".
func (s *Server) imagesSummary(images, engines int, direct bool) string {
	count := s.msg("results.images_count", images)
	if images == 1 {
		count = s.msg("results.images_count_one")
	}
	from := s.msg("results.images_engines", engines)
	if engines == 1 {
		from = s.msg("results.images_engines_one")
	}
	line := count
	if engines > 0 {
		line += " " + from
	}
	if direct {
		return line + " · " + s.msg("results.images_direct")
	}
	return line + " · " + s.msg("results.images_proxied")
}

// normalizeQuery trims the search text and collapses each run of white
// space into one space, so that the cache key is stable.
func normalizeQuery(q string) string {
	return strings.Join(strings.Fields(q), " ")
}

// errorPage renders error.html, in the look B frame, with this status.
func (s *Server) errorPage(w http.ResponseWriter, r *http.Request, code int, query, message, notice string) {
	var buf bytes.Buffer
	v := errorView{Chrome: s.chromeFor(r), Code: code, Query: query, Message: message, Notice: notice}
	if err := s.tmpl.ExecuteTemplate(&buf, "error.html", v); err != nil {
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

func buildResultsView(q string, page int, res webPage, direct bool) resultsView {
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
		} else if u, ok := directImage(ib.Image); ok && direct {
			box.Image, box.Direct = u, true
		}
		v.Infobox = box
	}
	return v
}

// buildImagesView keeps the image results with a safe link and a proxied
// thumbnail, in order, and the first max of them when max is above 0
// (search.images_max). With direct, the thumbnail must be an https
// address instead.
func buildImagesView(q string, page int, res webPage, direct bool, max int) imagesView {
	last := res.Last
	if len(res.Results) == 0 {
		last = page
	}
	v := imagesView{Query: q, Pages: makePager(page, last), Direct: direct}
	for _, r := range res.Results {
		if max > 0 && len(v.Images) >= max {
			break // search.images_max
		}
		u, ok := safeURL(r.URL)
		if !ok {
			continue
		}
		thumb := r.Thumbnail
		if direct {
			if thumb, ok = directImage(r.Thumbnail); !ok {
				continue
			}
		} else if !proxiedImage(thumb) {
			continue
		}
		host := strings.TrimPrefix(u.Hostname(), "www.")
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = host
		}
		v.Images = append(v.Images, imageItem{URL: u.String(), Host: host, Title: title, Thumb: thumb})
	}
	if len(v.Images) == 0 {
		v.Pages = makePager(page, page)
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

// directImage accepts an image's own address for a visitor who switched
// the image proxy off: an https URL, which the page's policy then allows
// as img-src. It returns the URL as the page writes it.
func directImage(src string) (string, bool) {
	u, ok := safeURL(src)
	if !ok || u.Scheme != "https" || len(src) > maxImageSrcLen {
		return "", false
	}
	return u.String(), true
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
