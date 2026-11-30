// SPDX-License-Identifier: AGPL-3.0-or-later

package browser

import (
	"bytes"

	"golang.org/x/net/html"
)

// ScriptFrom returns the text of the first script element of page that
// holds marker, from the marker's first place in that script on, the
// marker included. ok is false when no script element holds it.
//
// An engine's page keeps its results as data in a script, after a marker
// such as "data: [". The page also repeats the search text: in its title,
// in the search box's value, in links, and in the data itself. So the
// marker's text can stand anywhere in a page whose search held it, and a
// search for the marker over the whole page, from either end, can be led
// astray by whoever writes the search. The script elements are found with
// an HTML tokenizer instead: text in a title, in an attribute's value, in
// a comment or escaped in the page is never a script element. Inside the
// script that holds the data, the marker's first place is the real one:
// before it stands only the page's own code, and every text the page
// quotes comes after it, inside the data.
func ScriptFrom(page, marker []byte) (rest []byte, ok bool) {
	if !bytes.Contains(page, marker) {
		return nil, false
	}
	z := html.NewTokenizer(bytes.NewReader(page))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return nil, false
		case html.StartTagToken:
			if name, _ := z.TagName(); string(name) != "script" {
				continue
			}
			// A script's text is one token, read as it stands up to
			// the closing tag. An empty script has none.
			if z.Next() != html.TextToken {
				continue
			}
			text := z.Text()
			if i := bytes.Index(text, marker); i >= 0 {
				return text[i:], true
			}
		}
	}
}
