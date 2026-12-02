// SPDX-License-Identifier: AGPL-3.0-or-later

// Package imgproxy serves image thumbnails through Seekgo, so the
// visitor's browser never contacts an image host and leaks neither its IP
// address nor a referrer to it.
//
// A proxied URL is /img?u=<base64url target>&s=<HMAC-SHA256 of u>, signed
// with a key derived from server.secret. The proxy refuses any request
// whose signature does not match, so it fetches only URLs the server
// itself produced.
package imgproxy

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"

	"github.com/gureetk/seekgo/internal/cacerts"
)

// CacheControl is sent with every image. A signed URL always names the
// same image, so browsers may keep it for a day.
const CacheControl = "public, max-age=86400"

// Options configures a Proxy.
type Options struct {
	// Secret is server.secret. Empty means a random key for this run.
	Secret string
	// CacheDir is imgproxy.cache_dir. Images are kept in its img
	// subdirectory. Empty, or a directory that cannot be written, means
	// no disk cache.
	CacheDir string
	// Log receives warnings. Nil discards them.
	Log *slog.Logger
	// UserAgent is sent with every image fetch: outbound.user_agent.
	// Empty means DefaultUserAgent.
	UserAgent string
}

// Proxy serves /img.
type Proxy struct {
	signer *Signer
	fetch  *fetcher
	cache  *Cache // nil when there is no disk cache
	log    *slog.Logger
}

// New builds a proxy. Its fetch takes CA roots from the host, or from the
// bundle embedded in internal/cacerts when the host has none.
func New(opts Options) (*Proxy, error) {
	if _, err := cacerts.Install(); err != nil {
		return nil, fmt.Errorf("imgproxy: %w", err)
	}
	return newProxy(opts, fetcherOptions{})
}

func newProxy(opts Options, fo fetcherOptions) (*Proxy, error) {
	signer, err := NewSigner(opts.Secret)
	if err != nil {
		return nil, err
	}
	log := opts.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if fo.userAgent == "" {
		fo.userAgent = opts.UserAgent
	}
	return &Proxy{signer: signer, fetch: newFetcher(fo), cache: OpenCache(opts.CacheDir, log), log: log}, nil
}

// Sign returns the proxied URL for an image URL that the server produced,
// such as an engine's thumbnail.
func (p *Proxy) Sign(target string) (string, error) { return p.signer.Sign(target) }

// ServeHTTP serves GET /img. It refuses a missing or bad signature before
// doing anything else.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	target, err := p.signer.Verify(r.URL.Query())
	if err != nil {
		code := http.StatusForbidden
		if errors.Is(err, ErrNoSignature) {
			code = http.StatusBadRequest
		}
		fail(w, code)
		return
	}
	if cf, ok := p.cache.openCached(target); ok {
		defer cf.Close()
		serveCached(w, cf)
		return
	}
	img, err := p.fetch.Fetch(r.Context(), target)
	if err != nil {
		p.log.Debug("image fetch failed", "host", hostOf(target), "reason", reason(err))
		fail(w, status(err))
		return
	}
	serveImage(w, img)
	p.cache.Put(target, img)
}

func writeImageHeaders(w http.ResponseWriter, contentType string, size int64) {
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Length", strconv.FormatInt(size, 10))
	h.Set("Cache-Control", CacheControl)
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
}

func serveImage(w http.ResponseWriter, img *Image) {
	writeImageHeaders(w, img.ContentType, int64(len(img.Body)))
	w.Write(img.Body)
}

func serveCached(w http.ResponseWriter, cf *cachedFile) {
	writeImageHeaders(w, cf.contentType, cf.size)
	io.Copy(w, io.LimitReader(cf.file, cf.size))
}

// hostOf gives the host for the log. The rest of the URL stays out: an
// engine's thumbnail URL can carry the original image's address.
func hostOf(target string) string {
	if u, err := url.Parse(target); err == nil {
		return u.Hostname()
	}
	return ""
}

// fail writes a short plain-text error. It names the status only: the
// target URL and the reason stay out of the response.
func fail(w http.ResponseWriter, code int) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	http.Error(w, http.StatusText(code), code)
}
