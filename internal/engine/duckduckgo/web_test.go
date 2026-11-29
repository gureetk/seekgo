// SPDX-License-Identifier: AGPL-3.0-or-later
package duckduckgo

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
)

func TestParseWebResults(t *testing.T) {
	path, body := enginetest.Fixture(t, Name, "web_results.plain.html")
	got, err := ParseWeb(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 10 {
		t.Fatalf("got %d results, want 10", len(got))
	}
	for i, r := range got {
		u, err := url.Parse(r.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || strings.Contains(r.URL, "duckduckgo.com") {
			t.Errorf("result %d: URL %q is not a plain https link", i+1, r.URL)
		}
		if r.Title == "" || r.Snippet == "" {
			t.Errorf("result %d: empty title or snippet: %+v", i+1, r)
		}
		if strings.ContainsAny(r.Title+r.Snippet, "<>") || strings.Contains(r.Snippet, "  ") {
			t.Errorf("result %d: markup or double spaces left in %+v", i+1, r)
		}
	}
	enginetest.Golden(t, path, got)
}

// web_none-failed.plain.html is DuckDuckGo's challenge page, sent with HTTP
// 202 for the no-results query. It holds form#challenge-form.
func TestParseWebChallenge(t *testing.T) {
	_, body := enginetest.Fixture(t, Name, "web_none-failed.plain.html")
	got, err := ParseWeb(body)
	if !errors.Is(err, engine.ErrCaptcha) || len(got) != 0 {
		t.Fatalf("got %d results, %v; want ErrCaptcha", len(got), err)
	}
	if o := engine.Classify(got, err); o != engine.Captcha {
		t.Errorf("outcome %q, want %q", o, engine.Captcha)
	}
}

func TestParseWebSkipsAds(t *testing.T) {
	page := `<div id="links" class="results">
<div class="result results_links results_links_deep result--ad web-result"><h2 class="result__title"><a class="result__a" href="https://ad.example/">Buy now</a></h2><a class="result__snippet" href="https://ad.example/">An ad</a></div>
<div class="result results_links results_links_deep web-result "><h2 class="result__title"><a class="result__a" href="https://real.example/">Real</a></h2><a class="result__snippet" href="https://real.example/">A result</a></div>
<div class="result results_links results_links_deep result--ad"><h2 class="result__title"><a class="result__a" href="https://ad2.example/">Another ad</a></h2></div>
</div>`
	got, err := ParseWeb([]byte(page))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].URL != "https://real.example/" {
		t.Errorf("got %+v, want only the real result", got)
	}
}

func TestParseWebLinksTitlesAndSnippets(t *testing.T) {
	page := `<div id="links" class="results">
<div class="result web-result "><h2><a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.org%2Fa%3Fb%3Dc%26d%3De&amp;rut=abc">An  <b>example</b></a></h2>
<a class="result__snippet" href="x">First&nbsp;part <b>bold</b>
   and more</a></div>
<div class="result web-result "><h2><a class="result__a" href="https://plain.example/page?x=1&amp;y=2">Plain</a></h2></div>
<div class="result web-result "><h2><a class="result__a" href="//duckduckgo.com/l/?rut=no-target">No target</a></h2></div>
<div class="result web-result "><h2>No link</h2><a class="result__snippet">text</a></div>
</div>`
	got, err := ParseWeb([]byte(page))
	if err != nil {
		t.Fatal(err)
	}
	want := []engine.Result{
		{URL: "https://example.org/a?b=c&d=e", Title: "An example", Snippet: "First part bold and more"},
		{URL: "https://plain.example/page?x=1&y=2", Title: "Plain"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i].URL != want[i].URL || got[i].Title != want[i].Title || got[i].Snippet != want[i].Snippet {
			t.Errorf("result %d: got %+v, want %+v", i+1, got[i], want[i])
		}
	}
}

// The pages below are hand-made, not captures. No capture of a DuckDuckGo
// no-results page exists (the one no-results capture is the challenge page),
// so a page with div#links and no result in it is read as a page without
// results from its structure alone.
func TestParseWebEmptyListIsNoResults(t *testing.T) {
	for name, page := range map[string]string{
		"empty list":                   `<div id="links" class="results"></div>`,
		"list with white space only":   "<div id=\"links\" class=\"results\">\n  \n</div>",
		"list with a message":          `<div id="links" class="results"><div class="message">Nothing found.</div></div>`,
		"list with only ads":           `<div id="links"><div class="result result--ad web-result"><h2><a href="https://ad.example/">Ad</a></h2></div></div>`,
		"a whole page around the list": `<html><body><form id="search_form"></form><div class="serp__results"><div id="links" class="results"></div></div><div class="footer">DuckDuckGo</div></body></html>`,
	} {
		got, err := ParseWeb([]byte(page))
		if err != nil || len(got) != 0 {
			t.Errorf("%s: got %d results, %v; want none and no error", name, len(got), err)
			continue
		}
		if o := engine.Classify(got, err); o != engine.NoResults {
			t.Errorf("%s: outcome %q, want %q", name, o, engine.NoResults)
		}
	}
}

// Hand-made: the challenge form wins over an empty list, so a challenge is
// never taken for a page without results.
func TestParseWebChallengeBeatsEmptyList(t *testing.T) {
	page := `<div id="links" class="results"></div><form id="challenge-form" method="POST"></form>`
	got, err := ParseWeb([]byte(page))
	if !errors.Is(err, engine.ErrCaptcha) || len(got) != 0 {
		t.Errorf("got %d results, %v; want ErrCaptcha", len(got), err)
	}
}

func TestParseWebNotUnderstood(t *testing.T) {
	_, brave := enginetest.Fixture(t, "brave", "web.plain.html")
	_, bing := enginetest.Fixture(t, "bing", "web_results.plain.html")
	for name, body := range map[string][]byte{
		"empty":                             nil,
		"other page":                        []byte(`<html><body><p>A new layout.</p></body></html>`),
		"results without a link":            []byte(`<div id="links"><div class="result web-result"><h2>No link</h2></div></div>`),
		"an ad and a result without a link": []byte(`<div id="links"><div class="result result--ad web-result"><h2><a href="https://ad.example/">Ad</a></h2></div><div class="result web-result"><h2>No link</h2></div></div>`),
		"a link that unwraps to nothing":    []byte(`<div id="links"><div class="result web-result"><h2><a href="//duckduckgo.com/l/?rut=x">X</a></h2></div></div>`),
		"results outside the list":          []byte(`<div class="result web-result"><h2><a href="https://x.example/">X</a></h2></div>`),
		"another engine's block page":       brave,
		"another engine's results":          bing,
	} {
		got, err := ParseWeb(body)
		var pe *engine.ParseError
		if !errors.As(err, &pe) || len(got) != 0 {
			t.Errorf("%s: got %d results, %v; want a ParseError", name, len(got), err)
			continue
		}
		if pe.Engine != Name || len(pe.Body) != min(len(body), engine.MaxSavedBody) {
			t.Errorf("%s: ParseError %q kept %d bytes", name, pe.Engine, len(pe.Body))
		}
	}
}

func TestUnwrapLink(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"//duckduckgo.com/l/?uddg=https%3A%2F%2Frust-lang.org%2F&rut=0a1b", "https://rust-lang.org/"},
		{"//duckduckgo.com/l/?rut=0a1b&uddg=https%3A%2F%2Fa.example%2Fp%3Fq%3D1%26r%3D2", "https://a.example/p?q=1&r=2"},
		{"https://duckduckgo.com/l/?uddg=https%3A%2F%2Fb.example%2F", "https://b.example/"},
		{"http://duckduckgo.com/l/?uddg=http%3A%2F%2Fc.example%2F", "http://c.example/"},
		{"  //duckduckgo.com/l/?uddg=https%3A%2F%2Fd.example%2F  ", "https://d.example/"},
		{"//duckduckgo.com/l/?rut=no-target", ""},
		{"//duckduckgo.com/l/?uddg=", ""},
		{"//duckduckgo.com/l/?%zz", ""},
		{"https://rust-lang.org/", "https://rust-lang.org/"},
		{"https://en.wikipedia.org/wiki/Rust_(programming_language)", "https://en.wikipedia.org/wiki/Rust_(programming_language)"},
		// Only the redirect on duckduckgo.com is unwrapped.
		{"https://example.org/l/?uddg=https%3A%2F%2Fother.example%2F", "https://example.org/l/?uddg=https%3A%2F%2Fother.example%2F"},
		{"  https://direct.example/  ", "https://direct.example/"},
		{"", ""},
	} {
		if got := UnwrapLink(tc.in); got != tc.want {
			t.Errorf("UnwrapLink(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func FuzzUnwrapLink(f *testing.F) {
	for _, s := range []string{
		"//duckduckgo.com/l/?uddg=https%3A%2F%2Frust-lang.org%2F&rut=0a1b",
		"//duckduckgo.com/l/?uddg=",
		"//duckduckgo.com/l/?%zz",
		"https://duckduckgo.com/l/?uddg=%",
		"https://x.example/",
		"",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		UnwrapLink(s)
	})
}
