// SPDX-License-Identifier: AGPL-3.0-or-later
package duckduckgo

import (
	"context"
	"net/http"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/netx"
)

// Engine is DuckDuckGo as an engine.Engine. It serves web search, page 1
// only: page 2 needs the vqd value of page 1, which v1 does not carry.
type Engine struct{}

var _ engine.Engine = Engine{}

// New returns the DuckDuckGo engine.
func New() Engine { return Engine{} }

// Info describes DuckDuckGo.
func (Engine) Info() engine.Info {
	return engine.Info{
		ID:         Name,
		Name:       "DuckDuckGo",
		Categories: []engine.Category{engine.Web},
		MaxPage:    map[engine.Category]int{engine.Web: 1},
	}
}

// Search asks DuckDuckGo for q with c and parses the answer.
//
// The request does not follow redirects. A 303 is DuckDuckGo's answer to a
// query it has no results for, so it is a normal empty result, and it is
// handled before engine.CheckStatus, which would call it an error. No page
// exists for that case: the 303 has nothing to parse.
//
// An HTTP 202 is the challenge page, and gives engine.ErrCaptcha even when
// the page has lost its form#challenge-form.
func (Engine) Search(ctx context.Context, c netx.Client, q engine.Query) ([]engine.Result, error) {
	req, err := BuildRequest(q)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(ctx, req)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusSeeOther:
		return nil, nil
	case http.StatusAccepted:
		return nil, engine.ErrCaptcha
	}
	if err := engine.CheckStatus(Name, resp); err != nil {
		return nil, err
	}
	return ParseWeb(resp.Body)
}
