// SPDX-License-Identifier: AGPL-3.0-or-later

package imgproxy

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

// FuzzSignedAddress is the signed /img address, which any visitor can
// write: the u and s values of the query. Whatever they hold, the proxy
// takes a target only with the signature the server's key makes for that
// u, the target is then one the proxy may fetch, and every refusal is one
// of the three errors that ServeHTTP knows how to answer.
func FuzzSignedAddress(f *testing.F) {
	signer, err := NewSigner("the fuzz test's secret")
	if err != nil {
		f.Fatal(err)
	}
	for _, target := range []string{
		"https://ts1.mm.bing.net/th?id=OIP.abc&pid=15.1", "http://img.example/a.png", "https://imgs.search.brave.com/x/rs:fit:500:0:0:0/g:ce/aHR0cHM6Ly9leGFtcGxlLm9yZy9hLmpwZw",
		"javascript:alert(1)", "https://user:pw@img.example/a.png", "//img.example/a.png", "", "https://", "ftp://img.example/a", "https://[::1]/a.png",
	} {
		u := b64.EncodeToString([]byte(target))
		f.Add(u, signer.mac(u), false)
		f.Add(u, signer.mac(u), true)
		f.Add(u, "", false)
	}
	f.Add("!!!", "x", true)
	f.Add("aHR0cDovL2ltZy5leGFtcGxlL2EucG5n", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", false)
	f.Add(strings.Repeat("A", 4000), strings.Repeat("A", 43), true)
	f.Fuzz(func(t *testing.T, u, sig string, sign bool) {
		if sign {
			// The server's own signature over whatever u holds: what
			// a leaked key or a broken encoder would let through.
			sig = signer.mac(u)
		}
		// The query as it travels: built, written out and read again.
		q, err := url.ParseQuery(url.Values{"u": {u}, "s": {sig}}.Encode())
		if err != nil {
			t.Fatal(err)
		}
		target, err := signer.Verify(q)
		if err != nil {
			if target != "" || !errors.Is(err, ErrNoSignature) && !errors.Is(err, ErrBadSignature) && !errors.Is(err, ErrBadTarget) {
				t.Fatalf("Verify: target %q, %T %v", target, err, err)
			}
			if code := status(err); errors.Is(err, ErrBadTarget) && code != 403 {
				t.Fatalf("status %d for %v", code, err)
			}
			return
		}
		if sig != signer.mac(u) {
			t.Fatalf("u %q passed with the signature %q, which is not the key's", u, sig)
		}
		if len(target) > MaxTargetLen {
			t.Fatalf("a target of %d bytes passed", len(target))
		}
		pu, err := ParseTarget(target)
		if err != nil {
			t.Fatalf("target %q passed: %v", target, err)
		}
		if scheme := strings.ToLower(pu.Scheme); scheme != "http" && scheme != "https" || pu.Hostname() == "" || pu.User != nil {
			t.Fatalf("target %q passed", target)
		}
		// What the server signs for a target, it accepts for that target.
		path, err := signer.Sign(target)
		if err != nil {
			t.Fatalf("Sign(%q): %v", target, err)
		}
		rest, ok := strings.CutPrefix(path, Path+"?")
		q2, err := url.ParseQuery(rest)
		if !ok || err != nil {
			t.Fatalf("Sign(%q) = %q", target, path)
		}
		if again, err := signer.Verify(q2); err != nil || again != target {
			t.Fatalf("Sign(%q) = %q, which verifies as %q, %v", target, path, again, err)
		}
		checkGuardedURL(t, pu)
	})
}

// checkGuardedURL runs the fetch's first step on a target that passed
// ParseTarget: normalizeURL either refuses it, or leaves a URL whose host
// is the one ASCII form that the guard's dialer accepts.
func checkGuardedURL(t *testing.T, u *url.URL) {
	t.Helper()
	before := u.String()
	if err := normalizeURL(u); err != nil {
		if !errors.Is(err, ErrBlocked) && !errors.Is(err, ErrBadTarget) {
			t.Fatalf("normalizeURL(%q): %T %v", before, err, err)
		}
		return
	}
	host := u.Hostname()
	if u.Scheme != "http" && u.Scheme != "https" || host == "" || u.User != nil || u.Fragment != "" {
		t.Fatalf("normalizeURL(%q) left %q", before, u)
	}
	if p := u.Port(); p != "" && p != "80" && p != "443" {
		t.Fatalf("normalizeURL(%q) left port %s", before, p)
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == ':') {
			t.Fatalf("normalizeURL(%q) left the host %q", before, host)
		}
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if a.Zone() != "" || a.String() != host {
			t.Fatalf("normalizeURL(%q) left the address %q", before, host)
		}
	} else if !strings.Contains(host, ".") || strings.Contains(host, ":") {
		t.Fatalf("normalizeURL(%q) left the host %q, which is neither an address nor a full name", before, host)
	}
	// One spelling only: the host it left reads as itself, and the URL
	// written out and parsed again is the same URL.
	if again, err := asciiHost(host); err != nil || again != host {
		t.Fatalf("normalizeURL(%q) left the host %q, which reads as %q, %v", before, host, again, err)
	}
	u2, err := url.Parse(u.String())
	if err != nil || u2.Hostname() != host || u2.Port() != u.Port() || u2.Scheme != u.Scheme {
		t.Fatalf("normalizeURL(%q) left %q, which parses as %v, %v", before, u, u2, err)
	}
	if err := normalizeURL(u2); err != nil || u2.String() != u.String() {
		t.Fatalf("normalizeURL(%q) left %q, which normalizes to %q, %v", before, u, u2, err)
	}
}
