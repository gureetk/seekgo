// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
)

// The preferences cookie is the visitor's to write. Whatever it holds,
// the preferences read from it are ones the Preferences page could have
// saved, and they survive being written and read again.
func FuzzDecodePrefs(f *testing.F) {
	for _, s := range []string{
		"", "v=1", "v=2&theme=dark", "v=1&theme=dark", "v=1&theme=light&safe=2&off=bing.mojeek&method=post&proxy=off&infobox=off",
		"v=1&safe=0", "v=1&safe=9&theme=blue", "v=1&off=", "v=1&off=..bing..bing.nosuch", "v=1&off=brave.bing.duckduckgo.mojeek.startpage",
		"v=1&&=&theme&safe", "v=1&method=get&proxy=on&infobox=on", "theme=dark&v=1", "v=1&safe= 2 ",
		"v=1&" + strings.Repeat("theme=dark&", 60),
	} {
		f.Add(s)
	}
	enabled := []string{"brave", "bing", "duckduckgo", "mojeek", "startpage"}
	f.Fuzz(func(t *testing.T, v string) {
		p := decodePrefs(v, enabled)
		if p.Theme != "" && p.Theme != "dark" && p.Theme != "light" {
			t.Fatalf("theme %q", p.Theme)
		}
		if p.Safe != engine.SafeOff && p.Safe != engine.SafeModerate && p.Safe != engine.SafeStrict {
			t.Fatalf("safe search %d", p.Safe)
		}
		// Off holds enabled engines only, each once, in search order.
		last := -1
		for _, id := range p.Off {
			i := slices.Index(enabled, id)
			if i <= last {
				t.Fatalf("engines off: %q", p.Off)
			}
			last = i
		}
		if len(v) > maxPrefsCookie && !p.isDefault() {
			t.Fatalf("a cookie of %d bytes was read: %+v", len(v), p)
		}
		enc := p.encode()
		if len(enc) > maxPrefsCookie || strings.ContainsAny(enc, "; ,\"\\\r\n") {
			t.Fatalf("the cookie written back is %q", enc)
		}
		if again := decodePrefs(enc, enabled); !reflect.DeepEqual(again, p) {
			t.Fatalf("read %+v, wrote %q, read %+v", p, enc, again)
		}
	})
}

// X-Forwarded-For is the client's to write, up to the entry its own proxy
// appends. Whatever it holds, the walk gives a plain address, one that the
// peer or an entry named, and nothing a client writes to the left of the
// proxies' own entries changes the answer.
func FuzzForwardedClient(f *testing.F) {
	for _, s := range [][2]string{
		{"", ""}, {"203.0.113.9", ""}, {"6.6.6.6, 203.0.113.9", "10.0.0.1"}, {"203.0.113.9, unknown, 10.0.0.1", ""},
		{"203.0.113.9:4444", ""}, {"[2001:db8::1]:4711", "10.0.0.1:443"}, {"[2001:db8::1]", "::ffff:10.0.0.1"},
		{"::ffff:203.0.113.9", "fd00::5"}, {"[fe80::1%eth0]:4711", ""}, {"10.0.0.1, 10.0.0.2", ""}, {",,,", " , "},
		{"203.0.113.9:port", "[]"}, {"[203.0.113.9]:80", "2001:db8::1:4711x"}, {"_hidden, for=1.2.3.4", "\"[::1]\""},
	} {
		f.Add(s[0], s[1])
	}
	prefixes := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("fd00::/8"), netip.MustParsePrefix("127.0.0.1/32")}
	trusted := func(a netip.Addr) bool {
		for _, p := range prefixes {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}
	peer := netip.MustParseAddr("10.0.0.1")
	f.Fuzz(func(t *testing.T, v1, v2 string) {
		got := forwardedClient(peer, []string{v1, v2}, trusted)
		if !got.IsValid() || got.Zone() != "" || got.Is4In6() {
			t.Fatalf("client %v", got)
		}
		named := got == peer
		for _, entry := range strings.Split(v1+","+v2, ",") {
			a, ok := forwardedAddr(entry)
			if !ok {
				continue
			}
			if !a.IsValid() || a.Zone() != "" || a.Is4In6() {
				t.Fatalf("entry %q reads as %v", entry, a)
			}
			// What an entry reads as, written out, reads as itself.
			if b, ok := forwardedAddr(a.String()); !ok || b != a {
				t.Fatalf("entry %q reads as %v, which reads as %v", entry, a, b)
			}
			named = named || a == got
		}
		if !named {
			t.Fatalf("client %v is neither the peer nor an entry of %q, %q", got, v1, v2)
		}
		// The proxies' own entries come last: an untrusted address, then
		// a trusted proxy. The values before them are the client's.
		if got := forwardedClient(peer, []string{v1, v2, "203.0.113.9, 10.0.0.2:443"}, trusted); got != netip.MustParseAddr("203.0.113.9") {
			t.Fatalf("%q, %q before the proxies' entries changed the client to %v", v1, v2, got)
		}
	})
}
