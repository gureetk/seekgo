// SPDX-License-Identifier: AGPL-3.0-or-later

package imgproxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// The fetch limits, from the plan's image proxy design.
const (
	FetchTimeout = 10 * time.Second // whole fetch, redirects included
	// MaxBodyBytes is the largest picture, after any transfer decoding.
	// Only thumbnails pass through the proxy, and a fetch holds its
	// whole picture in memory: 2 MB, where the first design had 5.
	MaxBodyBytes  = 2 << 20
	MaxRedirects  = 3
	MaxConcurrent = 8 // fetches at a time
	// MaxPerHost is fetches at a time to one host name: 6, what a
	// browser allows itself. One images page asks for 35 thumbnails or
	// more, Brave's all from one host, and at 2 they took 3.6 s
	// (TestOneHostImagePage).
	MaxPerHost = 6
	// QueueTimeout bounds the wait for a free fetch slot.
	QueueTimeout = 10 * time.Second
)

// DefaultUserAgent is a current Firefox on Linux, the same string as
// netx.DefaultUserAgent. The proxy does not import netx, so bump both.
const DefaultUserAgent = "Mozilla/5.0 (X11; Linux x86_64; rv:159.0) Gecko/20100101 Firefox/159.0"

const acceptHeader = "image/avif,image/webp,image/png,image/jpeg,image/gif;q=0.9"

var (
	// ErrTooLarge means the body is over MaxBodyBytes.
	ErrTooLarge = errors.New("imgproxy: image too large")
	// ErrType means the Content-Type is not an allowed image type, or the
	// body does not start like one.
	ErrType = errors.New("imgproxy: not an allowed image type")
	// ErrUpstream means the image host answered with a status other
	// than 200.
	ErrUpstream = errors.New("imgproxy: upstream status")
	// ErrBusy means no fetch slot came free within QueueTimeout.
	ErrBusy = errors.New("imgproxy: too many fetches")
)

// imageTypes maps each allowed Content-Type to a check of the body's first
// bytes. SVG is not here: it can carry scripts.
var imageTypes = map[string]func([]byte) bool{
	"image/jpeg": isJPEG,
	"image/png":  isPNG,
	"image/gif":  isGIF,
	"image/webp": isWebP,
	"image/avif": isAVIF,
}

// typeAliases maps non-standard names some hosts send to the standard one,
// which is what the proxy serves.
var typeAliases = map[string]string{"image/jpg": "image/jpeg"}

func isJPEG(b []byte) bool { return len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF }
func isPNG(b []byte) bool  { return bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) }
func isGIF(b []byte) bool {
	return bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a"))
}
func isWebP(b []byte) bool {
	return len(b) >= 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WEBP"
}

// isAVIF checks for an ISO BMFF ftyp box whose major or compatible brands
// include avif (still image) or avis (image sequence).
func isAVIF(b []byte) bool {
	if len(b) < 16 || string(b[4:8]) != "ftyp" {
		return false
	}
	size := int(binary.BigEndian.Uint32(b[0:4]))
	if size < 16 || size > len(b) {
		size = min(len(b), 256)
	}
	isBrand := func(s string) bool { return s == "avif" || s == "avis" }
	if isBrand(string(b[8:12])) {
		return true
	}
	for i := 16; i+4 <= size; i += 4 {
		if isBrand(string(b[i : i+4])) {
			return true
		}
	}
	return false
}

// mediaType returns the allowed image type a Content-Type names, or "".
func mediaType(header string) string {
	mt, _, err := mime.ParseMediaType(header)
	if err != nil {
		return ""
	}
	if a, ok := typeAliases[mt]; ok {
		mt = a
	}
	if _, ok := imageTypes[mt]; !ok {
		return ""
	}
	return mt
}

// Image is a fetched image that passed every check.
type Image struct {
	ContentType string
	Body        []byte
}

