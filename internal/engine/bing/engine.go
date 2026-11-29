// SPDX-License-Identifier: AGPL-3.0-or-later
package bing

import (
	"context"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/netx"
)

// Engine is Bing as an engine.Engine. It serves web search, page 1 only:
// asked for first=11, Bing answered with page 1 again
// (testdata/bing/web_page2.plain.html). Images come with M10.
type Engine struct{}

var _ engine.Engine = Engine{}

// New returns the Bing engine.
func New() Engine { return Engine{} }

// Info describes Bing.
func (Engine) Info() engine.Info {
	return engine.Info{
		ID:         Name,
		Name:       "Bing",
		Categories: []engine.Category{engine.Web},
		MaxPage:    map[engine.Category]int{engine.Web: 1},
	}
}

// Search asks Bing for q with c and parses the answer.
func (Engine) Search(ctx context.Context, c netx.Client, q engine.Query) ([]engine.Result, error) {
	if q.IsImages() {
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
	return ParseWeb(resp.Body)
}
