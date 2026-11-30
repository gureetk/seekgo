// SPDX-License-Identifier: AGPL-3.0-or-later

package limit

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"testing"
	"time"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func key(s string) Key { return KeyOf(netip.MustParseAddr(s)) }

func TestBurstAndRefill(t *testing.T) {
	c := newClock()
	l := New(30, time.Minute, 10, c.now) // a token every 2 s
	k := key("192.0.2.1")
	for i := 0; i < 10; i++ {
		if ok, _ := l.Allow(k); !ok {
			t.Fatalf("request %d refused within the burst", i+1)
		}
	}
	ok, wait := l.Allow(k)
	if ok || wait != 2*time.Second {
		t.Fatalf("11th: ok %v, wait %s", ok, wait)
	}
	// A refused request takes nothing.
	c.add(time.Second)
	if ok, wait := l.Allow(k); ok || wait != time.Second {
		t.Fatalf("after 1 s: ok %v, wait %s", ok, wait)
	}
	c.add(time.Second)
	if ok, _ := l.Allow(k); !ok {
		t.Fatal("refused after the token came back")
	}
	if ok, _ := l.Allow(k); ok {
		t.Fatal("two tokens from 2 s")
	}
	// Another address has its own bucket.
	if ok, _ := l.Allow(key("192.0.2.2")); !ok {
		t.Fatal("a second address shares the first's bucket")
	}
	// A long pause fills the bucket to the burst, not past it.
	c.add(time.Hour)
	n := 0
	for {
		if ok, _ := l.Allow(k); !ok {
			break
		}
		n++
	}
	if n != 10 {
		t.Errorf("%d tokens after an hour, want the burst of 10", n)
	}
}

func TestRetryAfter(t *testing.T) {
	for d, want := range map[time.Duration]int{0: 1, time.Millisecond: 1, time.Second: 1, 1001 * time.Millisecond: 2, 100 * time.Millisecond * 25: 3} {
		if got := RetryAfter(d); got != want {
			t.Errorf("RetryAfter(%s) = %d, want %d", d, got, want)
		}
	}
}

func TestKeyOf(t *testing.T) {
	for in, want := range map[string]string{
		"192.0.2.1":                   "192.0.2.1/32",
		"::ffff:192.0.2.1":            "192.0.2.1/32",
		"2001:db8:1:2:3:4:5:6":        "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::1":        "2001:db8:1:2::/64",
		"fe80::1%eth0":                "fe80::/64",
		"2001:db8:1:3::1":             "2001:db8:1:3::/64",
		"::1":                         "::/64",
		"2001:0db8:0001:0002:0:0:0:0": "2001:db8:1:2::/64",
	} {
		if got := KeyOf(netip.MustParseAddr(in)).String(); got != want {
			t.Errorf("KeyOf(%s) = %s, want %s", in, got, want)
		}
	}
}

// Two addresses in one IPv6 /64 share a bucket.
func TestIPv6SharesSlash64(t *testing.T) {
	l := New(1, time.Hour, 1, newClock().now)
	if ok, _ := l.Allow(key("2001:db8:1:2::1")); !ok {
		t.Fatal("first refused")
	}
	if ok, _ := l.Allow(key("2001:db8:1:2:aaaa::9")); ok {
		t.Error("another address in the same /64 has its own bucket")
	}
	if ok, _ := l.Allow(key("2001:db8:1:3::1")); !ok {
		t.Error("the next /64 shares the bucket")
	}
}

func TestTableForgetsIdle(t *testing.T) {
	c := newClock()
	l := NewSized(1, time.Hour, 1, 10*time.Minute, 100, c.now)
	l.Allow(key("192.0.2.1"))
	c.add(5 * time.Minute)
	l.Allow(key("192.0.2.2"))
	if n := l.Len(); n != 2 {
		t.Fatalf("%d addresses", n)
	}
	c.add(5 * time.Minute) // .1 idle for 10 minutes, .2 for 5
	l.Allow(key("192.0.2.3"))
	if n := l.Len(); n != 2 {
		t.Errorf("%d addresses after .1 went idle, want 2", n)
	}
	// .1 starts again with a full bucket.
	if ok, _ := l.Allow(key("192.0.2.1")); !ok {
		t.Error("a forgotten address is still limited")
	}
	c.add(time.Hour)
	l.Allow(key("192.0.2.9"))
	if n := l.Len(); n != 1 {
		t.Errorf("%d addresses after an hour, want 1", n)
	}
}

func TestTableBounded(t *testing.T) {
	c := newClock()
	l := NewSized(1, time.Hour, 1, time.Hour, 3, c.now)
	for i := 1; i <= 3; i++ {
		l.Allow(key(fmt.Sprintf("192.0.2.%d", i)))
		c.add(time.Second)
	}
	// .1 is used again, so .2 is now the oldest.
	l.Allow(key("192.0.2.1"))
	l.Allow(key("192.0.2.4"))
	if n := l.Len(); n != 3 {
		t.Fatalf("%d addresses, want at most 3", n)
	}
	if ok, _ := l.Allow(key("192.0.2.2")); !ok {
		t.Error(".2 was not the one to go")
	}
	if ok, _ := l.Allow(key("192.0.2.1")); ok {
		t.Error(".1 went, though it was used more recently")
	}
	// The default bound.
	d := New(1, time.Hour, 1, c.now)
	for i := 0; i < MaxAddresses+50; i++ {
		d.Allow(KeyOf(netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)})))
	}
	if n := d.Len(); n != MaxAddresses {
		t.Errorf("%d addresses, want %d", n, MaxAddresses)
	}
}

func TestSlots(t *testing.T) {
	s := NewSlots(2)
	r1, err1 := s.Acquire(context.Background(), time.Millisecond)
	r2, err2 := s.Acquire(context.Background(), time.Millisecond)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	start := time.Now()
	if _, err := s.Acquire(context.Background(), 30*time.Millisecond); !errors.Is(err, ErrBusy) {
		t.Fatalf("third place: %v", err)
	}
	if d := time.Since(start); d < 30*time.Millisecond {
		t.Errorf("gave up after %s, before the wait", d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Acquire(ctx, time.Second); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	// A place given back during the wait is taken.
	go func() { time.Sleep(10 * time.Millisecond); r1() }()
	r3, err := s.Acquire(context.Background(), time.Second)
	if err != nil {
		t.Fatalf("after a release: %v", err)
	}
	r2()
	r3()
}
