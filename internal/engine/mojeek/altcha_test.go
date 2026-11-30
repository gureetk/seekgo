// SPDX-License-Identifier: AGPL-3.0-or-later

package mojeek

import (
	"bytes"
	"context"
	"crypto/pbkdf2"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/netx"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "mojeek", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// syntheticCounter solves the hand-made challenge,
// testdata/mojeek/challenge_synthetic.json. It has the saved challenge's
// algorithm, cost and key length, with made-up values.
const syntheticCounter = 517

// The hand-made challenge solves with syntheticCounter.
func TestSolveSyntheticChallenge(t *testing.T) {
	c, err := ParseChallenge(readFixture(t, "challenge_synthetic.json"))
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Parameters; p.Algorithm != "PBKDF2/SHA-256" || p.Cost != 8000 || p.KeyLength != 32 || len(p.KeyPrefix) != 32 {
		t.Fatalf("parameters %+v", p)
	}
	s, err := Solve(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if s.Counter != syntheticCounter {
		t.Errorf("counter %d, want %d", s.Counter, syntheticCounter)
	}
	if len(s.DerivedKey) != 64 || !strings.HasPrefix(s.DerivedKey, c.Parameters.KeyPrefix) {
		t.Errorf("derived key %q does not start with the key prefix %q", s.DerivedKey, c.Parameters.KeyPrefix)
	}
}

// The saved challenge, scrubbed, has the shape that ParseChallenge reads:
// its values are masked, so no counter solves it.
func TestParseSavedChallenge(t *testing.T) {
	c, err := ParseChallenge(readFixture(t, "challenge.plain.json"))
	if err != nil {
		t.Fatal(err)
	}
	p := c.Parameters
	if p.Algorithm != "PBKDF2/SHA-256" || p.Cost != 8000 || p.KeyLength != 32 || len(p.KeyPrefix) != 32 || len(p.Nonce) != 32 || len(p.Salt) != 32 {
		t.Errorf("parameters %+v", p)
	}
}

// The verify call sends the challenge back as it came, with the solution.
func TestVerifyPayload(t *testing.T) {
	body := readFixture(t, "challenge.plain.json")
	c, err := ParseChallenge(body)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := VerifyPayload(c, Solution{Counter: 42, DerivedKey: "abcd"}, 150)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		t.Fatalf("not standard base64: %v", err)
	}
	var got struct {
		Challenge json.RawMessage `json:"challenge"`
		Solution  map[string]any  `json:"solution"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Challenge, bytes.TrimSpace(body)) {
		t.Errorf("challenge changed on the way back:\n%s", got.Challenge)
	}
	want := map[string]any{"counter": 42.0, "derivedKey": "abcd", "time": 150.0}
	if len(got.Solution) != len(want) {
		t.Errorf("solution %v, want %v", got.Solution, want)
	}
	for k, v := range want {
		if got.Solution[k] != v {
			t.Errorf("solution %v, want %v", got.Solution, want)
		}
	}
}

// The saved answer to a solved challenge is a success; anything else is a
// failed challenge.
func TestParseVerify(t *testing.T) {
	if err := ParseVerify(readFixture(t, "verify.plain.txt")); err != nil {
		t.Errorf("saved answer: %v", err)
	}
	for _, body := range []string{`{"ok":true,"verified":false}`, `{"ok":false,"verified":true}`, `{}`, `<html>blocked</html>`, ``} {
		if err := ParseVerify([]byte(body)); !errors.Is(err, netx.ErrChallengeFailed) {
			t.Errorf("%q: %v", body, err)
		}
	}
}

func TestParseChallengeRefuses(t *testing.T) {
	for _, body := range []string{`<html>`, `{}`, `{"parameters":{}}`, `[1]`} {
		if _, err := ParseChallenge([]byte(body)); !errors.Is(err, netx.ErrChallengeFailed) {
			t.Errorf("%q: %v", body, err)
		}
	}
}

// challenge returns a made-up challenge with p's fields set.
func challenge(p ChallengeParams) *Challenge {
	if p.Algorithm == "" {
		p.Algorithm = "PBKDF2/SHA-256"
	}
	if p.Nonce == "" {
		p.Nonce = "00112233445566778899aabbccddeeff"
	}
	if p.Salt == "" {
		p.Salt = "ffeeddccbbaa99887766554433221100"
	}
	if p.KeyLength == 0 {
		p.KeyLength = 32
	}
	if p.Cost == 0 {
		p.Cost = 1
	}
	return &Challenge{Parameters: p, raw: json.RawMessage(`{}`)}
}

// A challenge from the network is not trusted: every limit holds, and a
// refusal comes at once.
func TestSolveLimits(t *testing.T) {
	never := strings.Repeat("ff", 16) // a 16-byte prefix no counter reaches
	for name, c := range map[string]*Challenge{
		"cost too high":      challenge(ChallengeParams{Cost: MaxCost + 1}),
		"cost negative":      challenge(ChallengeParams{Cost: -5}),
		"key too long":       challenge(ChallengeParams{KeyLength: MaxKeyLength + 1}),
		"prefix past key":    challenge(ChallengeParams{KeyLength: 4, KeyPrefix: "0011223344"}),
		"unknown algorithm":  challenge(ChallengeParams{Algorithm: "SHA-256"}),
		"nonce not hex":      challenge(ChallengeParams{Nonce: "xyz"}),
		"no solution in cap": challenge(ChallengeParams{KeyPrefix: never}),
	} {
		start := time.Now()
		_, err := Solve(context.Background(), c)
		if !errors.Is(err, netx.ErrChallengeFailed) {
			t.Errorf("%s: %v", name, err)
		}
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("%s: took %v", name, d)
		}
	}
}

// The solver stops when its context ends, between two tries.
func TestSolveStopsWithContext(t *testing.T) {
	c := challenge(ChallengeParams{Cost: MaxCost, KeyPrefix: strings.Repeat("ff", 16)})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Solve(ctx, c)
	if !errors.Is(err, netx.ErrChallengeFailed) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
	// One try at MaxCost takes milliseconds; MaxCounter of them would take
	// many seconds.
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("stopped after %v", d)
	}

	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if _, err := Solve(ctx, challenge(ChallengeParams{})); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled context: %v", err)
	}
}

// A made-up challenge solves with each hash: the counter is written after
// the nonce as 4 bytes, big-endian.
func TestSolveEachHash(t *testing.T) {
	for alg, h := range hashes {
		c := challenge(ChallengeParams{Algorithm: alg, KeyLength: 20})
		nonce, _ := hex.DecodeString(c.Parameters.Nonce)
		salt, _ := hex.DecodeString(c.Parameters.Salt)
		key, err := pbkdf2.Key(h, string(append(nonce, 0, 0, 0, 3)), salt, 1, 20)
		if err != nil {
			t.Fatal(err)
		}
		c.Parameters.KeyPrefix = hex.EncodeToString(key[:2])
		s, err := Solve(context.Background(), c)
		if err != nil || s.Counter != 3 || s.DerivedKey != hex.EncodeToString(key) {
			t.Errorf("%s: %+v %v", alg, s, err)
		}
	}
}
