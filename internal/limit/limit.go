// SPDX-License-Identifier: AGPL-3.0-or-later

// Package limit holds the visitor limits: a token bucket for each client
// address, in a bounded table kept in memory only, and a cap on how many
// searches ask engines at the same time.
package limit

import (
	"container/list"
	"context"
	"errors"
	"math"
	"net/netip"
	"sync"
	"time"
)

// Defaults for the address table.
const (
	// IdleAfter is how long an address is kept without a request. Every
	// bucket in use is full again well before this, so forgetting one
	// loses nothing.
	IdleAfter = 10 * time.Minute
	// MaxAddresses bounds the table; past it the address seen longest ago
	// goes.
	MaxAddresses = 20000
)

// Key is the address a bucket belongs to: an IPv4 address, or the /64 of
// an IPv6 address, since one host is usually given a whole /64.
type Key = netip.Prefix

// KeyOf returns the bucket key for a client address.
func KeyOf(a netip.Addr) Key {
	a = a.Unmap()
	if a.Is6() {
		p, _ := a.WithZone("").Prefix(64)
		return p
	}
	return netip.PrefixFrom(a, a.BitLen())
}

// Limiter is a token bucket for each address: each holds up to burst
// tokens, a request takes one, and they come back at n per period. It is
// safe for concurrent use.
//
// Each bucket keeps the time at which it will be full again (the
// theoretical arrival time of the generic cell rate algorithm), so the
// arithmetic is in whole nanoseconds and a Retry-After is exact.
type Limiter struct {
	every time.Duration // for one token to come back
	burst int
	idle  time.Duration
	max   int
	now   func() time.Time

	mu      sync.Mutex
	entries map[Key]*list.Element
	// lru holds *bucket, the most recently used at the front.
	lru *list.List
}

type bucket struct {
	key Key
	// full is when the bucket holds burst tokens again: each request
	// taken moves it on by every.
	full time.Time
	last time.Time
}

// New returns a limiter of n requests per period with this burst, with
// the default table bounds. now is time.Now when nil.
func New(n int, per time.Duration, burst int, now func() time.Time) *Limiter {
	return NewSized(n, per, burst, IdleAfter, MaxAddresses, now)
}

// NewSized is New with the table bounds given.
func NewSized(n int, per time.Duration, burst int, idle time.Duration, maxAddrs int, now func() time.Time) *Limiter {
	if now == nil {
		now = time.Now
	}
	n, burst, maxAddrs = max(n, 1), max(burst, 1), max(maxAddrs, 1)
	return &Limiter{
		every:   max(per/time.Duration(n), 1),
		burst:   burst,
		idle:    idle,
		max:     maxAddrs,
		now:     now,
		entries: map[Key]*list.Element{},
		lru:     list.New(),
	}
}

// Allow takes a token for key. When there is none it returns false and
// how long until one is back.
func (l *Limiter) Allow(key Key) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.forgetIdle(now)
	var b *bucket
	if el, ok := l.entries[key]; ok {
		b = el.Value.(*bucket)
		l.lru.MoveToFront(el)
	} else {
		b = &bucket{key: key}
		l.entries[key] = l.lru.PushFront(b)
		for l.lru.Len() > l.max {
			l.remove(l.lru.Back())
		}
	}
	b.last = now
	if b.full.Before(now) {
		b.full = now
	}
	// A token is there while the bucket is less than a whole burst
	// short of full.
	if over := b.full.Sub(now) - time.Duration(l.burst-1)*l.every; over > 0 {
		return false, over
	}
	b.full = b.full.Add(l.every)
	return true, 0
}

// forgetIdle drops the addresses with no request for l.idle. l.mu must be
// held.
func (l *Limiter) forgetIdle(now time.Time) {
	for el := l.lru.Back(); el != nil; el = l.lru.Back() {
		if now.Sub(el.Value.(*bucket).last) < l.idle {
			return
		}
		l.remove(el)
	}
}

func (l *Limiter) remove(el *list.Element) {
	l.lru.Remove(el)
	delete(l.entries, el.Value.(*bucket).key)
}

// Len returns how many addresses the table holds.
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lru.Len()
}

// ErrBusy is what Slots.Acquire returns when no place came free in time.
var ErrBusy = errors.New("limit: every search place is taken")

// Slots caps how many searches ask engines at the same time.
type Slots struct {
	ch chan struct{}
}

// NewSlots returns n places.
func NewSlots(n int) *Slots {
	return &Slots{ch: make(chan struct{}, max(n, 1))}
}

// Acquire takes a place, waiting up to wait for one. It returns a function
// that gives the place back, ErrBusy when none came free in time, or ctx's
// error when ctx ended first.
func (s *Slots) Acquire(ctx context.Context, wait time.Duration) (release func(), err error) {
	select {
	case s.ch <- struct{}{}:
		return s.release, nil
	default:
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case s.ch <- struct{}{}:
		return s.release, nil
	case <-t.C:
		return nil, ErrBusy
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Slots) release() { <-s.ch }

// RetryAfter is a Retry-After value in whole seconds, at least 1.
func RetryAfter(d time.Duration) int {
	return max(1, int(math.Ceil(d.Seconds())))
}
