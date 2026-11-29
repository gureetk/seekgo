// SPDX-License-Identifier: AGPL-3.0-or-later
package duckduckgo

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
	"github.com/gureetk/seekgo/internal/netx"
)

// reply is what the fake DuckDuckGo answers to POST /html/. A reply with a
// location is a redirect to it.
type reply struct {
	status   int
	body     []byte
	location string
}

// seen is one request that reached the fake DuckDuckGo.
type seen struct {
	method, path, body string
	header             http.Header
}

// fakeDDG is an httptest handler. It answers /html/ with one reply and any
// other path (where a followed redirect would land) with a results page,
// and it keeps every request.
type fakeDDG struct {
	reply   reply
	results []byte

	mu   sync.Mutex
	reqs []seen
}

func (f *fakeDDG) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.reqs = append(f.reqs, seen{r.Method, r.URL.Path, string(b), r.Header.Clone()})
	f.mu.Unlock()
	if r.URL.Path != "/html/" {
		w.WriteHeader(http.StatusOK)
		w.Write(f.results)
		return
	}
	if f.reply.location != "" {
		w.Header().Set("Location", f.reply.location)
	}
	w.WriteHeader(f.reply.status)
	w.Write(f.reply.body)
}

func (f *fakeDDG) requests() []seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seen(nil), f.reqs...)
}

// toServer is a real plain client that sends every request to the test
// server instead of html.duckduckgo.com, keeping the method, headers,
// cookies, body and NoRedirects.
type toServer struct {
	netx.Client
	base string
}

func (c toServer) Do(ctx context.Context, r *netx.Request) (*netx.Response, error) {
	u, err := url.Parse(r.URL)
	if err != nil {
		return nil, err
	}
	cp := *r
	cp.URL = c.base + u.Path
	return c.Client.Do(ctx, &cp)
}

// errClient fails every request with err.
type errClient struct{ err error }

func (c errClient) Do(context.Context, *netx.Request) (*netx.Response, error) { return nil, c.err }
func (errClient) Mode() string                                                { return netx.ModePlain }

func TestEngineSearch(t *testing.T) {
	_, results := enginetest.Fixture(t, Name, "web_results.plain.html")
	_, challenge := enginetest.Fixture(t, Name, "web_none-failed.plain.html")
	ctx := context.Background()
	q := engine.Query{Text: "rust programming", SafeSearch: engine.SafeModerate}

	// A case marked "hand-made" answers with markup written for this test,
	// not a DuckDuckGo capture. No capture of a no-results page exists, and
	// none of a challenge page without its form.
	for _, tc := range []struct {
		name string
		rep  reply
		want engine.Outcome
	}{
		{"results", reply{status: 200, body: results}, engine.OK},
		{"hand-made: 200, an empty results list", reply{status: 200, body: []byte(`<div id="links" class="results"></div>`)}, engine.NoResults},
		{"hand-made: 202, the challenge form is missing", reply{status: 202, body: []byte(`<html><body><p>One moment, please.</p></body></html>`)}, engine.Captcha},
		{"hand-made: 202, an empty body", reply{status: 202}, engine.Captcha},
		// No results is a 303 with nothing to parse. The Location would
		// lead to a results page: following it would show.
		{"303", reply{status: 303, location: "/elsewhere"}, engine.NoResults},
		{"challenge, HTTP 202", reply{status: 202, body: challenge}, engine.Captcha},
		{"403", reply{status: 403}, engine.Blocked},
		{"429", reply{status: 429}, engine.RateLimited},
		{"503", reply{status: 503}, engine.HTTPError},
		{"302 is not a no-results answer", reply{status: 302, location: "/elsewhere"}, engine.HTTPError},
		{"hand-made: 200, neither div#links nor the form", reply{status: 200, body: []byte("<html></html>")}, engine.ParseFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeDDG{reply: tc.rep, results: results}
			c := toServer{enginetest.Client(t), enginetest.Server(t, f).URL}
			got, err := New().Search(ctx, c, q)
			if o := engine.Classify(got, err); o != tc.want {
				t.Fatalf("outcome %q, want %q (err %v)", o, tc.want, err)
			}
			switch tc.want {
			case engine.OK:
				if len(got) != 10 {
					t.Errorf("got %d results, want 10", len(got))
				}
			case engine.NoResults:
				if err != nil || len(got) != 0 {
					t.Errorf("got %d results, %v; want none and no error", len(got), err)
				}
			case engine.Captcha:
				if !errors.Is(err, engine.ErrCaptcha) {
					t.Errorf("err %v, want ErrCaptcha", err)
				}
			}
			if reqs := f.requests(); len(reqs) != 1 || reqs[0].path != "/html/" {
				t.Errorf("the server saw %+v; want one request to /html/ and no redirect followed", reqs)
			}
		})
	}
}

