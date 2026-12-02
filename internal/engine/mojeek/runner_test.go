// SPDX-License-Identifier: AGPL-3.0-or-later

package mojeek

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/netx"
)

// fakeSolver counts its calls. Each call waits for release (when set) or
// for its context, then answers with tok or err.
type fakeSolver struct {
	calls   atomic.Int64
	release chan struct{}
	mu      sync.Mutex
	tok     Token
	err     error
}

func (s *fakeSolver) solve(ctx context.Context, _ netx.Client) (Token, error) {
	s.calls.Add(1)
	if s.release != nil {
		select {
		case <-s.release:
		case <-ctx.Done():
			return Token{}, ctx.Err()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tok, s.err
}

func (s *fakeSolver) answer(tok Token, err error) {
	s.mu.Lock()
	s.tok, s.err = tok, err
	s.mu.Unlock()
}

type nopClient struct{}

func (nopClient) Do(context.Context, *netx.Request) (*netx.Response, error) {
	return nil, errors.New("no network")
}

// idle waits until no handshake runs.
func idle(t *testing.T, h *handshake) {
	t.Helper()
	for i := 0; i < 500; i++ {
		h.mu.Lock()
		r := h.running
		h.mu.Unlock()
		if !r {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("the handshake never finished")
}

func makeToken(life time.Duration) Token {
	return Token{Cookies: map[string]string{"chllg": "t"}, Expires: time.Now().Add(life)}
}

// Token cloning, expiry, deletion, and empty-cookie validation.
func TestHandshakeTokenStorage(t *testing.T) {
	s := &fakeSolver{}
	h := newHandshake(s.solve)
	defer h.Close()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return now }

	if _, ok := h.storedToken(); ok {
		t.Fatal("empty handshake returned a token")
	}
	cookies := map[string]string{"chllg": "tok"}
	h.mu.Lock()
	h.setTokenLocked(Token{Cookies: cookies, Expires: now.Add(time.Hour)})
	h.mu.Unlock()
	cookies["chllg"] = "changed"
	tok, ok := h.storedToken()
	if !ok || tok.Cookies["chllg"] != "tok" {
		t.Fatalf("got %v %v", tok, ok)
	}
	tok.Cookies["chllg"] = "changed"
	if tok, _ := h.storedToken(); tok.Cookies["chllg"] != "tok" {
		t.Error("storedToken returned the stored map")
	}

	now = now.Add(time.Hour)
	if _, ok := h.storedToken(); ok {
		t.Error("expired token returned")
	}
	h.mu.Lock()
	h.setTokenLocked(Token{Cookies: cookies, Expires: now.Add(time.Hour)})
	h.tok, h.hasTok = Token{}, false
	h.mu.Unlock()
	if _, ok := h.storedToken(); ok {
		t.Error("deleted token returned")
	}
	if (Token{Expires: now.Add(time.Hour)}).Valid(now) {
		t.Error("token with no cookies is valid")
	}
}

// Searches that find no token answer at once, and one handshake serves
// them all.
func TestHandshakeOnceForAll(t *testing.T) {
	s := &fakeSolver{release: make(chan struct{})}
	s.answer(makeToken(time.Hour), nil)
	h := newHandshake(s.solve)
	defer h.Close()

	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok := h.Token(nopClient{}); ok {
				t.Error("a token before the handshake ended")
			}
		}()
	}
	wg.Wait()
	if d := time.Since(start); d > time.Second {
		t.Errorf("searches waited %v for the handshake", d)
	}
	close(s.release)
	idle(t, h)
	if n := s.calls.Load(); n != 1 {
		t.Errorf("%d handshakes, want 1", n)
	}
	if tok, ok := h.Token(nopClient{}); !ok || tok.Cookies["chllg"] != "t" {
		t.Errorf("after the handshake: %v %v", tok, ok)
	}
	if n := s.calls.Load(); n != 1 {
		t.Errorf("a valid token started another handshake (%d)", n)
	}
}

// Start runs the handshake before any search asks.
func TestHandshakeStart(t *testing.T) {
	s := &fakeSolver{}
	s.answer(makeToken(time.Hour), nil)
	h := newHandshake(s.solve)
	defer h.Close()
	h.Start(nopClient{})
	idle(t, h)
	if _, ok := h.Token(nil); !ok || s.calls.Load() != 1 {
		t.Errorf("no token after Start (%d calls)", s.calls.Load())
	}
}

// A failed handshake is not repeated at once: the next one waits, longer
// after each failure in a row.
func TestHandshakeFailureWaits(t *testing.T) {
	s := &fakeSolver{}
	s.answer(Token{}, netx.ErrChallengeFailed)
	h := newHandshake(s.solve)
	defer h.Close()
	var mu sync.Mutex
	now := time.Now()
	h.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }

	h.Token(nopClient{})
	idle(t, h)
	if !errors.Is(h.Err(), netx.ErrChallengeFailed) {
		t.Errorf("Err = %v", h.Err())
	}
	h.Token(nopClient{})
	idle(t, h)
	if n := s.calls.Load(); n != 1 {
		t.Fatalf("%d handshakes right after a failure, want 1", n)
	}
	advance(handshakeRetryFirst)
	h.Token(nopClient{})
	idle(t, h)
	if n := s.calls.Load(); n != 2 {
		t.Fatalf("%d handshakes after the first pause, want 2", n)
	}
	advance(handshakeRetryFirst) // the second pause is twice as long
	h.Token(nopClient{})
	idle(t, h)
	if n := s.calls.Load(); n != 2 {
		t.Fatalf("%d handshakes, want 2: the pause doubles", n)
	}
	advance(handshakeRetryFirst)
	s.answer(makeToken(time.Hour), nil)
	h.Token(nopClient{})
	idle(t, h)
	if _, ok := h.Token(nopClient{}); !ok || h.Err() != nil {
		t.Errorf("no token after a success: %v", h.Err())
	}

	for n, want := range map[int]time.Duration{1: time.Minute, 2: 2 * time.Minute, 4: 8 * time.Minute, 7: time.Hour, 50: time.Hour} {
		if got := retryAfter(n, handshakeRetryFirst, handshakeRetryCap); got != want {
			t.Errorf("retryAfter(%d) = %v, want %v", n, got, want)
		}
	}
}

