// SPDX-License-Identifier: AGPL-3.0-or-later

package netx

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/gureetk/seekgo/internal/cacerts"
)

// Plain is the plain client mode: Go's own net/http.
type Plain struct {
	client *http.Client
	ua     string
}

var _ Client = (*Plain)(nil)

// NewPlain returns a plain client. Make one per distinct set of Options
// and keep it: it pools connections.
func NewPlain(opts Options) (*Plain, error) {
	// Register the embedded CA bundle as Go's fallback roots. It is used
	// only when the host has none. The server logs which is in use.
	if _, err := cacerts.Install(); err != nil {
		return nil, err
	}
	proxyURL, err := ParseProxy(opts.Proxy)
	if err != nil {
		return nil, err
	}
	dial, err := dialer(proxyURL, opts.ForceIPv4)
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{
		DialContext: dial,
		// A custom DialContext turns HTTP/2 off unless asked for. Go's
		// default client, which the transport check used, has it on.
		ForceAttemptHTTP2: true,
		TLSClientConfig: &tls.Config{
			RootCAs:    opts.RootCAs,
			MinVersion: tls.VersionTLS12,
		},
		TLSHandshakeTimeout:   handshakeTimeout,
		ExpectContinueTimeout: time.Second,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
	}
	if proxyURL != nil && (proxyURL.Scheme == "http" || proxyURL.Scheme == "https") {
		tr.Proxy = http.ProxyURL(proxyURL)
	}
	ua := opts.UserAgent
	if ua == "" {
		ua = DefaultUserAgent
	}
	return &Plain{
		client: &http.Client{Transport: tr, CheckRedirect: checkRedirect},
		ua:     ua,
	}, nil
}

// Mode returns ModePlain.
func (p *Plain) Mode() string { return ModePlain }

// callState carries one Do call's settings and findings through the
// shared http.Client's redirect hook.
type callState struct {
	noRedirects bool
	setCookies  []*http.Cookie
}

type callStateKey struct{}

func checkRedirect(req *http.Request, via []*http.Request) error {
	st, _ := req.Context().Value(callStateKey{}).(*callState)
	if st == nil {
		return http.ErrUseLastResponse
	}
	if st.noRedirects {
		// The 3xx response becomes the final one and Do records its
		// cookies there.
		return http.ErrUseLastResponse
	}
	if len(via) > MaxRedirects {
		return ErrTooManyRedirects
	}
	if req.Response != nil {
		st.setCookies = append(st.setCookies, req.Response.Cookies()...)
	}
	return nil
}

// Do sends req and reads the whole response body, up to MaxBodySize.
func (p *Plain) Do(ctx context.Context, r *Request) (*Response, error) {
	var body io.Reader
	if len(r.Body) > 0 {
		body = bytes.NewReader(r.Body)
	}
	st := &callState{noRedirects: r.NoRedirects}
	ctx = context.WithValue(ctx, callStateKey{}, st)
	req, err := http.NewRequestWithContext(ctx, r.method(), r.URL, body)
	if err != nil {
		return nil, fmt.Errorf("netx: %w", err)
	}
	if r.Header != nil {
		req.Header = r.Header.Clone()
	}
	// Go asks for gzip and decodes it only when Accept-Encoding is unset.
	// It cannot decode br or zstd.
	req.Header.Del("Accept-Encoding")
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", p.ua)
	}
	req.Header.Del("Cookie")
	if c := CookieHeader(r.Cookies); c != "" {
		req.Header.Set("Cookie", c)
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := ReadCapped(resp.Body, MaxBodySize)
	if err != nil {
		return nil, err
	}
	st.setCookies = append(st.setCookies, resp.Cookies()...)
	return &Response{
		StatusCode: resp.StatusCode,
		Proto:      resp.Proto,
		URL:        resp.Request.URL.String(),
		Header:     resp.Header,
		SetCookies: st.setCookies,
		Body:       b,
	}, nil
}

// ReadCapped reads all of r, or fails with ErrBodyTooLarge once it passes
// max bytes.
func ReadCapped(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, fmt.Errorf("netx: reading body: %w", err)
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%w (%d bytes)", ErrBodyTooLarge, max)
	}
	return b, nil
}
