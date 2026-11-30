// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The host's own addresses come in more spellings than the general address
// rule (replaceIPs) reads. This file holds them. Masking and Check use the
// same list, so each spelling is masked, and refused if it is left.
//
// For an IPv4 host address, shown here for 192.0.2.1:
//
//   - its /24 with -, _ or %2E for the dots, and with dots, each number
//     with or without leading zeros up to three digits: 192-0-2-1,
//     192_0_2_1, 192%2E0%2E2%2E1, 192.000.002.001. The last number is
//     any number, so every address of the /24 counts.
//   - the same turned round, 1.2.0.192 or 1-2-0-192, and 2.0.192 before
//     .in-addr.arpa.
//   - the address itself as one decimal number (3221225985), as eight hex
//     digits (c0000201) and as the two groups an IPv6 address would hold
//     it in (c000:201, c000:0201).
//
// For an IPv6 host address, its /64, shown here for 2001:db8:0:1::/64:
//
//   - its four groups, each with or without leading zeros, joined by
//     colons, by %3A or by dashes: 2001:db8:0:1, 2001:0db8:0000:0001.
//   - the same with :: in the place of groups that are zero: 2001:db8::1.
//   - its sixteen hex digits with nothing between them, and those digits
//     turned round and joined by dots, as in an ip6.arpa name.
//
// A spelling counts wherever it stands, in either case, also glued to a
// letter or a digit, with two exceptions. A spelling that starts or ends
// with a decimal number of the address is another number when a digit
// stands on that side, as the dashed form always had it. And the decimal
// number counts only as a whole number. That masks too much now and then,
// which costs nothing; missing the host's address would.
//
// A host address that is not public (IsPublic) has no spellings: the
// replacements come from the documentation ranges, so such an address
// would be found again in what replaced it, without end.

// Replacements for the spellings, all made from the two replacement
// addresses.
var (
	v4Arpa   = "113.0.203.in-addr.arpa"
	v4Number = func() [4]byte { return netip.MustParseAddr(IPv4Replacement).As4() }()
	v4Dec    = strconv.FormatUint(uint64(binary.BigEndian.Uint32(v4Number[:])), 10)
	v4Hex    = fmt.Sprintf("%02x%02x%02x%02x", v4Number[0], v4Number[1], v4Number[2], v4Number[3])
	v4Groups = v4Hex[:4] + ":" + v4Hex[4:]
	v6Hex32  = func() string {
		b := netip.MustParseAddr(IPv6Replacement).As16()
		return fmt.Sprintf("%x", b[:])
	}()
	v6Hex16 = v6Hex32[:16]
	v6Nib32 = reversedNibbles(v6Hex32)
	v6Nib16 = reversedNibbles(v6Hex16)
)

// v4Seps are what may stand for the dots of an IPv4 address: as the
// pattern has it, in lower case, and as a replacement is written with it.
var v4Seps = []struct{ re, text string }{
	{`\.`, "."}, {`-`, "-"}, {`_`, "_"}, {`%2e`, "%2E"},
}

// v6Seps are what may stand for the colons of an IPv6 address, each with
// the characters an address written that way goes on with.
var v6Seps = []struct {
	re, text string
	more     func(byte) bool
}{
	{`:`, ":", isHexOrColon},
	{`%3a`, "%3A", isHexOrPercent},
	{`-`, "-", func(c byte) bool { return isHexDigit(c) || c == '-' }},
}

// hostReplacements lists every text that replaces a spelling of a host
// address.
func hostReplacements() []string {
	out := []string{v4Arpa, v4Dec, v4Hex, strings.ToUpper(v4Hex), v4Groups, strings.ToUpper(v4Groups),
		v6Hex16, strings.ToUpper(v6Hex16), v6Hex32, strings.ToUpper(v6Hex32), v6Nib16, v6Nib32}
	for _, sep := range v4Seps {
		out = append(out, strings.ReplaceAll(IPv4Replacement, ".", sep.text))
	}
	for _, sep := range v6Seps {
		out = append(out, strings.ReplaceAll(IPv6Replacement, ":", sep.text))
	}
	return out
}

