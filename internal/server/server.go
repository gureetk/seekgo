// SPDX-License-Identifier: AGPL-3.0-or-later

// Package server holds the HTTP server: routes, middleware, handlers and
// templates.
package server

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"sync"
	"time"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/health"
	"github.com/gureetk/seekgo/internal/i18n"
	"github.com/gureetk/seekgo/internal/imgproxy"
	ibox "github.com/gureetk/seekgo/internal/infobox"
	"github.com/gureetk/seekgo/internal/search"
	"github.com/gureetk/seekgo/web"
)

// ShutdownTimeout bounds how long Serve waits for in-flight requests after
// its context is cancelled.
const ShutdownTimeout = 10 * time.Second

// Server serves Seekgo's pages.
type Server struct {
	cfg     *config.Config
	log     *slog.Logger
	version string
	cat     *i18n.Catalog
	tmpl    *template.Template
	static  fs.FS
	trusted []netip.Prefix
	handler http.Handler

	// img serves /img. M10 signs thumbnail URLs with img.Sign.
	img *imgproxy.Proxy

	// engines are the enabled engines with their clients, and searcher
	// the search core over them.
	engines  *engineSet
	searcher *search.Searcher
	// health keeps each engine's health, for the search core and
	// /engines.
	health *health.Tracker
	// failedPages saves pages not understood (search.save_failed_pages),
	// or is nil.
	failedPages *search.FailedPages
	// wiki looks up Wikipedia's summary for the infobox, or is nil while
	// infobox.wikipedia_contact is empty. It is no engine.
	wiki *ibox.WikipediaClient
	// webSearch serves /search: liveSearch, or a stub in tests.
	webSearch webSearchFunc
	// apiKey is the SHA-256 of [api] key, or nil when no key is set.
	apiKey []byte
	// limits are the visitor limits of [limits].
	limits *limits
	// forwardedOnce makes the X-Forwarded-For warning once for each
	// start.
	forwardedOnce sync.Once
}

// New builds a server from a validated config.
func New(cfg *config.Config, log *slog.Logger, version string) (*Server, error) {
	trusted, err := cfg.TrustedProxyPrefixes()
	if err != nil {
		return nil, err
	}
	cat, err := i18n.Load(web.FS, "en")
	if err != nil {
		return nil, fmt.Errorf("server: %w", err)
	}
	tmpl, err := parseTemplates(cat)
	if err != nil {
		return nil, fmt.Errorf("server: templates: %w", err)
	}
	static, err := fs.Sub(web.FS, "static")
	if err != nil {
		return nil, err
	}
	img, err := imgproxy.New(imgproxy.Options{
		Secret:    cfg.Server.Secret,
		CacheDir:  cfg.Imgproxy.CacheDir,
		Log:       log,
		UserAgent: cfg.Outbound.UserAgent,
	})
	if err != nil {
		return nil, fmt.Errorf("server: %w", err)
	}
	lim, err := newLimits(cfg.Limits, nil)
	if err != nil {
		return nil, fmt.Errorf("server: limits: %w", err)
	}
	engines, err := buildEngines(cfg)
	if err != nil {
		return nil, err
	}
	wiki, err := newWikipedia(cfg, version)
	if err != nil {
		engines.close()
		return nil, err
	}
	s := &Server{
		cfg:     cfg,
		log:     log,
		version: version,
		cat:     cat,
		tmpl:    tmpl,
		static:  static,
		trusted: trusted,
		img:     img,
		engines: engines,
		wiki:    wiki,
		health:  health.New(healthRules(cfg.Health), nil),
		apiKey:  apiKeyHash(cfg.API.Key),
		limits:  lim,
	}
	if cfg.Search.SaveFailedPages {
		if cfg.Imgproxy.CacheDir == "" {
			log.Warn("search.save_failed_pages is on but imgproxy.cache_dir is empty: no page is saved")
		} else {
			s.failedPages = &search.FailedPages{Dir: filepath.Join(cfg.Imgproxy.CacheDir, "debug")}
			log.Info("saving pages that engines' parsers do not understand", "dir", s.failedPages.Dir)
		}
	}
	s.searcher = newSearcher(cfg, func() *engineSet { return s.engines }, s)
	s.webSearch = s.liveSearch
	s.handler = s.recoverPanics(s.securityHeaders(s.warnForwarded(s.logRequests(s.routes()))))
	return s, nil
}

// parseTemplates parses every page with the catalog's functions: t looks
// up a message and lang gives the page language.
func parseTemplates(cat *i18n.Catalog) (*template.Template, error) {
	funcs := template.FuncMap{
		"t":    cat.T,
		"lang": cat.Lang,
	}
	for name, f := range frameFuncs {
		funcs[name] = f
	}
	return template.New("").Funcs(funcs).ParseFS(web.FS, "templates/*.html")
}

// Handler returns the server's full handler chain.
func (s *Server) Handler() http.Handler { return s.handler }

// minWriteTimeout is the write timeout of a server whose searches are
// short, and writeMargin what a search may take beyond its engines'
// answers and its wait for a place: the infobox, the ranking and writing
// the page.
const (
	minWriteTimeout = 30 * time.Second
	writeMargin     = 5 * time.Second
)

// writeTimeout is the time the server gives a request from its header to
// the end of the answer: the larger of minWriteTimeout and what the longest
// search takes, which is the wait for a place under limits.concurrent,
// then search.timeout, then writeMargin. search.timeout may be a minute;
// with a fixed 30 s a slow search was cut off before its page was written.
func writeTimeout(cfg *config.Config) time.Duration {
	return max(minWriteTimeout, slotWait+cfg.Search.Timeout.Std()+writeMargin)
}

// httpServer returns the HTTP server that Serve runs, with its limits.
func (s *Server) httpServer() *http.Server {
	return &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      writeTimeout(s.cfg),
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
	}
}

// Serve serves on ln until ctx is cancelled, then shuts down gracefully,
// waiting up to ShutdownTimeout for in-flight requests.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := s.httpServer()
	s.engines.warm(s.log)
	defer s.engines.close()
	// The search cache drops what has expired once in every TTL, so that
	// an idle server does not hold pages nobody can get. The timer stops
	// at shutdown.
	if s.searcher != nil && s.searcher.Cache != nil {
		defer s.searcher.Cache.StartSweep()()
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	s.log.Info("shutting down", "timeout", ShutdownTimeout)
	shCtx, cancel := context.WithTimeout(context.Background(), ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shCtx); err != nil {
		return fmt.Errorf("server: shutdown: %w", err)
	}
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
