// SPDX-License-Identifier: AGPL-3.0-or-later
package brave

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

func TestParseImagesResults(t *testing.T) {
	path, body := enginetest.Fixture(t, Name, "images_results.full-h3.html")
	got, err := ParseImages(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 200 {
		t.Fatalf("got %d images, want 200", len(got))
	}
	for i, r := range got {
		for name, s := range map[string]string{"URL": r.URL, "ImageURL": r.ImageURL, "ThumbnailURL": r.ThumbnailURL} {
			u, err := url.Parse(s)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				t.Errorf("image %d: %s %q is not an absolute web address", i+1, name, s)
			}
			// The brief: a /go/v1/ redirect in place of a real address
			// is for the director. None is in the fixture.
			if strings.Contains(s, "/go/v1/") {
				t.Errorf("image %d: %s %q is a Brave redirect", i+1, name, s)
			}
		}
		if r.URL != r.SourceURL || r.Title == "" {
			t.Errorf("image %d: URL %q, source %q, title %q", i+1, r.URL, r.SourceURL, r.Title)
		}
		if (r.Width > 0) != (r.Height > 0) {
			t.Errorf("image %d: size %dx%d", i+1, r.Width, r.Height)
		}
	}
	first := got[0]
	if first.URL != "https://unsplash.com/s/photos/red-panda" ||
		!strings.HasPrefix(first.ImageURL, "https://images.unsplash.com/photo-1656899367728-cf0194bf3aeb?fm=jpg&q=60") ||
		!strings.HasPrefix(first.ThumbnailURL, "https://imgs.search.brave.com/") ||
		first.Title != "a red panda on a tree branch" || first.Snippet != "" ||
		first.Width != 3000 || first.Height != 4498 {
		t.Errorf("first image: %+v", first)
	}
	enginetest.Golden(t, path, got)
}

func TestParseImagesNone(t *testing.T) {
	path, body := enginetest.Fixture(t, Name, "images_none.full-h3.html")
	got, err := ParseImages(body)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %d images, %v; want none and no error", len(got), err)
	}
	if o := engine.Classify(got, err); o != engine.NoResults {
		t.Errorf("outcome %q", o)
	}
	enginetest.Golden(t, path, got)
}

// Brave's block page came with a 429. With a 200 it would be a challenge.
func TestParseImagesChallenge(t *testing.T) {
	_, body := enginetest.Fixture(t, Name, "web.plain.html")
	got, err := ParseImages(body)
	if !errors.Is(err, engine.ErrCaptcha) || len(got) != 0 {
		t.Fatalf("got %d images, %v; want ErrCaptcha", len(got), err)
	}
}

func payloadPage(data string) []byte {
	return []byte(`<html><body><script>__sveltekit.start(app, element, {node_ids: [0, 2], data: ` + data + `, form: null});</script></body></html>`)
}

func TestParseImagesNotUnderstood(t *testing.T) {
	_, bing := enginetest.Fixture(t, "bing", "images_results.plain.html")
	for name, body := range map[string][]byte{
		"empty":           nil,
		"no payload":      []byte(`<html><body>A new layout.</body></html>`),
		"Bing's page":     bing,
		"broken payload":  payloadPage(`[{type:"data",data:{`),
		"no results path": payloadPage(`[null,{type:"data",data:{body:{response:{type:"images"}}}}]`),
		"results not a list": payloadPage(
			`[null,{type:"data",data:{body:{response:{type:"images",results:{}}}}}]`),
		"web response": payloadPage(
			`[null,{type:"data",data:{body:{response:{type:"search",results:[]}}}}]`),
		"no usable address": payloadPage(`[null,{type:"data",data:{body:{response:{type:"images",results:[` +
			`{title:"x",url:"https://search.brave.com/go/v1/abcdefghijklmnopqrstuvwxyz",properties:{url:"https://i.example/a.jpg"},thumbnail:{src:"https://t.example/a"}},` +
			`{title:"y",url:"javascript:alert(1)",properties:{url:"https://i.example/b.jpg"},thumbnail:{src:"https://t.example/b"}}]}}}}]`),
	} {
		got, err := ParseImages(body)
		var pe *engine.ParseError
		if !errors.As(err, &pe) || len(got) != 0 {
			t.Errorf("%s: got %d images, %v; want a ParseError", name, len(got), err)
			continue
		}
		if pe.Engine != Name {
			t.Errorf("%s: ParseError for %q", name, pe.Engine)
		}
	}
}

