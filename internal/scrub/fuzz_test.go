// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FuzzScrub is the scrubber on a whole page, as fetchfixtures runs it on
// what an engine sent: learn the page, scrub it, check it. Whatever the
// page holds, the scrubber must not panic or hang; a page it passes holds
// none of the host's addresses or hidden words, and passes Check.
func FuzzScrub(f *testing.F) {
	// The smaller saved pages, each of another engine's kind.
	for _, name := range []string{
		"mojeek/web_results.plain.html", "mojeek/web_none-failed.plain.html", "mojeek/challenge.plain.json",
		"duckduckgo/web_results.plain.html", "startpage/web_results_anubis.plain.html", "wikipedia/summary_synthetic.json",
	} {
		b, err := os.ReadFile(filepath.Join("..", "..", "testdata", filepath.FromSlash(name)))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	for _, s := range []string{
		``,
		ordinary,
		`<p>from 8.8.4.4 and 2a00:1450:4001:82a::200e, host 93-184-216-34.example.net, 93.184.216.34, 2a02:1234:5678:9abc::1</p>`,
		`<a href="https://www.bing.com/ck/a?!&&p=0123456789abcdef0123456789abcdefJmltdHM9MTc&ptn=3&ver=2&hsh=4&fclid=0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0&u=a1aHR0cHM6Ly9leGFtcGxlLm9yZy8&ntb=1">x</a>`,
		`<input type="hidden" name="vqd" value="4-123456789012345678901234567890123456789"><input name="sc" value="AbCdEfGhIjKlMnOpQrStUvWxYz0123456789">`,
		`<script>var _G={IG:"0123456789ABCDEF0123456789ABCDEF",EventID:"0123456789abcdef0123456789abcdef",region:"Springfield, Oregon",lat:"45.5231",long:"-122.6765"};</script>`,
		`{"session":"0123456789abcdef0123456789abcdef","token":"dGhpcyBpcyBhIHRva2VuIHZhbHVlIG9mIHNvbWUgbGVuZ3Ro","city":"Springfield","country":"US","ip":"203.0.114.7"}`,
		`<div data-x="eyJtYXJrZXQiOiJlbi1VUyIsImNpdHkiOiJTcHJpbmdmaWVsZCIsImlwIjoiOC44LjQuNCJ9">block</div>`,
		`Set-Cookie: MUID=0123456789ABCDEF0123456789ABCDEF; SRCHHPGUSR=SRCHLANG=en&IG=0123456789ABCDEF0123456789ABCDEF`,
		`<span class="js-geo">Springfield</span> ef_loc="US" lat=45.5231&long=-122.6765 %7B%22ip%22%3A%228.8.4.4%22%7D`,
		// The host's /64 goes wherever its text stands: after "ip:" and
		// glued to a letter or a digit. The first of these is the input
		// that the first run of this target found.
		`00002a02:1234:5678:9abc`, `00002a02:1234:5678:9abc:1`, `x2A02:1234:5678:9ABC:0:0:0:1 [2a02:1234:5678:9abc::]:443`,
		`ip:2a02:1234:5678:9abc::42 f2a02:1234:5678:9abc 2a02:1234:5678:9abcd "p":"2A02:1234:5678:9aBc"`,
		`1:2:3:2a02:1234:5678:9abc 2a02:1234:5678:2a02:1234:5678:9abc:1 2a02:1234:5678:9abc2a02:1234:5678:9abc`,
		// The dashed IPv4 forms glued to more digits are other numbers,
		// and stay; as tokens of their own they go.
		`193-184-216-34 93-184-216-99.dyn.example 93.184.216.345 193.184.216.34 93.184.216.34. 93.184.216.34.5`,
		`93%2E184%2E216%2E34 93_184_216_34 093.184.216.034 093-184-216-034 34.216.184.93.in-addr.arpa 216.184.93.IN-ADDR.ARPA`,
		`n=1572395042 11572395042 5db8d822 x5DB8D822y ::ffff:5db8:d822 34-216-184-93.rev.example`,
		`2a02%3A1234%3A5678%3A9abc%3A%3A1 2a02-1234-5678-9abc--1.ipv6-literal.net 2a02123456789abc0000000000000001`,
		`1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.c.b.a.9.8.7.6.5.4.3.2.1.2.0.a.2.ip6.arpa 2A02123456789ABC`,
	} {
		f.Add([]byte(s))
	}
	// Made-up public addresses for the host. Documentation addresses
	// would not do: the scrubber leaves those alone, and writes them.
	hostV4, hostV6 := netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("2a02:1234:5678:9abc::1")
	f.Fuzz(func(t *testing.T, body []byte) {
		s := New(Options{HostIPs: []netip.Addr{hostV4, hostV6}, Hide: []string{"Springfield"}})
		s.AddCookieValues("0123456789ABCDEF0123456789ABCDEF")
		p := Page{Name: "fuzz.html", Body: body}
		s.Learn(p)
		out, err := s.Scrub(p)
		if err != nil {
			// The check after the scrub found something left. That is a
			// refusal to write the page, which is safe.
			if out != nil {
				t.Fatalf("an error and a body: %v", err)
			}
			return
		}
		if err := s.Check(p, out); err != nil {
			t.Fatalf("Scrub passed what Check refuses: %v", err)
		}
		text := string(out)
		if strings.Contains(text, "0123456789ABCDEF0123456789ABCDEF") {
			t.Fatal("the scrubbed page still holds the cookie's value")
		}
		// The text of the host's IPv6 /64 is gone wherever it stood, in
		// either case and whatever it was glued to.
		lower := strings.ToLower(text)
		if i := strings.Index(lower, "2a02:1234:5678:9abc"); i >= 0 {
			t.Fatalf("the scrubbed page still holds the host's /64 at %d", i)
		}
		// The host's IPv4 address and its dashed spellings are gone where
		// they stand as tokens of their own: glued to more digits they
		// are other numbers, which the scrubber leaves alone by its rules.
		// The other spellings of the host's addresses, wherever they stand.
		for _, spelling := range []string{
			"5db8d822", "5db8:d822", "93%2e184%2e216%2e", "2a02123456789abc", "2a02%3a1234%3a5678%3a9abc", "2a02-1234-5678-9abc",
			"c.b.a.9.8.7.6.5.4.3.2.1.2.0.a.2",
		} {
			if i := strings.Index(lower, spelling); i >= 0 {
				t.Fatalf("the scrubbed page still holds a spelling of a host address at %d", i)
			}
		}
		for i := 0; i < len(lower); i++ {
			rest, before := lower[i:], byte(' ')
			if i > 0 {
				before = lower[i-1]
			}
			digit := func(c byte) bool { return c >= '0' && c <= '9' }
			switch {
			case strings.HasPrefix(rest, "93.184.216.34") && !digit(before) && before != '.':
				after := rest[len("93.184.216.34"):]
				if after == "" || !digit(after[0]) && !(after[0] == '.' && len(after) > 1 && digit(after[1])) {
					t.Fatalf("the scrubbed page still holds the host's IPv4 address at %d", i)
				}
			case strings.HasPrefix(rest, "93-184-216-") && !digit(before):
				t.Fatalf("the scrubbed page still holds the host's /24 in dashed form at %d", i)
			case (strings.HasPrefix(rest, "93_184_216_") || strings.HasPrefix(rest, "216.184.93.in-addr.arpa")) && !digit(before):
				t.Fatalf("the scrubbed page still holds the host's /24 in another spelling at %d", i)
			case strings.HasPrefix(rest, "1572395042") && !digit(before) && (len(rest) == 10 || !digit(rest[10])):
				t.Fatalf("the scrubbed page still holds the host's IPv4 address as a number at %d", i)
			}
		}
	})
}
