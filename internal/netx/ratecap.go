// SPDX-License-Identifier: AGPL-3.0-or-later

package netx

import (
	"sync"
	"time"
)

// DefaultRateBurst is how many requests an engine may send at once before
// outbound.rate holds it back.
const DefaultRateBurst = 5

// RateCap is a token bucket on one engine's outbound searches: it holds up
// to burst tokens and refills at n per period. A search with no token for
// an engine leaves that engine out. It is safe for concurrent use.
type RateCap struct {
	every time.Duration // the time one token takes to come back
	burst float64
	now   func() time.Time

	mu     sync.Mutex
	tokens float64
	last   time.Time
}

// NewRateCap returns a full bucket of burst tokens that refills at n per
// per. now is the clock; nil means time.Now.
func NewRateCap(n int, per time.Duration, burst int, now func() time.Time) *RateCap {
	if now == nil {
		now = time.Now
	}
	n, burst = max(n, 1), max(burst, 1)
	return &RateCap{
		every:  max(per/time.Duration(n), 1),
		burst:  float64(burst),
		now:    now,
		tokens: float64(burst),
		last:   now(),
	}
}

// refill adds the tokens that came back since the last call. r.mu must
// be held.
func (r *RateCap) refill() {
	now := r.now()
	if d := now.Sub(r.last); d > 0 {
		r.tokens = min(r.burst, r.tokens+float64(d)/float64(r.every))
	}
	r.last = now
}

// Ready reports whether a token is there now, without taking it.
func (r *RateCap) Ready() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refill()
	return r.tokens >= 1
}

// Take takes a token if one is there, and reports whether it did.
func (r *RateCap) Take() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refill()
	if r.tokens < 1 {
		return false
	}
	r.tokens--
	return true
}
