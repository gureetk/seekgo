// SPDX-License-Identifier: AGPL-3.0-or-later

package mojeek

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
	"github.com/gureetk/seekgo/internal/netx"
)

// Whatever Mojeek sends, the parser must not panic or hang, and it answers
// with results, with none, with a block, a captcha or a parse error.
func FuzzParseWeb(f *testing.F) {
	for _, name := range []string{
		"web_results.plain.html", "web_none_synthetic.html", "web_none-failed.plain.html",
		"web_page2-failed.plain.html", "preferences.plain.html",
	} {
		_, page := enginetest.Fixture(f, Name, name)
		f.Add(page)
	}
	for _, s := range []string{
		``,
		`<ul class="results-standard"></ul>`,
		`<title>403 Forbidden</title>`,
		`<altcha-widget challengeurl="/captcha/challenge"></altcha-widget>`,
		`<ul class="results-standard"><li><a class="ob" href="https://example.org/a">example.org</a><h2><a href="https://example.org/a">A  title</a></h2><p class="s">Some text</p></li></ul>`,
		`<ul class="results-standard"><li><a class="ob" href="javascript:alert(1)">x</a></li><li><div><a class="ob" href="//no.scheme/">y</a></div></li></ul>`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		res, err := ParseWeb(body)
		if err != nil {
			var pe *engine.ParseError
			if !errors.Is(err, engine.ErrBlocked) && !errors.Is(err, engine.ErrCaptcha) && !errors.As(err, &pe) || len(res) != 0 {
				t.Fatalf("%d results and %T %v", len(res), err, err)
			}
			return
		}
		for _, r := range res {
			u, err := url.Parse(r.URL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
				r.Title != strings.Join(strings.Fields(r.Title), " ") || r.Snippet != strings.Join(strings.Fields(r.Snippet), " ") {
				t.Fatalf("result %+v", r)
			}
		}
	})
}

// FuzzChallenge is the ALTCHA reader: the challenge, the solver's checks of
// what it asks for, the payload sent back, and the verify answer. Whatever
// Mojeek sends, each fails only with netx.ErrChallengeFailed, and the solver
// never works beyond its limits.
func FuzzChallenge(f *testing.F) {
	for _, name := range []string{"challenge.plain.json", "challenge_synthetic.json", "verify.plain.txt"} {
		_, body := enginetest.Fixture(f, Name, name)
		f.Add(body)
	}
	for _, s := range []string{
		``, `{}`, `null`, `[]`, `{"ok":true,"verified":true}`, `{"ok":true}`,
		string(cheapChallenge),
		`{"parameters":{"algorithm":"PBKDF2/SHA-512","cost":2,"keyLength":64,"keyPrefix":"00","nonce":"ab","salt":""},"signature":"s"}`,
		`{"parameters":{"algorithm":"PBKDF2/SHA-384","cost":1,"keyLength":1,"keyPrefix":"0000","nonce":"00","salt":"00"}}`,
		`{"parameters":{"algorithm":"PBKDF2/SHA-256","cost":1,"keyLength":2,"keyPrefix":"A","nonce":"00","salt":"00"}}`,
		`{"parameters":{"algorithm":"PBKDF2/SHA-256","cost":1,"keyLength":1,"keyPrefix":"abc","nonce":"00","salt":"00"}}`,
		`{"parameters":{"algorithm":"SHA-256","cost":1,"keyLength":32,"nonce":"00"}}`,
		`{"parameters":{"algorithm":"PBKDF2/SHA-256","cost":99999999999,"keyLength":-5,"keyPrefix":"zz","nonce":"0","salt":"x"}}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		if err := ParseVerify(body); err != nil && !errors.Is(err, netx.ErrChallengeFailed) {
			t.Fatalf("ParseVerify: %v", err)
		}
		c, err := ParseChallenge(body)
		if err != nil {
			if !errors.Is(err, netx.ErrChallengeFailed) || c != nil {
				t.Fatalf("ParseChallenge: %v, challenge %v", err, c)
			}
			return
		}
		// Two tries where a try is cheap, none where it is not: the
		// checks of the parameters run either way.
		tries := 0
		if p := c.Parameters; p.Cost <= 64 {
			tries = 2
		}
		sol, err := solve(context.Background(), c, tries)
		if err != nil {
			if !errors.Is(err, netx.ErrChallengeFailed) {
				t.Fatalf("solve: %v", err)
			}
			return
		}
		p := c.Parameters
		key, herr := hex.DecodeString(sol.DerivedKey)
		if herr != nil || sol.Counter < 0 || sol.Counter >= tries || len(key) != p.KeyLength || !strings.HasPrefix(sol.DerivedKey, strings.ToLower(p.KeyPrefix)) ||
			p.Cost < 1 || p.Cost > MaxCost || p.KeyLength < 1 || p.KeyLength > MaxKeyLength {
			t.Fatalf("solution %+v for %+v", sol, p)
		}
		payload, err := VerifyPayload(c, sol, 150)
		if err != nil {
			t.Fatalf("VerifyPayload: %v", err)
		}
		raw, err := base64.StdEncoding.DecodeString(payload)
		var sent struct {
			Challenge json.RawMessage `json:"challenge"`
			Solution  struct {
				Counter    *int   `json:"counter"`
				DerivedKey string `json:"derivedKey"`
				Time       int    `json:"time"`
			} `json:"solution"`
		}
		if err != nil || json.Unmarshal(raw, &sent) != nil || sent.Solution.Counter == nil ||
			*sent.Solution.Counter != sol.Counter || sent.Solution.DerivedKey != sol.DerivedKey || sent.Solution.Time != 150 {
			t.Fatalf("payload %s: %v", raw, err)
		}
		// The challenge goes back as it came: Mojeek signed it.
		var came, back any
		if json.Unmarshal(body, &came) != nil || json.Unmarshal(sent.Challenge, &back) != nil {
			t.Fatalf("the challenge sent back is not the JSON that came: %s", sent.Challenge)
		}
		a, _ := json.Marshal(came)
		b, _ := json.Marshal(back)
		if !bytes.Equal(a, b) {
			t.Fatalf("the challenge sent back differs: %s, came %s", b, a)
		}
	})
}
