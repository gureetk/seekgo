// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

// hostCase is one spelling of a host address in a page, and what the scrub
// makes of it. A case whose want equals its in is not the host's.
type hostCase struct{ in, want string }

// checkHostCases scrubs each case with opts and compares. A case that the
// scrub changes must also be refused by Check as it came, and its result
// must pass Check and scrub to itself.
func checkHostCases(t *testing.T, opts Options, cases []hostCase) {
	t.Helper()
	for _, c := range cases {
		out := run(t, opts, nil, Page{Name: "host", Body: []byte(c.in)})[0]
		if out != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.in, out, c.want)
			continue
		}
		s := New(opts)
		err := s.Check(Page{Name: "host"}, []byte(c.in))
		switch {
		case c.in == c.want && err != nil:
			t.Errorf("Check(%s) = %v, want nil: it is not the host's", c.in, err)
		case c.in != c.want && (err == nil || !strings.Contains(err.Error(), "host address form")):
			t.Errorf("Check(%s) = %v, want a host address form", c.in, err)
		}
		if again := run(t, opts, nil, Page{Name: "host", Body: []byte(out)})[0]; again != out {
			t.Errorf("a second scrub changes %s to %s", out, again)
		}
	}
}

// Every spelling of an IPv4 host address is masked, and refused by Check if
// it is left. The host is 81.2.69.160, which is 1359103392 as one number
// and 510245a0 in hex.
func TestHostSpellingsIPv4(t *testing.T) {
	opts := Options{HostIPs: []netip.Addr{netip.MustParseAddr("81.2.69.160")}}
	checkHostCases(t, opts, []hostCase{
		// %2E or _ for the dots; any address of the /24
		{`ip=81%2E2%2E69%2E160&x=1`, `ip=203%2E0%2E113%2E1&x=1`},
		{`ip=81%2e2%2e69%2e7&x=1`, `ip=203%2E0%2E113%2E1&x=1`},
		{`host_81_2_69_160_x`, `host_203_0_113_1_x`},
		// each number padded to three digits, with dots or dashes
		{`from 081.002.069.160 on`, `from 203.0.113.1 on`},
		{`from 081.002.069.007 on`, `from 203.0.113.1 on`},
		{`ip-081-002-069-160.example`, `ip-203-0-113-1.example`},
		{`x81.02.069.160y`, `x203.0.113.1y`},
		// turned round, and before .in-addr.arpa
		{`ptr 160.69.2.81.in-addr.arpa.`, `ptr 203.0.113.1.in-addr.arpa.`},
		{`zone 69.2.81.in-addr.arpa`, `zone 113.0.203.in-addr.arpa`},
		{`zone 069.002.081.IN-ADDR.ARPA`, `zone 113.0.203.in-addr.arpa`},
		{`160-69-2-81.rev.example`, `203-0-113-1.rev.example`},
		{`7_69_2_81`, `203_0_113_1`},
		// one decimal number, alone
		{`"ip":1359103392,`, `"ip":3405803777,`},
		{`n=1359103392`, `n=3405803777`},
		// eight hex digits, wherever they stand, in either case
		{`id=510245a0;`, `id=cb007101;`},
		{`ff510245A0FF`, `ffCB007101FF`},
		{`x510245a0y`, `xcb007101y`},
		// the two groups of an IPv6 address
		{`::ffff:5102:45a0`, `::ffff:cb00:7101`},
		{`64:FF9B::5102:45A0`, `64:FF9B::CB00:7101`},
		// the dashed form, as before
		{`host-81-2-69-160.isp.example`, `host-203-0-113-1.isp.example`},

		// Not the host's: another /24, or another number.
		{`181-2-69-1 and 1181_2_69_1`, `181-2-69-1 and 1181_2_69_1`},
		{`081-002-070-005`, `081-002-070-005`},
		{`zone 70.2.81.in-addr.arpa`, `zone 70.2.81.in-addr.arpa`},
		{`169.2.81.in-addr.arpa`, `169.2.81.in-addr.arpa`},
		{`7_69_2_811`, `7_69_2_811`},
		{`n=11359103392 m=13591033920 k=1359103393`, `n=11359103392 m=13591033920 k=1359103393`},
		{`id=510245a1`, `id=510245a1`},
		{`5102:45b0`, `5102:45b0`},
	})
}