// reversedNibbles writes hex digits last first, with dots between them.
func reversedNibbles(hex string) string {
	out := make([]string, len(hex))
	for i := range hex {
		out[len(hex)-1-i] = hex[i : i+1]
	}
	return strings.Join(out, ".")
}

// hostForm is one spelling of one host address. Its pattern is in lower
// case and is matched against a lower-case copy of the page, so that it
// starts with plain text where it can: a pattern that ignores case, or that
// starts with a choice, is tried at every byte of every page.
type hostForm struct {
	// must is a text the page holds if it holds the spelling, or empty.
	must string
	re   *regexp.Regexp
	// bounds returns the span that the match body[i:j] stands for and
	// what replaces it, or false when the match does not count.
	bounds func(body string, i, j int) (span, string, bool)
}

// newHostForms returns the spellings of the public addresses in ips.
func newHostForms(ips []netip.Addr) []hostForm {
	var out []hostForm
	var seen []netip.Addr
	for _, a := range ips {
		a = a.Unmap().WithZone("")
		if !IsPublic(a) || slices.Contains(seen, a) {
			continue
		}
		seen = append(seen, a)
		if a.Is4() {
			out = append(out, v4Forms(a.As4())...)
		} else {
			out = append(out, v6Forms(a.As16())...)
		}
	}
	return out
}

// digitAt reports a decimal digit at body[i]; there is none outside body.
func digitAt(body string, i int) bool {
	return i >= 0 && i < len(body) && body[i] >= '0' && body[i] <= '9'
}

// zerosBefore moves i back over up to n zeros that stand before it: the
// leading zeros of a number whose pattern starts at its first other digit.
func zerosBefore(body string, i, n int) int {
	for ; n > 0 && i > 0 && body[i-1] == '0'; n-- {
		i--
	}
	return i
}

// paddedDec is the pattern of a number of an IPv4 address, with or without
// leading zeros up to three digits.
func paddedDec(n byte) string {
	s := strconv.Itoa(int(n))
	switch {
	case n == 0:
		return "0{1,3}"
	case len(s) == 3:
		return s
	}
	return fmt.Sprintf("0{0,%d}%s", 3-len(s), s)
}

// paddedHex is the pattern of a group of an IPv6 address, in lower case,
// with or without leading zeros up to four digits.
func paddedHex(g uint16) string {
	s := strconv.FormatUint(uint64(g), 16)
	switch {
	case g == 0:
		return "0{1,4}"
	case len(s) == 4:
		return s
	}
	return fmt.Sprintf("0{0,%d}%s", 4-len(s), s)
}

// caseLikeHex writes repl, which is lower-case hex, in upper case when the
// hex letters of model are.
func caseLikeHex(model, repl string) string {
	if model != strings.ToLower(model) && model == strings.ToUpper(model) {
		return strings.ToUpper(repl)
	}
	return repl
}

