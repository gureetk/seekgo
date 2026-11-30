// SPDX-License-Identifier: AGPL-3.0-or-later

package netx

import (
	"context"
	"log/slog"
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
// that find no token, again before the token expires, again after the
// engine rejected it, and again after a failure. A search never waits for
// it.
//
// After a failed handshake the next one starts by itself once a pause is
// over: HandshakeRetryFirst, then twice as long after each further failure,
// up to HandshakeRetryCap. A search in the pause does not start one.
type Handshake struct {
	engine  string
	solver  Solver
	store   *TokenStore
	timeout time.Duration
	now     func() time.Time
	// after starts a timer; time.AfterFunc, or a fake in tests.
	after func(time.Duration, func()) *time.Timer

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu         sync.Mutex
	client     Client
	log        *slog.Logger
	retryFirst time.Duration
	retryCap   time.Duration
	running    bool
	closed     bool
	failures   int
	notBefore  time.Time
	lastErr    error
	// timer starts the next handshake: a refresh before the token
	// expires, or a retry after a failure. Close stops it.
	timer *time.Timer
}

// NewHandshake returns the handshake for the engine, which keeps the
// engine's token in store.
func NewHandshake(engine string, s Solver, store *TokenStore) *Handshake {
	ctx, cancel := context.WithCancel(context.Background())
	return &Handshake{
		engine: engine, solver: s, store: store,
		timeout: DefaultHandshakeTimeout, now: time.Now, after: time.AfterFunc,
		ctx: ctx, cancel: cancel,
		log:        slog.New(slog.DiscardHandler),
		retryFirst: HandshakeRetryFirst, retryCap: HandshakeRetryCap,
	}
}

// SetLogger sets where the handshake logs: each failed handshake at warn
// level, with the engine and the error, and each success at debug level.
// It never logs a token or a cookie. Without one it logs nothing.
func (h *Handshake) SetLogger(l *slog.Logger) {
	if l == nil {
		l = slog.New(slog.DiscardHandler)
	}
	h.mu.Lock()
	h.log = l
	h.mu.Unlock()
}

// SetRetry sets the pause after the first failed handshake and the most
// it doubles to: HandshakeRetryFirst and HandshakeRetryCap unless set.
// Tests use short ones.
func (h *Handshake) SetRetry(first, limit time.Duration) {
	h.mu.Lock()
	h.retryFirst, h.retryCap = first, max(first, limit)
	h.mu.Unlock()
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

// Failures returns how many handshakes in a row have failed: 0 before the
// first one ends and after a success.
func (h *Handshake) Failures() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.failures
}

// Close stops the handshake and its timer, and waits for one that is
// running.
func (h *Handshake) Close() {
	h.mu.Lock()
	h.closed = true
	if h.timer != nil {
		h.timer.Stop()
	}
	h.mu.Unlock()
	h.cancel()
	h.wg.Wait()
}

// kick starts a handshake unless one is running, the handshake is closed,
// a valid token is stored (unless refresh: the refresh timer and the retry
// timer run with one), or a failure is too recent (unless due: the retry
// timer says the pause is over). c replaces the remembered client when it
// is not nil.
func (h *Handshake) kick(c Client, refresh bool) { h.start(c, refresh, false) }

func (h *Handshake) start(c Client, refresh, due bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c != nil {
		h.client = c
	}
	if h.closed || h.running || h.client == nil || !due && h.now().Before(h.notBefore) {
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
		pause := retryAfter(h.failures, h.retryFirst, h.retryCap)
		h.notBefore = now.Add(pause)
		// The retry runs though a token may be stored: after a failed
		// refresh the old token is still valid, and it would run out
		// with no timer left if the retry gave way to it.
		h.setTimer(pause, func() { h.start(nil, true, true) })
		h.log.Warn("engine handshake failed", "engine", h.engine, "err", h.lastErr.Error(),
			"failures", h.failures, "retry_in", pause.String())
		return
	}
	h.failures, h.notBefore = 0, time.Time{}
	h.store.Set(h.engine, t)
	life := t.Expires.Sub(now)
	refresh := life - min(refreshMargin, life/10)
	h.setTimer(refresh, func() { h.kick(nil, true) })
	h.log.Debug("engine handshake done", "engine", h.engine, "refresh_in", refresh.Round(time.Second).String())
}

// setTimer replaces the timer with one that calls f after d. h.mu is held.
func (h *Handshake) setTimer(d time.Duration, f func()) {
	if h.timer != nil {
		h.timer.Stop()
	}
	h.timer = h.after(d, f)
}

// retryAfter is the pause after n failed handshakes in a row: first, then
// twice as long after each further one, up to limit.
func retryAfter(n int, first, limit time.Duration) time.Duration {
	d := first
	for i := 1; i < n && d < limit; i++ {
		d *= 2
	}
	return min(d, limit)
}
