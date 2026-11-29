// SPDX-License-Identifier: AGPL-3.0-or-later

// Package enginetest has fake engines for tests of the search core: an
// Engine that searches an httptest server through a real netx client, and
// handlers for that server that return results, no results, a slow
// response, a 403, a 429, a 5xx, a captcha page or a page no parser
// understands.
//
// The fake engine reads a tiny JSON format, not an engine's real HTML:
//
//	{"results":[{"url":"…","title":"…","snippet":"…"}]}
//	{"results":[],"no_results":true}
//
// A page holding CaptchaMarker is a challenge. Anything else is a parse
// error.
package enginetest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/netx"
)

// CaptchaMarker marks a fake challenge page.
const CaptchaMarker = `<form id="captcha">`

// Engine is a fake engine that searches the server at URL.
type Engine struct {
	ID  string
	URL string
	// Categories defaults to web only.
	Categories []engine.Category
	// MaxPage is copied into Info.
	MaxPage map[engine.Category]int
	// Calls counts the searches that reached Search.
	Calls atomic.Int64
}

var _ engine.Engine = (*Engine)(nil)

// Info returns the engine's Info.
func (e *Engine) Info() engine.Info {
	cats := e.Categories
	if cats == nil {
		cats = []engine.Category{engine.Web}
	}
	return engine.Info{ID: e.ID, Name: e.ID, Categories: cats, MaxPage: e.MaxPage}
}

type page struct {
	Results []struct {
		URL     string `json:"url"`
		Title   string `json:"title"`
		Snippet string `json:"snippet"`
	} `json:"results"`
	NoResults bool `json:"no_results"`
}

// Search sends GET URL/search?q=…&page=… with c and parses the answer.
func (e *Engine) Search(ctx context.Context, c netx.Client, q engine.Query) ([]engine.Result, error) {
	e.Calls.Add(1)
	u := e.URL + "/search?q=" + url.QueryEscape(q.Text) + "&page=" + strconv.Itoa(q.PageNumber())
	resp, err := c.Do(ctx, &netx.Request{URL: u})
	if err != nil {
		return nil, err
	}
	if err := engine.CheckStatus(e.ID, resp); err != nil {
		return nil, err
	}
	return Parse(e.ID, resp.Body)
}

// Parse reads a fake results page.
func Parse(id string, body []byte) ([]engine.Result, error) {
	if bytes.Contains(body, []byte(CaptchaMarker)) {
		return nil, engine.ErrCaptcha
	}
	var p page
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, engine.NewParseError(id, err.Error(), body)
	}
	if len(p.Results) == 0 {
		if p.NoResults {
			return nil, nil
		}
		return nil, engine.NewParseError(id, "no results and no no-results marker", body)
	}
	out := make([]engine.Result, len(p.Results))
	for i, r := range p.Results {
		out[i] = engine.Result{URL: r.URL, Title: r.Title, Snippet: r.Snippet}
	}
	return out, nil
}

// Server starts an httptest server with h and closes it when the test
// ends.
func Server(t testing.TB, h http.Handler) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

// New starts a server with h and returns a fake engine that searches it.
func New(t testing.TB, id string, h http.Handler) *Engine {
	t.Helper()
	return &Engine{ID: id, URL: Server(t, h).URL}
}

// Client returns a plain netx client for the fake servers.
func Client(t testing.TB) netx.Client {
	t.Helper()
	c, err := netx.NewPlain(netx.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Results answers with these URLs as results, titled "Title <n>".
func Results(urls ...string) http.Handler {
	var p page
	for i, u := range urls {
		p.Results = append(p.Results, struct {
			URL     string `json:"url"`
			Title   string `json:"title"`
			Snippet string `json:"snippet"`
		}{u, "Title " + strconv.Itoa(i+1), "Snippet " + strconv.Itoa(i+1)})
	}
	b, _ := json.Marshal(p)
	return Body(http.StatusOK, string(b))
}

// NoResults answers with the no-results marker.
func NoResults() http.Handler {
	return Body(http.StatusOK, `{"results":[],"no_results":true}`)
}

// Captcha answers with a challenge page.
func Captcha() http.Handler {
	return Body(http.StatusOK, `<html><body>`+CaptchaMarker+`<p>Are you a robot?</p></form></body></html>`)
}

// Garbage answers with a page that has neither results nor the marker.
func Garbage() http.Handler {
	return Body(http.StatusOK, `<html><body><p>A new layout.</p></body></html>`)
}

// Status answers with an empty page and this status, such as 403, 429
// or 503.
func Status(code int) http.Handler { return Body(code, "") }

// Body answers with this status and body.
func Body(code int, body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		w.Write([]byte(body))
	})
}

// Slow waits d before it passes the request to h, or gives up when the
// client goes away.
func Slow(d time.Duration, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(d):
			h.ServeHTTP(w, r)
		case <-r.Context().Done():
		}
	})
}