// v4Forms returns the spellings of the IPv4 host address b. A public
// address does not start with 0, so its first number has a first digit
// that is no zero: the patterns start there, and bounds takes the leading
// zeros before it.
func v4Forms(b [4]byte) []hostForm {
	var out []hostForm
	first := strconv.Itoa(int(b[0]))
	n := [4]string{paddedDec(b[0]), paddedDec(b[1]), paddedDec(b[2]), paddedDec(b[3])}
	for _, sep := range v4Seps {
		repl := strings.ReplaceAll(IPv4Replacement, ".", sep.text)
		// The /24 and whatever number follows it.
		out = append(out, hostForm{
			re: regexp.MustCompile(first + sep.re + n[1] + sep.re + n[2] + sep.re),
			bounds: func(body string, i, j int) (span, string, bool) {
				i = zerosBefore(body, i, 3-len(first))
				if digitAt(body, i-1) {
					return span{}, "", false
				}
				for digitAt(body, j) {
					j++
				}
				return span{i, j}, repl, true
			},
		})
		// The same turned round: any number, then the /24's three. The
		// pattern starts after that number.
		out = append(out, hostForm{
			re: regexp.MustCompile(sep.re + n[2] + sep.re + n[1] + sep.re + n[0]),
			bounds: func(body string, i, j int) (span, string, bool) {
				start := i
				for i-start < 3 && digitAt(body, start-1) {
					start--
				}
				if start == i || digitAt(body, start-1) || digitAt(body, j) {
					return span{}, "", false
				}
				return span{start, j}, repl, true
			},
		})
	}
	// The /24's reverse-lookup zone.
	out = append(out, hostForm{
		must: ".in-addr.arpa",
		re:   regexp.MustCompile(n[2] + `\.` + n[1] + `\.` + n[0] + `\.in-addr\.arpa`),
		bounds: func(body string, i, j int) (span, string, bool) {
			if digitAt(body, i-1) {
				return span{}, "", false
			}
			return span{i, j}, v4Arpa, true
		},
	})
	// The address as one decimal number, alone.
	out = append(out, hostForm{
		re: regexp.MustCompile(strconv.FormatUint(uint64(binary.BigEndian.Uint32(b[:])), 10)),
		bounds: func(body string, i, j int) (span, string, bool) {
			if digitAt(body, i-1) || digitAt(body, j) {
				return span{}, "", false
			}
			return span{i, j}, v4Dec, true
		},
	})
	// The address as eight hex digits, and as two groups of an IPv6
	// address, the first of which may have a leading zero.
	hi, lo := binary.BigEndian.Uint16(b[:2]), binary.BigEndian.Uint16(b[2:])
	out = append(out, hostForm{
		re: regexp.MustCompile(fmt.Sprintf("%04x%04x", hi, lo)),
		bounds: func(body string, i, j int) (span, string, bool) {
			return span{i, j}, caseLikeHex(body[i:j], v4Hex), true
		},
	})
	high := strconv.FormatUint(uint64(hi), 16)
	out = append(out, hostForm{
		re: regexp.MustCompile(high + ":" + paddedHex(lo)),
		bounds: func(body string, i, j int) (span, string, bool) {
			i = zerosBefore(body, i, 4-len(high))
			return span{i, j}, caseLikeHex(body[i:j], v4Groups), true
		},
	})
	return out
}

// v6Forms returns the spellings of the /64 of the IPv6 host address b. A
// public address starts with a group of four digits, so every pattern
// starts with plain text.
func v6Forms(b [16]byte) []hostForm {
	var out []hostForm
	var g [4]uint16
	var parts [4]string
	hex := ""
	for i := range g {
		g[i] = binary.BigEndian.Uint16(b[2*i:])
		parts[i] = paddedHex(g[i])
		hex += fmt.Sprintf("%04x", g[i])
	}
	for _, sep := range v6Seps {
		repl := strings.ReplaceAll(IPv6Replacement, ":", sep.text)
		// The span runs on over the rest of the address.
		bounds := func(body string, i, j int) (span, string, bool) {
			for j < len(body) && sep.more(body[j]) {
				j++
			}
			return span{i, j}, repl, true
		}
		out = append(out, hostForm{re: regexp.MustCompile(strings.Join(parts[:], sep.re)), bounds: bounds})
		// The same with :: in the place of each run of zero groups. The
		// first group of a public address is never zero.
		for i := 1; i < len(g); i++ {
			for j := i; j < len(g) && g[j] == 0; j++ {
				re := strings.Join(parts[:i], sep.re) + sep.re + sep.re + strings.Join(parts[j+1:], sep.re)
				out = append(out, hostForm{re: regexp.MustCompile(re), bounds: bounds})
			}
		}
	}
	// The sixteen hex digits with nothing between them, and any more of
	// the address after them.
	out = append(out, hostForm{
		re: regexp.MustCompile(hex),
		bounds: func(body string, i, j int) (span, string, bool) {
			end := j
			for end < len(body) && isHexDigit(body[end]) {
				end++
			}
			repl := v6Hex16
			if end > j {
				repl = v6Hex32
			}
			return span{i, end}, caseLikeHex(body[i:end], repl), true
		},
	})
	// The same digits turned round and joined by dots, as in an ip6.arpa
	// name, where the rest of the address stands before them.
	out = append(out, hostForm{
		re: regexp.MustCompile(strings.ReplaceAll(reversedNibbles(hex), ".", `\.`)),
		bounds: func(body string, i, j int) (span, string, bool) {
			start := i
			for start >= 2 && body[start-1] == '.' && isHexDigit(body[start-2]) && (start == 2 || !isAlnum(body[start-3])) {
				start -= 2
			}
			repl := v6Nib16
			if start < i {
				repl = v6Nib32
			}
			return span{start, j}, repl, true
		},
	})
	return out
}

