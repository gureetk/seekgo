// SPDX-License-Identifier: AGPL-3.0-or-later

package imgproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// ErrBlocked means the SSRF guard refused a host, a port or an address.
var ErrBlocked = errors.New("imgproxy: blocked")

// AllowedPorts are the only ports the proxy connects to.
var AllowedPorts = []uint16{80, 443}

func portAllowed(p uint16) bool {
	for _, a := range AllowedPorts {
		if p == a {
			return true
		}
	}
	return false
}

// metadataIP is the cloud metadata address. It is link-local, so the
// link-local rule already blocks it; it is named here because it is the
// address SSRF attacks go for first.
var metadataIP = netip.MustParseAddr("169.254.169.254")

// blockedPrefixes are the ranges that netip's own tests do not cover. The
// rest (loopback, private, link-local, multicast, unspecified) are checked
// with netip's methods in Blocked.
var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		// IPv4
		"0.0.0.0/8",          // "this network"
		"100.64.0.0/10",      // CGNAT, RFC 6598
		"192.0.0.0/24",       // IETF protocol assignments
		"192.0.2.0/24",       // TEST-NET-1
		"198.18.0.0/15",      // benchmarking
		"198.51.100.0/24",    // TEST-NET-2
		"203.0.113.0/24",     // TEST-NET-3
		"240.0.0.0/4",        // reserved, and 255.255.255.255
		"169.254.169.254/32", // cloud metadata, also link-local
		// IPv6
		"::/96",           // IPv4-compatible (deprecated), with :: and ::1
		"::ffff:0:0:0/96", // IPv4-translated (SIIT), RFC 2765
		"64:ff9b:1::/48",  // local-use NAT64, RFC 8215: a gateway on the host's own network
		"100::/64",        // discard
		"2001::/32",       // Teredo, which tunnels to an embedded IPv4
		"2001:2::/48",     // benchmarking, RFC 5180
		"2001:db8::/32",   // documentation
		"2001:10::/28",    // ORCHID
		"2001:20::/28",    // ORCHIDv2
		"2002::/16",       // 6to4, which tunnels to an embedded IPv4
		"3fff::/20",       // documentation
		"5f00::/16",       // segment routing SIDs
		"fec0::/10",       // site-local (deprecated)
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// nat64 is the well-known NAT64 prefix. An address in it stands for the
// IPv4 address in its last 32 bits, which is checked in its place. The
// local-use prefix 64:ff9b:1::/48 is refused whole instead: where the
// IPv4 address sits in it depends on the network's own gateway.
var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// Blocked reports whether the proxy must not connect to a. It blocks
// loopback, private (RFC 1918 and fc00::/7), link-local (with the metadata
// address 169.254.169.254), CGNAT, multicast, unspecified, broadcast and
// reserved addresses, for IPv4 and IPv6. An IPv4-mapped IPv6 address is
// checked as the IPv4 address it carries.
func Blocked(a netip.Addr) bool {
	if !a.IsValid() {
		return true
	}
	a = a.WithZone("").Unmap()
	if nat64.Contains(a) {
		b := a.As16()
		return Blocked(netip.AddrFrom4([4]byte(b[12:16])))
	}
	if a == metadataIP || !a.IsGlobalUnicast() || a.IsPrivate() ||
		a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// asciiHost returns the one ASCII form of a host name that the proxy both
// checks and dials. A name that has no clean ASCII form is refused, so two
// spellings of one name cannot pass the checks differently (the class of
// bug behind GO-2026-5026).
func asciiHost(host string) (string, error) {
	if host == "" {
		return "", fmt.Errorf("%w: empty host", ErrBlocked)
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if a.Zone() != "" {
			return "", fmt.Errorf("%w: zoned address", ErrBlocked)
		}
		return a.String(), nil
	}
	// A name that is not UTF-8 has no ASCII form: idna would write its
	// broken bytes as U+FFFD and return a name that it refuses itself
	// (FuzzSignedAddress found "t\xd0.t", which came out as xn--t-q10i.t).
	if !utf8.ValidString(host) {
		return "", fmt.Errorf("%w: host name is not UTF-8", ErrBlocked)
	}
	ascii, err := idna.Lookup.ToASCII(host)
	if err != nil {
		return "", fmt.Errorf("%w: host name: %v", ErrBlocked, err)
	}
	// The ASCII form must read as itself. If it does not, the name has
	// two spellings after all, and the dialer would refuse the second.
	if again, err := idna.Lookup.ToASCII(ascii); err != nil || again != ascii {
		return "", fmt.Errorf("%w: host name has no stable ASCII form", ErrBlocked)
	}
	ascii = strings.ToLower(strings.TrimSuffix(ascii, "."))
	for i := 0; i < len(ascii); i++ {
		c := ascii[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.') {
			return "", fmt.Errorf("%w: host name has %q", ErrBlocked, c)
		}
	}
	if ascii == "" || strings.Contains(ascii, "..") || strings.HasPrefix(ascii, ".") {
		return "", fmt.Errorf("%w: host name", ErrBlocked)
	}
	// Single-label names (router, metadata) and localhost name hosts on
	// the local network. Their addresses would be blocked anyway.
	if !strings.Contains(ascii, ".") || ascii == "localhost" || strings.HasSuffix(ascii, ".localhost") {
		return "", fmt.Errorf("%w: local host name", ErrBlocked)
	}
	// A name such as 127.1 or 2130706433 is not an address to netip, but
	// some resolvers read it as one. No real top-level domain is numeric.
	last := ascii[strings.LastIndexByte(ascii, '.')+1:]
	if last == "" || last[0] >= '0' && last[0] <= '9' {
		return "", fmt.Errorf("%w: numeric host name", ErrBlocked)
	}
	if v, err := netip.ParseAddr(ascii); err == nil {
		// The ASCII form of a Unicode name turned out to be an address.
		return v.String(), nil
	}
	return ascii, nil
}

// normalizeURL checks one URL, the first or a redirect hop, and rewrites
// its host to the ASCII form that the dialer will see. The port must be
// one of AllowedPorts.
func normalizeURL(u *url.URL) error {
	if err := checkURL(u); err != nil {
		return err
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host, err := asciiHost(u.Hostname())
	if err != nil {
		return err
	}
	port := u.Port()
	switch {
	case port == "" && u.Scheme == "http":
		port = "80"
	case port == "":
		port = "443"
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil || !portAllowed(uint16(p)) {
		return fmt.Errorf("%w: port %s", ErrBlocked, port)
	}
	if u.Port() == "" {
		u.Host = hostPort(host, "")
	} else {
		u.Host = hostPort(host, port)
	}
	u.Fragment, u.RawFragment = "", ""
	return nil
}

func hostPort(host, port string) string {
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port == "" {
		return host
	}
	return host + ":" + port
}

// Resolver looks up a host name's addresses. *net.Resolver satisfies it;
// tests use a fake one.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// guard is the proxy's dialer. It resolves the host itself, refuses the
// connection if any address is blocked, and connects to an address it
// checked, so a DNS answer that changes between check and connect (DNS
// rebinding) cannot reach a blocked address. net/http calls it for every
// new connection, so it runs again on every redirect hop.
type guard struct {
	resolver Resolver
	// dial connects to a checked ip:port. It is a net.Dialer whose
	// Control checks the socket address once more; tests swap it to
	// reach httptest servers.
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (g *guard) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return nil, fmt.Errorf("%w: network %q", ErrBlocked, network)
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBlocked, err)
	}
	p, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil || !portAllowed(uint16(p)) {
		return nil, fmt.Errorf("%w: port %s", ErrBlocked, portStr)
	}
	ascii, err := asciiHost(host)
	if err != nil {
		return nil, err
	}
	if ascii != strings.ToLower(host) {
		// normalizeURL already rewrote the host, so a difference here
		// means something bypassed it. Refuse rather than guess.
		return nil, fmt.Errorf("%w: host %q is not in ASCII form", ErrBlocked, host)
	}

	var addrs []netip.Addr
	if a, err := netip.ParseAddr(ascii); err == nil {
		addrs = []netip.Addr{a}
	} else {
		addrs, err = g.resolver.LookupNetIP(ctx, "ip", ascii)
		if err != nil {
			return nil, err
		}
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("imgproxy: %s has no addresses", ascii)
	}
	// One blocked answer blocks the host: a name that mixes public and
	// private addresses is not one to trust.
	for _, a := range addrs {
		if Blocked(a) {
			return nil, fmt.Errorf("%w: %s resolves to a blocked address", ErrBlocked, ascii)
		}
	}
	var errs []error
	for _, a := range addrs {
		ap := netip.AddrPortFrom(a.Unmap().WithZone(""), uint16(p))
		c, err := g.dial(ctx, "tcp", ap.String())
		if err == nil {
			return c, nil
		}
		errs = append(errs, err)
		if ctx.Err() != nil {
			break
		}
	}
	return nil, errors.Join(errs...)
}

// controlAddr is net.Dialer's Control hook: the last check, on the address
// the socket is about to connect to.
func controlAddr(network, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBlocked, err)
	}
	if Blocked(ap.Addr()) || !portAllowed(ap.Port()) {
		return fmt.Errorf("%w: %s", ErrBlocked, address)
	}
	return nil
}
