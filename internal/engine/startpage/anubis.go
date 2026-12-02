// SPDX-License-Identifier: AGPL-3.0-or-later

// Package startpage is the Startpage engine (M15). It is asked with the
// plain client: two runs of the director's tool showed that Go's plain
// client gets results.
package startpage

// The solver for Anubis, the proof-of-work page that Startpage can answer
// any request with (M15 brief, step 1). The page holds the challenge as
// JSON in <script id="anubis_challenge">. The answer is the smallest number
// whose decimal form, appended to challenge.randomData, gives a SHA-256
// that starts with rules.difficulty zero hex digits. It is handed in with a
// GET of PassPath, whose answer sets the cookies that let the request
// through.
//
// The challenge comes from the network, so the solver trusts none of its
// numbers: it refuses a difficulty above MaxDifficulty as a captcha, gives
// up after a bounded number of tries, and stops when its context ends.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
)

// Limits on what a challenge may ask for.
const (
	// MaxDifficulty is the most leading zero hex digits the solver works
	// for. Each one more takes 16 times as long; 5 takes about a million
	// hashes. The saved challenge asks for 4.
	MaxDifficulty = 5
	// triesPerAnswer is how many times the expected number of tries the
	// solver makes before it gives up. The chance that a challenge has no
	// answer that early is e^-32.
	triesPerAnswer = 32
	// MaxFieldBytes is the longest randomData or id accepted from a
	// challenge page. The saved challenge has 128 and 36 bytes.
	MaxFieldBytes = 1024
	// ctxEvery is how many tries pass between looks at the context.
	ctxEvery = 4096
)

// PassChallengePath is where an answer is handed in, after the challenge's
// base prefix.
const PassChallengePath = "/.within.website/x/cmd/anubis/api/pass-challenge"

// Anubis algorithms that are a SHA-256 proof of work. Both count leading zero
// hex digits; the browser runs fast with several workers and slow with one.
var anubisAlgorithms = map[string]bool{"fast": true, "slow": true}

// AnubisChallenge is a parsed Anubis challenge.
type AnubisChallenge struct {
	Algorithm  string // rules.algorithm, such as "fast"
	Difficulty int    // rules.difficulty: leading zero hex digits
	RandomData string // challenge.randomData
	ID         string // challenge.id
	// BasePrefix is the path prefix that the page's anubis_base_prefix
	// names, usually empty.
	BasePrefix string
}

// AnubisSolution is a solved challenge.
type AnubisSolution struct {
	Nonce int    // the number appended to the random data
	Hash  string // the SHA-256 of both, in lower-case hex
}

// anubisError wraps engine.ErrCaptcha: a challenge the solver refuses or
// cannot solve suspends the engine like a captcha.
func anubisError(format string, args ...any) error {
	return fmt.Errorf("startpage: anubis: %s: %w", fmt.Sprintf(format, args...), engine.ErrCaptcha)
}

// IsAnubis reports whether body is an Anubis challenge page.
func IsAnubis(body []byte) bool {
	return bytes.Contains(body, []byte(`id="anubis_challenge"`))
}

// scriptJSON returns the contents of <script id="<id>" ...>, or false.
func scriptJSON(body []byte, id string) ([]byte, bool) {
	i := bytes.Index(body, []byte(`<script id="`+id+`"`))
	if i < 0 {
		return nil, false
	}
	start := bytes.IndexByte(body[i:], '>')
	if start < 0 {
		return nil, false
	}
	start += i + 1
	end := bytes.Index(body[start:], []byte("</script>"))
	if end < 0 {
		return nil, false
	}
	return body[start : start+end], true
}

