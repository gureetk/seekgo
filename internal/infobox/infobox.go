// SPDX-License-Identifier: AGPL-3.0-or-later

// Package infobox makes the box that sits beside the web results: a
// calculator answer, a unit conversion or a Wikipedia summary. At most one
// box is shown, and they are tried in that order.
//
// The calculator and the unit converter work on the query alone and make
// no request. Wikipedia is not a search engine: it is asked about a short,
// topic-like query, in parallel with the engines, and a slow or failed
// answer never fails the search.
package infobox

// Kind says which box this is. It is also the "engine" in the JSON API.
type Kind string

// The kinds of box, in the order they are tried.
const (
	Calculator Kind = "calculator"
	Units      Kind = "units"
	Wikipedia  Kind = "wikipedia"
)

// Fact is one labelled value in a box.
type Fact struct{ Label, Value string }

// Box is what a lookup found. The server turns it into the page's card and
// the JSON infobox, and adds what the box leaves out.
type Box struct {
	Kind Kind
	// Title is the article's title for Wikipedia. It is empty for the
	// calculator and the unit converter: the server names those from its
	// message catalog.
	Title string
	// Summary is the text under the title: for the calculator and the unit
	// converter, the answer, such as "2 + 2 = 4".
	Summary string
	Facts   []Fact
	// URL is the page the box came from, or empty.
	URL string
	// Image is the address of a thumbnail on the source's image host.
	// The server never links it: it signs it for the image proxy.
	Image string
	// RefusedImageHost is the host of a thumbnail that the source named
	// and Image left out, for the server's debug log. It holds the host
	// only, never the address, and no page or JSON answer shows it.
	RefusedImageHost string `json:"-"`
	// Source names where the box came from, shown as "source: <name>", or
	// is empty when the box is computed here.
	Source string
}

// Local returns the box that query asks for when it needs no request: the
// calculator's, then the unit converter's. It returns nil for any other
// query. Lookups never panic and always return quickly, whatever the
// query holds.
func Local(query string) *Box {
	if b, ok := Calculate(query); ok {
		return b
	}
	if b, ok := Convert(query); ok {
		return b
	}
	return nil
}
