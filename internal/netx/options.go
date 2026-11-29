// SPDX-License-Identifier: AGPL-3.0-or-later

package netx

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/net/proxy"
)

// Options configure a Client. The zero value is a usable default.
type Options struct {
	// UserAgent is the plain mode's User-Agent. Empty means
	// DefaultUserAgent. The full mode ignores it and sends its browser
	// profile's own.
	UserAgent string
	// Proxy is an optional proxy URL: http://, https://, socks5:// or
	// socks5h://, with optional user:password. Both SOCKS5 schemes let the
	// proxy resolve the host name. Empty means a direct connection. The
	// environment's HTTP_PROXY and similar are never used.
	Proxy string
	// ForceIPv4 dials IPv4 addresses only. With a proxy it applies to the
	// connection to the proxy.
	ForceIPv4 bool
	// RootCAs replaces the host's CA roots. Nil means the host's roots, or
	// the embedded fallback from internal/cacerts when the host has none.
	// Tests set it to trust their own servers.
	RootCAs *x509.CertPool
}

// Dial and handshake timeouts. A search's own deadline, from the context,
// is usually shorter.
const (
	dialTimeout      = 10 * time.Second
	handshakeTimeout = 10 * time.Second
	keepAlive        = 30 * time.Second
)

// ParseProxy checks a proxy URL and returns it parsed, or nil for "".
func ParseProxy(s string) (*url.URL, error) {
	if s == "" {
		return nil, nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("netx: proxy: %w", err)
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("netx: proxy %q: want http, https, socks5 or socks5h", redactProxy(u))
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("netx: proxy %q: no host", redactProxy(u))
	}
	return u, nil
}

// redactProxy hides a proxy password in error messages.
func redactProxy(u *url.URL) string {
	return u.Redacted()
}

// dialFunc is net.Dialer.DialContext's shape.
type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// baseDialer dials directly, IPv4 only if forced.
type baseDialer struct {
	d         *net.Dialer
	forceIPv4 bool
}

func newBaseDialer(forceIPv4 bool) *baseDialer {
	return &baseDialer{
		d:         &net.Dialer{Timeout: dialTimeout, KeepAlive: keepAlive},
		forceIPv4: forceIPv4,
	}
}

// network narrows tcp to tcp4 and udp to udp4 when IPv4 is forced.
func (b *baseDialer) network(network string) string {
	if !b.forceIPv4 {
		return network
	}
	switch network {
	case "tcp", "tcp6":
		return "tcp4"
	case "udp", "udp6":
		return "udp4"
	}
	return network
}

func (b *baseDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return b.d.DialContext(ctx, b.network(network), addr)
}

func (b *baseDialer) Dial(network, addr string) (net.Conn, error) {
	return b.DialContext(context.Background(), network, addr)
}

// dialer returns the function that opens TCP connections: through a SOCKS5
// proxy when one is set, otherwise direct. An HTTP proxy is not handled
// here: the transport sends requests to it, and this dials the proxy.
func dialer(proxyURL *url.URL, forceIPv4 bool) (dialFunc, error) {
	base := newBaseDialer(forceIPv4)
	if proxyURL == nil || (proxyURL.Scheme != "socks5" && proxyURL.Scheme != "socks5h") {
		return base.DialContext, nil
	}
	d, err := proxy.FromURL(proxyURL, base)
	if err != nil {
		return nil, fmt.Errorf("netx: proxy %q: %w", redactProxy(proxyURL), err)
	}
	cd, ok := d.(proxy.ContextDialer)
	if !ok {
		return nil, errors.New("netx: SOCKS5 dialer has no DialContext")
	}
	return cd.DialContext, nil
}

// TunnelDialer returns a function that opens a TCP connection to addr,
// directly or through opts.Proxy: SOCKS5, or an HTTP proxy's CONNECT
// method. The full mode uses it, because it does its own TLS on top.
func TunnelDialer(opts Options) (func(ctx context.Context, network, addr string) (net.Conn, error), error) {
	proxyURL, err := ParseProxy(opts.Proxy)
	if err != nil {
		return nil, err
	}
	if proxyURL == nil || proxyURL.Scheme == "socks5" || proxyURL.Scheme == "socks5h" {
		return dialer(proxyURL, opts.ForceIPv4)
	}
	base := newBaseDialer(opts.ForceIPv4)
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return connectTunnel(ctx, base, proxyURL, opts.RootCAs, addr)
	}, nil
}

// connectTunnel asks an HTTP or HTTPS proxy to CONNECT to addr.
func connectTunnel(ctx context.Context, base *baseDialer, p *url.URL, roots *x509.CertPool, addr string) (net.Conn, error) {
	paddr := p.Host
	if p.Port() == "" {
		port := "80"
		if p.Scheme == "https" {
			port = "443"
		}
		paddr = net.JoinHostPort(p.Hostname(), port)
	}
	conn, err := base.DialContext(ctx, "tcp", paddr)
	if err != nil {
		return nil, fmt.Errorf("netx: dialing proxy: %w", err)
	}
	if p.Scheme == "https" {
		tc := tls.Client(conn, &tls.Config{ServerName: p.Hostname(), RootCAs: roots, MinVersion: tls.VersionTLS12})
		if err := tc.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, fmt.Errorf("netx: proxy TLS: %w", err)
		}
		conn = tc
	}
	if d, ok := ctx.Deadline(); ok {
		conn.SetDeadline(d)
	} else {
		conn.SetDeadline(time.Now().Add(dialTimeout))
	}
	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: addr},
		Host:   addr,
		Header: http.Header{},
	}
	if u := p.User; u != nil {
		pw, _ := u.Password()
		req.SetBasicAuth(u.Username(), pw)
		req.Header["Proxy-Authorization"] = req.Header["Authorization"]
		delete(req.Header, "Authorization")
	}
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("netx: proxy CONNECT: %w", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("netx: proxy CONNECT: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("netx: proxy CONNECT to %s: %s", addr, resp.Status)
	}
	if br.Buffered() > 0 {
		conn.Close()
		return nil, errors.New("netx: proxy sent data before the tunnel opened")
	}
	conn.SetDeadline(time.Time{})
	return conn, nil
}
