// SPDX-License-Identifier: AGPL-3.0-or-later

package netx

import (
	"context"
	"errors"
	"maps"
	"sync"
	"time"
)

// ErrChallengeFailed is what a Solver returns, wrapped, when it cannot
// solve a challenge within its cap. The engine reports it as a captcha, so
// the health layer suspends the engine.
var ErrChallengeFailed = errors.New("netx: challenge not solved")

// Solver handles one engine's automatic proof-of-work challenge. Mojeek's
// ALTCHA solver is the first one. Human captchas are never solved: the
// engine detects them and is suspended.
//
// A handshake runs in the background, at startup and again before the
// token expires, never inside a search. A search that finds no valid token
// skips the engine and lists it as warming up.
type Solver interface {
	// Challenged reports whether resp is this solver's challenge page.
	Challenged(resp *Response) bool
	// Solve runs the whole handshake through c and returns the token it
	// earns. It gives up with an error wrapping ErrChallengeFailed when ctx
	// ends or its CPU cap is reached.
	Solve(ctx context.Context, c Client) (Token, error)
}

// Token is what a solved challenge earns: cookies to send with the
// engine's requests until Expires.
type Token struct {
	Cookies map[string]string
	Expires time.Time
}

// Valid reports whether the token has cookies and has not expired at now.
func (t Token) Valid(now time.Time) bool {
	return len(t.Cookies) > 0 && now.Before(t.Expires)
}

// TokenStore keeps one Token per engine, in memory only.
type TokenStore struct {
	mu     sync.Mutex
	tokens map[string]Token
	now    func() time.Time
}

// NewTokenStore returns an empty store.
func NewTokenStore() *TokenStore {
	return &TokenStore{tokens: map[string]Token{}, now: time.Now}
}

// Get returns the engine's token if it has a valid one. It drops an
// expired token. The returned cookie map is a copy.
func (s *TokenStore) Get(engine string) (Token, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tokens[engine]
	if !ok {
		return Token{}, false
	}
	if !t.Valid(s.now()) {
		delete(s.tokens, engine)
		return Token{}, false
	}
	t.Cookies = maps.Clone(t.Cookies)
	return t, true
}

// Set stores the engine's token, replacing any earlier one.
func (s *TokenStore) Set(engine string, t Token) {
	t.Cookies = maps.Clone(t.Cookies)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[engine] = t
}

// Delete drops the engine's token, for example after the engine rejected
// it.
func (s *TokenStore) Delete(engine string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tokens, engine)
}
