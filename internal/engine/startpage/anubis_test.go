// SPDX-License-Identifier: AGPL-3.0-or-later

package startpage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
)

// madeUpData is the random data of the made-up challenges. The answers
// below were worked out with Python's hashlib, apart from this code.
const madeUpData = "made-up-random-data-for-seekgo-tests-0f1e2d3c4b5a69788796a5b4c3d2e1f0"

// anubisPage is a made-up challenge page in the shape of the saved one.
func anubisPage(algorithm string, difficulty int, data, id, prefix string) string {
	return `<!doctype html><html><head><title>Making sure you're not a bot!</title>
<script id="anubis_version" type="application/json">"v1.26.4"
</script><script id="anubis_challenge" type="application/json">{"rules":{"algorithm":"` + algorithm +
		`","difficulty":` + strconv.Itoa(difficulty) + `},"challenge":{"issuedAt":"2026-01-01T00:00:00.000000000Z",` +
		`"id":"` + id + `","method":"` + algorithm + `","randomData":"` + data + `","difficulty":` + strconv.Itoa(difficulty) +
		`,"spent":false}}
</script><script id="anubis_base_prefix" type="application/json">"` + prefix + `"
</script></head><body><h1>Making sure you're not a bot!</h1></body></html>`
}

func TestSolveAnubis(t *testing.T) {
	for _, c := range []struct {
		difficulty, nonce int
		hash              string
	}{
		{3, 312, "0006e3f391bb8ab55081ef59504b03d2ddf5cfd252c66be8257711b2f18cd977"},
		{4, 2914, "0000dc305d10f642a7236314f0842ab20455008a8b816b65e96642d6b9c290d5"},
		{1, 0, "0919e2f5f57cc140d2b9dfa2f42655e844c6bdca2107e75163761397d5d62103"},
		{0, 0, ""},
	} {
		ch := &AnubisChallenge{Algorithm: "fast", Difficulty: c.difficulty, RandomData: madeUpData, ID: "x"}
		s, err := SolveAnubis(context.Background(), ch)
		if err != nil {
			t.Fatalf("difficulty %d: %v", c.difficulty, err)
		}
		if s.Nonce != c.nonce || c.hash != "" && s.Hash != c.hash {
			t.Errorf("difficulty %d: got %d %s, want %d %s", c.difficulty, s.Nonce, s.Hash, c.nonce, c.hash)
		}
		// The answer is the smallest one, and its hash is the real one.
		sum := sha256.Sum256([]byte(madeUpData + strconv.Itoa(s.Nonce)))
		if s.Hash != hex.EncodeToString(sum[:]) || !strings.HasPrefix(s.Hash, strings.Repeat("0", c.difficulty)) {
			t.Errorf("difficulty %d: hash %s is not the answer's", c.difficulty, s.Hash)
		}
		for n := 0; n < s.Nonce; n++ {
			sum := sha256.Sum256([]byte(madeUpData + strconv.Itoa(n)))
			if strings.HasPrefix(hex.EncodeToString(sum[:]), strings.Repeat("0", c.difficulty)) {
				t.Fatalf("difficulty %d: %d answers too, and is smaller", c.difficulty, n)
			}
		}
	}
	// slow is the same work.
	s, err := SolveAnubis(context.Background(), &AnubisChallenge{Algorithm: "slow", Difficulty: 3, RandomData: madeUpData, ID: "x"})
	if err != nil || s.Nonce != 312 {
		t.Errorf("slow: %+v, %v", s, err)
	}
}

func TestZeroHexDigits(t *testing.T) {
	sum := []byte{0x00, 0x00, 0x1f, 0xff} // 00001fff: four zero hex digits
	for d, want := range []bool{true, true, true, true, true, false, false} {
		if got := zeroHexDigits(sum, d); got != want {
			t.Errorf("zeroHexDigits(%x, %d) = %t, want %t", sum, d, got, want)
		}
	}
}

