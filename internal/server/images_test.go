// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/bing"
	"github.com/gureetk/seekgo/internal/engine/brave"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
	"github.com/gureetk/seekgo/internal/imgproxy"
	"github.com/gureetk/seekgo/internal/netx"
)

// imageEngine is a fake engine that serves images only.
type imageEngine struct {
	id, name string
	maxPage  int
	results  []engine.Result

	mu    sync.Mutex
	asked []engine.Query
}

func (e *imageEngine) Info() engine.Info {
	i := engine.Info{ID: e.id, Name: e.name, Categories: []engine.Category{engine.Images}}
	if e.maxPage > 0 {
		i.MaxPage = map[engine.Category]int{engine.Images: e.maxPage}
	}
	return i
}

func (e *imageEngine) Search(_ context.Context, _ netx.Client, q engine.Query) ([]engine.Result, error) {
	e.mu.Lock()
	e.asked = append(e.asked, q)
	e.mu.Unlock()
	return append([]engine.Result(nil), e.results...), nil
}

// images makes image results for pages p0, p1, … with one picture each.
func images(prefix string, n int) []engine.Result {
	var out []engine.Result
	for i := 0; i < n; i++ {
		page := fmt.Sprintf("https://www.%s.example/page%d", prefix, i)
		out = append(out, engine.Result{
			URL: page, SourceURL: page, Title: fmt.Sprintf("%s picture %d", prefix, i),
			ImageURL:     fmt.Sprintf("https://img.%s.example/%d.jpg", prefix, i),
			ThumbnailURL: fmt.Sprintf("https://thumbs.%s.example/th?id=%d&w=300", prefix, i),
			Width:        640, Height: 480,
		})
	}
	return out
}

var srcAttr = regexp.MustCompile(`\ssrc="([^"]*)"`)

// checkNoImageHost fails if any src in body names a host: the page loads
// every picture through /img.
func checkNoImageHost(t *testing.T, body string) []string {
	t.Helper()
	var srcs []string
	for _, m := range srcAttr.FindAllStringSubmatch(body, -1) {
		src := m[1]
		srcs = append(srcs, src)
		if strings.HasPrefix(src, "http") || strings.HasPrefix(src, "//") || !proxiedImage(strings.ReplaceAll(src, "&amp;", "&")) {
			t.Errorf("src %q is not a signed /img path", src)
		}
	}
	if strings.Contains(body, "url(") {
		t.Error("the page has a CSS url()")
	}
	return srcs
}

