// SPDX-License-Identifier: AGPL-3.0-or-later
package server

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gureetk/seekgo/internal/health"
)

// enginesView is what engines.html renders.
type enginesView struct {
	Engines []engineRow
	// Notice confirms a Retry now, or is empty.
	Notice string
}

// engineRow is one engine on /engines. Every text is ready to show.
type engineRow struct {
	ID, Name string
	// State is healthy, degraded or suspended, for the badge's class.
	State     health.State
	StateText string
	// Until is the suspension's end, or empty when not suspended.
	Until     string
	LastError string
	// SavedPage names the page saved with the last error, or is empty.
	SavedPage   string
	SuccessRate string
	Latency     string
	// SoftBlock is the warning, or empty.
	SoftBlock string
}

// handleEngines shows each enabled engine's health.
func (s *Server) handleEngines(w http.ResponseWriter, r *http.Request) {
	v := enginesView{}
	if id := r.URL.Query().Get("retried"); id != "" && slices.Contains(s.engines.order, id) {
		v.Notice = s.msg("engines.retried", s.engineName(id))
	}
	now := s.health.Now()
	for _, id := range s.engines.order {
		v.Engines = append(v.Engines, s.engineRow(id, s.health.Status(id), now))
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "engines.html", v)
}

func (s *Server) engineRow(id string, st health.Status, now time.Time) engineRow {
	row := engineRow{ID: id, Name: s.engineName(id), State: st.State}
	switch st.State {
	case health.Suspended:
		row.StateText = s.msg("engines.state_suspended", string(st.Reason))
		row.Until = s.msg("engines.until", clockTime(st.Until), shortDuration(st.Until.Sub(now)))
	case health.Degraded:
		row.StateText = s.msg("engines.state_degraded")
	default:
		row.StateText = s.msg("engines.state_healthy")
	}
	row.LastError = s.msg("engines.none")
	if st.LastError != "" {
		row.LastError = s.msg("engines.error_at", st.LastError, clockTime(st.LastErrorAt))
	}
	if st.SavedPage != "" {
		row.SavedPage = s.msg("engines.saved_as", st.SavedPage)
	}
	row.SuccessRate, row.Latency = s.msg("engines.no_searches"), s.msg("engines.no_searches")
	if st.Searches > 0 {
		row.SuccessRate = s.msg("engines.success_rate_of", fmt.Sprintf("%.0f%%", st.SuccessRate*100), st.Searches)
		row.Latency = latency(st.MedianLatency)
	}
	if st.SoftBlock {
		row.SoftBlock = s.msg("engines.soft_block", st.EmptyInARow)
	}
	return row
}

// clockTime shows a time in UTC, to the second.
func clockTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05 UTC") }

// shortDuration shows d as "45s", "27m" or "3h12m".
func shortDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return max(d, 0).Round(time.Second).String()
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Round(time.Minute)/time.Minute))
	}
	d = d.Round(time.Minute)
	return fmt.Sprintf("%dh%02dm", int(d/time.Hour), int(d%time.Hour/time.Minute))
}

// latency shows a median latency as "340 ms" or "1.25 s".
func latency(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	return fmt.Sprintf("%.2f s", d.Seconds())
}

// savePage is the search core's SavePage: it saves a page not
// understood when search.save_failed_pages is on, and returns the file's
// name or "".
func (s *Server) savePage(engineID string, page []byte) string {
	if s.failedPages == nil {
		return ""
	}
	name, err := s.failedPages.Save(engineID, page)
	if err != nil {
		s.log.Warn("failed page", "engine", engineID, "err", err)
	}
	if name != "" {
		s.log.Info("failed page saved", "engine", engineID, "file", name)
	}
	return name
}

// handleEngineRetry is the Retry now button: it clears one engine's
// suspension and goes back to /engines.
func (s *Server) handleEngineRetry(w http.ResponseWriter, r *http.Request) {
	if !s.fromThisSite(r) {
		s.errorPage(w, http.StatusForbidden, "", s.msg("errors.cross_site"), "")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		s.errorPage(w, http.StatusBadRequest, "", s.msg("errors.bad_request"), "")
		return
	}
	id := r.PostForm.Get("engine")
	if !slices.Contains(s.engines.order, id) {
		s.errorPage(w, http.StatusBadRequest, "", s.msg("errors.unknown_engine"), "")
		return
	}
	if s.health.Retry(id) {
		s.log.Info("engine retry", "engine", id)
	}
	http.Redirect(w, r, "/engines?retried="+url.QueryEscape(id), http.StatusSeeOther)
}

// fromThisSite reports whether a form post came from a page of this
// server. The Origin header, or without one the Referer, must name the
// host the request was sent to. Every page sends Referrer-Policy:
// no-referrer, so browsers send Origin: null with a form post even from
// this server's own pages; a Sec-Fetch-Site of same-origin is accepted
// for that, and a cross-site or same-site one is refused. M12 may replace
// this with its form protection.
func (s *Server) fromThisSite(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin":
		return true
	case "cross-site", "same-site":
		return false
	}
	from := r.Header.Get("Origin")
	if from == "" {
		from = r.Header.Get("Referer")
	}
	u, err := url.Parse(from)
	if from == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	base, err := url.Parse(s.baseURL(r))
	return err == nil && hostKey(u.Host) == hostKey(base.Host)
}

// hostKey is a host for comparison: lower case, without brackets, and
// without the default ports 80 and 443, which Origin leaves out.
func hostKey(h string) string {
	h = strings.ToLower(h)
	host, port, err := net.SplitHostPort(h)
	if err != nil {
		host, port = strings.Trim(h, "[]"), ""
	}
	if port == "" || port == "80" || port == "443" {
		return host
	}
	return net.JoinHostPort(host, port)
}
