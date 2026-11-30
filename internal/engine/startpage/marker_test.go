// SPDX-License-Identifier: AGPL-3.0-or-later

package startpage

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
)

// place is one place where Startpage's result page repeats the search
// text: what stands there in the saved page, whose search was "rust
// programming", and what would stand there for another search text,
// escaped as the page escapes it in that place.
type place struct {
	name string
	old  string
	new  func(text string) string
	// first limits the change to the first place old stands at.
	first bool
}

// The saved page repeats the search text in the hidden query field of its
// 13 forms, in the search box, in the script of its ads (as the argument
// of decodeURIComponent) and in the page data's query. The two in scripts
// are written as a URL writes them.
var places = []place{
	{name: "the hidden fields", old: `name="query" value="rust programming"`,
		new: func(s string) string { return `name="query" value="` + escapeText(s) + `"` }},
	{name: "the search box", old: `class="search-form-input" value="rust programming"`,
		new: func(s string) string { return `class="search-form-input" value="` + escapeText(s) + `"` }},
	{name: "the ads script", old: `decodeURIComponent("rust%20programming")`,
		new: func(s string) string { return `decodeURIComponent("` + escapeURI(s) + `")` }},
	{name: "the page data's query", old: `"query":"rust%20programming"`,
		new: func(s string) string { return `"query":"` + escapeURI(s) + `"` }},
	// Any text can stand in a string of the page data, a result's title
	// for one: here, in a field of its own in the first web result, which
	// the parser does not read.
	{name: "a string of the page data", old: `"clickUrl":"https://rust-lang.org/"`, first: true,
		new: func(s string) string { return `"quote":"` + escapeText(s) + `","clickUrl":"https://rust-lang.org/"` }},
}

// escapeText escapes text as HTML does in an attribute's value. The page
// data's titles and descriptions are escaped the same way: the saved page
// writes " as &quot; and ' as &#39; in them, and no \" at all. The texts of
// this test hold none of these characters but the double quote.
func escapeText(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;").Replace(s)
}

// escapeURI escapes text as JavaScript's encodeURIComponent does. The
// saved page shows only that a space becomes %20 there; the rest is taken
// from the decodeURIComponent call the page reads the text with.
func escapeURI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', strings.IndexByte("-_.!~*'()", c) >= 0:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// startpage-1: a search text that holds the marker of the page data does
// not lead the parser astray, wherever the page repeats it. Each case is
// the saved page as it would be for that search text, and must give the
// saved results.
func TestMarkerInTheSearchText(t *testing.T) {
	path, page := enginetest.Fixture(t, Name, "web_results.plain.html")
	for _, text := range []string{
		appSerpWeb + `x`, appSerpWeb + `{`, appSerpWeb + `[`,
		`x ` + appSerpWeb + `{} y`,
		// What looks like page data of its own.
		appSerpWeb + `{"render":{"presenter":{"regions":{"mainline":[]}}}})`,
	} {
		all := page
		for _, p := range places {
			n := -1
			if p.first {
				n = 1
			}
			if !bytes.Contains(page, []byte(p.old)) {
				t.Fatalf("the saved page has no %q", p.old)
			}
			one := bytes.Replace(page, []byte(p.old), []byte(p.new(text)), n)
			all = bytes.Replace(all, []byte(p.old), []byte(p.new(text)), n)
			t.Run(text+" in "+p.name, func(t *testing.T) { checkGolden(t, path, one) })
		}
		t.Run(text+" in every place", func(t *testing.T) { checkGolden(t, path, all) })
	}
}

func checkGolden(t *testing.T, path string, page []byte) {
	t.Helper()
	got, err := ParseWeb(page)
	if err != nil {
		t.Fatal(err)
	}
	enginetest.Golden(t, path, got)
}

// The page data is read from a script element only, and from the first
// one that holds the marker.
func TestPageDataOnlyFromAScript(t *testing.T) {
	const data = `{"render":{"presenter":{"regions":{"mainline":[{"display_type":"web-google","results":[{"clickUrl":"https://a.example/","title":"t","description":"d"}]}]}}}}`
	good := "<script>" + appSerpWeb + data + ")</script>"
	for name, page := range map[string]string{
		"a field before":            `<input value="` + appSerpWeb + `{"><p>` + good,
		"text before":               `<p>` + appSerpWeb + `{}</p>` + good,
		"a title before":            `<title>` + appSerpWeb + `{}</title>` + good,
		"a script without it first": `<script>var a = "UIStartpage.AppSerpWeb";</script>` + good,
		"in the data's own text":    "<script>" + appSerpWeb + `{"x":"` + appSerpWeb + `{}",` + data[1:] + ")</script>",
	} {
		got, err := ParseWeb([]byte(page))
		if err != nil || len(got) != 1 || got[0].URL != "https://a.example/" {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	for name, page := range map[string]string{
		"a paragraph": `<p>` + appSerpWeb + data + `)</p>`,
		"a textarea":  `<textarea>` + appSerpWeb + data + `)</textarea>`,
		"a comment":   `<!-- ` + appSerpWeb + data + `) -->`,
		"no element":  appSerpWeb + data + `)`,
	} {
		got, err := ParseWeb([]byte(page))
		if !errors.Is(err, engine.ErrParse) || len(got) != 0 {
			t.Errorf("%s: %d results, %v; want a parse error", name, len(got), err)
		}
	}
}
