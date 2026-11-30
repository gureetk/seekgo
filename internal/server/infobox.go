// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"context"
	"strings"

	"github.com/gureetk/seekgo/internal/engine"
	ibox "github.com/gureetk/seekgo/internal/infobox"
)

// startInfobox begins looking up the box for q and returns a function that
// waits for it, which the caller calls once the engines have answered. The
// box is nil for most searches, and for any page after the first. A lookup
// never fails a search: it either has a box or it does not.
func (s *Server) startInfobox(_ context.Context, q engine.Query) func() *infobox {
	if q.CategoryOrWeb() != engine.Web || q.PageNumber() != 1 {
		return func() *infobox { return nil }
	}
	box := s.makeInfobox(ibox.Local(q.Text))
	return func() *infobox { return box }
}

// makeInfobox turns what a lookup found into the page's box. The calculator
// and the unit converter have no title of their own: the catalog names them.
func (s *Server) makeInfobox(b *ibox.Box) *infobox {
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
	return out
}