func TestEngineSendsTheForm(t *testing.T) {
	_, results := enginetest.Fixture(t, Name, "web_results.plain.html")
	f := &fakeDDG{reply: reply{status: 200, body: results}, results: results}
	c := toServer{enginetest.Client(t), enginetest.Server(t, f).URL}
	q := engine.Query{Text: "rust programming", Language: "de", Region: "DE"}
	if _, err := New().Search(context.Background(), c, q); err != nil {
		t.Fatal(err)
	}
	reqs := f.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	r := reqs[0]
	if r.method != http.MethodPost || r.path != "/html/" || r.body != "q=rust+programming&b=&kl=de-de" {
		t.Errorf("sent %s %s %q", r.method, r.path, r.body)
	}
	for k, v := range map[string]string{
		"Content-Type":   "application/x-www-form-urlencoded",
		"Referer":        "https://html.duckduckgo.com/",
		"Sec-Fetch-Dest": "document",
		"Sec-Fetch-Mode": "navigate",
		"Sec-Fetch-Site": "same-origin",
		"Sec-Fetch-User": "?1",
		"Cookie":         "kl=de-de",
	} {
		if g := r.header.Get(k); g != v {
			t.Errorf("%s = %q, want %q", k, g, v)
		}
	}
	if !strings.HasPrefix(r.header.Get("Accept-Language"), "de") {
		t.Errorf("Accept-Language = %q", r.header.Get("Accept-Language"))
	}
}

func TestEngineSkipsWhatItDoesNotServe(t *testing.T) {
	_, results := enginetest.Fixture(t, Name, "web_results.plain.html")
	f := &fakeDDG{reply: reply{status: 200, body: results}, results: results}
	c := toServer{enginetest.Client(t), enginetest.Server(t, f).URL}
	for name, q := range map[string]engine.Query{
		"page 2":    {Text: "x", Page: 2},
		"images":    {Text: "x", Category: engine.Images},
		"500 chars": {Text: strings.Repeat("x", MaxQueryLen)},
	} {
		if _, err := New().Search(context.Background(), c, q); !errors.Is(err, engine.ErrSkip) {
			t.Errorf("%s: err %v, want ErrSkip", name, err)
		}
	}
	if reqs := f.requests(); len(reqs) != 0 {
		t.Errorf("the server saw %+v; want nothing sent", reqs)
	}
}

func TestEngineTransportError(t *testing.T) {
	got, err := New().Search(context.Background(), errClient{context.DeadlineExceeded}, engine.Query{Text: "x"})
	if o := engine.Classify(got, err); o != engine.Timeout {
		t.Errorf("outcome %q, want %q (err %v)", o, engine.Timeout, err)
	}
}

func TestInfo(t *testing.T) {
	i := New().Info()
	if i.ID != Name || i.Name != "DuckDuckGo" || !i.Serves(engine.Query{Text: "x"}) {
		t.Errorf("%+v does not serve web page 1", i)
	}
	if i.Serves(engine.Query{Text: "x", Page: 2}) || i.Serves(engine.Query{Text: "x", Category: engine.Images}) {
		t.Errorf("%+v serves page 2 or images", i)
	}
}