// target decodes the u parameter of a signed /img path.
func target(t *testing.T, src string) string {
	t.Helper()
	u, err := url.Parse(strings.ReplaceAll(src, "&amp;", "&"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := base64.RawURLEncoding.DecodeString(u.Query().Get("u"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestImagesPage(t *testing.T) {
	s := newTestServer(t, nil)
	a := &imageEngine{id: "bing", name: "Bing", results: images("a", 3)}
	b := &imageEngine{id: "brave", name: "Brave", maxPage: 1, results: images("b", 2)}
	useEngines(t, s, a, b)
	w := get(t, s.Handler(), "/search?q=red+panda&categories=images", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	checkSecurityHeaders(t, w)
	body := w.Body.String()

	if q := a.asked; len(q) != 1 || q[0].Category != engine.Images || q[0].Text != "red panda" || q[0].PageNumber() != 1 {
		t.Errorf("bing was asked %+v", q)
	}
	srcs := checkNoImageHost(t, body)
	if len(srcs) != 5 {
		t.Fatalf("%d pictures, want 5", len(srcs))
	}
	// Each picture is the signed thumbnail, and its tile links to the page
	// it came from, not to the image.
	for _, r := range append(images("a", 3), images("b", 2)...) {
		signed, err := s.img.Sign(r.ThumbnailURL)
		if err != nil {
			t.Fatal(err)
		}
		esc := strings.ReplaceAll(signed, "&", "&amp;")
		tile := `<a class="tile" href="` + r.URL + `" rel="noreferrer noopener">` + "\n" + `<img class="thumb" src="` + esc + `" alt="" loading="lazy">`
		if !strings.Contains(body, tile) {
			t.Errorf("no tile for %s with its signed thumbnail", r.URL)
		}
		if strings.Contains(body, r.ImageURL) || strings.Contains(body, "thumbs.") {
			t.Errorf("the page names an image address of %s", r.URL)
		}
	}
	// Brave and Bing tie at each position; Brave is first in search.order.
	if target(t, srcs[0]) != "https://thumbs.b.example/th?id=0&w=300" || target(t, srcs[1]) != "https://thumbs.a.example/th?id=0&w=300" {
		t.Errorf("first pictures are %s, %s", target(t, srcs[0]), target(t, srcs[1]))
	}
	for _, want := range []string{
		`<span class="title">a picture 0</span>`,
		`<span class="host">a.example</span>`,
		`<p class="summary">5 images from 2 engines · loaded through this server</p>`,
		`&amp;categories=images" aria-current="page">Images</a>`,
		`">All</a>`,
		`<input type="hidden" name="categories" value="images">`,
		// Bing serves 10 pages: the pager goes on, and stays on images.
		`&amp;categories=images&amp;pageno=2" rel="next">next →</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %s", want)
		}
	}
	if strings.Contains(body, `class="result"`) || strings.Contains(body, "infobox") {
		t.Error("the images page shows web results or an infobox")
	}
	for _, link := range pageLinks(t, body) {
		if strings.HasPrefix(link, "/search?") && !strings.Contains(link, "categories=images") && !strings.HasSuffix(link, "q=red+panda") {
			t.Errorf("link %s leaves the images", link)
		}
	}
}

func TestImagesPageTwoAndOneResult(t *testing.T) {
	s := newTestServer(t, nil)
	a := &imageEngine{id: "bing", name: "Bing", results: images("a", 1)}
	useEngines(t, s, a)
	w := get(t, s.Handler(), "/search?q=x&categories=images&pageno=2", nil)
	body := w.Body.String()
	if q := a.asked; len(q) != 1 || q[0].PageNumber() != 2 {
		t.Errorf("asked %+v", q)
	}
	for _, want := range []string{
		`<p class="summary">1 image from 1 engine · loaded through this server</p>`,
		`href="/search?q=x&amp;categories=images&amp;pageno=1" rel="prev"`,
		`href="/search?q=x&amp;categories=images&amp;pageno=2" aria-current="page"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %s", want)
		}
	}
}

func TestImagesPageDropsUnsafe(t *testing.T) {
	good := images("ok", 1)[0]
	noThumb := images("nothumb", 1)[0]
	noThumb.ThumbnailURL = "javascript:alert(1)"
	badLink := images("badlink", 1)[0]
	badLink.URL = "javascript:alert(2)"
	evil := images("evil", 1)[0]
	evil.Title = `<script>alert(3)</script>`
	s := newTestServer(t, nil)
	useEngines(t, s, &imageEngine{id: "bing", name: "Bing", results: []engine.Result{good, noThumb, badLink, evil}})
	body := get(t, s.Handler(), "/search?q=x&categories=images", nil).Body.String()
	if n := len(checkNoImageHost(t, body)); n != 2 {
		t.Errorf("%d pictures, want 2", n)
	}
	if strings.Contains(body, "javascript:") || strings.Contains(body, "<script>") {
		t.Error("an unsafe link or title reached the page")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(3)&lt;/script&gt;") {
		t.Error("the title was not escaped")
	}
	// The stub path: a result with no signed thumbnail is dropped too.
	h := stubSearch(t, webPage{Results: []webResult{
		{URL: "https://a.example/", Title: "raw", Thumbnail: "https://img.example/a.jpg"},
		{URL: "https://b.example/", Title: "none"},
	}})
	body = get(t, h, "/search?q=x&categories=images", nil).Body.String()
	if strings.Contains(body, "img.example") || strings.Contains(body, `class="tile"`) {
		t.Error("a thumbnail that is not a signed /img path was shown")
	}
}

func TestImagesPageEmptyAndNotice(t *testing.T) {
	s := newTestServer(t, nil)
	failing := &staticEngine{id: "duckduckgo", name: "DuckDuckGo"}
	useEngines(t, s, &imageEngine{id: "bing", name: "Bing"}, failing)
	body := get(t, s.Handler(), "/search?q=nothing&categories=images", nil).Body.String()
	if !strings.Contains(body, `<p class="none">No results for “nothing”.</p>`) {
		t.Error("no empty state")
	}
	if strings.Contains(body, `class="summary"`) || strings.Contains(body, `class="pages"`) || strings.Contains(body, "<img") {
		t.Error("an empty page shows a summary, a pager or a picture")
	}
	if len(failing.queries()) != 0 {
		t.Error("a web-only engine was asked for images")
	}

	h := stubSearch(t, webPage{Unresponsive: []string{"Brave"}})
	body = get(t, h, "/search?q=x&categories=images", nil).Body.String()
	if !strings.Contains(body, `<p class="notice" role="status">No answer from Brave. <a href="/engines">engine status</a></p>`) {
		t.Error("no notice")
	}
}

// search.images_max cuts the page to its first pictures, in ranking order.
// A picture that the page drops anyway does not count, and the JSON
// answer is not cut.
func TestImagesMax(t *testing.T) {
	engines := func() []engine.Engine {
		bad := images("bad", 1)[0]
		bad.URL = "javascript:alert(1)"
		return []engine.Engine{
			&imageEngine{id: "bing", name: "Bing", results: images("a", 4)},
			&imageEngine{id: "brave", name: "Brave", maxPage: 1, results: append([]engine.Result{bad}, images("b", 4)...)},
		}
	}
	shown := func(max int) []string {
		s := newTestServer(t, func(c *config.Config) { c.Search.ImagesMax = max })
		useEngines(t, s, engines()...)
		w := get(t, s.Handler(), "/search?q=red+panda&categories=images", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("images_max %d: status %d", max, w.Code)
		}
		body := w.Body.String()
		var targets []string
		for _, src := range checkNoImageHost(t, body) {
			targets = append(targets, target(t, src))
		}
		summary := fmt.Sprintf(`<p class="summary">%d images from 2 engines`, len(targets))
		if len(targets) == 1 {
			summary = `<p class="summary">1 image from 2 engines`
		}
		if !strings.Contains(body, summary) {
			t.Errorf("images_max %d: no summary for %d pictures", max, len(targets))
		}
		if !strings.Contains(body, `&amp;categories=images&amp;pageno=2" rel="next">`) {
			t.Errorf("images_max %d: the pager lost its next page", max)
		}
		return targets
	}
	thumb := func(prefix string, i int) string {
		return fmt.Sprintf("https://thumbs.%s.example/th?id=%d&w=300", prefix, i)
	}

	all := shown(0)
	if len(all) != 8 {
		t.Fatalf("no limit: %d pictures, want 8: %v", len(all), all)
	}
	if got := shown(3); len(got) != 3 || !slices.Equal(got, all[:3]) {
		t.Errorf("images_max 3: %v, want the first 3 of %v", got, all)
	}
	// Bing's first picture ties with the one of Brave's that the page
	// drops, so it leads.
	if got := shown(1); len(got) != 1 || got[0] != thumb("a", 0) {
		t.Errorf("images_max 1: %v", got)
	}
	if got := shown(8); len(got) != 8 {
		t.Errorf("images_max 8: %d pictures", len(got))
	}
	if got := shown(500); len(got) != 8 {
		t.Errorf("images_max 500: %d pictures", len(got))
	}

	s := newTestServer(t, func(c *config.Config) { c.Search.ImagesMax = 2; c.API.Enabled = true })
	useEngines(t, s, engines()...)
	var out struct {
		Results []json.RawMessage `json:"results"`
	}
	w := get(t, s.Handler(), "/search?q=red+panda&categories=images&format=json", nil)
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Results) < 8 {
		t.Errorf("JSON with images_max 2: %d results, %v", len(out.Results), err)
	}
}

func TestParseCategories(t *testing.T) {
	for in, want := range map[string]engine.Category{
		"": engine.Web, "general": engine.Web, "images": engine.Images, " Images ": engine.Images,
		"videos": engine.Web, "general,images": engine.Web, "images,general": engine.Images,
		"videos, images": engine.Images, "news,,music": engine.Web,
	} {
		if got := parseCategories(in); got != want {
			t.Errorf("parseCategories(%q) = %q, want %q", in, got, want)
		}
	}
}

// fixtureClient answers every request with one saved page.
type fixtureClient struct{ body []byte }

func (c fixtureClient) Do(context.Context, *netx.Request) (*netx.Response, error) {
	return &netx.Response{StatusCode: 200, Body: c.body}, nil
}

func (fixtureClient) Mode() string { return netx.ModePlain }

// The real engines on their saved pages, through the search core and the
// page: Bing's 35 and Brave's 200 pictures, each through /img.
func TestImagesPageFromFixtures(t *testing.T) {
	s := newTestServer(t, nil)
	useEngines(t, s, brave.New(), bing.New())
	_, bingPage := enginetest.Fixture(t, "bing", "images_results.plain.html")
	_, bravePage := enginetest.Fixture(t, "brave", "images_results.full-h3.html")
	s.engines.clients[bing.Name] = fixtureClient{bingPage}
	s.engines.clients[brave.Name] = fixtureClient{bravePage}

	run, err := s.runSearch(context.Background(), engine.Query{Text: "red panda", Category: engine.Images}, searchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	merged := len(run.res.Results)
	if merged < 200 || merged > 235 {
		t.Fatalf("%d merged images", merged)
	}
	w := get(t, s.Handler(), "/search?q=red+panda&categories=images", nil)
	body := w.Body.String()
	srcs := checkNoImageHost(t, body)
	if len(srcs) != merged {
		t.Errorf("%d pictures on the page, %d merged", len(srcs), merged)
	}
	hosts := map[string]int{}
	for _, src := range srcs {
		u, _ := url.Parse(target(t, src))
		hosts[u.Hostname()]++
	}
	if hosts["imgs.search.brave.com"] < 190 || hosts["ts3.mm.bing.net"] == 0 {
		t.Errorf("thumbnail hosts %v", hosts)
	}
	if !strings.Contains(body, fmt.Sprintf(`<p class="summary">%d images from 2 engines · loaded through this server</p>`, merged)) {
		t.Error("no summary for both engines")
	}
	if !strings.Contains(body, `<a class="tile" href="https://commons.wikimedia.org/wiki/File:Red_Panda_%2825193861686%29.jpg"`) &&
		!strings.Contains(body, `<a class="tile" href="https://commons.wikimedia.org/wiki/File:Red_Panda_(25193861686).jpg"`) {
		t.Error("Bing's first picture does not link to its page")
	}
	t.Logf("%d merged images; thumbnail hosts %v", merged, hosts)
}

func TestImagesJSON(t *testing.T) {
	s := newTestServer(t, func(c *config.Config) { c.API.Enabled = true })
	a := &imageEngine{id: "bing", name: "Bing", results: images("a", 2)}
	b := &imageEngine{id: "brave", name: "Brave", maxPage: 1, results: images("a", 1)}
	bad := images("bad", 1)[0]
	bad.ImageURL = "data:image/png;base64,AAAA"
	b.results = append(b.results, bad)
	useEngines(t, s, a, b)
	w := get(t, s.Handler(), "/search?q=red+panda&categories=images&format=json", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		NumberOfResults int `json:"number_of_results"`
		Results         []struct {
			URL          string   `json:"url"`
			Title        string   `json:"title"`
			Engines      []string `json:"engines"`
			Category     string   `json:"category"`
			ImgSrc       string   `json:"img_src"`
			ThumbnailSrc string   `json:"thumbnail_src"`
		} `json:"results"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.NumberOfResults != 2 || len(out.Results) != 2 {
		t.Fatalf("%d results: %s", len(out.Results), w.Body.String())
	}
	want := images("a", 2)
	for i, r := range out.Results {
		if r.URL != want[i].URL || r.ImgSrc != want[i].ImageURL || r.ThumbnailSrc != want[i].ThumbnailURL || r.Category != "images" {
			t.Errorf("result %d: %+v", i, r)
		}
	}
	// One picture both engines returned is one result.
	if e := out.Results[0].Engines; len(e) != 2 {
		t.Errorf("first result engines %v", e)
	}
	if strings.Contains(w.Body.String(), imgproxy.Path+"?") {
		t.Error("the API gives proxied addresses")
	}

	// Web results carry neither field.
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")})
	body := get(t, s.Handler(), "/search?q=x&format=json", nil).Body.String()
	if strings.Contains(body, "img_src") || strings.Contains(body, "thumbnail_src") || !strings.Contains(body, `"category":"general"`) {
		t.Errorf("web JSON: %s", body)
	}
}
