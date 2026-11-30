// SPDX-License-Identifier: AGPL-3.0-or-later

package startpage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
)

// Whatever Startpage sends, the reader of its page data must not panic or
// hang, and it answers with results, with none, with a captcha or with a
// parse error.
func FuzzParseWeb(f *testing.F) {
	for _, name := range []string{"web_results.plain.html", "web_page2.plain.html", "web_none.plain.html", "web_results_anubis.plain.html"} {
		_, page := enginetest.Fixture(f, Name, name)
		f.Add(page)
	}
	for _, data := range []string{
		`{"render":{"presenter":{"regions":{"mainline":[{"display_type":"web-google","results":[{"clickUrl":"https://example.org/","title":"A <b>title</b>","description":"Some &amp; text"}]}]}}}}`,
		`{"render":{"presenter":{"regions":{"mainline":[{"display_type":"notice-noresults-x"}]}}}}`,
		`{"render":{"presenter":{"regions":{"mainline":[{"display_type":"web-google","results":[{"clickUrl":"javascript:alert(1)","title":"}{\"\\"}]}]}}}}`,
		`{"render":{}}`, `{`, `{"a":"}"}`, `[]`,
	} {
		f.Add([]byte(`<script>React.createElement(UIStartpage.AppSerpWeb, ` + data + `)</script>`))
	}
	f.Add([]byte(``))
	f.Add([]byte(`<script id="anubis_challenge" type="application/json">{}</script>`))
	f.Fuzz(func(t *testing.T, body []byte) {
		res, err := ParseWeb(body)
		if err != nil {
			var pe *engine.ParseError
			if !errors.Is(err, engine.ErrCaptcha) && !errors.As(err, &pe) || len(res) != 0 {
				t.Fatalf("%d results and %T %v", len(res), err, err)
			}
			return
		}
		for _, r := range res {
			if !strings.HasPrefix(r.URL, "https://") && !strings.HasPrefix(r.URL, "http://") ||
				strings.ContainsAny(r.Title+r.Snippet, "\n\t") || r.Title != strings.TrimSpace(r.Title) || r.Snippet != strings.TrimSpace(r.Snippet) {
				t.Fatalf("result %+v", r)
			}
		}
	})
}

// The home page's reader gives the sc code or a captcha, whatever comes.
func FuzzParseHome(f *testing.F) {
	for _, name := range []string{"home.plain.html", "web_results_anubis.plain.html"} {
		_, page := enginetest.Fixture(f, Name, name)
		f.Add(page)
	}
	for _, s := range []string{
		``,
		`<form id="search"><input type="hidden" name="sc" value="abc123"></form>`,
		`<form id="search"><input name="sc" value=""></form>`,
		`<form id="other"><input name="sc" value="x"></form><form id="search"><input name="q"></form>`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		sc, err := ParseHome(body)
		if (err == nil) == (sc == "") || err != nil && !errors.Is(err, engine.ErrCaptcha) {
			t.Fatalf("sc %q, err %v", sc, err)
		}
	})
}

// FuzzAnubis is the Anubis reader: the challenge, the solver's checks of
// what it asks for, and the address the answer is handed in at. Whatever
// the page holds, a failure is a captcha, an answer is right, and the
// answer goes to a path on Startpage and nowhere else.
func FuzzAnubis(f *testing.F) {
	_, page := enginetest.Fixture(f, Name, "web_results_anubis.plain.html")
	f.Add(page)
	challenge := func(rules, ch string) string {
		return `<script id="anubis_challenge" type="application/json">{"rules":` + rules + `,"challenge":` + ch + `}</script>`
	}
	for _, s := range []string{
		``,
		challenge(`{"algorithm":"fast","difficulty":1}`, `{"id":"abc","randomData":"0123abcd"}`),
		challenge(`{"algorithm":"slow","difficulty":0}`, `{"id":"abc","randomData":"x"}`),
		challenge(`{"algorithm":"fast","difficulty":2}`, `{"id":"a b&c","randomData":"x"}`) + `<script id="anubis_base_prefix" type="application/json">"/prefix/"</script>`,
		challenge(`{"algorithm":"metarefresh","difficulty":1}`, `{"id":"abc","randomData":"x"}`),
		challenge(`{"algorithm":"fast","difficulty":99}`, `{"id":"abc","randomData":"x"}`),
		challenge(`{"algorithm":"fast","difficulty":-1}`, `{"id":"abc","randomData":"x"}`),
		challenge(`{"algorithm":"fast"}`, `{"id":"abc","randomData":"x"}`),
		challenge(`{"algorithm":"fast","difficulty":1}`, `{"id":"abc","randomData":"x"}`) + `<script id="anubis_base_prefix" type="application/json">"@other.example"</script>`,
		challenge(`{"algorithm":"fast","difficulty":1}`, `{"id":"abc","randomData":"x"}`) + `<script id="anubis_base_prefix" type="application/json">"//other.example/x"</script>`,
		`<script id="anubis_challenge">not json</script>`,
		`<script id="anubis_challenge"`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		c, err := ParseAnubis(body)
		if err != nil {
			if !errors.Is(err, engine.ErrCaptcha) || c != nil {
				t.Fatalf("ParseAnubis: %v, challenge %v", err, c)
			}
			return
		}
		if !IsAnubis(body) || c.RandomData == "" || c.ID == "" {
			t.Fatalf("a challenge %+v from a page that IsAnubis calls %v", c, IsAnubis(body))
		}
		var sol AnubisSolution
		if c.Difficulty < 0 || c.Difficulty > MaxDifficulty {
			if _, err := SolveAnubis(context.Background(), c); !errors.Is(err, engine.ErrCaptcha) {
				t.Fatalf("difficulty %d: %v", c.Difficulty, err)
			}
		} else {
			// A few tries: enough for difficulty 0 and 1, and the checks
			// run for the others.
			sol, err = solveAnubis(context.Background(), c, 64)
			if err != nil {
				if !errors.Is(err, engine.ErrCaptcha) {
					t.Fatalf("solveAnubis: %v", err)
				}
			} else {
				sum := sha256.Sum256([]byte(c.RandomData + strconv.Itoa(sol.Nonce)))
				if sol.Hash != hex.EncodeToString(sum[:]) || !strings.HasPrefix(sol.Hash, strings.Repeat("0", c.Difficulty)) ||
					sol.Nonce < 0 || sol.Nonce >= 64 || !anubisAlgorithms[c.Algorithm] {
					t.Fatalf("solution %+v for %+v", sol, c)
				}
			}
		}
		// The answer is handed in on Startpage itself, with the cookies
		// of the session: the page's prefix must not lead elsewhere.
		u, err := url.Parse(Base + c.PassPath(sol, "/sp/search", time.Second))
		if err != nil || u.Scheme != "https" || u.Host != "www.startpage.com" || u.User != nil ||
			!strings.HasSuffix(u.Path, PassChallengePath) || u.Query().Get("id") != c.ID || u.Query().Get("redir") != "/sp/search" {
			t.Fatalf("the answer of %+v goes to %q (%v)", c, Base+c.PassPath(sol, "/sp/search", time.Second), err)
		}
	})
}
