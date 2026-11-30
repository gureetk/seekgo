// SPDX-License-Identifier: AGPL-3.0-or-later

package startpage

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
)

// checkResults checks what every web result must be: a plain http(s) link
// away from Startpage, and a title and snippet without markup.
func checkResults(t *testing.T, got []engine.Result) {
	t.Helper()
	for i, r := range got {
		u, err := url.Parse(r.URL)
		if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || strings.Contains(u.Host, "startpage") {
			t.Errorf("result %d: URL %q is not a plain link", i+1, r.URL)
		}
		if r.Title == "" || r.Snippet == "" {
			t.Errorf("result %d: empty title or snippet: %+v", i+1, r)
		}
		if strings.ContainsAny(r.Title+r.Snippet, "<>") || strings.Contains(r.Title+r.Snippet, "  ") ||
			strings.Contains(r.Title+r.Snippet, "&amp;") {
			t.Errorf("result %d: markup, entities or double spaces left in %+v", i+1, r)
		}
	}
}

func TestParseWebGolden(t *testing.T) {
	for _, name := range []string{"web_results.plain.html", "web_page2.plain.html"} {
		path, body := enginetest.Fixture(t, Name, name)
		got, err := ParseWeb(body)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// Each page has ten web-google results, besides ads and extras.
		if len(got) != 10 {
			t.Fatalf("%s: got %d results, want 10", name, len(got))
		}
		checkResults(t, got)
		enginetest.Golden(t, path, got)
	}
}

// Page 2 is another page of results, not page 1 again. In the saved pages
// one result moved: the last of page 1 is the first of page 2.
func TestParseWebPage2Differs(t *testing.T) {
	_, b1 := enginetest.Fixture(t, Name, "web_results.plain.html")
	_, b2 := enginetest.Fixture(t, Name, "web_page2.plain.html")
	p1, _ := ParseWeb(b1)
	p2, _ := ParseWeb(b2)
	seen := map[string]bool{}
	for _, r := range p1 {
		seen[r.URL] = true
	}
	repeated := 0
	for _, r := range p2 {
		if seen[r.URL] {
			repeated++
		}
	}
	if repeated > 1 {
		t.Errorf("page 2 repeats %d results of page 1", repeated)
	}
}

// web_none has one mainline entry, display_type notice-noresults-empty,
// and no web-google entry: the positive no-results marker.
func TestParseWebNoResults(t *testing.T) {
	path, body := enginetest.Fixture(t, Name, "web_none.plain.html")
	got, err := ParseWeb(body)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %d results, %v; want none and no error", len(got), err)
	}
	if o := engine.Classify(got, err); o != engine.NoResults {
		t.Errorf("outcome %q", o)
	}
	enginetest.Golden(t, path, got)
}

// script is a page whose script gives data to the AppSerpWeb component.
func script(data string) string {
	return "<html><body><script>\n  " + appSerpWeb + data + "\n</script></body></html>"
}

func TestParseWebOtherPages(t *testing.T) {
	_, anubis := enginetest.Fixture(t, Name, "web_results_anubis.plain.html")
	_, home := enginetest.Fixture(t, Name, "home.plain.html")
	for name, c := range map[string]struct {
		body string
		want error
	}{
		"challenge":      {string(anubis), engine.ErrCaptcha},
		"home page":      {string(home), engine.ErrParse},
		"no data":        {`<html><body>Startpage</body></html>`, engine.ErrParse},
		"broken JSON":    {script(`{"render":{"presenter":` + "\n"), engine.ErrParse},
		"not an object":  {script(`[1,2]`), engine.ErrParse},
		"only ads":       {script(`{"render":{"presenter":{"regions":{"mainline":[{"display_type":"ads-google-top","results":[{"clickUrl":"https://ad.example/"}]}]}}}})`), engine.ErrParse},
		"no links":       {script(`{"render":{"presenter":{"regions":{"mainline":[{"display_type":"web-google","results":[{"clickUrl":"/sp/x","title":"t"}]}]}}}})`), engine.ErrParse},
		"braces in text": {script(`{"render":{"presenter":{"regions":{"mainline":[{"display_type":"web-google","results":[{"clickUrl":"https://a.example/","title":"a } \" {","description":"d"}]}]}}}})`), nil},
	} {
		got, err := ParseWeb([]byte(c.body))
		if c.want == nil {
			if err != nil || len(got) != 1 || got[0].Title != `a } " {` {
				t.Errorf("%s: %+v, %v", name, got, err)
			}
			continue
		}
		if !errors.Is(err, c.want) || len(got) != 0 {
			t.Errorf("%s: %d results, %v; want %v", name, len(got), err, c.want)
		}
	}
}

func TestText(t *testing.T) {
	for in, want := range map[string]string{
		"<b>Rust</b> Programming  Language":      "Rust Programming Language",
		"Feb 24, 2023 <b>...</b> <b>Rust</b> is": "Feb 24, 2023 ... Rust is",
		"Tom &amp; Jerry&#39;s\n<i>x</i>":        "Tom & Jerry's x",
	} {
		if got := text(in); got != want {
			t.Errorf("text(%q) = %q, want %q", in, got, want)
		}
	}
}

// The home page's search form holds the sc code (masked in the saved page).
func TestParseHome(t *testing.T) {
	_, body := enginetest.Fixture(t, Name, "home.plain.html")
	sc, err := ParseHome(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(sc) < 100 || strings.ContainsAny(sc, `"<> `) {
		t.Errorf("sc = %q", sc)
	}
	for name, page := range map[string]string{
		"no form":    `<html><body><input type="hidden" name="sc" value="Abc123"></body></html>`,
		"empty sc":   `<form id="search"><input type="hidden" name="sc" value=""></form>`,
		"other form": `<form id="settings"><input type="hidden" name="sc" value="Abc123"></form>`,
	} {
		if _, err := ParseHome([]byte(page)); !errors.Is(err, engine.ErrCaptcha) {
			t.Errorf("%s: %v, want a captcha", name, err)
		}
	}
	_, anubis := enginetest.Fixture(t, Name, "web_results_anubis.plain.html")
	if _, err := ParseHome(anubis); !errors.Is(err, engine.ErrCaptcha) {
		t.Errorf("challenge page: %v", err)
	}
}
