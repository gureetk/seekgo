// SPDX-License-Identifier: AGPL-3.0-or-later

package duckduckgo

import (
	"errors"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
)

// Whatever DuckDuckGo sends, the parser must not panic or hang, and it
// answers with results, with none, with a captcha or with a parse error.
func FuzzParseWeb(f *testing.F) {
	for _, name := range []string{"web_results.plain.html", "web_none-failed.plain.html"} {
		_, page := enginetest.Fixture(f, Name, name)
		f.Add(page)
	}
	for _, s := range []string{
		``,
		`<div id="links"></div>`,
		`<form id="challenge-form"></form>`,
		`<div id="links"><div class="result results_links results_links_deep web-result"><h2><a href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.org%2F&amp;rut=x">A  title</a></h2><a class="result__snippet">Some text</a></div></div>`,
		`<div id="links"><div class="web-result result--ad"><h2><a href="https://ad.example/">ad</a></h2></div><div class="web-result"><h2><a href="https://duckduckgo.com/l/?x=1">no target</a></h2></div></div>`,
		`<div id="links"><div class="web-result"><h2><a href="https://example.org/direct">d</a></h2></div>`,
	} {
		f.Add([]byte(s))
	}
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
			if r.URL == "" || r.URL != strings.TrimSpace(r.URL) ||
				r.Title != strings.Join(strings.Fields(r.Title), " ") || r.Snippet != strings.Join(strings.Fields(r.Snippet), " ") {
				t.Fatalf("result %+v", r)
			}
		}
	})
}
