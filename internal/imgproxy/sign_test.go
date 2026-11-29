// SPDX-License-Identifier: AGPL-3.0-or-later

package imgproxy

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

func mustSigner(t *testing.T, secret string) *Signer {
	t.Helper()
	s, err := NewSigner(secret)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// query splits a signed /img URL into its query values.
func query(t *testing.T, signed string) url.Values {
	t.Helper()
	u, err := url.Parse(signed)
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != Path {
		t.Fatalf("path %q, want %q", u.Path, Path)
	}
	return u.Query()
}

func TestSignVerifyRoundTrip(t *testing.T) {
	s := mustSigner(t, "a long enough secret for tests")
	for _, target := range []string{
		"https://tse1.mm.bing.net/th?id=OIP.abc&w=200&h=200&c=7",
		"http://example.com/a b?q=ü#frag",
		"https://imgs.search.brave.com/x/rs:fit:200:200:1/g:ce/aHR0cHM6Ly9leGFt",
		"HTTPS://EXAMPLE.COM:443/",
	} {
		signed, err := s.Sign(target)
		if err != nil {
			t.Fatalf("Sign(%q): %v", target, err)
		}
		q := query(t, signed)
		if strings.ContainsAny(q.Get("u")+q.Get("s"), " +/=#%&?") {
			t.Errorf("signed URL %q has characters that need escaping", signed)
		}
		got, err := s.Verify(q)
		if err != nil || got != target {
			t.Errorf("Verify(Sign(%q)) = %q, %v", target, got, err)
		}
	}
}

func TestSameSecretSameSignature(t *testing.T) {
	const target = "https://example.com/a.jpg"
	a, _ := mustSigner(t, "shared secret").Sign(target)
	b, _ := mustSigner(t, "shared secret").Sign(target)
	if a != b {
		t.Errorf("one secret signed one URL two ways: %q, %q", a, b)
	}
	if _, err := mustSigner(t, "another secret").Verify(query(t, a)); !errors.Is(err, ErrBadSignature) {
		t.Errorf("another secret accepted the signature: %v", err)
	}
}

func TestEmptySecretIsRandomPerSigner(t *testing.T) {
	const target = "https://example.com/a.jpg"
	a, _ := mustSigner(t, "").Sign(target)
	b, _ := mustSigner(t, "").Sign(target)
	if a == b {
		t.Error("two signers with an empty secret share a key")
	}
	if _, err := mustSigner(t, "").Verify(query(t, a)); !errors.Is(err, ErrBadSignature) {
		t.Errorf("a fresh random key accepted the signature: %v", err)
	}
}

func TestVerifyRefuses(t *testing.T) {
	s := mustSigner(t, "a long enough secret for tests")
	signed, err := s.Sign("https://example.com/cat.jpg")
	if err != nil {
		t.Fatal(err)
	}
	good := query(t, signed)
	u, sig := good.Get("u"), good.Get("s")

	other, _ := s.Sign("https://example.com/dog.jpg")
	otherU := query(t, other).Get("u")

	flip := func(s string) string {
		b := []byte(s)
		if b[3] == 'A' {
			b[3] = 'B'
		} else {
			b[3] = 'A'
		}
		return string(b)
	}

	cases := []struct {
		name string
		q    url.Values
		want error
	}{
		{"no parameters", url.Values{}, ErrNoSignature},
		{"no signature", url.Values{"u": {u}}, ErrNoSignature},
		{"no target", url.Values{"s": {sig}}, ErrNoSignature},
		{"empty signature", url.Values{"u": {u}, "s": {""}}, ErrNoSignature},
		{"repeated target", url.Values{"u": {u, otherU}, "s": {sig}}, ErrNoSignature},
		{"repeated signature", url.Values{"u": {u}, "s": {sig, sig}}, ErrNoSignature},
		{"changed signature", url.Values{"u": {u}, "s": {flip(sig)}}, ErrBadSignature},
		{"other target, old signature", url.Values{"u": {otherU}, "s": {sig}}, ErrBadSignature},
		{"changed target", url.Values{"u": {flip(u)}, "s": {sig}}, ErrBadSignature},
		{"short signature", url.Values{"u": {u}, "s": {sig[:20]}}, ErrBadSignature},
		{"padded signature", url.Values{"u": {u}, "s": {sig + "="}}, ErrBadSignature},
		{"signature not base64url", url.Values{"u": {u}, "s": {strings.Repeat("!", len(sig))}}, ErrBadSignature},
		{"signature in std base64", url.Values{"u": {u}, "s": {strings.Repeat("+", len(sig))}}, ErrBadSignature},
		{"huge target", url.Values{"u": {strings.Repeat("A", 2*MaxTargetLen)}, "s": {sig}}, ErrBadSignature},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := s.Verify(c.q)
			if !errors.Is(err, c.want) {
				t.Errorf("err = %v, want %v", err, c.want)
			}
			if got != "" {
				t.Errorf("returned target %q on error", got)
			}
		})
	}
}

func TestSignRefusesTargets(t *testing.T) {
	s := mustSigner(t, "a long enough secret for tests")
	for _, target := range []string{
		"",
		"javascript:alert(1)",
		"data:image/png;base64,AAAA",
		"file:///etc/passwd",
		"ftp://example.com/a.jpg",
		"gopher://example.com/",
		"//example.com/a.jpg",
		"/local/path.jpg",
		"http:///no-host",
		"http:example.com",
		"https://user:pw@example.com/a.jpg",
		"https://user@example.com/a.jpg",
		"https://example.com/" + strings.Repeat("a", MaxTargetLen),
		"http://[::1/",
	} {
		if got, err := s.Sign(target); !errors.Is(err, ErrBadTarget) || got != "" {
			t.Errorf("Sign(%q) = %q, %v; want ErrBadTarget", target, got, err)
		}
	}
}