// A challenge comes from the network: a difficulty above 5, a negative one,
// an oversized randomData or id, or an algorithm that is not a proof of
// work is a captcha.
func TestAnubisRefuses(t *testing.T) {
	for _, ch := range []*AnubisChallenge{
		{Algorithm: "fast", Difficulty: MaxDifficulty + 1, RandomData: madeUpData, ID: "x"},
		{Algorithm: "fast", Difficulty: 64, RandomData: madeUpData, ID: "x"},
		{Algorithm: "fast", Difficulty: -1, RandomData: madeUpData, ID: "x"},
		{Algorithm: "metarefresh", Difficulty: 1, RandomData: madeUpData, ID: "x"},
		{Algorithm: "", Difficulty: 1, RandomData: madeUpData, ID: "x"},
		{Algorithm: "fast", Difficulty: 1, RandomData: strings.Repeat("a", MaxFieldBytes+1), ID: "x"},
		{Algorithm: "fast", Difficulty: 1, RandomData: madeUpData, ID: strings.Repeat("b", MaxFieldBytes+1)},
	} {
		start := time.Now()
		_, err := SolveAnubis(context.Background(), ch)
		if !errors.Is(err, engine.ErrCaptcha) {
			t.Errorf("%+v: %v, want a captcha", ch, err)
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("%+v: refused after %v", ch, d)
		}
	}
}

// The solver gives up after its tries, as a captcha.
func TestAnubisGivesUp(t *testing.T) {
	ch := &AnubisChallenge{Algorithm: "fast", Difficulty: 4, RandomData: madeUpData, ID: "x"}
	_, err := solveAnubis(context.Background(), ch, 2914) // the answer is 2914
	if !errors.Is(err, engine.ErrCaptcha) || !strings.Contains(err.Error(), "no answer in 2914 tries") {
		t.Errorf("err = %v", err)
	}
}

// The solver stops when its context ends, with the context's error, which
// is not a captcha.
func TestAnubisStopsWithContext(t *testing.T) {
	// No difficulty-5 answer for this data comes before 2286335 tries.
	ch := &AnubisChallenge{Algorithm: "fast", Difficulty: 5, RandomData: madeUpData, ID: "x"}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := SolveAnubis(ctx, ch)
	if !errors.Is(err, context.Canceled) || errors.Is(err, engine.ErrCaptcha) {
		t.Errorf("cancelled: %v", err)
	}

	ctx, cancel = context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = SolveAnubis(ctx, ch)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("deadline: %v", err)
	}
	if engine.Classify(nil, err) != engine.Timeout {
		t.Errorf("deadline is classified %v", engine.Classify(nil, err))
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("stopped %v after the start, the deadline was 20ms", d)
	}
}

func TestParseAnubis(t *testing.T) {
	page := anubisPage("fast", 4, madeUpData, "019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a5b", "/anubis/")
	if !IsAnubis([]byte(page)) {
		t.Fatal("IsAnubis = false")
	}
	c, err := ParseAnubis([]byte(page))
	if err != nil {
		t.Fatal(err)
	}
	want := AnubisChallenge{Algorithm: "fast", Difficulty: 4, RandomData: madeUpData, ID: "019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a5b", BasePrefix: "/anubis"}
	if *c != want {
		t.Errorf("got %+v\nwant %+v", *c, want)
	}
	// Fields at exactly MaxFieldBytes are still accepted.
	atCap := anubisPage("fast", 1, strings.Repeat("a", MaxFieldBytes), strings.Repeat("b", MaxFieldBytes), "")
	if _, err := ParseAnubis([]byte(atCap)); err != nil {
		t.Errorf("at cap (%d bytes): %v", MaxFieldBytes, err)
	}
}

