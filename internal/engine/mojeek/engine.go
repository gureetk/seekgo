// SPDX-License-Identifier: AGPL-3.0-or-later

package mojeek

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/netx"
)

// Engine is Mojeek as an engine.Engine: web search, up to MaxPages pages.
// Its searches carry the token of a background handshake. A search that
// finds no token does not wait: it fails at once, which lists Mojeek as
// unavailable for that search, and the handshake runs on its own. While
// fewer than FailuresForCaptcha handshakes in a row have failed, the
// failure is engine.ErrNotReady ("warming up"), which does not count
// against Mojeek's health; from then on it is netx.ErrChallengeFailed, a
// captcha.
type Engine struct {
	hs *netx.Handshake
}

// FailuresForCaptcha is how many failed handshakes in a row turn a search
// without a token from warming up into a captcha.
const FailuresForCaptcha = 3

var (
	_ engine.Engine = (*Engine)(nil)
	_ engine.Warmer = (*Engine)(nil)
)

// New returns the Mojeek engine, with an empty token store.
func New() *Engine {
	return &Engine{hs: netx.NewHandshake(Name, Solver{}, netx.NewTokenStore())}
}

// Info describes Mojeek.
func (*Engine) Info() engine.Info {
	return engine.Info{
		ID:         Name,
		Name:       "Mojeek",
		Categories: []engine.Category{engine.Web},
		MaxPage:    map[engine.Category]int{engine.Web: MaxPages},
	}
}

// Warm starts the handshake through c, so that a token is ready before
// the first search, and logs each handshake to log. The returned function
// stops it.
func (e *Engine) Warm(c netx.Client, log *slog.Logger) (stop func()) {
	e.hs.SetLogger(log)
	e.hs.Start(c)
	return e.hs.Close
}

// Search asks Mojeek for q with c and parses the answer.
//
// A 403 is Mojeek's block page and gives engine.ErrBlocked; a challenge in
// place of the results gives engine.ErrCaptcha. Either way the token may be
// the reason, so it is dropped and a new handshake starts.
func (e *Engine) Search(ctx context.Context, c netx.Client, q engine.Query) ([]engine.Result, error) {
	req, err := BuildRequest(q)
	if err != nil {
		return nil, err
	}
	tok, ok := e.hs.Token(c)
	if !ok {
		n, err := e.hs.Failures(), e.hs.Err()
		switch {
		case n >= FailuresForCaptcha:
			return nil, fmt.Errorf("mojeek: no token (last handshake: %v): %w", err, netx.ErrChallengeFailed)
		case err != nil:
			return nil, fmt.Errorf("mojeek: no token yet (%d failed handshakes, last: %v): %w", n, err, engine.ErrNotReady)
		}
		return nil, fmt.Errorf("mojeek: no token yet: %w", engine.ErrNotReady)
	}
	for k, v := range tok.Cookies {
		req.Cookies[k] = v
	}
	resp, err := c.Do(ctx, req)
	if err != nil {
		return nil, err
	}
	if (Solver{}).Challenged(resp) {
		e.hs.Reject(c)
		return nil, fmt.Errorf("mojeek: challenged with a token: %w", engine.ErrCaptcha)
	}
	if resp.StatusCode == http.StatusForbidden {
		e.hs.Reject(c)
	}
	if err := engine.CheckStatus(Name, resp); err != nil {
		return nil, err
	}
	return ParseWeb(resp.Body)
}