// A token is refreshed before it expires, and a rejected token is dropped
// and replaced.
func TestHandshakeRefreshAndReject(t *testing.T) {
	s := &fakeSolver{}
	s.answer(makeToken(200*time.Millisecond), nil)
	h := newHandshake(s.solve)
	h.Start(nopClient{})
	deadline := time.Now().Add(2 * time.Second)
	for s.calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := s.calls.Load(); n < 2 {
		t.Fatalf("the token was not refreshed before it expired (%d handshakes)", n)
	}
	h.Close()

	s = &fakeSolver{}
	s.answer(makeToken(time.Hour), nil)
	h = newHandshake(s.solve)
	defer h.Close()
	h.Start(nopClient{})
	idle(t, h)
	h.Reject(nil)
	idle(t, h)
	if n := s.calls.Load(); n != 2 {
		t.Errorf("%d handshakes, want 2: Reject starts one", n)
	}
	if _, ok := h.Token(nil); !ok {
		t.Error("no token after the new handshake")
	}
}

// Close stops a running handshake and no new one starts.
func TestHandshakeClose(t *testing.T) {
	s := &fakeSolver{release: make(chan struct{})}
	h := newHandshake(s.solve)
	h.Start(nopClient{})
	done := make(chan struct{})
	go func() { h.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not stop the running handshake")
	}
	h.Token(nopClient{})
	if n := s.calls.Load(); n != 1 {
		t.Errorf("%d handshakes, want 1: none after Close", n)
	}
}

// waitFor waits until cond holds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// A failed handshake is tried again when the pause is over, with no
// search to ask for it, and the pause doubles with each failure in a row.
// Failures counts them; a success resets it. Close stops the timer.
func TestHandshakeRetriesByItself(t *testing.T) {
	s := &fakeSolver{}
	s.answer(Token{}, netx.ErrChallengeFailed)
	h := newHandshake(s.solve)
	var mu sync.Mutex
	var pauses []time.Duration
	h.after = func(d time.Duration, f func()) *time.Timer {
		mu.Lock()
		pauses = append(pauses, d)
		mu.Unlock()
		return time.AfterFunc(time.Millisecond, f) // the pause, made short
	}
	if n := h.Failures(); n != 0 {
		t.Errorf("Failures before any handshake = %d", n)
	}
	h.Start(nopClient{})
	waitFor(t, "three handshakes", func() bool { return s.calls.Load() >= 3 })
	idle(t, h)
	if n := h.Failures(); n < 3 {
		t.Errorf("Failures = %d after %d failed handshakes", n, s.calls.Load())
	}
	mu.Lock()
	got := append([]time.Duration(nil), pauses[:3]...)
	mu.Unlock()
	if want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute}; !slices.Equal(got, want) {
		t.Errorf("pauses %v, want %v", got, want)
	}

	s.answer(makeToken(time.Hour), nil)
	waitFor(t, "a token", func() bool { _, ok := h.storedToken(); return ok })
	idle(t, h)
	if n := h.Failures(); n != 0 || h.Err() != nil {
		t.Errorf("after a success: Failures %d, Err %v", n, h.Err())
	}

	// After Close no timer starts another handshake.
	s.answer(Token{}, netx.ErrChallengeFailed)
	h.Reject(nil)
	idle(t, h)
	h.Close()
	n := s.calls.Load()
	time.Sleep(20 * time.Millisecond)
	if m := s.calls.Load(); m != n {
		t.Errorf("%d handshakes after Close", m-n)
	}
}

