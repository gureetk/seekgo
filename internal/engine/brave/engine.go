// SPDX-License-Identifier: AGPL-3.0-or-later
package brave

import (
	"context"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/netx"
)

// Engine is Brave as an engine.Engine, for images only, page 1 only.
// Brave web is not in this version (see the package comment).
type Engine struct{}

var _ engine.Engine = Engine{}

// New returns the Brave engine.
func New() Engine { return Engine{} }

// Info describes Brave.
func (Engine) Info() engine.Info {
	return engine.Info{
		ID:         Name,
		Name:       "Brave",
		Categories: []engine.Category{engine.Images},
		MaxPage:    map[engine.Category]int{engine.Images: 1},
	}
}

// Search asks Brave for q's images with c and parses the answer. A web
// query gives engine.ErrSkip and sends nothing.
func (Engine) Search(ctx context.Context, c netx.Client, q engine.Query) ([]engine.Result, error) {
	if !q.IsImages() {
		return nil, engine.ErrSkip
	}
	req, err := BuildRequest(q)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := engine.CheckStatus(Name, resp); err != nil {
		return nil, err
	}
	return ParseImages(resp.Body)
}
