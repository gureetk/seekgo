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
	"io"
	"log/slog"
	"net/http"
)

// Options configures a Proxy.
type Options struct {
	// Secret is server.secret. Empty means a random key for this run.
	Secret string
	// Log receives warnings. Nil discards them.
	Log *slog.Logger
}

// Proxy serves /img.
type Proxy struct {
	signer *Signer
	log    *slog.Logger
}

// New builds a proxy.
func New(opts Options) (*Proxy, error) {
	signer, err := NewSigner(opts.Secret)
	if err != nil {
		return nil, err
	}
	log := opts.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Proxy{signer: signer, log: log}, nil
}

// Sign returns the proxied URL for an image URL that the server produced,
// such as an engine's thumbnail.
func (p *Proxy) Sign(target string) (string, error) { return p.signer.Sign(target) }

// ServeHTTP serves GET /img. It refuses a missing or bad signature before
// doing anything else.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, err := p.signer.Verify(r.URL.Query())
	if err != nil {
		code := http.StatusForbidden
		if errors.Is(err, ErrNoSignature) {
			code = http.StatusBadRequest
		}
		fail(w, code)
		return
	}
	// The fetch arrives in the next step of M9.
	fail(w, http.StatusNotImplemented)
}

// fail writes a short plain-text error. It names the status only: the
// target URL and the reason stay out of the response.
func fail(w http.ResponseWriter, code int) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	http.Error(w, http.StatusText(code), code)
}
