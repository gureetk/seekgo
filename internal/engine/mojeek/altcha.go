// SPDX-License-Identifier: AGPL-3.0-or-later

package mojeek

// The ALTCHA proof-of-work solver for Mojeek's handshake. Ported from
// SearXNG: solve_altcha in searx/utils.py and _captcha_token in
// searx/engines/mojeek.py.
//
// The challenge comes from the network, so the solver trusts none of its
// numbers: it counts to MaxCounter at most, refuses a cost above MaxCost
// and a key longer than MaxKeyLength, and stops when its context ends. A
// hostile challenge cannot keep a processor busy for longer than
// MaxCounter tries of MaxCost iterations.

import (
	"bytes"
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"strings"

	"github.com/gureetk/seekgo/internal/netx"
)

// Limits on what a challenge may ask for.
const (
	// MaxCounter is how far the solver counts. SearXNG gives up after
	// 1000 tries too; the saved challenge needed 274.
	MaxCounter = 1000
	// MaxCost is the most PBKDF2 iterations per try. The saved challenge
	// asks for 8000.
	MaxCost = 50_000
	// MaxKeyLength is the longest derived key, in bytes. The saved
	// challenge asks for 32.
	MaxKeyLength = 64
	// MaxHexParam is the longest nonce or salt, in hex digits. The saved
	// challenge has 32 each.
	MaxHexParam = 1024
)

// Challenge is the answer to ChallengeRequest: an ALTCHA challenge with
// PBKDF2 parameters and the server's signature over them.
type Challenge struct {
	Parameters ChallengeParams `json:"parameters"`
	// raw is the whole object as it came. The verify call sends it back.
	raw json.RawMessage
}

// ChallengeParams are the parameters of a challenge. The counter is
// written after Nonce as 4 bytes, big-endian, and the result is the
// PBKDF2 password; the solution is the first counter whose derived key
// starts with KeyPrefix. Nonce, Salt and KeyPrefix are hex.
type ChallengeParams struct {
	Algorithm string `json:"algorithm"` // such as "PBKDF2/SHA-256"
	Cost      int    `json:"cost"`      // iterations
	KeyLength int    `json:"keyLength"` // bytes
	KeyPrefix string `json:"keyPrefix"`
	Nonce     string `json:"nonce"`
	Salt      string `json:"salt"`
}

// Solution is a solved challenge.
type Solution struct {
	Counter    int
	DerivedKey string // hex
}

// challengeError wraps netx.ErrChallengeFailed, so the engine reports a
// failed handshake as a captcha.
func challengeError(format string, args ...any) error {
	return fmt.Errorf("mojeek: altcha: %s: %w", fmt.Sprintf(format, args...), netx.ErrChallengeFailed)
}

// ParseChallenge reads the answer to ChallengeRequest.
func ParseChallenge(body []byte) (*Challenge, error) {
	var c Challenge
	if err := json.Unmarshal(body, &c); err != nil {
		return nil, challengeError("challenge is not JSON")
	}
	if c.Parameters.Algorithm == "" || c.Parameters.Nonce == "" {
		return nil, challengeError("challenge has no parameters")
	}
	c.raw = append(json.RawMessage(nil), body...)
	return &c, nil
}

// hashes are the PBKDF2 hash functions an ALTCHA challenge can name.
var hashes = map[string]func() hash.Hash{
	"PBKDF2/SHA-256": sha256.New,
	"PBKDF2/SHA-384": sha512.New384,
	"PBKDF2/SHA-512": sha512.New,
}

// Solve finds the challenge's counter. It returns an error wrapping
// netx.ErrChallengeFailed when the challenge breaks a limit, when no
// counter below MaxCounter fits, or when ctx ends first.
func Solve(ctx context.Context, c *Challenge) (Solution, error) {
	return solve(ctx, c, MaxCounter)
}

