// SPDX-License-Identifier: AGPL-3.0-or-later

package mojeek

import (
	"context"
	"fmt"
	"net/http"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/netx"
)

// Engine is Mojeek as an engine.Engine: web search, up to MaxPages pages.
// Its searches carry the token of a background handshake. A search that
// finds no token does not wait: it fails at once with
// netx.ErrChallengeFailed, which lists Mojeek as unavailable for that
// search, and the handshake runs on its own.
type Engine struct {
	hs *netx.Handshake
}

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
// the first search. The returned function stops it.
func (e *Engine) Warm(c netx.Client) (stop func()) {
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
		if err := e.hs.Err(); err != nil {
			return nil, fmt.Errorf("mojeek: no token (last handshake: %v): %w", err, netx.ErrChallengeFailed)
		}
		return nil, fmt.Errorf("mojeek: no token yet: %w", netx.ErrChallengeFailed)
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
