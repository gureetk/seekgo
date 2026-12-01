// SPDX-License-Identifier: AGPL-3.0-or-later

// Package engine holds what all search engines share. Each engine lives in
// a sub-package named as in the config (bing, brave, duckduckgo, mojeek,
// startpage) and exports a pure function that builds its request from a
// Query: BuildRequest, or Startpage's SearchRequest, which also takes the
// code from its home page. This package never imports those sub-packages.
//
// The package holds the Engine interface (engine.go), the Query type
// (this file), the Result type, the typed errors and the outcome of one
// engine's part of a search (errors.go), and the Registry.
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

// CategoryOrWeb returns Category, with "" read as Web.
func (q Query) CategoryOrWeb() Category {
	if q.Category == "" {
		return Web
	}
	return q.Category
}

// IsImages reports whether the query asks for images.
func (q Query) IsImages() bool { return q.Category == Images }

// ErrSkip is what a request builder returns for a query the engine does
// not serve: a page past its last, a category it lacks, or a text too
// long. The engine is left out of that search; it is not a failure and
// does not count against the engine's health.
var ErrSkip = errors.New("engine: query not served by this engine")
