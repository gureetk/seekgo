// SPDX-License-Identifier: AGPL-3.0-or-later
package bing

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
	"github.com/gureetk/seekgo/internal/netx"
)

func TestParseWebResults(t *testing.T) {
	path, body := enginetest.Fixture(t, Name, "web_results.plain.html")
	got, err := ParseWeb(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 10 {
		t.Fatalf("got %d results, want 10", len(got))
	}
	for i, r := range got {
		u, err := url.Parse(r.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || strings.Contains(r.URL, "bing.com/ck/a") {
			t.Errorf("result %d: URL %q is not an unwrapped https link", i+1, r.URL)
		}
		if r.Title == "" || r.Snippet == "" {
			t.Errorf("result %d: empty title or snippet: %+v", i+1, r)
		}
		if strings.HasSuffix(r.Snippet, "Read more") {
			t.Errorf("result %d: snippet keeps the Read more link: %q", i+1, r.Snippet)
		}
	}
	enginetest.Golden(t, path, got)
}

func TestParseWebNone(t *testing.T) {
	path, body := enginetest.Fixture(t, Name, "web_none.plain.html")
	got, err := ParseWeb(body)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %d results, %v; want none and no error", len(got), err)
	}
	if o := engine.Classify(got, err); o != engine.NoResults {
		t.Errorf("outcome %q, want %q", o, engine.NoResults)
	}
	enginetest.Golden(t, path, got)
}

// Bing answers a Chrome-like client with its no-results page even for an
// ordinary query. The parser cannot tell, so this reads as no results.
func TestParseWebChromeClientLooksEmpty(t *testing.T) {
	_, body := enginetest.Fixture(t, Name, "web.full.html")
	got, err := ParseWeb(body)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %d results, %v; want none and no error", len(got), err)
	}
}

// first=11 brought back page 1, which is why Bing serves page 1 only.
func TestPage2RepeatsPage1(t *testing.T) {
	_, b1 := enginetest.Fixture(t, Name, "web_results.plain.html")
	_, b2 := enginetest.Fixture(t, Name, "web_page2.plain.html")
	p1, err1 := ParseWeb(b1)
	p2, err2 := ParseWeb(b2)
	if err1 != nil || err2 != nil || len(p1) != len(p2) {
		t.Fatalf("page 1: %d, %v; page 2: %d, %v", len(p1), err1, len(p2), err2)
	}
	for i := range p1 {
		if p1[i].URL != p2[i].URL {
			t.Errorf("result %d: page 1 %q, page 2 %q", i+1, p1[i].URL, p2[i].URL)
		}
	}
}

func TestParseWebNotUnderstood(t *testing.T) {
	_, block := enginetest.Fixture(t, "brave", "web.plain.html")
	for name, body := range map[string][]byte{
		"empty":                       nil,
		"other page":                  []byte(`<html><body><p>A new layout.</p></body></html>`),
		"list without items":          []byte(`<ol id="b_results"></ol>`),
		"results without a link":      []byte(`<ol id="b_results"><li class="b_algo"><h2>No link</h2><p>text</p></li></ol>`),
		"another engine's block page": block,
	} {
		got, err := ParseWeb(body)
		var pe *engine.ParseError
		if !errors.As(err, &pe) || len(got) != 0 {
			t.Errorf("%s: got %d results, %v; want a ParseError", name, len(got), err)
			continue
		}
		if pe.Engine != Name || len(pe.Body) != min(len(body), engine.MaxSavedBody) {
			t.Errorf("%s: ParseError %q kept %d bytes", name, pe.Engine, len(pe.Body))
		}
	}
}

func TestParseWebSnippetAndLink(t *testing.T) {
	page := `<ol id="b_results">
<li class="b_algo"><h2><a href="https://www.bing.com/ck/a?!&amp;&amp;p=x&amp;u=a1aHR0cHM6Ly9leGFtcGxlLm9yZy9hP2I9YyZkPWU&amp;ntb=1">An  <strong>example</strong></a></h2>
<div class="b_caption"><p><span class="algoSlug_icon">Web</span>First&nbsp;part …<a class="b_algoReadMore" href="#">Read more</a></p><p>second part</p></div></li>
<li class="b_algo"><h2><a href="https://plain.example/">Plain</a></h2></li>
</ol>`
	got, err := ParseWeb([]byte(page))
	if err != nil {
		t.Fatal(err)
	}
	want := []engine.Result{
		{URL: "https://example.org/a?b=c&d=e", Title: "An example", Snippet: "First part … second part"},
		{URL: "https://plain.example/", Title: "Plain"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i].URL != want[i].URL || got[i].Title != want[i].Title || got[i].Snippet != want[i].Snippet {
			t.Errorf("result %d: got %+v, want %+v", i+1, got[i], want[i])
		}
	}
}