// fetcher fetches images with its own HTTP client. It does not use netx:
// its dialer is the SSRF guard, and it sends no cookies, no Referer and no
// headers beyond User-Agent and Accept.
type fetcher struct {
	client       *http.Client
	transport    *http.Transport
	limit        *limiter
	userAgent    string
	timeout      time.Duration
	queueTimeout time.Duration
}

// fetcherOptions holds what tests swap out. The zero value is the
// production setup.
type fetcherOptions struct {
	resolver Resolver
	dial     func(ctx context.Context, network, addr string) (net.Conn, error)
	// rootCAs nil means the host's roots, with the embedded fallback from
	// internal/cacerts when the host has none (see cacerts.Install).
	rootCAs   *x509.CertPool
	userAgent string
}

func newFetcher(o fetcherOptions) *fetcher {
	if o.resolver == nil {
		o.resolver = net.DefaultResolver
	}
	if o.dial == nil {
		d := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second, Control: controlAddr}
		o.dial = d.DialContext
	}
	if o.userAgent == "" {
		o.userAgent = DefaultUserAgent
	}
	g := &guard{resolver: o.resolver, dial: o.dial}
	tr := &http.Transport{
		Proxy:                  nil, // never HTTP_PROXY: the guard must see the real address
		DialContext:            g.DialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: o.rootCAs},
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    5 * time.Second,
		ResponseHeaderTimeout:  FetchTimeout,
		MaxResponseHeaderBytes: 64 << 10,
		MaxIdleConns:           16,
		MaxIdleConnsPerHost:    MaxPerHost,
		IdleConnTimeout:        90 * time.Second,
	}
	client := &http.Client{
		Transport:     tr,
		Jar:           nil, // no cookies, ever
		CheckRedirect: checkRedirect,
	}
	return &fetcher{
		client:       client,
		transport:    tr,
		limit:        newLimiter(MaxConcurrent, MaxPerHost),
		userAgent:    o.userAgent,
		timeout:      FetchTimeout,
		queueTimeout: QueueTimeout,
	}
}

// checkRedirect allows MaxRedirects hops and checks each one like the
// first URL. net/http sets a Referer on a redirect before it calls this,
// so it is removed here.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > MaxRedirects {
		return fmt.Errorf("imgproxy: more than %d redirects", MaxRedirects)
	}
	req.Header.Del("Referer")
	req.Header.Del("Cookie")
	if err := normalizeURL(req.URL); err != nil {
		return err
	}
	req.Host = ""
	return nil
}

// Fetch gets target, which must already carry a good signature, and
// checks the answer: status 200, an allowed image type whose first bytes
// match, at most MaxBodyBytes, all within the fetch timeout.
func (f *fetcher) Fetch(ctx context.Context, target string) (*Image, error) {
	u, err := ParseTarget(target)
	if err != nil {
		return nil, err
	}
	if err := normalizeURL(u); err != nil {
		return nil, err
	}

	qctx, qcancel := context.WithTimeout(ctx, f.queueTimeout)
	release, err := f.limit.acquire(qctx, u.Hostname())
	qcancel()
	if err != nil {
		return nil, err
	}
	defer release()

	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadTarget, err)
	}
	req.Header.Set("User-Agent", f.userAgent)
	req.Header.Set("Accept", acceptHeader)
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w %d", ErrUpstream, resp.StatusCode)
	}
	ct := mediaType(resp.Header.Get("Content-Type"))
	if ct == "" {
		return nil, fmt.Errorf("%w: Content-Type %q", ErrType, resp.Header.Get("Content-Type"))
	}
	if resp.ContentLength > MaxBodyBytes {
		return nil, fmt.Errorf("%w: Content-Length %d", ErrTooLarge, resp.ContentLength)
	}
	body, err := readBody(resp.Body, resp.ContentLength)
	if err != nil {
		return nil, err
	}
	if len(body) > MaxBodyBytes {
		return nil, fmt.Errorf("%w: body over %d bytes", ErrTooLarge, MaxBodyBytes)
	}
	if !imageTypes[ct](body) {
		return nil, fmt.Errorf("%w: body does not start like %s", ErrType, ct)
	}
	return &Image{ContentType: ct, Body: body}, nil
}