func TestParseAnubisRefuses(t *testing.T) {
	for name, page := range map[string]string{
		"no challenge":        `<html><body>Startpage</body></html>`,
		"not JSON":            `<script id="anubis_challenge" type="application/json">{"rules":</script>`,
		"no difficulty":       `<script id="anubis_challenge" type="application/json">{"rules":{"algorithm":"fast"},"challenge":{"id":"a","randomData":"b"}}</script>`,
		"no random data":      `<script id="anubis_challenge" type="application/json">{"rules":{"algorithm":"fast","difficulty":4},"challenge":{"id":"a"}}</script>`,
		"no end of script":    `<script id="anubis_challenge" type="application/json">{"rules":{}}`,
		"randomData too long": anubisPage("fast", 1, strings.Repeat("a", MaxFieldBytes+1), "id", ""),
		"id too long":         anubisPage("fast", 1, madeUpData, strings.Repeat("b", MaxFieldBytes+1), ""),
	} {
		if _, err := ParseAnubis([]byte(page)); !errors.Is(err, engine.ErrCaptcha) {
			t.Errorf("%s: %v, want a captcha", name, err)
		}
	}
	if IsAnubis([]byte(`<html><body>Startpage</body></html>`)) {
		t.Error("IsAnubis on an ordinary page")
	}
}

// The saved challenge page has its values masked, so it only shows that the
// JSON is read where Startpage put it.
func TestParseAnubisSavedPage(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "startpage", "web_results_anubis.plain.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !IsAnubis(b) {
		t.Fatal("IsAnubis = false")
	}
	c, err := ParseAnubis(b)
	if err != nil {
		t.Fatal(err)
	}
	if c.Algorithm != "fast" || c.Difficulty != 4 || len(c.RandomData) != 128 || len(c.ID) != 36 || c.BasePrefix != "" {
		t.Errorf("got %+v", *c)
	}
}

func TestPassPath(t *testing.T) {
	c := &AnubisChallenge{ID: "019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a5b"}
	s := AnubisSolution{Nonce: 2914, Hash: "0000dc305d10f642a7236314f0842ab20455008a8b816b65e96642d6b9c290d5"}
	want := "/.within.website/x/cmd/anubis/api/pass-challenge?response=0000dc305d10f642a7236314f0842ab20455008a8b816b65e96642d6b9c290d5" +
		"&nonce=2914&redir=%2Fsp%2Fsearch%3Fquery%3Drust%26page%3D2&elapsedTime=1234&id=019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a5b"
	if got := c.PassPath(s, "/sp/search?query=rust&page=2", 1234500*time.Microsecond); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	c.BasePrefix = "/anubis"
	if got := c.PassPath(s, "/", 0); !strings.HasPrefix(got, "/anubis/.within.website/x/cmd/anubis/api/pass-challenge?") ||
		!strings.Contains(got, "&redir=%2F&elapsedTime=0&") {
		t.Errorf("with a prefix: %s", got)
	}
}

// The page's base prefix is where the answer goes, with the session's
// cookies. Only a plain path is taken; anything else is a challenge the
// solver refuses, so that no page can send the answer to another host.
// FuzzAnubis found the first of these.
func TestParseAnubisBasePrefix(t *testing.T) {
	for prefix, want := range map[string]string{
		"": "", "/": "", "/anubis": "/anubis", "/anubis/": "/anubis", "/a/b-c/d_e.f": "/a/b-c/d_e.f",
	} {
		c, err := ParseAnubis([]byte(anubisPage("fast", 1, madeUpData, "id", prefix)))
		if err != nil || c.BasePrefix != want {
			t.Errorf("prefix %q: %v, %+v; want %q", prefix, err, c, want)
			continue
		}
		u, err := url.Parse(Base + c.PassPath(AnubisSolution{Hash: "00"}, "/sp/search", time.Second))
		if err != nil || u.Host != "www.startpage.com" || u.Path != want+PassChallengePath {
			t.Errorf("prefix %q: the answer goes to %v (%v)", prefix, u, err)
		}
	}
	for _, prefix := range []string{
		"@other.example", "@other.example/", ".other.example", ":8443", "//other.example", "//other.example/x",
		"/a//b", "/../x", "/a/./b", "/a/..", "anubis", "/a?x=1", "/a#x", "/a b", "/a%2f", `/a\\b`, "/é",
		"https://other.example", "/a@b", "/a:b",
	} {
		if c, err := ParseAnubis([]byte(anubisPage("fast", 1, madeUpData, "id", prefix))); !errors.Is(err, engine.ErrCaptcha) || c != nil {
			t.Errorf("prefix %q: %v, %+v; want a captcha", prefix, err, c)
		}
	}
}
