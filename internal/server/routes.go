// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"net/http"

	"github.com/gureetk/seekgo/internal/imgproxy"
)

// routes registers every route. Later milestones add their routes here,
// one line each, and their handlers in their own files.
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleHome)
	mux.HandleFunc("GET /search", s.handleSearch)
	mux.HandleFunc("POST /search", s.handleSearch)
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /opensearch.xml", s.handleOpenSearch)
	mux.HandleFunc("GET /favicon.ico", s.handleFavicon)
	mux.HandleFunc("GET /engines", s.handleEngines)
	mux.HandleFunc("POST /engines", s.handleEngineRetry)
	mux.HandleFunc("GET /preferences", s.handlePreferences)
	mux.HandleFunc("POST /preferences", s.handlePreferencesPost)
	mux.Handle("GET /static/", s.staticHandler())
	mux.Handle("GET "+imgproxy.Path, s.limitImages(s.img))
	return mux
}