func TestUnwrapLink(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"https://www.bing.com/ck/a?!&&p=1&u=a1aHR0cHM6Ly9ydXN0LWxhbmcub3JnLw&ntb=1", "https://rust-lang.org/"},
		// One, two and no padding characters left out.
		{"https://www.bing.com/ck/a?u=a1aHR0cHM6Ly9hLmV4YW1wbGUv", "https://a.example/"},
		{"https://www.bing.com/ck/a?u=a1aHR0cHM6Ly9hYi5leGFtcGxlLw", "https://ab.example/"},
		{"https://www.bing.com/ck/a?u=a1aHR0cHM6Ly9hYmMuZXhhbXBsZS8", "https://abc.example/"},
		{"https://www.bing.com/ck/a?u=https%3A%2F%2Fplain.example%2F", "https://plain.example/"},
		{"https://www.bing.com/ck/a?u=a1!!!", ""},
		{"https://www.bing.com/ck/a?p=no-u", ""},
		{"https://direct.example/page", "https://direct.example/page"},
		{"  https://direct.example/  ", "https://direct.example/"},
	} {
		if got := UnwrapLink(tc.in); got != tc.want {
			t.Errorf("UnwrapLink(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func FuzzUnwrapLink(f *testing.F) {
	for _, s := range []string{
		"https://www.bing.com/ck/a?!&&p=1&u=a1aHR0cHM6Ly9ydXN0LWxhbmcub3JnLw&ntb=1",
		"https://www.bing.com/ck/a?u=a1",
		"https://www.bing.com/ck/a?u=a1=",
		"https://www.bing.com/ck/a?%zz",
		"https://x.example/",
		"",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		UnwrapLink(s)
	})
}

// pageClient answers every request with one page.
type pageClient struct {
	status int
	body   []byte
	err    error
	got    *netx.Request
}

func (c *pageClient) Do(_ context.Context, r *netx.Request) (*netx.Response, error) {
	c.got = r
	if c.err != nil {
		return nil, c.err
	}
	return &netx.Response{StatusCode: c.status, Body: c.body}, nil
}

func (c *pageClient) Mode() string { return netx.ModePlain }

func TestEngineSearch(t *testing.T) {
	_, results := enginetest.Fixture(t, Name, "web_results.plain.html")
	_, none := enginetest.Fixture(t, Name, "web_none.plain.html")
	ctx := context.Background()
	q := engine.Query{Text: "rust programming", SafeSearch: engine.SafeModerate}

	c := &pageClient{status: 200, body: results}
	got, err := New().Search(ctx, c, q)
	if err != nil || len(got) != 10 {
		t.Fatalf("got %d results, %v", len(got), err)
	}
	if !strings.HasPrefix(c.got.URL, webURL+"?q=rust+programming") {
		t.Errorf("asked %s", c.got.URL)
	}

	for _, tc := range []struct {
		name   string
		client *pageClient
		want   engine.Outcome
	}{
		{"no results", &pageClient{status: 200, body: none}, engine.NoResults},
		{"403", &pageClient{status: 403}, engine.Blocked},
		{"429", &pageClient{status: 429}, engine.RateLimited},
		{"503", &pageClient{status: 503}, engine.HTTPError},
		{"garbage", &pageClient{status: 200, body: []byte("<html></html>")}, engine.ParseFailed},
		{"transport", &pageClient{err: context.DeadlineExceeded}, engine.Timeout},
	} {
		got, err := New().Search(ctx, tc.client, q)
		if o := engine.Classify(got, err); o != tc.want {
			t.Errorf("%s: outcome %q, want %q (err %v)", tc.name, o, tc.want, err)
		}
	}

	for _, q := range []engine.Query{{Text: "x", Page: 2}, {Text: "x", Category: "video"}} {
		c := &pageClient{status: 200, body: results}
		if _, err := New().Search(ctx, c, q); !errors.Is(err, engine.ErrSkip) || c.got != nil {
			t.Errorf("%+v: err %v, sent %v; want ErrSkip and nothing sent", q, err, c.got != nil)
		}
	}
}

func TestInfo(t *testing.T) {
	i := New().Info()
	if i.ID != Name || !i.Serves(engine.Query{Text: "x"}) {
		t.Errorf("%+v does not serve web page 1", i)
	}
	if i.Serves(engine.Query{Text: "x", Page: 2}) {
		t.Errorf("%+v serves web page 2", i)
	}
	for _, p := range []int{1, 2, 10} {
		if !i.Serves(engine.Query{Text: "x", Category: engine.Images, Page: p}) {
			t.Errorf("%+v does not serve images page %d", i, p)
		}
	}
}