// Every spelling of the /64 of an IPv6 host address is masked, and refused
// by Check if it is left. The host's /64 is 2a02:1234:0:5::/64, which has
// a group that is zero and one that is short.
func TestHostSpellingsIPv6(t *testing.T) {
	opts := Options{HostIPs: []netip.Addr{netip.MustParseAddr("2a02:1234:0:5::42")}}
	checkHostCases(t, opts, []hostCase{
		// the groups with or without leading zeros, in either case
		{`addr 2a02:1234:0:5:1:2:3:4 end`, `addr 2001:db8::1 end`},
		{`addr 2a02:1234:0000:0005:1:2:3:4 end`, `addr 2001:db8::1 end`},
		{`addr 2A02:1234:00:005::42 end`, `addr 2001:db8::1 end`},
		{`"prefix":"2a02:1234:0:5"`, `"prefix":"2001:db8::1"`},
		// :: in the place of the group that is zero
		{`addr 2a02:1234::5:1:2:3:4 end`, `addr 2001:db8::1 end`},
		{`addr 2A02:1234::0005:1:2:3:4 end`, `addr 2001:db8::1 end`},
		// %3A or - for the colons
		{`ip=2a02%3A1234%3A0%3A5%3A%3A42&x=1`, `ip=2001%3Adb8%3A%3A1&x=1`},
		{`ip=2a02%3a1234%3a%3a5%3a1%3a2%3a3%3a4&x=1`, `ip=2001%3Adb8%3A%3A1&x=1`},
		{`2a02-1234-0-5--42.ipv6-literal.net`, `2001-db8--1.ipv6-literal.net`},
		{`2a02-1234--5-1-2-3-4.ipv6-literal.net`, `2001-db8--1.ipv6-literal.net`},
		// the sixteen hex digits with nothing between them
		{`"p":"2a02123400000005"`, `"p":"20010db800000000"`},
		{`x2A021234000000050000000000000042y`, `x20010DB8000000000000000000000001y`},
		// turned round and joined by dots
		{`5.0.0.0.0.0.0.0.4.3.2.1.2.0.a.2.ip6.arpa`, `0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa`},
		{`ptr 2.4.0.0.0.0.0.0.0.0.0.0.0.0.0.0.5.0.0.0.0.0.0.0.4.3.2.1.2.0.A.2.ip6.arpa.`,
			`ptr 1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa.`},

		// Not the host's /64.
		{`"p":"2a02123400000006"`, `"p":"2a02123400000006"`},
		{`2a02-1234-0-6--42.ipv6-literal.net`, `2a02-1234-0-6--42.ipv6-literal.net`},
		{`6.0.0.0.0.0.0.0.4.3.2.1.2.0.a.2.ip6.arpa`, `6.0.0.0.0.0.0.0.4.3.2.1.2.0.a.2.ip6.arpa`},
	})
	// A /64 whose last two groups are zero: :: stands for one of them or
	// for both, and the address may go on after it.
	opts = Options{HostIPs: []netip.Addr{netip.MustParseAddr("2a02:1234::1")}}
	checkHostCases(t, opts, []hostCase{
		{`a 2a02:1234::1 b`, `a 2001:db8::1 b`},
		{`a 2a02:1234:0::1 b`, `a 2001:db8::1 b`},
		{`a 2a02:1234::0:9:8:7:6 b`, `a 2001:db8::1 b`},
		{`a 2a02:1234:0:0:9:8:7:6 b`, `a 2001:db8::1 b`},
		{`a 2a02-1234--1.ipv6-literal.net`, `a 2001-db8--1.ipv6-literal.net`},
	})
}

// scrub-1: the error says what kind is left, how many and where the first
// one stands. It never names what it found.
func TestCheckNeverNamesAnAddress(t *testing.T) {
	s := New(Options{HostIPs: []netip.Addr{netip.MustParseAddr("81.2.69.160"), netip.MustParseAddr("2a02:1234:0:5::42")}})
	for body, want := range map[string]string{
		`ip 8.8.4.4 here`:                  "1 address (at byte 3)",
		`a 8.8.4.4 b 2a00:1450:4001::200e`: "2 addresses (the first at byte 2)",
		`rdns host-81-2-69-160.example`:    "1 host address form (at byte 10)",
		`x510245a0 and 2a02123400000005`:   "2 host address forms (the first at byte 1)",
	} {
		err := s.Check(Page{Name: "p"}, []byte(body))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Check(%s) = %v, want %q", body, err, want)
			continue
		}
		for _, value := range []string{"8.8.4.4", "2a00:1450", "81-2-69", "510245a0", "2a0212340"} {
			if strings.Contains(err.Error(), value) {
				t.Errorf("Check(%s) names %q: %v", body, value, err)
			}
		}
	}
}

