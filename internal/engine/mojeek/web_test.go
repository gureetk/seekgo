// SPDX-License-Identifier: AGPL-3.0-or-later

package mojeek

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
		if err != nil || u.Scheme != "https" || u.Host == "" || strings.Contains(u.Host, "mojeek") {
			t.Errorf("result %d: URL %q is not a plain https link", i+1, r.URL)
		}
		if r.Title == "" || r.Snippet == "" {
			t.Errorf("result %d: empty title or snippet: %+v", i+1, r)
		}
		if strings.ContainsAny(r.Title+r.Snippet, "<>") || strings.Contains(r.Title+r.Snippet, "  ") {
			t.Errorf("result %d: markup or double spaces left in %+v", i+1, r)
		}
	}
	enginetest.Golden(t, path, got)
}

// The two -failed pages are Mojeek's 403 page.
func TestParseWebBlockPages(t *testing.T) {
	for _, name := range []string{"web_none-failed.plain.html", "web_page2-failed.plain.html"} {
		_, body := enginetest.Fixture(t, Name, name)
		got, err := ParseWeb(body)
		if !errors.Is(err, engine.ErrBlocked) || len(got) != 0 {
			t.Errorf("%s: %d results, %v; want ErrBlocked", name, len(got), err)
		}
		if o := engine.Classify(got, err); o != engine.Blocked {
			t.Errorf("%s: outcome %q", name, o)
		}
	}
}

// Page 2 of a real search, captured on 2026-12-01.
func TestParseWebPage2(t *testing.T) {
	path, body := enginetest.Fixture(t, Name, "web_page2.plain.html")
	got, err := ParseWeb(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 10 {
		t.Fatalf("got %d results, want 10", len(got))
	}
	enginetest.Golden(t, path, got)
}

// Mojeek's real page for a search without results, captured on
// 2026-12-01: no ul.results-standard, and an empty div.results.
func TestParseWebNoResultsReal(t *testing.T) {
	_, body := enginetest.Fixture(t, Name, "web_none.plain.html")
	got, err := ParseWeb(body)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %d results, %v; want none and no error", len(got), err)
	}
	if o := engine.Classify(got, err); o != engine.NoResults {
		t.Errorf("outcome %q", o)
	}
}

// Without the list, only an empty div.results in its place on the page
// means no results. Anything else is a parse error.
func TestParseWebEmptyResultsDiv(t *testing.T) {
	frame := func(inner string) []byte {
		return []byte(`<html><body><div class="container serp-results"><div class="top-info"></div>` +
			`<div class="result-col">` + inner + `<p>No pages found</p></div></div></body></html>`)
	}
	if got, err := ParseWeb(frame("<div class=\"results\">\n</div>")); err != nil || len(got) != 0 {
		t.Errorf("empty div.results: %d results, %v; want none and no error", len(got), err)
	}
	var pe *engine.ParseError
	for name, page := range map[string][]byte{
		"div.results with an element":               frame(`<div class="results"><ol class="results-new"><li>x</li></ol></div>`),
		"div.results with a comment and an element": frame(`<div class="results"><!-- x --><span></span></div>`),
		"div.results not in div.result-col":         []byte(`<div class="serp-results"><div class="results"></div></div>`),
		"div.results deeper in div.result-col":      frame(`<div><div class="results"></div></div>`),
		"no div.serp-results":                       []byte(`<div class="result-col"><div class="results"></div></div>`),
	} {
		if _, err := ParseWeb(page); !errors.As(err, &pe) {
			t.Errorf("%s: %v; want a parse error", name, err)
		}
	}
}

// The hand-made stand-in is the results page's frame with an empty
// ul.results-standard: a list without result links still means no results.
func TestParseWebNoResults(t *testing.T) {
	_, body := enginetest.Fixture(t, Name, "web_none_synthetic.html")
	got, err := ParseWeb(body)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %d results, %v; want none and no error", len(got), err)
	}
	if o := engine.Classify(got, err); o != engine.NoResults {
		t.Errorf("outcome %q", o)
	}
}

func TestParseWebOtherPages(t *testing.T) {
	challenge := `<html><body><form action="/captcha/verify"><altcha-widget challengeurl="/captcha/challenge"></altcha-widget></form></body></html>`
	if _, err := ParseWeb([]byte(challenge)); !errors.Is(err, engine.ErrCaptcha) {
		t.Errorf("challenge: %v", err)
	}
	var pe *engine.ParseError
	if _, err := ParseWeb([]byte(`<html><body><div class="results"><p>A new layout</p></div></body></html>`)); !errors.As(err, &pe) {
		t.Errorf("new layout: %v", err)
	}
	// Items with a.ob but no link that can be read mean the layout changed.
	broken := `<ul class="results-standard"><li><a class="ob">x</a><h2><a>T</a></h2></li><li><a class="ob" href="/relative">y</a></li></ul>`
	if _, err := ParseWeb([]byte(broken)); !errors.As(err, &pe) {
		t.Errorf("unreadable items: %v", err)
	}
}

func TestParseWebItems(t *testing.T) {
	page := `<ul class="results-standard">
<li class="r1"><a href="https://a.example/x?y=1&amp;z=2" class="ob"><p class="i">a.example</p></a><h2><a class="title" href="https://a.example/x">An  <strong>example</strong></a></h2><p class="s">First&nbsp;part <strong>bold</strong>
   and more</p></li>
<li class="ad"><p>Not a result</p></li>
<li class="r2 clu-result"><a href="/search?q=site%3Ab.example" class="ob">rel</a><h2><a>Relative</a></h2></li>
<li class="r3"><a href="http://c.example/" class="ob"></a><h2><a>No snippet</a></h2></li>
</ul>`
	got, err := ParseWeb([]byte(page))
	if err != nil {
		t.Fatal(err)
	}
	want := []engine.Result{
		{URL: "https://a.example/x?y=1&z=2", Title: "An example", Snippet: "First part bold and more"},
		{URL: "http://c.example/", Title: "No snippet"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i].URL != want[i].URL || got[i].Title != want[i].Title || got[i].Snippet != want[i].Snippet {
			t.Errorf("result %d: %+v, want %+v", i, got[i], want[i])
		}
	}
}
