// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// checkForm is the check that every form post of this server passes, the
// Retry now button and the Preferences form alike: the post must come
// from one of this server's own pages, and its body must parse. When it
// does not, checkForm answers with the 403 or 400 page and returns false.
func (s *Server) checkForm(w http.ResponseWriter, r *http.Request) bool {
	if !s.fromThisSite(r) {
		s.errorPage(w, r, http.StatusForbidden, "", s.msg("errors.cross_site"), "")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		s.errorPage(w, r, http.StatusBadRequest, "", s.msg("errors.bad_request"), "")
		return false
	}
	return true
}

// fromThisSite reports whether a form post came from a page of this
// server. A Sec-Fetch-Site of same-origin is accepted, and a cross-site or
// same-site one is refused. Browsers send it only to HTTPS and to
// localhost, so without it the Origin header, or without one the Referer,
// must name the host the request was sent to. The two pages that hold a
// checked form send Referrer-Policy: same-origin for that: under
// no-referrer, which every other page sends, a browser sends Origin: null
// with a form post even from this server's own pages. A post with none of
// these headers is refused.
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