// netx-1: a refresh that fails is tried again when the pause is over,
// though the old token is still valid then. The retry used to start
// nothing and leave no timer, so the token ran out and the next search
// found none.
func TestHandshakeRetriesAFailedRefresh(t *testing.T) {
	s := &fakeSolver{}
	s.answer(makeToken(time.Hour), nil)
	h := newHandshake(s.solve)
	defer h.Close()
	// The timers never run by themselves: the test calls the last one.
	var mu sync.Mutex
	var timers []func()
	h.after = func(_ time.Duration, f func()) *time.Timer {
		mu.Lock()
		timers = append(timers, f)
		mu.Unlock()
		stopped := time.NewTimer(time.Hour)
		stopped.Stop()
		return stopped
	}
	set := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(timers)
	}
	fire := func() {
		mu.Lock()
		f := timers[len(timers)-1]
		mu.Unlock()
		f()
	}
	done := func(what string, calls int64) {
		t.Helper()
		waitFor(t, what, func() bool { return s.calls.Load() >= calls })
		idle(t, h)
	}

	h.Start(nopClient{})
	done("the first handshake", 1)
	first, ok := h.storedToken()
	if !ok || set() != 1 {
		t.Fatalf("after the first handshake: token %v, %d timers", ok, set())
	}

	// The refresh fails while the first token has most of its hour left.
	s.answer(Token{}, netx.ErrChallengeFailed)
	fire()
	done("the refresh", 2)
	if _, ok := h.storedToken(); !ok || h.Failures() != 1 || set() != 2 {
		t.Fatalf("after the failed refresh: token %v, Failures %d, %d timers", ok, h.Failures(), set())
	}

	// The pause is over: the retry runs, with the old token still valid,
	// stores the new one and sets the next refresh.
	fresh := makeToken(2 * time.Hour)
	s.answer(fresh, nil)
	fire()
	done("the retry of the refresh", 3)
	got, ok := h.storedToken()
	if !ok || !got.Expires.Equal(fresh.Expires) || got.Expires.Equal(first.Expires) {
		t.Errorf("after the retry: token %v, expires %v, want the new one of %v", ok, got.Expires, fresh.Expires)
	}
	if h.Failures() != 0 || h.Err() != nil || set() != 3 {
		t.Errorf("after the retry: Failures %d, Err %v, %d timers; want a refresh timer set", h.Failures(), h.Err(), set())
	}
}

// A failed handshake is logged at warn level with the engine and the
// error, a success at debug level, and neither shows the token.
func TestHandshakeLogs(t *testing.T) {
	var buf bytes.Buffer
	var mu sync.Mutex
	log := slog.New(slog.NewTextHandler(&lockedWriter{w: &buf, mu: &mu}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := &fakeSolver{}
	s.answer(Token{}, errors.New("mojeek: altcha: verify answered HTTP 403: challenge failed"))
	h := newHandshake(s.solve)
	h.SetLogger(log)
	h.after = func(_ time.Duration, f func()) *time.Timer { return time.AfterFunc(time.Hour, f) }
	defer h.Close()
	h.Start(nopClient{})
	idle(t, h)
	s.answer(Token{Cookies: map[string]string{"chllg": "secret-token-value"}, Expires: time.Now().Add(time.Hour)}, nil)
	h.mu.Lock()
	h.notBefore = time.Time{}
	h.mu.Unlock()
	h.Token(nopClient{})
	idle(t, h)

	mu.Lock()
	out := buf.String()
	mu.Unlock()
	for _, want := range []string{
		`level=WARN msg="engine handshake failed" engine=mojeek err="mojeek: altcha: verify answered HTTP 403: challenge failed" failures=1 retry_in=1m0s`,
		`level=DEBUG msg="engine handshake done" engine=mojeek refresh_in=55m0s`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "secret-token-value") || strings.Contains(out, "chllg") {
		t.Errorf("the log shows the token:\n%s", out)
	}
}

// lockedWriter lets the handshake's goroutine and the test share a buffer.
type lockedWriter struct {
	w  *bytes.Buffer
	mu *sync.Mutex
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
