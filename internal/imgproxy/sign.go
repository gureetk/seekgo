// SPDX-License-Identifier: AGPL-3.0-or-later

package imgproxy

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Path is the route the proxy serves.
const Path = "/img"

// MaxTargetLen caps the length of a URL the proxy signs or fetches. Engine
// thumbnail URLs are a few hundred bytes at most.
const MaxTargetLen = 4096

var (
	// ErrNoSignature means the request lacks u or s, or repeats one.
	ErrNoSignature = errors.New("imgproxy: missing u or s")
	// ErrBadSignature means s is not the HMAC of u under this server's key.
	ErrBadSignature = errors.New("imgproxy: bad signature")
	// ErrBadTarget means the URL is not one the proxy will sign or fetch.
	ErrBadTarget = errors.New("imgproxy: bad target URL")
)

var b64 = base64.RawURLEncoding.Strict()

// keyLabel separates the proxy's HMAC key from any other use of
// server.secret.
const keyLabel = "seekgo imgproxy url v1"

// Signer makes and checks signed /img URLs. Only URLs the server itself
// produced carry a valid signature, so the proxy is not an open proxy.
type Signer struct {
	key []byte
}

// NewSigner derives the signing key from server.secret. An empty secret
// gives a random key, so signed URLs last only until the next start.
func NewSigner(secret string) (*Signer, error) {
	base := []byte(secret)
	if secret == "" {
		base = make([]byte, 32)
		if _, err := rand.Read(base); err != nil {
			return nil, fmt.Errorf("imgproxy: random key: %w", err)
		}
	}
	m := hmac.New(sha256.New, base)
	m.Write([]byte(keyLabel))
	return &Signer{key: m.Sum(nil)}, nil
}

// Sign returns the proxied form of target: /img?u=<base64url target>&s=<HMAC
// of u>. It refuses a URL the proxy would not fetch.
func (s *Signer) Sign(target string) (string, error) {
	if _, err := ParseTarget(target); err != nil {
		return "", err
	}
	u := b64.EncodeToString([]byte(target))
	return Path + "?u=" + u + "&s=" + s.mac(u), nil
}

// Verify checks the u and s values of an /img request and returns the
// target URL they carry.
func (s *Signer) Verify(query url.Values) (string, error) {
	us, ss := query["u"], query["s"]
	if len(us) != 1 || len(ss) != 1 || us[0] == "" || ss[0] == "" {
		return "", ErrNoSignature
	}
	u, sig := us[0], ss[0]
	if len(u) > b64.EncodedLen(MaxTargetLen) || len(sig) != b64.EncodedLen(sha256.Size) {
		return "", ErrBadSignature
	}
	got, err := b64.DecodeString(sig)
	if err != nil {
		return "", ErrBadSignature
	}
	if !hmac.Equal(got, s.macBytes(u)) {
		return "", ErrBadSignature
	}
	target, err := b64.DecodeString(u)
	if err != nil {
		// Only a server-made u is signed, so this means the key leaked
		// or the encoder broke.
		return "", ErrBadTarget
	}
	if _, err := ParseTarget(string(target)); err != nil {
		return "", err
	}
	return string(target), nil
}

func (s *Signer) macBytes(u string) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(u))
	return m.Sum(nil)
}

func (s *Signer) mac(u string) string { return b64.EncodeToString(s.macBytes(u)) }

// ParseTarget parses a URL the proxy may sign or fetch: absolute http or
// https, with a host, no user info and at most MaxTargetLen bytes. The
// fetch adds its own checks on the host, the port and the address.
func ParseTarget(target string) (*url.URL, error) {
	if len(target) > MaxTargetLen {
		return nil, fmt.Errorf("%w: longer than %d bytes", ErrBadTarget, MaxTargetLen)
	}
	u, err := url.Parse(target)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadTarget, err)
	}
	if err := checkURL(u); err != nil {
		return nil, err
	}
	return u, nil
}

// checkURL holds the checks that apply to the first URL and to every
// redirect hop.
func checkURL(u *url.URL) error {
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return fmt.Errorf("%w: scheme %q", ErrBadTarget, u.Scheme)
	}
	if u.Opaque != "" || u.Hostname() == "" {
		return fmt.Errorf("%w: no host", ErrBadTarget)
	}
	if u.User != nil {
		return fmt.Errorf("%w: user info", ErrBadTarget)
	}
	return nil
}