// lowerASCII returns s with its ASCII capitals in lower case. The result
// has the length of s, byte for byte, which strings.ToLower does not
// promise.
func lowerASCII(s string) string {
	i := strings.IndexFunc(s, func(r rune) bool { return r >= 'A' && r <= 'Z' })
	if i < 0 {
		return s
	}
	b := []byte(s)
	for ; i < len(b); i++ {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}

// hostPasses is how often replaceHostForms goes over a page at most. One
// pass replaces every spelling it finds; a second finds what the first
// uncovered where two spellings overlapped. A page that still holds one
// after the last pass is refused by the check.
const hostPasses = 4

// placeholders finds where body holds a text that replaces a spelling of a
// host address. A spelling of a host address can read the same as a
// replacement, as the eight hex digits of 32.1.13.184 are the start of
// the IPv6 replacement's: such a match is the replacement, not the host.
func placeholders(body string) []span {
	var out []span
	for _, r := range hostReplacements() {
		for from := 0; ; {
			i := strings.Index(body[from:], r)
			if i < 0 {
				break
			}
			out = append(out, span{from + i, from + i + len(r)})
			from += i + 1
		}
	}
	return out
}

// hostFormSpans finds the spellings of the host's addresses in body, each
// with its replacement, in the order they stand in.
func (s *Scrubber) hostFormSpans(body string) (spans []span, repl []string) {
	type hit struct {
		span
		repl string
	}
	var hits []hit
	var own []span
	looked := false
	lower := ""
	for k, f := range s.hostForms {
		if k == 0 {
			lower = lowerASCII(body)
		}
		if f.must != "" && !strings.Contains(lower, f.must) {
			continue
		}
		for _, m := range f.re.FindAllStringIndex(lower, -1) {
			v, r, ok := f.bounds(body, m[0], m[1])
			if !ok {
				continue
			}
			if !looked {
				own, looked = placeholders(body), true
			}
			if slices.ContainsFunc(own, func(p span) bool { return p.start <= m[0] && m[1] <= p.end }) {
				continue
			}
			hits = append(hits, hit{v, r})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return a.start - b.start })
	for _, h := range hits {
		spans, repl = append(spans, h.span), append(repl, h.repl)
	}
	return spans, repl
}

// replaceHostForms replaces what hostFormSpans finds. Where two spellings
// overlap, the one that starts first is replaced and the next pass looks
// again.
func (s *Scrubber) replaceHostForms(body string) string {
	for pass := 0; pass < hostPasses; pass++ {
		spans, repl := s.hostFormSpans(body)
		if len(spans) == 0 {
			break
		}
		var b strings.Builder
		last := 0
		for k, v := range spans {
			if v.start < last {
				continue
			}
			b.WriteString(body[last:v.start])
			b.WriteString(repl[k])
			last = v.end
		}
		b.WriteString(body[last:])
		body = b.String()
	}
	return body
}