func solve(ctx context.Context, c *Challenge, maxCounter int) (Solution, error) {
	p := c.Parameters
	h, ok := hashes[p.Algorithm]
	if !ok {
		return Solution{}, challengeError("unknown algorithm %q", p.Algorithm)
	}
	if len(p.Nonce) > MaxHexParam || len(p.Salt) > MaxHexParam {
		return Solution{}, challengeError("nonce or salt is longer than %d hex digits", MaxHexParam)
	}
	nonce, err1 := hex.DecodeString(p.Nonce)
	salt, err2 := hex.DecodeString(p.Salt)
	fits, err3 := keyPrefix(p.KeyPrefix)
	if err := errors.Join(err1, err2, err3); err != nil {
		return Solution{}, challengeError("nonce, salt or key prefix is not hex")
	}
	switch {
	case p.Cost < 1 || p.Cost > MaxCost:
		return Solution{}, challengeError("cost %d is outside 1 to %d", p.Cost, MaxCost)
	case p.KeyLength < 1 || p.KeyLength > MaxKeyLength:
		return Solution{}, challengeError("key length %d is outside 1 to %d", p.KeyLength, MaxKeyLength)
	case len(p.KeyPrefix) > 2*p.KeyLength:
		return Solution{}, challengeError("key prefix is longer than the key")
	}
	password := make([]byte, len(nonce)+4)
	copy(password, nonce)
	for n := 0; n < maxCounter; n++ {
		if err := ctx.Err(); err != nil {
			return Solution{}, fmt.Errorf("mojeek: altcha: stopped after %d tries: %w: %w", n, netx.ErrChallengeFailed, err)
		}
		binary.BigEndian.PutUint32(password[len(nonce):], uint32(n))
		key, err := pbkdf2.Key(h, string(password), salt, p.Cost, p.KeyLength)
		if err != nil {
			return Solution{}, challengeError("pbkdf2: %v", err)
		}
		if fits(key) {
			return Solution{Counter: n, DerivedKey: hex.EncodeToString(key)}, nil
		}
	}
	return Solution{}, challengeError("no solution in %d tries", maxCounter)
}

// keyPrefix returns the test of a derived key against the challenge's key
// prefix, or an error when the prefix is not hex. It compares as ALTCHA's
// own solver does (solveChallenge in src/v2/pow.ts of altcha-org/altcha-lib;
// SearXNG's solve_altcha reads the prefix as bytes only): the bytes when
// the prefix has an even number of hex digits, and the key's lower-case hex
// text when the number is odd, since its last digit is half a byte.
func keyPrefix(prefix string) (fits func(key []byte) bool, err error) {
	if len(prefix)%2 == 0 {
		b, err := hex.DecodeString(prefix)
		return func(key []byte) bool { return bytes.HasPrefix(key, b) }, err
	}
	if _, err := hex.DecodeString(prefix + "0"); err != nil {
		return nil, err
	}
	text := strings.ToLower(prefix)
	return func(key []byte) bool { return strings.HasPrefix(hex.EncodeToString(key), text) }, nil
}

// VerifyPayload returns the value of the verify call's altcha part: the
// base64 of the challenge as it came and the solution, with took as the
// solving time in milliseconds that the browser widget reports.
func VerifyPayload(c *Challenge, s Solution, took int) (string, error) {
	type solution struct {
		Counter    int    `json:"counter"`
		DerivedKey string `json:"derivedKey"`
		Time       int    `json:"time"`
	}
	b, err := json.Marshal(struct {
		Challenge json.RawMessage `json:"challenge"`
		Solution  solution        `json:"solution"`
	}{c.raw, solution{s.Counter, s.DerivedKey, took}})
	if err != nil {
		return "", challengeError("payload: %v", err)
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// ParseVerify reads the answer to the verify call. Only an answer that says
// both ok and verified is a success; anything else wraps
// netx.ErrChallengeFailed.
func ParseVerify(body []byte) error {
	var v struct {
		OK       bool `json:"ok"`
		Verified bool `json:"verified"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return challengeError("verify answer is not JSON")
	}
	if !v.OK || !v.Verified {
		return challengeError("verify answer: ok %t, verified %t", v.OK, v.Verified)
	}
	return nil
}