// scrub-2: a host address that is not public has no spellings. Before, one
// from 203.0.113.0/24 was found again in its own replacement, without end.
// One address from every documentation range, IPv4 and IPv6.
func TestHostAddressFromADocumentationRange(t *testing.T) {
	body := `a 203.0.113.1 b 203-0-113-1 c 192-0-2-7 d 198-51-100-7 e 2001:db8::1 f 2001:db8:1:2::7 g 3fff:0:0:1::7 ` +
		strings.Join(hostReplacements(), " ")
	for _, host := range []string{"192.0.2.7", "198.51.100.7", "203.0.113.7", "203.0.113.1", "2001:db8::7", "2001:db8::1", "2001:db8:1:2::7", "3fff:0:0:1::7"} {
		s := New(Options{HostIPs: []netip.Addr{netip.MustParseAddr(host)}})
		if len(s.hostForms) != 0 {
			t.Errorf("%s: %d spellings, want none", host, len(s.hostForms))
		}
		done := make(chan string, 1)
		go func() {
			out, err := s.Scrub(Page{Name: "doc", Body: []byte(body)})
			if err != nil {
				out = []byte(err.Error())
			}
			done <- string(out)
		}()
		select {
		case out := <-done:
			if out != body {
				t.Errorf("%s: the scrub changed the page:\n got %s\nwant %s", host, out, body)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the scrub did not come back", host)
		}
	}
}

// No text that the scrubber writes in place of a host address is a spelling
// of a host address, for any host: or a scrubbed page would be scrubbed
// again, and refused by Check. The hosts are two ordinary ones and four
// whose spellings read like a replacement: 32.1.13.184 is 20010db8 in hex
// and 2001:db8 as two groups, 203.0.113.1 is the IPv4 replacement as an
// IPv6 address's last groups, and 113.0.203.9 is its /24 turned round.
func TestNoReplacementIsAHostForm(t *testing.T) {
	hosts := []string{
		"81.2.69.160", "93.184.216.34", "32.1.13.184", "1.113.0.203", "113.0.203.9", "13.184.0.0",
		"2a02:1234:0:5::42", "2a02:1234:5678:9abc::1", "2001:db9::1", "2a02:1234::1",
	}
	var ips []netip.Addr
	for _, h := range hosts {
		ips = append(ips, netip.MustParseAddr(h))
	}
	all := "start " + strings.Join(hostReplacements(), " | ") + " end"
	for i := range ips {
		for _, opts := range []Options{{HostIPs: ips[i : i+1]}, {HostIPs: ips}} {
			s := New(opts)
			if len(s.hostForms) == 0 {
				t.Fatalf("%s has no spellings", hosts[i])
			}
			for _, r := range hostReplacements() {
				for _, text := range []string{r, "x" + r + "y", " " + r + " ", "0" + r + "0"} {
					if spans, _ := s.hostFormSpans(text); len(spans) != 0 {
						t.Errorf("host %s: the replacement %q in %q is taken for a host address at %d", hosts[i], r, text, spans[0].start)
					}
				}
			}
			out, err := s.Scrub(Page{Name: "all", Body: []byte(all)})
			if err != nil || string(out) != all {
				t.Errorf("host %s: scrubbing the replacements gives %q, %v", hosts[i], out, err)
			}
		}
	}
}

// What a spelling's replacement is made of: the two replacement addresses.
func TestHostReplacements(t *testing.T) {
	for got, want := range map[string]string{
		v4Dec:    "3405803777",
		v4Hex:    "cb007101",
		v4Groups: "cb00:7101",
		v6Hex16:  "20010db800000000",
		v6Hex32:  "20010db8000000000000000000000001",
		v6Nib16:  "0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2",
		v6Nib32:  "1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2",
	} {
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}
