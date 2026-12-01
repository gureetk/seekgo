// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"net/http"
	"runtime/debug"
	"time"
)

// ContentSecurityPolicy is sent on every response. Pages use no scripts,
// no inline styles and no third-party resources.
const ContentSecurityPolicy = "default-src 'none'; img-src 'self'; style-src 'self'; " +
	"form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

// ContentSecurityPolicyDirectImages replaces it on the results and images
// pages of a visitor who switched the image proxy off: the pictures load
// from the image hosts' https addresses.
const ContentSecurityPolicyDirectImages = "default-src 'none'; img-src 'self' https:; style-src 'self'; " +
	"form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

// ReferrerPolicy is sent on every response, errors included, but the two
// pages below.
const ReferrerPolicy = "no-referrer"

// ReferrerPolicyForms replaces it on the two pages that hold a checked
// form, /preferences and /engines, in the header and in the layout's
// meta. A browser that reaches the server over plain HTTP by an address
// other than localhost sends no Sec-Fetch-Site, and with no-referrer it
// sends Origin: null and no Referer with the form post, so fromThisSite
// would have nothing to go on. With same-origin it sends the page's
// Origin and Referer to this server, and still no Referer to any other.
const ReferrerPolicyForms = "same-origin"

// referrerPolicy is the Referrer-Policy of the page that the template
// name renders. The templates of the same two pages take "formhead" for
// their head, which writes the same policy into the meta.
func referrerPolicy(page string) string {
	switch page {
	case "preferences.html", "engines.html":
		return ReferrerPolicyForms
	}
	return ReferrerPolicy
}

// securityHeaders sets the plan's headers on every response, errors included.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", ContentSecurityPolicy)
		h.Set("Referrer-Policy", ReferrerPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

// recoverPanics turns a handler panic into a 500 and a logged stack.
func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.log.Error("handler panic", "path", r.URL.Path, "panic", v, "stack", string(debug.Stack()))
				http.Error(w, "internal error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// logRequests logs each request at debug level. It logs the path only:
// query strings hold search text, which is not logged by default.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		s.log.Debug("request", "method", r.Method, "path", r.URL.Path,
			"status", sw.status, "bytes", sw.bytes, "duration", time.Since(start))
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status, w.wrote = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	w.wrote = true
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// fromTrustedProxy reports whether the TCP peer is in server.trusted_proxies.
func (s *Server) fromTrustedProxy(r *http.Request) bool {
	return s.trustedAddr(peerAddr(r))
}
