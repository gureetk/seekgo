// SPDX-License-Identifier: AGPL-3.0-or-later

package imgproxy

import (
	"errors"
	"net/netip"
	"net/url"
	"testing"
)

func TestBlocked(t *testing.T) {
	blocked := []string{
		// loopback
		"127.0.0.1", "127.255.255.254", "::1",
		// RFC 1918 and IPv6 unique local
		"10.0.0.1", "172.16.0.1", "172.31.255.255", "192.168.1.1", "fc00::1", "fd12:3456::1",
		// link-local and the metadata address
		"169.254.0.1", "169.254.169.254", "fe80::1", "fe80::1%eth0",
		// CGNAT
		"100.64.0.1", "100.127.255.254",
		// multicast, broadcast, unspecified, "this network", reserved
		"224.0.0.1", "239.255.255.250", "ff02::1", "ff05::2", "255.255.255.255",
		"0.0.0.0", "0.1.2.3", "::", "240.0.0.1",
		// documentation, benchmarking and protocol ranges
		"192.0.0.8", "192.0.2.1", "198.18.0.1", "198.51.100.1", "203.0.113.1", "2001:db8::1", "3fff::1",
		// IPv4-mapped, IPv4-compatible and tunnelled forms of blocked IPv4
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254", "::ffff:100.64.0.1",
		"::127.0.0.1", "::10.0.0.1",
		"64:ff9b::7f00:1", "64:ff9b::a9fe:a9fe", "64:ff9b::a00:1",
		"2002:7f00:1::1", "2001:0:4136:e378::1",
		// other special IPv6
		"100::1", "2001:10::1", "2001:20::1", "fec0::1", "5f00::1",
		// local-use NAT64, whatever it carries: a public IPv4 address, a
		// private one, and the ends of the range
		"64:ff9b:1::", "64:ff9b:1::808:808", "64:ff9b:1::a00:1", "64:ff9b:1:ffff:ffff:ffff:ffff:ffff",
		"64:ff9b:1:0:8:808:800::", // 8.8.8.8 as a /64 gateway embeds it
		// benchmarking
		"2001:2::", "2001:2::1", "2001:2:0:ffff:ffff:ffff:ffff:ffff",
		// IPv4-translated (::ffff:0:0:0/96), public and private embedded IPv4
		"::ffff:0:0:0", "::ffff:0:127.0.0.1", "::ffff:0:8.8.8.8", "::ffff:0:169.254.169.254", "::ffff:0:ffff:ffff",
	}
	allowed := []string{
		"8.8.8.8", "1.1.1.1", "151.101.1.69", "204.79.197.200", "172.15.255.255", "172.32.0.1",
		"100.63.255.255", "100.128.0.1", "169.255.0.1", "11.0.0.1",
		"2606:4700:4700::1111", "2a04:4e42::645", "2620:1ec:c11::200",
		"::ffff:8.8.8.8", "64:ff9b::808:808",
		// just outside the two ranges
		"64:ff9b:2::808:808", "64:ff9b:0:1::808:808", "2001:2:1::1", "2001:3::1", "2001:1:ffff:ffff:ffff:ffff:ffff:ffff",
	}
	for _, s := range blocked {
		if !Blocked(netip.MustParseAddr(s)) {
			t.Errorf("Blocked(%s) = false", s)
		}
	}
	for _, s := range allowed {
		if Blocked(netip.MustParseAddr(s)) {
			t.Errorf("Blocked(%s) = true", s)
		}
	}
	if !Blocked(netip.Addr{}) {
		t.Error("the zero Addr is not blocked")
	}
}