func TestParseImagesFields(t *testing.T) {
	page := payloadPage(`[null,(function(a,b){return {type:"data",data:{body:{response:{type:"images",results:[` +
		`{title:" Two  words ",url:"https://page.example/a",description:"A <b>bold</b> one",properties:{url:"https://img.example/a.jpg",width:640,height:480},thumbnail:{src:a}},` +
		`{title:"No size",url:"https://page.example/b",description:"No size",properties:{url:"https://img.example/b.jpg",width:void 0,height:-3},thumbnail:{src:b}},` +
		`{title:"Half a size",url:"https://page.example/c",properties:{url:"https://img.example/c.jpg",width:10},thumbnail:{src:b}},` +
		`{title:"",source:"site.example",url:"https://page.example/e",properties:{url:"https://img.example/e.jpg"},thumbnail:{src:b}},` +
		`{url:"https://host.example/f",properties:{url:"https://img.example/f.jpg"},thumbnail:{src:b}},` +
		`{title:"No thumbnail",url:"https://page.example/d",properties:{url:"https://img.example/d.jpg"}}` +
		`]}}}}}("https://t.example/a","https://t.example/b"))]`)
	got, err := ParseImages(page)
	if err != nil {
		t.Fatal(err)
	}
	want := []engine.Result{
		{URL: "https://page.example/a", SourceURL: "https://page.example/a", ImageURL: "https://img.example/a.jpg",
			ThumbnailURL: "https://t.example/a", Title: "Two words", Snippet: "A <b>bold</b> one", Width: 640, Height: 480},
		{URL: "https://page.example/b", SourceURL: "https://page.example/b", ImageURL: "https://img.example/b.jpg",
			ThumbnailURL: "https://t.example/b", Title: "No size"},
		{URL: "https://page.example/c", SourceURL: "https://page.example/c", ImageURL: "https://img.example/c.jpg",
			ThumbnailURL: "https://t.example/b", Title: "Half a size"},
		{URL: "https://page.example/e", SourceURL: "https://page.example/e", ImageURL: "https://img.example/e.jpg",
			ThumbnailURL: "https://t.example/b", Title: "site.example"},
		{URL: "https://host.example/f", SourceURL: "https://host.example/f", ImageURL: "https://img.example/f.jpg",
			ThumbnailURL: "https://t.example/b", Title: "host.example"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d images: %+v", len(got), got)
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.URL != w.URL || g.SourceURL != w.SourceURL || g.ImageURL != w.ImageURL || g.ThumbnailURL != w.ThumbnailURL ||
			g.Title != w.Title || g.Snippet != w.Snippet || g.Width != w.Width || g.Height != w.Height {
			t.Errorf("image %d:\n got %+v\nwant %+v", i+1, got[i], want[i])
		}
	}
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

func TestEngineSearch(t *testing.T) {
	_, results := enginetest.Fixture(t, Name, "images_results.full-h3.html")
	_, none := enginetest.Fixture(t, Name, "images_none.full-h3.html")
	_, block := enginetest.Fixture(t, Name, "web.plain.html")
	ctx := context.Background()
	q := engine.Query{Text: "red panda", Category: engine.Images, SafeSearch: engine.SafeStrict}

	c := &pageClient{status: 200, body: results}
	got, err := New().Search(ctx, c, q)
	if err != nil || len(got) != 200 {
		t.Fatalf("got %d images, %v", len(got), err)
	}
	if c.got.URL != imagesURL+"?q=red+panda&source=web" || c.got.Cookies["safesearch"] != "strict" {
		t.Errorf("asked %s with %v", c.got.URL, c.got.Cookies)
	}

	for _, tc := range []struct {
		name   string
		client *pageClient
		want   engine.Outcome
	}{
		{"no results", &pageClient{status: 200, body: none}, engine.NoResults},
		{"429 block page", &pageClient{status: 429, body: block}, engine.RateLimited},
		{"challenge with 200", &pageClient{status: 200, body: block}, engine.Captcha},
		{"403", &pageClient{status: 403}, engine.Blocked},
		{"503", &pageClient{status: 503}, engine.HTTPError},
		{"garbage", &pageClient{status: 200, body: []byte("<html></html>")}, engine.ParseFailed},
		{"transport", &pageClient{err: context.DeadlineExceeded}, engine.Timeout},
	} {
		got, err := New().Search(ctx, tc.client, q)
		if o := engine.Classify(got, err); o != tc.want {
			t.Errorf("%s: outcome %q, want %q (err %v)", tc.name, o, tc.want, err)
		}
	}
	if _, err := New().Search(ctx, c, q); err != nil {
		t.Fatal(err)
	}

	for _, q := range []engine.Query{{Text: "x"}, {Text: "x", Category: engine.Images, Page: 2}} {
		c := &pageClient{status: 200, body: results}
		if _, err := New().Search(ctx, c, q); !errors.Is(err, engine.ErrSkip) || c.got != nil {
			t.Errorf("%+v: err %v, sent %v; want ErrSkip and nothing sent", q, err, c.got != nil)
		}
	}
}

func TestInfo(t *testing.T) {
	i := New().Info()
	if i.ID != Name || !i.Serves(engine.Query{Text: "x", Category: engine.Images}) {
		t.Errorf("%+v does not serve images page 1", i)
	}
	if i.Serves(engine.Query{Text: "x"}) || i.Serves(engine.Query{Text: "x", Category: engine.Images, Page: 2}) {
		t.Errorf("%+v serves web or images page 2", i)
	}
}

func TestAbsURL(t *testing.T) {
	// Identical to browser.AbsURL on every non-/go/v1/ input.
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"/relative/path", ""},
		{"//example.com/a.jpg", ""},
		{"ftp://example.com/a.jpg", ""},
		{"javascript:alert(1)", ""},
		{"http://", ""},
		{"https://example.com/%zz", ""},
		{"http://example.com/a.jpg", "http://example.com/a.jpg"},
		{"  https://example.com/p?q=1#frag  ", "https://example.com/p?q=1#frag"},
		{"HTTP://Example.COM/a.jpg", "HTTP://Example.COM/a.jpg"},
		{"https://example.com/a b.jpg", "https://example.com/a b.jpg"},
		// Brave's extra rule: /go/v1/ redirects on brave.com are dropped,
		// while /go/v1/ on other hosts and other paths on brave.com stay.
		{"https://search.brave.com/go/v1/tok", ""},
		{"https://brave.com/go/v1/tok", ""},
		{"https://example.com/go/v1/tok", "https://example.com/go/v1/tok"},
		{"https://search.brave.com/images?q=x", "https://search.brave.com/images?q=x"},
	} {
		if got := absURL(tc.in); got != tc.want {
			t.Errorf("absURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
