// SPDX-License-Identifier: AGPL-3.0-or-later

// Package full is netx's full client mode: a Chrome-like TLS or QUIC
// handshake, HTTP/2 settings and header order through azuretls-client,
// with an option to use HTTP/3. Brave uses it over HTTP/3, the only
// combination that got Brave's web results in the transport check.
//
// It is a separate package so that only binaries that import it link
// azuretls-client and its dependencies.
//
// How it bends azuretls-client to netx's rules:
//
//   - One session per Client, and a Client is meant to live as long as the
//     process: make it once and keep it.
//   - No cookie jar. Every request carries exactly its Request.Cookies.
//   - The session's certificate pinning is bypassed, because it makes an
//     extra direct TLS connection to every new host, around any proxy.
//     Certificates are verified the normal way instead: against the host's
//     roots (or the embedded fallback), or Options.RootCAs over TCP.
//   - Bodies are read here, not by azuretls-client, so the 2 MB cap holds
//     after decompression and nothing past it is read into memory.
//   - Redirects follow netx's cap of 5, and Set-Cookie values from every
//     hop are kept.
package full

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	azuretls "github.com/Noooste/azuretls-client"
	fhttp "github.com/Noooste/fhttp"
	utls "github.com/Noooste/utls"

	"github.com/gureetk/seekgo/internal/cacerts"
	"github.com/gureetk/seekgo/internal/netx"
)

// UserAgent is the full mode's User-Agent: azuretls-client's own Chrome
// profile, which matches its TLS and HTTP/2 fingerprint.
const UserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/135.0.0.0 Safari/537.36"

// ErrHTTP3Proxy is returned for HTTP/3 with a proxy. HTTP/3 runs over UDP,
// which an HTTP proxy cannot carry, and SOCKS5 UDP is not supported yet.
var ErrHTTP3Proxy = errors.New("netx/full: HTTP/3 cannot go through a proxy")

// sessionTimeout bounds a request that has no deadline of its own.
const sessionTimeout = 30 * time.Second

// chromeHeaders are the headers Chrome sends on a top-level navigation, in
// Chrome's order. An empty value marks where a header goes when the
// engine supplies it. User-Agent and Accept-Encoding always come from
// here; the engine may set or override any other.
var chromeHeaders = [][2]string{
	{"cache-control", ""},
	{"sec-ch-ua", `"Google Chrome";v="135", "Not-A.Brand";v="8", "Chromium";v="135"`},
	{"sec-ch-ua-mobile", "?0"},
	{"sec-ch-ua-platform", `"Windows"`},
	{"origin", ""},
	{"content-type", ""},
	{"upgrade-insecure-requests", "1"},
	{"user-agent", UserAgent},
	{"accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7"},
	{"sec-fetch-site", "none"},
	{"sec-fetch-mode", "navigate"},
	{"sec-fetch-user", "?1"},
	{"sec-fetch-dest", "document"},
	{"referer", ""},
	{"accept-encoding", "gzip, deflate, br, zstd"},
	{"accept-language", "en-US,en;q=0.9"},
	{"cookie", ""},
	{"priority", "u=0, i"},
}

// fixed are the headers an engine cannot change, because they are part of
// the imitated browser's fingerprint or of how bodies are decoded.
var fixed = map[string]bool{"user-agent": true, "accept-encoding": true}

// Client is the full mode.
type Client struct {
	sess  *azuretls.Session
	http3 bool
}

var _ netx.Client = (*Client)(nil)

// New returns a full-mode client with its own session. With http3 set,
// every request goes over HTTP/3. opts.UserAgent is ignored: the profile
// has its own. Make one Client and keep it for the life of the process.
func New(opts netx.Options, http3 bool) (*Client, error) {
	if _, err := cacerts.Install(); err != nil {
		return nil, err
	}
	proxyURL, err := netx.ParseProxy(opts.Proxy)
	if err != nil {
		return nil, err
	}
	if http3 && proxyURL != nil {
		return nil, ErrHTTP3Proxy
	}
	dial, err := netx.TunnelDialer(opts)
	if err != nil {
		return nil, err
	}

	s := azuretls.NewSession()
	s.Browser = azuretls.Chrome
	s.UserAgent = UserAgent
	s.CookieJar = noJar{}
	s.Dial = dial
	s.TimeOut = sessionTimeout
	s.MaxRedirects = netx.MaxRedirects
	s.CheckRedirect = checkRedirect
	// Requests set InsecureSkipVerify, which only skips the session's
	// pinning dial. This turns verification back on, the normal way.
	roots := opts.RootCAs
	s.ModifyConfig = func(c *utls.Config) error {
		c.InsecureSkipVerify = false
		c.VerifyPeerCertificate = nil
		c.RootCAs = roots
		return nil
	}
	if http3 {
		// The HTTP/3 transport takes the session's InsecureSkipVerify
		// (false) and the host's roots. Force it for redirect hops too.
		if err := s.EnableHTTP3(); err != nil {
			s.Close()
			return nil, fmt.Errorf("netx/full: %w", err)
		}
		s.HTTP3Config.ForceHTTP3 = true
	}
	return &Client{sess: s, http3: http3}, nil
}

