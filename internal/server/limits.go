// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/limit"
)

// slotWait is how long a search waits for a free place under
// limits.concurrent before it gets 503.
const slotWait = 2 * time.Second

// limits are the visitor limits of [limits]. A nil field is off.
type limits struct {
	search *limit.Limiter
	images *limit.Limiter
	slots  *limit.Slots
	// slotWait is slotWait, shorter in tests.
	slotWait time.Duration
}

// newLimits builds the limits from a validated config, with now as the
// buckets' clock (time.Now when nil).
func newLimits(c config.LimitsConfig, now func() time.Time) (*limits, error) {
	l := &limits{slotWait: slotWait}
	bucket := func(rate string, burst int) (*limit.Limiter, error) {
		if config.RateOff(rate) {
			return nil, nil
		}
		n, per, err := config.ParseRate(rate)
		if err != nil {
			return nil, err
		}
		return limit.New(n, per, burst, now), nil
	}
	var err error
	if l.search, err = bucket(c.Search, c.SearchBurst); err != nil {
		return nil, err
	}
	if l.images, err = bucket(c.Images, c.ImagesBurst); err != nil {
		return nil, err
	}
	if c.Concurrent > 0 {
		l.slots = limit.NewSlots(c.Concurrent)
	}
	return l, nil
}

// peerAddr returns the TCP peer's address, or an invalid Addr.
func peerAddr(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return a.WithZone("").Unmap()
}

// trustedAddr reports whether a is in server.trusted_proxies.
func (s *Server) trustedAddr(a netip.Addr) bool {
	if !a.IsValid() {
		return false
	}
	for _, p := range s.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// clientAddr returns the visitor's address. It is the TCP peer, unless
// the peer is in server.trusted_proxies: then every X-Forwarded-For value
// is read from right to left, addresses that are trusted proxies are
// skipped, and the first that is not is the client. An entry that is not
// an IP address ends the walk at the last address accepted; if every
// entry is trusted, the left-most is taken. A client cannot spoof its
// address this way: it can only add entries to the left of the one its
// proxy appends.
func (s *Server) clientAddr(r *http.Request) netip.Addr {
	peer := peerAddr(r)
	if !s.trustedAddr(peer) {
		return peer
	}
	return forwardedClient(peer, r.Header.Values("X-Forwarded-For"), s.trustedAddr)
}

// forwardedClient is clientAddr's walk over the X-Forwarded-For values
// that a trusted peer sent.
func forwardedClient(peer netip.Addr, values []string, trusted func(netip.Addr) bool) netip.Addr {
	var entries []string
	for _, v := range values {
		entries = append(entries, strings.Split(v, ",")...)
	}
	last := peer
	for i := len(entries) - 1; i >= 0; i-- {
		a, ok := forwardedAddr(entries[i])
		if !ok {
			return last
		}
		if !trusted(a) {
			return a
		}
		last = a
	}
	return last
}

// forwardedAddr reads one X-Forwarded-For entry: an IP address, alone or
// with a port as some proxies write it, such as 203.0.113.7:4711 or
// [2001:db8::1]:4711, or in brackets without one. The port is dropped, and
// so is an IPv6 zone.
func forwardedAddr(entry string) (netip.Addr, bool) {
	entry = strings.TrimSpace(entry)
	a, err := netip.ParseAddr(entry)
	if err != nil {
		if ap, perr := netip.ParseAddrPort(entry); perr == nil {
			a, err = ap.Addr(), nil
		} else if len(entry) > 2 && entry[0] == '[' && entry[len(entry)-1] == ']' {
			a, err = netip.ParseAddr(entry[1 : len(entry)-1])
		}
	}
	if err != nil || !a.IsValid() {
		return netip.Addr{}, false
	}
	return a.WithZone("").Unmap(), true
}

// warnForwarded logs, once for each start, that a peer that is not a
// trusted proxy sent X-Forwarded-For. The peer is named only when it is a
// loopback or private address, which is a proxy's, never a visitor's.
func (s *Server) warnForwarded(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Header["X-Forwarded-For"]; ok {
			if peer := peerAddr(r); !s.trustedAddr(peer) {
				s.forwardedOnce.Do(func() {
					attrs := []any{}
					if peer.IsLoopback() || peer.IsPrivate() {
						attrs = append(attrs, "peer", peer.String())
					}
					s.log.Warn("X-Forwarded-For from a peer that is not a trusted proxy is ignored; "+
						"put a reverse proxy in server.trusted_proxies, or every visitor shares its allowance", attrs...)
				})
			}
		}
		next.ServeHTTP(w, r)
	})
}

// allowSearch takes a /search token for the visitor. When there is none
// it returns false and the Retry-After value in seconds.
func (s *Server) allowSearch(r *http.Request) (bool, int) {
	return allow(s.limits.search, s.clientAddr(r))
}

func allow(l *limit.Limiter, a netip.Addr) (bool, int) {
	if l == nil || !a.IsValid() {
		return true, 0
	}
	ok, wait := l.Allow(limit.KeyOf(a))
	if ok {
		return true, 0
	}
	return false, limit.RetryAfter(wait)
}

// limitImages answers /img with a bare 429 when the visitor has no token
// left.
func (s *Server) limitImages(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ok, after := allow(s.limits.images, s.clientAddr(r)); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(after))
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// errBusy is a search that found no free place under limits.concurrent.
type errBusy struct{}

func (errBusy) Error() string { return "every search place is taken" }

// takeSlot takes a place under limits.concurrent for a search that will
// ask engines. It returns a function that gives it back, errBusy when no
// place came free in time, or ctx's error.
func (s *Server) takeSlot(ctx context.Context) (func(), error) {
	if s.limits.slots == nil {
		return func() {}, nil
	}
	release, err := s.limits.slots.Acquire(ctx, s.limits.slotWait)
	if err == limit.ErrBusy {
		return nil, errBusy{}
	}
	return release, err
}
