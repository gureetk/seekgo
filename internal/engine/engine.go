// SPDX-License-Identifier: AGPL-3.0-or-later

package engine

import (
	"context"
	"log/slog"
	"slices"

	"github.com/gureetk/seekgo/internal/netx"
)

// Engine is one search engine. Each sub-package exports pure
// BuildRequest(q) and parse functions, which tests call directly with
// fixtures; its Engine's Search composes them and handles any handshake
// (such as Mojeek's token).
//
// Search returns the results in the engine's own order. A page with the
// engine's no-results marker is a normal empty result: no results and a
// nil error. Anything else that goes wrong is one of the errors in
// errors.go, wrapped or not, and Classify tells which.
type Engine interface {
	Info() Info
	Search(ctx context.Context, c netx.Client, q Query) ([]Result, error)
}

// Warmer is an engine that prepares in the background before it can
// search, such as one that needs a token from a handshake. The server
// calls Warm once with the engine's client and its own logger when it
// starts serving, and the returned function when it stops. Until it is
// ready, the engine's Search returns ErrNotReady.
type Warmer interface {
	Warm(c netx.Client, log *slog.Logger) (stop func())
}

// Info describes an engine.
type Info struct {
	// ID is the engine's config name, such as "bing".
	ID string
	// Name is the display name, such as "Bing".
	Name string
	// Categories lists the categories the engine serves.
	Categories []Category
	// MaxPage is the last page the engine serves, per category. A
	// category that is not listed has no limit.
	MaxPage map[Category]int
}

// Serves reports whether the engine takes part in a search for q: it
// serves q's category, and q's page is not past its last.
func (i Info) Serves(q Query) bool {
	c := q.CategoryOrWeb()
	if !slices.Contains(i.Categories, c) {
		return false
	}
	if max, ok := i.MaxPage[c]; ok && q.PageNumber() > max {
		return false
	}
	return true
}

// Result is one search result.
type Result struct {
	// URL is the link to show.
	URL string
	// Title and Snippet are plain text.
	Title   string
	Snippet string
	// Hits lists the engines that returned this result and where. An
	// engine's Search leaves it empty; the search core fills it in.
	Hits []Hit
	// Score is set by the ranking.
	Score float64

	// Image results also have these.
	ThumbnailURL string
	ImageURL     string // the full image
	SourceURL    string // the page the image is on
	Width        int
	Height       int
}

// Hit is one engine's return of a result: the engine's ID and the 1-based
// position in its list.
type Hit struct {
	Engine   string
	Position int
}

// Engines returns the IDs of the engines that returned r, in Hits order.
func (r Result) Engines() []string {
	ids := make([]string, len(r.Hits))
	for i, h := range r.Hits {
		ids[i] = h.Engine
	}
	return ids
}
