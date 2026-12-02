// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
	ibox "github.com/gureetk/seekgo/internal/infobox"
	"github.com/gureetk/seekgo/internal/netx"
)

// newWikipedia returns the Wikipedia lookup, or nil while
// infobox.wikipedia_contact is empty: then the box is off and nothing is
// sent to Wikipedia. Wikipedia is not an engine. It has its own plain
// client, with the [outbound] User-Agent base, proxy and IPv4 options, and
// it shares outbound.rate: no more lookups than that are sent.
func newWikipedia(cfg *config.Config, version string) (*ibox.WikipediaClient, error) {
	contact := strings.TrimSpace(cfg.Infobox.WikipediaContact)
	if contact == "" {
		return nil, nil
	}
	client, err := netx.NewPlain(netx.Options{
		UserAgent: cfg.Outbound.UserAgent,
		Proxy:     cfg.Outbound.Proxy,
		ForceIPv4: cfg.Outbound.ForceIPv4,
	})
	if err != nil {
		return nil, fmt.Errorf("server: wikipedia: %w", err)
	}
	return buildWikipedia(cfg, version, client)
}

// buildWikipedia is newWikipedia over a given client, which tests use.
func buildWikipedia(cfg *config.Config, version string, client netx.Client) (*ibox.WikipediaClient, error) {
	contact := strings.TrimSpace(cfg.Infobox.WikipediaContact)
	n, per, err := config.ParseRate(cfg.Outbound.Rate)
	if err != nil {
		return nil, fmt.Errorf("server: outbound.rate: %w", err)
	}
	w, err := ibox.NewWikipediaClient(ibox.WikipediaOptions{
		Client:  client,
		Contact: contact,
		Version: version,
		Allow:   netx.NewRateCap(n, per, netx.DefaultRateBurst, nil).Take,
	})
	if err != nil {
		return nil, fmt.Errorf("server: wikipedia: %w", err)
	}
	return w, nil
}

// localInfobox returns the calculator or unit-converter box for q, if any.
// It makes no network request.
func (s *Server) localInfobox(q engine.Query, opts searchOptions) *infobox {
	if opts.noInfobox || q.CategoryOrWeb() != engine.Web || q.PageNumber() != 1 {
		return nil
	}
	if b := ibox.Local(q.Text); b != nil {
		return s.makeInfobox(b, opts.directImages)
	}
	return nil
}

// startInfobox begins looking up the box for q and returns a function that
// waits for it, which the caller calls once the engines have answered. The
// box is nil for most searches, and for any page after the first. One box
// at most: the calculator first, then the unit converter, then Wikipedia.
//
// Wikipedia is asked beside the engines, only for a short topic-like query
// that the calculator and the converter did not answer. Its lookup has its
// own 1.5 s budget, which starts now, so a slow answer holds the page back
// for at most what is left of it, and a slow or failed one only leaves the
// box out: it is no engine, never in the health records or the notice, and
// never fails a search.
func (s *Server) startInfobox(ctx context.Context, q engine.Query, opts searchOptions) func() *infobox {
	none := func() *infobox { return nil }
	if opts.noInfobox || q.CategoryOrWeb() != engine.Web || q.PageNumber() != 1 {
		return none
	}
	if box := s.localInfobox(q, opts); box != nil {
		return func() *infobox { return box }
	}
	if s.wiki == nil || !ibox.TopicLike(q.Text) {
		return none
	}
	ctx, cancel := context.WithTimeout(ctx, s.wiki.Timeout())
	done := make(chan *infobox, 1)
	go func() {
		defer cancel()
		var found *infobox
		defer func() {
			if r := recover(); r != nil {
				s.log.Error("wikipedia lookup panicked", "panic", fmt.Sprint(r))
				found = nil
			}
			done <- found
		}()
		b, err := s.wiki.Lookup(ctx, q.Text)
		if err != nil {
			s.log.Debug("wikipedia: no box", "error", s.errText(err, q.Text))
			return
		}
		if b != nil && b.RefusedImageHost != "" {
			// The host only: so that a move of Wikipedia's thumbnails
			// shows, without the address or the search text.
			s.log.Debug("wikipedia: thumbnail refused", "host", b.RefusedImageHost)
		}
		found = s.makeInfobox(b, opts.directImages)
	}()
	var once sync.Once
	var box *infobox
	return func() *infobox {
		once.Do(func() { box = <-done })
		return box
	}
}

// makeInfobox turns what a lookup found into the page's box. The calculator
// and the unit converter have no title of their own: the catalog names them.
// A thumbnail is signed for the image proxy, so that the page never links
// an image host; if it cannot be signed the box has no image. With direct
// (the visitor switched the proxy off) it keeps its own address.
func (s *Server) makeInfobox(b *ibox.Box, direct bool) *infobox {
	if b == nil {
		return nil
	}
	out := &infobox{Kind: string(b.Kind), Title: b.Title, Summary: b.Summary, URL: b.URL, Source: b.Source}
	for _, f := range b.Facts {
		out.Facts = append(out.Facts, fact{Label: f.Label, Value: f.Value})
	}
	if strings.TrimSpace(out.Title) == "" {
		out.Title = s.msg("infobox." + string(b.Kind))
	}
	if b.Image != "" && direct {
		out.Image = b.Image
	} else if b.Image != "" {
		if signed, err := s.img.Sign(b.Image); err == nil {
			out.Image = signed
		}
	}
	return out
}
