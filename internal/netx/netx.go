// SPDX-License-Identifier: AGPL-3.0-or-later

// Package netx is Seekgo's outbound HTTP client. Engines build a Request,
// a Client sends it and returns the whole body as a Response.
//
// The client is Plain, over Go's net/http; every engine uses it. It caps
// redirects at MaxRedirects and bodies at MaxBodySize, takes cookies as an
// explicit map per request, and supports a proxy (HTTP or SOCKS5) and
// forcing IPv4.
package netx

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Limits of every request.
const (
	// MaxRedirects is the number of redirects a request may follow.
	MaxRedirects = 5
	// MaxBodySize is the largest body a response may have, after
	// decompression.
	MaxBodySize = 2 << 20
	// DefaultHandshakeTimeout bounds one whole engine handshake.
	DefaultHandshakeTimeout = 30 * time.Second
)

// DefaultUserAgent is the client's User-Agent: a current Firefox on
// Linux. Bump it at each release (SearXNG's useragents.json lists current
// versions). Bing serves different markup to different user agents, so an
// engine's fixtures and its live requests must use the same one.
const DefaultUserAgent = "Mozilla/5.0 (X11; Linux x86_64; rv:159.0) Gecko/20100101 Firefox/159.0"

// Errors a Client returns. A response with a 4xx or 5xx status is not an
// error at this level: the engine decides what a status means.
var (
	ErrTooManyRedirects = errors.New("netx: stopped after too many redirects")
	ErrBodyTooLarge     = errors.New("netx: response body exceeds the size cap")
	// ErrChallengeFailed is returned, wrapped, when an engine's challenge
	// solver cannot solve a challenge within its cap. The engine layer
	// classifies it as a captcha so health suspends the engine.
	ErrChallengeFailed = errors.New("netx: challenge not solved")
)

// Request is one outbound request. The zero Method means GET.
type Request struct {
	Method string
	URL    string
	// Header holds the engine's own headers. The client adds its
	// User-Agent unless Header has one, and drops any Accept-Encoding so
	// that Go asks for gzip and decodes it itself.
	Header http.Header
	// Cookies are sent as one Cookie header, sorted by name. The client
	// keeps no cookie jar: every request carries exactly these.
	Cookies map[string]string
	// Body is sent as is. Set Content-Type in Header.
	Body []byte
	// NoRedirects returns a 3xx response as it is instead of following it.
	NoRedirects bool
}

// Response is a whole response, its body already read and decoded.
type Response struct {
	StatusCode int
	// Proto is the protocol of the final response, such as HTTP/1.1 or
	// HTTP/2.0.
	Proto string
	// URL is the final URL, after any redirects.
	URL    string
	Header http.Header
	// SetCookies holds every cookie that a server set during the request,
	// on redirect responses as well as on the final one, in order.
	SetCookies []*http.Cookie
	Body       []byte
}

// Client sends a Request. Implementations are safe for concurrent use.
type Client interface {
	Do(ctx context.Context, req *Request) (*Response, error)
}

// CookieHeader formats cookies as one Cookie header value, sorted by name
// so that requests and tests are deterministic. It returns "" for none.
func CookieHeader(cookies map[string]string) string {
	if len(cookies) == 0 {
		return ""
	}
	names := make([]string, 0, len(cookies))
	for k := range cookies {
		names = append(names, k)
	}
	slices.Sort(names)
	var b strings.Builder
	for i, k := range names {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(cookies[k])
	}
	return b.String()
}

func (r *Request) method() string {
	if r.Method == "" {
		return http.MethodGet
	}
	return r.Method
}