// ParseAnubis reads the challenge of an Anubis page. An error wraps
// engine.ErrCaptcha.
func ParseAnubis(body []byte) (*AnubisChallenge, error) {
	raw, ok := scriptJSON(body, "anubis_challenge")
	if !ok {
		return nil, anubisError("no challenge in the page")
	}
	var v struct {
		Rules struct {
			Algorithm  string `json:"algorithm"`
			Difficulty *int   `json:"difficulty"`
		} `json:"rules"`
		Challenge struct {
			ID         string `json:"id"`
			RandomData string `json:"randomData"`
		} `json:"challenge"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, anubisError("challenge is not JSON")
	}
	if v.Rules.Difficulty == nil || v.Challenge.RandomData == "" || v.Challenge.ID == "" {
		return nil, anubisError("challenge lacks its difficulty, random data or id")
	}
	if len(v.Challenge.RandomData) > MaxFieldBytes || len(v.Challenge.ID) > MaxFieldBytes {
		return nil, anubisError("random data or id is longer than %d bytes", MaxFieldBytes)
	}
	c := &AnubisChallenge{
		Algorithm:  v.Rules.Algorithm,
		Difficulty: *v.Rules.Difficulty,
		RandomData: v.Challenge.RandomData,
		ID:         v.Challenge.ID,
	}
	if raw, ok := scriptJSON(body, "anubis_base_prefix"); ok {
		var prefix string
		if json.Unmarshal(raw, &prefix) == nil {
			// The answer goes to this prefix on Startpage, with the
			// session's cookies. A prefix that is not a plain path, such
			// as "@other.example", would send them to another host.
			if !isPathPrefix(prefix) {
				return nil, anubisError("base prefix is not a path")
			}
			c.BasePrefix = strings.TrimRight(prefix, "/")
		}
	}
	return c, nil
}

// isPathPrefix reports whether p is empty or a plain absolute path: one
// slash, then segments of letters, digits, "-", "." and "_" with single
// slashes between them, and none that is "." or "..".
func isPathPrefix(p string) bool {
	if p == "" {
		return true
	}
	if p[0] != '/' {
		return false
	}
	for _, seg := range strings.Split(strings.TrimRight(p[1:], "/"), "/") {
		if seg == "." || seg == ".." {
			return false
		}
		if seg == "" && p != "/" {
			return false
		}
		for i := 0; i < len(seg); i++ {
			c := seg[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_') {
				return false
			}
		}
	}
	return true
}

// SolveAnubis finds the challenge's answer. It returns an error wrapping
// engine.ErrCaptcha for an algorithm that is not a proof of work, a
// difficulty outside 0 to MaxDifficulty, oversized randomData or id, or no
// answer within its tries, and ctx's error, wrapped, when ctx ends first.
func SolveAnubis(ctx context.Context, c *AnubisChallenge) (AnubisSolution, error) {
	if c.Difficulty < 0 || c.Difficulty > MaxDifficulty {
		return AnubisSolution{}, anubisError("difficulty %d is outside 0 to %d", c.Difficulty, MaxDifficulty)
	}
	if len(c.RandomData) > MaxFieldBytes || len(c.ID) > MaxFieldBytes {
		return AnubisSolution{}, anubisError("random data or id is longer than %d bytes", MaxFieldBytes)
	}
	return solveAnubis(ctx, c, triesPerAnswer<<(4*c.Difficulty))
}

func solveAnubis(ctx context.Context, c *AnubisChallenge, maxTries int) (AnubisSolution, error) {
	if !anubisAlgorithms[c.Algorithm] {
		return AnubisSolution{}, anubisError("algorithm %q is not a proof of work", c.Algorithm)
	}
	buf := []byte(c.RandomData)
	n := len(buf)
	for nonce := 0; nonce < maxTries; nonce++ {
		if nonce%ctxEvery == 0 {
			if err := ctx.Err(); err != nil {
				return AnubisSolution{}, fmt.Errorf("startpage: anubis: stopped after %d tries: %w", nonce, err)
			}
		}
		buf = strconv.AppendInt(buf[:n], int64(nonce), 10)
		sum := sha256.Sum256(buf)
		if zeroHexDigits(sum[:], c.Difficulty) {
			return AnubisSolution{Nonce: nonce, Hash: hex.EncodeToString(sum[:])}, nil
		}
	}
	return AnubisSolution{}, anubisError("no answer in %d tries", maxTries)
}

// zeroHexDigits reports whether sum starts with d zero hex digits.
func zeroHexDigits(sum []byte, d int) bool {
	for i := 0; i < d/2; i++ {
		if sum[i] != 0 {
			return false
		}
	}
	return d%2 == 0 || sum[d/2] < 0x10
}

// PassPath returns the path and query that hand in the answer s: redir is
// the path of the request that was challenged, and elapsed the time spent
// solving. The parameters come in the order the browser sends them.
func (c *AnubisChallenge) PassPath(s AnubisSolution, redir string, elapsed time.Duration) string {
	q := []string{
		"response=" + url.QueryEscape(s.Hash),
		"nonce=" + strconv.Itoa(s.Nonce),
		"redir=" + url.QueryEscape(redir),
		"elapsedTime=" + strconv.FormatInt(elapsed.Milliseconds(), 10),
		"id=" + url.QueryEscape(c.ID),
	}
	return c.BasePrefix + PassChallengePath + "?" + strings.Join(q, "&")
}
