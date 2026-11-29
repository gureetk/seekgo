// SPDX-License-Identifier: AGPL-3.0-or-later

// Package engine holds what all search engines share. Each engine lives in
// a sub-package named as in the config (bing, brave, duckduckgo, mojeek)
// and exports a pure BuildRequest(Query). This package never imports those
// sub-packages.
//
// M3 starts it with the Query type, with only the fields the request
// builders read, as the plan's Engine interface lists them. M4 adds the
// Engine interface, the Result type and the typed errors.
package engine

import "errors"

// Category is the kind of results a search asks for.
type Category string

// Categories.
const (
	Web    Category = "web"
	Images Category = "images"
)

// Safe-search levels.
const (
	SafeOff      = 0
	SafeModerate = 1
	SafeStrict   = 2
)

// Query is one search as the engines see it.
type Query struct {
	// Text is the search text as the user typed it.
	Text string
	// Category is Web or Images. Empty means Web.
	Category Category
	// Page is 1-based. 0 means 1.
	Page int
	// SafeSearch is SafeOff, SafeModerate or SafeStrict.
	SafeSearch int
	// Language is a lowercase language code such as "en". Empty means
	// the engine's default.
	Language string
	// Region is an uppercase two-letter country code such as "GB".
	// Empty means all regions.
	Region string
}

// PageNumber returns Page, with 0 read as 1.
func (q Query) PageNumber() int {
	if q.Page < 1 {
		return 1
	}
	return q.Page
}

// IsImages reports whether the query asks for images.
func (q Query) IsImages() bool { return q.Category == Images }

// ErrSkip is what a request builder returns for a query the engine does
// not serve: a page past its last, a category it lacks, or a text too
// long. The engine is left out of that search; it is not a failure and
// does not count against the engine's health.
var ErrSkip = errors.New("engine: query not served by this engine")