func TestASCIIHost(t *testing.T) {
	good := map[string]string{
		"example.com":           "example.com",
		"EXAMPLE.com.":          "example.com",
		"tse1.mm.bing.net":      "tse1.mm.bing.net",
		"bücher.example":        "xn--bcher-kva.example",
		"ｉｍｇ.example":           "img.example", // fullwidth letters map to ASCII
		"xn--bcher-kva.example": "xn--bcher-kva.example",
		"8.8.8.8":               "8.8.8.8",
		"2606:4700::1111":       "2606:4700::1111",
		"2606:4700:0:0::1111":   "2606:4700::1111",
	}
	for in, want := range good {
		got, err := asciiHost(in)
		if err != nil || got != want {
			t.Errorf("asciiHost(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", ".", "a..b.com", ".example.com",
		"localhost", "LOCALHOST", "ｌｏｃａｌｈｏｓｔ", "foo.localhost", "metadata", "router",
		"127.1", "2130706433", "0x7f000001", "0x7f.0.0.1", "10.1", "example.123",
		"fe80::1%eth0",
		"ex ample.com", "exam_ple.com", "example.com\x00.evil", "a/b.com",
		// Not UTF-8, and names whose ASCII form idna itself refuses:
		// neither has one spelling that both the check and the dialer
		// accept. FuzzSignedAddress found the first.
		"t\xd0.t", "\xff.example", "img\xc3.example.com", "a\ufffdb.example", "xn--t-q10i.t",
	} {
		if got, err := asciiHost(in); !errors.Is(err, ErrBlocked) {
			t.Errorf("asciiHost(%q) = %q, %v; want ErrBlocked", in, got, err)
		}
	}
	// Whatever asciiHost accepts reads as itself.
	for _, out := range good {
		if again, err := asciiHost(out); err != nil || again != out {
			t.Errorf("asciiHost(%q) = %q, %v; want it unchanged", out, again, err)
		}
	}
}

func TestNormalizeURL(t *testing.T) {
	good := map[string]string{
		"https://Example.COM/a.jpg#frag":  "https://example.com/a.jpg",
		"http://example.com:80/a.jpg":     "http://example.com:80/a.jpg",
		"https://example.com:443/a.jpg":   "https://example.com:443/a.jpg",
		"http://bücher.example/a.png":     "http://xn--bcher-kva.example/a.png",
		"https://[2606:4700::1111]/x.gif": "https://[2606:4700::1111]/x.gif",
		"https://8.8.8.8/x.gif":           "https://8.8.8.8/x.gif",
	}
	for in, want := range good {
		u, err := url.Parse(in)
		if err != nil {
			t.Fatal(err)
		}
		if err := normalizeURL(u); err != nil || u.String() != want {
			t.Errorf("normalizeURL(%q) = %q, %v; want %q", in, u, err, want)
		}
	}
	for _, in := range []string{
		"http://example.com:8080/", "https://example.com:22/", "http://example.com:0/",
		"http://example.com:65536/", "http://example.com:http/",
		"ftp://example.com/", "http://user@example.com/", "http://localhost/",
	} {
		u, err := url.Parse(in)
		if err != nil {
			continue // refused by the parser: also fine
		}
		if err := normalizeURL(u); err == nil {
			t.Errorf("normalizeURL(%q) passed", in)
		}
	}
}

func TestControlAddr(t *testing.T) {
	for addr, ok := range map[string]bool{
		"151.101.1.69:443":         true,
		"[2a04:4e42::645]:80":      true,
		"127.0.0.1:80":             false,
		"10.0.0.1:443":             false,
		"169.254.169.254:80":       false,
		"[::ffff:127.0.0.1]:443":   false,
		"[::1]:443":                false,
		"151.101.1.69:8080":        false,
		"not an address":           false,
		"[fe80::1%eth0]:443":       false,
		"[64:ff9b::a00:1]:443":     false,
		"[64:ff9b:1::808:808]:443": false,
		"[2001:2::1]:80":           false,
		"[64:ff9b::808:808]:443":   true,
		"[::ffff:151.101.1.69]:80": true,
	} {
		err := controlAddr("tcp", addr, nil)
		if (err == nil) != ok {
			t.Errorf("controlAddr(%q) = %v, want ok=%v", addr, err, ok)
		}
		if err != nil && !errors.Is(err, ErrBlocked) {
			t.Errorf("controlAddr(%q) error is not ErrBlocked: %v", addr, err)
		}
	}
}