// readBody reads at most MaxBodyBytes+1 bytes from r. When contentLength is
// known and within MaxBodyBytes it reads into a single buffer of that size
// plus one, avoiding io.ReadAll's doubling; the limit reader still bounds
// the read so a lying header gains nothing.
func readBody(r io.Reader, contentLength int64) ([]byte, error) {
	lr := io.LimitReader(r, MaxBodyBytes+1)
	if contentLength < 0 || contentLength > MaxBodyBytes {
		return io.ReadAll(lr)
	}
	buf := make([]byte, 0, contentLength+1)
	for {
		n, err := lr.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if err != nil {
			if err == io.EOF {
				return buf, nil
			}
			return buf, err
		}
		if len(buf) == cap(buf) {
			if len(buf) > MaxBodyBytes {
				return buf, nil
			}
			rest, err := io.ReadAll(lr)
			if err != nil {
				return nil, err
			}
			return append(buf, rest...), nil
		}
	}
}

// reason names an error's kind for the log, without the URL, which a
// *url.Error carries in its text.
func reason(err error) string {
	var ue *url.Error
	switch {
	case errors.Is(err, ErrBlocked):
		return "blocked"
	case errors.Is(err, ErrBadTarget):
		return "bad target"
	case errors.Is(err, ErrTooLarge):
		return "too large"
	case errors.Is(err, ErrType):
		return "not an allowed image"
	case errors.Is(err, ErrUpstream):
		return strings.TrimPrefix(err.Error(), "imgproxy: ")
	case errors.Is(err, ErrBusy):
		return "busy"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ue) && ue.Timeout():
		return "timeout"
	case errors.Is(err, errFetchPanic):
		return "panic"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return "fetch failed"
}

// status maps a fetch error to the proxy's answer.
func status(err error) int {
	var ue *url.Error
	switch {
	case errors.Is(err, ErrBlocked), errors.Is(err, ErrBadTarget):
		return http.StatusForbidden
	case errors.Is(err, ErrBusy):
		return http.StatusServiceUnavailable
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ue) && ue.Timeout():
		return http.StatusGatewayTimeout
	}
	return http.StatusBadGateway
}

// limiter caps fetches overall and per host name. A fetch takes its
// host's slot first, so a queue for one busy host does not hold global
// slots that other hosts could use.
type limiter struct {
	global  chan struct{}
	perHost int

	mu    sync.Mutex
	hosts map[string]*hostSlots
}

type hostSlots struct {
	ch   chan struct{}
	refs int
}

func newLimiter(global, perHost int) *limiter {
	return &limiter{
		global:  make(chan struct{}, global),
		perHost: perHost,
		hosts:   map[string]*hostSlots{},
	}
}

func (l *limiter) acquire(ctx context.Context, host string) (release func(), err error) {
	l.mu.Lock()
	h := l.hosts[host]
	if h == nil {
		h = &hostSlots{ch: make(chan struct{}, l.perHost)}
		l.hosts[host] = h
	}
	h.refs++
	l.mu.Unlock()

	drop := func() {
		l.mu.Lock()
		if h.refs--; h.refs == 0 {
			delete(l.hosts, host)
		}
		l.mu.Unlock()
	}
	select {
	case h.ch <- struct{}{}:
	case <-ctx.Done():
		drop()
		return nil, fmt.Errorf("%w: %v", ErrBusy, ctx.Err())
	}
	select {
	case l.global <- struct{}{}:
	case <-ctx.Done():
		<-h.ch
		drop()
		return nil, fmt.Errorf("%w: %v", ErrBusy, ctx.Err())
	}
	return func() {
		<-l.global
		<-h.ch
		drop()
	}, nil
}