// Mode returns netx.ModeFull.
func (c *Client) Mode() string { return netx.ModeFull }

// HTTP3 reports whether the client uses HTTP/3.
func (c *Client) HTTP3() bool { return c.http3 }

// Close ends the session and its connections.
func (c *Client) Close() { c.sess.Close() }

type callState struct {
	setCookies []*http.Cookie
}

type callStateKey struct{}

func checkRedirect(req *azuretls.Request, via []*azuretls.Request) error {
	if len(via) > netx.MaxRedirects {
		return netx.ErrTooManyRedirects
	}
	if st, _ := req.Context().Value(callStateKey{}).(*callState); st != nil && req.Response != nil {
		st.setCookies = append(st.setCookies, setCookies(req.Response.Header)...)
	}
	return nil
}

// Do sends r and reads the whole response body, up to netx.MaxBodySize.
func (c *Client) Do(ctx context.Context, r *netx.Request) (*netx.Response, error) {
	method := r.Method
	if method == "" {
		method = http.MethodGet
	}
	if _, err := url.ParseRequestURI(r.URL); err != nil {
		return nil, fmt.Errorf("netx/full: %w", err)
	}
	st := &callState{}
	ctx = context.WithValue(ctx, callStateKey{}, st)
	req := &azuretls.Request{
		Method:           method,
		Url:              r.URL,
		OrderedHeaders:   orderedHeaders(r),
		DisableRedirects: r.NoRedirects,
		MaxRedirects:     netx.MaxRedirects,
		// Read the body here, with the cap, rather than in azuretls.
		IgnoreBody: true,
		// Skips the pinning dial only: see New.
		InsecureSkipVerify: true,
		ForceHTTP3:         c.http3,
	}
	if len(r.Body) > 0 {
		req.Body = r.Body
	}
	req.SetContext(ctx)

	resp, err := c.sess.Do(req)
	if err != nil {
		// azuretls-client replaces context errors with plain text.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("netx/full: %w", ctxErr)
		}
		if errors.Is(err, netx.ErrTooManyRedirects) {
			return nil, err
		}
		return nil, fmt.Errorf("netx/full: %w", err)
	}
	if resp.RawBody == nil {
		return nil, errors.New("netx/full: response has no body stream")
	}
	defer resp.RawBody.Close()

	header := http.Header(resp.Header)
	body, err := decodeBody(resp.RawBody, header.Get("Content-Encoding"))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("netx/full: %w", ctxErr)
		}
		return nil, err
	}
	proto := ""
	if resp.HttpResponse != nil {
		proto = resp.HttpResponse.Proto
	}
	return &netx.Response{
		StatusCode: resp.StatusCode,
		Proto:      proto,
		URL:        resp.Url,
		Header:     header,
		SetCookies: append(st.setCookies, setCookies(resp.Header)...),
		Body:       body,
	}, nil
}

// orderedHeaders merges the engine's headers into Chrome's, in Chrome's
// order. Headers Chrome does not send go just before priority.
func orderedHeaders(r *netx.Request) azuretls.OrderedHeaders {
	engine := map[string][]string{}
	for k, vs := range r.Header {
		k = strings.ToLower(k)
		if fixed[k] || len(vs) == 0 {
			continue
		}
		engine[k] = vs
	}
	if c := netx.CookieHeader(r.Cookies); c != "" {
		engine["cookie"] = []string{c}
	} else {
		delete(engine, "cookie")
	}

	var extra []string
	known := map[string]bool{}
	for _, h := range chromeHeaders {
		known[h[0]] = true
	}
	for k := range engine {
		if !known[k] {
			extra = append(extra, k)
		}
	}
	slices.Sort(extra)

	out := make(azuretls.OrderedHeaders, 0, len(chromeHeaders)+len(extra))
	for _, h := range chromeHeaders {
		name := h[0]
		if name == "priority" {
			for _, k := range extra {
				out = append(out, append([]string{k}, engine[k]...))
			}
		}
		if vs, ok := engine[name]; ok {
			out = append(out, append([]string{name}, vs...))
		} else if h[1] != "" {
			out = append(out, []string{name, h[1]})
		}
	}
	return out
}

// setCookies parses the Set-Cookie headers of a response with net/http's
// rules.
func setCookies(h fhttp.Header) []*http.Cookie {
	vs := h.Values("Set-Cookie")
	if len(vs) == 0 {
		return nil
	}
	return (&http.Response{Header: http.Header{"Set-Cookie": vs}}).Cookies()
}

// noJar is a cookie jar that keeps nothing.
type noJar struct{}

func (noJar) SetCookies(*url.URL, []*fhttp.Cookie) {}
func (noJar) Cookies(*url.URL) []*fhttp.Cookie     { return nil }
