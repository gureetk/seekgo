// SPDX-License-Identifier: AGPL-3.0-or-later

package brave

import (
	"bytes"
	"net/url"
	"testing"

	"github.com/gureetk/seekgo/internal/engine/enginetest"
)

// place is one place where Brave's images page repeats the search text:
// what stands there in the saved page, whose search was "red panda", and
// what would stand there for another search text, escaped as the page
// escapes it in that place.
type place struct {
	name string
	old  string
	new  func(text string) string
	// first limits the change to the first place old stands at; the
	// others belong to results.
	first bool
}

// The saved page repeats the search text in its title, in the search box's
// value, in the links of its tabs (as a URL parameter), and three times in
// the page data: as query, as the response's original query and in each
// result's link to similar images.
var places = []place{
	{name: "the title", old: `<title>red panda - Brave Search</title>`,
		new: func(s string) string { return `<title>` + escapeText(s) + ` - Brave Search</title>` }},
	{name: "the search box", old: `value="red panda"`,
		new: func(s string) string { return `value="` + escapeText(s) + `"` }},
	{name: "the links", old: `?q=red+panda`,
		new: func(s string) string { return `?q=` + url.QueryEscape(s) }},
	{name: "the page data's query", old: `query:"red panda"`,
		new: func(s string) string { return `query:"` + escapeData(s) + `"` }},
	{name: "the page data's original query", old: `query:{original:"red panda"`,
		new: func(s string) string { return `query:{original:"` + escapeData(s) + `"` }},
	// Any text can stand in a string of the page data: here, in a field
	// of its own in the first result, which the parser does not read.
	{name: "a string of the page data", old: `page_fetched:"2026-`, first: true,
		new: func(s string) string { return `quote:"` + escapeData(s) + `",page_fetched:"2026-` }},
}

// escapeText escapes text as HTML does in text and in an attribute's
// value. The texts of this test hold none of the characters it changes
// but one: the page writes < as &lt;.
func escapeText(s string) string {
	s = string(bytes.ReplaceAll([]byte(s), []byte("&"), []byte("&amp;")))
	s = string(bytes.ReplaceAll([]byte(s), []byte("<"), []byte("&lt;")))
	return string(bytes.ReplaceAll([]byte(s), []byte(`"`), []byte("&quot;")))
}

// escapeData escapes text as the page data does in a string: the saved
// page writes < as \u003C there, 40 times, so that no text ends the script.
func escapeData(s string) string {
	s = string(bytes.ReplaceAll([]byte(s), []byte(`\`), []byte(`\\`)))
	s = string(bytes.ReplaceAll([]byte(s), []byte(`"`), []byte(`\"`)))
	return string(bytes.ReplaceAll([]byte(s), []byte("<"), []byte(`\u003C`)))
}

// brave-1: a search text that holds the payload's marker does not lead the
// parser astray, wherever the page repeats it. Each case is the saved page
// as it would be for that search text, and must give the saved results.
func TestPayloadMarkerInTheSearchText(t *testing.T) {
	path, page := enginetest.Fixture(t, Name, "images_results.full-h3.html")
	for _, text := range []string{
		`data: [`, `data: [[`, `data: [{`, `x data: [null,{type:1}] y`,
		// What defeats a search for the marker after "kit.start(".
		`kit.start(app, element, { node_ids: [0, 33], data: [`,
		// A script element of its own, as the page escapes it.
		`<script>kit.start({data: [null]})</script>`,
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
	got, err := ParseImages(page)
	if err != nil {
		t.Fatal(err)
	}
	enginetest.Golden(t, path, got)
}

// The payload is read from a script element only, and from the first one
// that holds the marker.
func TestPayloadOnlyFromAScript(t *testing.T) {
	for page, want := range map[string]int{
		`<title>data: [1,2,3]</title><script>start({data: [7]})</script>`:                        1,
		`<input value="data: [1,2,3]"><script>var a;</script><script>x({data: [7, 8]})</script>`: 2,
		`<script>x({data: [7, "data: [1,2,3]", 9]})</script>`:                                    3,
	} {
		data, err := Payload([]byte(page))
		if err != nil || len(data) != want {
			t.Errorf("%s: %d elements, %v; want %d", page, len(data), err, want)
		}
	}
	for _, page := range []string{`<title>data: [1]</title>`, `<p>data: [1]</p>`, `<input value="data: [1]">`, `data: [1]`} {
		if _, err := Payload([]byte(page)); err != ErrNoPayload {
			t.Errorf("%s: %v, want ErrNoPayload", page, err)
		}
	}
}
