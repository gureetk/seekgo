// SPDX-License-Identifier: AGPL-3.0-or-later

package netx

import (
	"context"
	"sync"
	"time"
)

// Handshake timings.
const (
	// DefaultHandshakeTimeout bounds one whole handshake.
	DefaultHandshakeTimeout = 30 * time.Second
	// HandshakeRetryFirst is the pause after a failed handshake before
	// the next one; it doubles with each failure in a row, up to
	// HandshakeRetryCap.
	HandshakeRetryFirst = time.Minute
	HandshakeRetryCap   = time.Hour
	// refreshMargin is how long before a token expires the next
	// handshake starts, at most; a short-lived token is refreshed when a
	// tenth of its life is left.
	refreshMargin = 5 * time.Minute
)

// Handshake keeps one engine's token in a TokenStore. It runs the engine's
// Solver in the background: when asked first, once for all the searches
// that find no token, again before the token expires, and again after the
// engine rejected it. A search never waits for it.
//
// After a failed handshake the next one waits HandshakeRetryFirst, then
// twice as long after each further failure, up to HandshakeRetryCap.
type Handshake struct {
	engine  string
	solver  Solver
	store   *TokenStore
	timeout time.Duration
	now     func() time.Time

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu        sync.Mutex
	client    Client
	running   bool
	closed    bool
	failures  int
	notBefore time.Time
	lastErr   error
	refresh   *time.Timer
}

// NewHandshake returns the handshake for the engine, which keeps the
// engine's token in store.
func NewHandshake(engine string, s Solver, store *TokenStore) *Handshake {
	ctx, cancel := context.WithCancel(context.Background())
	return &Handshake{
		engine: engine, solver: s, store: store,
		timeout: DefaultHandshakeTimeout, now: time.Now,
		ctx: ctx, cancel: cancel,
	}
}

// Start starts a handshake through c now, unless a valid token is stored
// or a handshake is running. The server calls it at startup.
func (h *Handshake) Start(c Client) { h.kick(c, false) }

// Token returns the engine's token at once. With no valid token it
// starts a handshake through c in the background, unless one is running
// or the last one failed too recently, and reports false.
func (h *Handshake) Token(c Client) (Token, bool) {
	if t, ok := h.store.Get(h.engine); ok {
		return t, true
	}
	h.kick(c, false)
	return Token{}, false
}

// Reject drops the token after the engine refused it, and starts a new
// handshake through c.
func (h *Handshake) Reject(c Client) {
	h.store.Delete(h.engine)
	h.kick(c, false)
}

// Err returns the error of the last handshake, or nil after a success.
func (h *Handshake) Err() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lastErr
}

// Close stops the handshake and waits for one that is running.
func (h *Handshake) Close() {
	h.mu.Lock()
	h.closed = true
	if h.refresh != nil {
		h.refresh.Stop()
	}
	h.mu.Unlock()
	h.cancel()
	h.wg.Wait()
}

// kick starts a handshake unless one is running, the handshake is closed,
// a valid token is stored (unless refresh), or a failure is too recent. c
// replaces the remembered client when it is not nil.
func (h *Handshake) kick(c Client, refresh bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c != nil {
		h.client = c
	}
	if h.closed || h.running || h.client == nil || h.now().Before(h.notBefore) {
		return
	}
	if !refresh {
		if _, ok := h.store.Get(h.engine); ok {
			return
		}
	}
	h.running = true
	h.wg.Add(1)
	go h.run(h.client)
}

func (h *Handshake) run(c Client) {
	defer h.wg.Done()
	ctx, cancel := context.WithTimeout(h.ctx, h.timeout)
	t, err := h.solver.Solve(ctx, c)
	cancel()

	h.mu.Lock()
	defer h.mu.Unlock()
	h.running = false
	h.lastErr = err
	if h.closed {
		return
	}
	now := h.now()
	if err != nil || !t.Valid(now) {
		if err == nil {
			h.lastErr = ErrChallengeFailed
		}
		h.failures++
		h.notBefore = now.Add(retryAfter(h.failures))
		return
	}
	h.failures, h.notBefore = 0, time.Time{}
	h.store.Set(h.engine, t)
	life := t.Expires.Sub(now)
	if h.refresh != nil {
		h.refresh.Stop()
	}
	h.refresh = time.AfterFunc(life-min(refreshMargin, life/10), func() { h.kick(nil, true) })
}

// retryAfter is the pause after n failed handshakes in a row.
func retryAfter(n int) time.Duration {
	d := HandshakeRetryFirst
	for i := 1; i < n && d < HandshakeRetryCap; i++ {
		d *= 2
	}
	return min(d, HandshakeRetryCap)
}
