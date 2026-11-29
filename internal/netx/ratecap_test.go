// SPDX-License-Identifier: AGPL-3.0-or-later

package netx

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRateCap(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	r := NewRateCap(20, time.Minute, DefaultRateBurst, func() time.Time { return now })
	for i := range DefaultRateBurst {
		if !r.Ready() || !r.Take() {
			t.Fatalf("token %d of the burst refused", i+1)
		}
	}
	if r.Ready() || r.Take() {
		t.Fatal("a token past the burst")
	}
	// 20 a minute is one every 3 s.
	now = now.Add(2999 * time.Millisecond)
	if r.Take() {
		t.Error("a token before 3 s")
	}
	now = now.Add(time.Millisecond)
	if !r.Ready() || !r.Ready() || !r.Take() {
		t.Error("no token after 3 s, or Ready took it")
	}
	if r.Take() {
		t.Error("two tokens after 3 s")
	}
	// A long wait fills the bucket to the burst, not past it.
	now = now.Add(time.Hour)
	n := 0
	for r.Take() {
		n++
	}
	if n != DefaultRateBurst {
		t.Errorf("%d tokens after an hour, want %d", n, DefaultRateBurst)
	}
	// A clock that goes back gives nothing and breaks nothing.
	now = now.Add(-time.Hour)
	if r.Take() {
		t.Error("a token from a clock going back")
	}
}

func TestRateCapOddValues(t *testing.T) {
	r := NewRateCap(0, time.Second, 0, nil)
	if !r.Take() || r.Take() {
		t.Error("a count or burst under 1 should act as 1")
	}
	fast := NewRateCap(1000, time.Nanosecond, 1, nil)
	if !fast.Take() {
		t.Error("no first token")
	}
}

func TestRateCapConcurrentUse(t *testing.T) {
	r := NewRateCap(1, time.Hour, 50, nil)
	var got atomic.Int64
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				if r.Take() {
					got.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	if got.Load() != 50 {
		t.Errorf("%d tokens taken, want 50", got.Load())
	}
}
