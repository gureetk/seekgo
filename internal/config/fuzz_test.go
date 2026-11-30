// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import (
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/limit"
	"github.com/gureetk/seekgo/internal/netx"
)

// A rate is read from the config and from the environment. Whatever is
// written there, ParseRate gives an error or a count and a period that the
// limiters built from it can work with.
func FuzzParseRate(f *testing.F) {
	for _, s := range []string{
		"20/m", "30/m", "600/m", "1/s", "1000000/s", "5/h", "007/m", "off", "0", "", "0/m", "-1/m", "20/d", "20 / m", "20/m ",
		"9223372036854775807/s", "9223372036854775808/h", "99999999999999999999999999/m", "1e3/s", "٣/m", "20/M", "/m", "20/",
	} {
		f.Add(s)
	}
	clock := func() time.Time { return time.Unix(1_800_000_000, 0) }
	key := limit.KeyOf(netip.MustParseAddr("203.0.113.9"))
	f.Fuzz(func(t *testing.T, s string) {
		n, per, err := ParseRate(s)
		if err != nil {
			if n != 0 || per != 0 {
				t.Fatalf("ParseRate(%q) = %d, %s and %v", s, n, per, err)
			}
			return
		}
		if n < 1 || (per != time.Second && per != time.Minute && per != time.Hour) {
			t.Fatalf("ParseRate(%q) = %d per %s", s, n, per)
		}
		unit := map[time.Duration]string{time.Second: "s", time.Minute: "m", time.Hour: "h"}[per]
		if n2, per2, err := ParseRate(fmt.Sprintf("%d/%s", n, unit)); err != nil || n2 != n || per2 != per {
			t.Fatalf("ParseRate(%q) = %d per %s, which reads back as %d per %s, %v", s, n, per, n2, per2, err)
		}
		// A full bucket gives its first token, however large the count.
		if ok, wait := limit.New(n, per, 3, clock).Allow(key); !ok || wait != 0 {
			t.Fatalf("%q: the visitor limit refuses the first request (wait %s)", s, wait)
		}
		c := netx.NewRateCap(n, per, netx.DefaultRateBurst, clock)
		if !c.Ready() || !c.Take() {
			t.Fatalf("%q: the engine cap refuses the first request", s)
		}
	})
}

// server.trusted_proxies comes from the config or, comma-separated, from
// SEEKGO_TRUSTED_PROXIES. Whatever is written there, the list is refused
// by Validate and TrustedProxyPrefixes alike, or each entry becomes a
// prefix the server can compare a visitor's address with: masked, without
// a zone, and IPv4 where it was written as IPv4 inside IPv6, because the
// server compares addresses in that form.
func FuzzTrustedProxies(f *testing.F) {
	for _, s := range []string{
		"", "127.0.0.1", "10.0.0.1, 10.0.0.2,fd00::/8", "10.1.2.3,192.168.1.7/16,::1,::ffff:10.0.0.9", "not-an-ip",
		"::ffff:10.0.0.0/104", "::ffff:10.1.2.3/128", "::ffff:0:0/96", "::ffff:0.0.0.0/95", "fe80::1%eth0", "fe80::1%eth0/64",
		"0.0.0.0/0", "::/0", "10.0.0.1/33", "10.0.0.1/-1", "10.0.0.1/", "/8", "[::1]", "127.0.0.1:80", "10.0.0.0/8,,", " , ",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, list string) {
		c := Defaults()
		c.Server.TrustedProxies = splitList(list)
		ps, err := c.TrustedProxyPrefixes()
		verr := c.Validate()
		if refused := verr != nil && strings.Contains(verr.Error(), "trusted_proxies"); refused != (err != nil) {
			t.Fatalf("%q: TrustedProxyPrefixes says %v, Validate says %v", list, err, verr)
		}
		if err != nil {
			return
		}
		if len(ps) != len(c.Server.TrustedProxies) {
			t.Fatalf("%q: %d prefixes for %d entries", list, len(ps), len(c.Server.TrustedProxies))
		}
		for i, p := range ps {
			entry := c.Server.TrustedProxies[i]
			if !p.IsValid() || p != p.Masked() || p.Addr().Zone() != "" {
				t.Fatalf("entry %q became %v", entry, p)
			}
			if p.Addr().Is4In6() && p.Bits() >= 96 {
				t.Fatalf("entry %q became %v, which no address the server compares is in", entry, p)
			}
			// An entry with a slash is a prefix, and any other an address
			// that stands for itself alone. Either way the entry's own
			// address is in the result, in the form the server compares:
			// unmapped.
			var a netip.Addr
			if strings.Contains(entry, "/") {
				wp, err := netip.ParsePrefix(entry)
				if err != nil {
					t.Fatalf("entry %q is no prefix, and became %v", entry, p)
				}
				a = wp.Addr()
			} else {
				var err error
				if a, err = netip.ParseAddr(entry); err != nil || !p.IsSingleIP() {
					t.Fatalf("entry %q became %v (%v)", entry, p, err)
				}
			}
			if a = a.WithZone("").Unmap(); !p.Contains(a) {
				t.Fatalf("entry %q became %v, which does not hold %v", entry, p, a)
			}
		}
	})
}
