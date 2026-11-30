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
)

// checkImages checks what every image result must have.
func checkImages(t *testing.T, got []engine.Result) {
	t.Helper()
	for i, r := range got {
		for name, s := range map[string]string{"URL": r.URL, "SourceURL": r.SourceURL, "ImageURL": r.ImageURL, "ThumbnailURL": r.ThumbnailURL} {
			u, err := url.Parse(s)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				t.Errorf("image %d: %s %q is not an absolute web address", i+1, name, s)
			}
		}
		if r.URL != r.SourceURL {
			t.Errorf("image %d: URL %q is not the source page %q", i+1, r.URL, r.SourceURL)
		}
		if r.Title == "" {
			t.Errorf("image %d: no title: %+v", i+1, r)
		}
		// Some items have no size line (a YouTube one in images_none).
		if (r.Width > 0) != (r.Height > 0) || r.Width < 0 || r.Height < 0 {
			t.Errorf("image %d: size %dx%d", i+1, r.Width, r.Height)
		}
		if r.Snippet == r.Title && r.Snippet != "" {
			t.Errorf("image %d: snippet repeats the title", i+1)
		}
	}
}

func TestParseImagesResults(t *testing.T) {
	for _, tc := range []struct {
		name string
		want int
	}{
		{"images_results.plain.html", 35},
		{"images_page2.plain.html", 34},
		// The made-up words still brought 35 images.
		{"images_none.plain.html", 35},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, body := enginetest.Fixture(t, Name, tc.name)
			got, err := ParseImages(body)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tc.want {
				t.Fatalf("got %d images, want %d", len(got), tc.want)
			}
			checkImages(t, got)
			sized := 0
			for _, r := range got {
				if r.Width > 0 {
					sized++
				}
			}
			if sized < len(got)-2 {
				t.Errorf("only %d of %d images have a size", sized, len(got))
			}
			enginetest.Golden(t, path, got)
		})
	}
}

// The first image of the results page, field by field.
func TestParseImagesFirst(t *testing.T) {
	_, body := enginetest.Fixture(t, Name, "images_results.plain.html")
	got, err := ParseImages(body)
	if err != nil || len(got) == 0 {
		t.Fatal(len(got), err)
	}
	want := engine.Result{
		URL:          "https://commons.wikimedia.org/wiki/File:Red_Panda_(25193861686).jpg",
		SourceURL:    "https://commons.wikimedia.org/wiki/File:Red_Panda_(25193861686).jpg",
		ImageURL:     "https://upload.wikimedia.org/wikipedia/commons/6/6d/Red_Panda_(25193861686).jpg",
		ThumbnailURL: "https://ts3.explicit.bing.net/th?id=OIP.Vb2eVaHxgzs33jl0mHXUiwHaE5&pid=15.1",
		Title:        "File:Red Panda (25193861686).jpg - Wikimedia Commons",
		Width:        4535,
		Height:       3004,
	}
	if g := got[0]; g.URL != want.URL || g.SourceURL != want.SourceURL || g.ImageURL != want.ImageURL ||
		g.ThumbnailURL != want.ThumbnailURL || g.Title != want.Title || g.Snippet != "" ||
		g.Width != want.Width || g.Height != want.Height {
		t.Errorf("got  %+v\nwant %+v", g, want)
	}
}

// Page 2 (first=36) brings mostly other images than page 1. Bing repeats
// some: 10 of the 34 in the fixtures are on page 1 too.
func TestParseImagesPage2IsNew(t *testing.T) {
	_, b1 := enginetest.Fixture(t, Name, "images_results.plain.html")
	_, b2 := enginetest.Fixture(t, Name, "images_page2.plain.html")
	p1, err1 := ParseImages(b1)
	p2, err2 := ParseImages(b2)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	seen := map[string]bool{}
	for _, r := range p1 {
		seen[r.ImageURL] = true
	}
	repeats := 0
	for _, r := range p2 {
		if seen[r.ImageURL] {
			repeats++
		}
	}
	if repeats > len(p2)/3 {
		t.Errorf("%d of page 2's %d images are on page 1", repeats, len(p2))
	}
}

func TestParseImagesGridWithoutImages(t *testing.T) {
	for name, page := range map[string]string{
		"empty grid":        `<div id="mmComponent_images_1" class="dgControl dtl hover"></div>`,
		"empty list":        `<div class="dgControl"><ul class="dgControl_list "></ul></div>`,
		"only an AI card":   `<div class="dgControl"><ul class="dgControl_list "><li><div class="iuscp varh gencell">Content powered by AI</div></li></ul></div>`,
		"item without an m": `<div class="dgControl"><ul class="dgControl_list "><li><div class="imgpt"><a class="iusc" href="/x"></a></div></li></ul></div>`,
	} {
		got, err := ParseImages([]byte(page))
		if err != nil || len(got) != 0 {
			t.Errorf("%s: got %d images, %v; want none and no error", name, len(got), err)
		}
		if o := engine.Classify(got, err); o != engine.NoResults {
			t.Errorf("%s: outcome %q", name, o)
		}
	}
}

func TestParseImagesNotUnderstood(t *testing.T) {
	_, web := enginetest.Fixture(t, Name, "web_results.plain.html")
	_, block := enginetest.Fixture(t, "brave", "web.plain.html")
	for name, body := range map[string][]byte{
		"empty":                       nil,
		"other page":                  []byte(`<html><body><ul class="dgControl_list"><li>x</li></ul></body></html>`),
		"Bing's web page":             web,
		"another engine's block page": block,
		"bad JSON":                    []byte(`<div class="dgControl"><ul class="dgControl_list"><li><a class="iusc" m="{not json"></a></li></ul></div>`),
		"no usable address": []byte(`<div class="dgControl"><ul class="dgControl_list"><li><a class="iusc" ` +
			`m="{&quot;purl&quot;:&quot;javascript:alert(1)&quot;,&quot;murl&quot;:&quot;https://i.example/a.jpg&quot;,&quot;turl&quot;:&quot;https://t.example/a&quot;}"></a></li></ul></div>`),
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
	page := `<div class="dgControl"><ul class="dgControl_list ">
<li><div class="imgpt"><a class="iusc" m="{&quot;purl&quot;:&quot;https://page.example/a&quot;,&quot;murl&quot;:&quot;https://img.example/a.jpg&quot;,&quot;turl&quot;:&quot;https://th.example/th?id=1&amp;pid=15.1&quot;,&quot;t&quot;:&quot;From m&quot;,&quot;desc&quot;:&quot;A  description&quot;}"></a>
<div class="img_info"><span class="nowrap">640 × 480 · jpeg</span></div></div>
<div class="infnmpt"><a title="From the title">  The   caption </a></div></li>
<li><div class="imgpt"><a class="iusc" m="{&quot;purl&quot;:&quot;https://page.example/b&quot;,&quot;murl&quot;:&quot;https://img.example/b.png&quot;,&quot;turl&quot;:&quot;https://th.example/b&quot;,&quot;t&quot;:&quot;From m&quot;}"></a></div>
<div class="infnmpt"><a title="From the title"></a></div></li>
<li><div class="imgpt"><a class="iusc" m="{&quot;purl&quot;:&quot;https://page.example/c&quot;,&quot;murl&quot;:&quot;https://img.example/c.png&quot;,&quot;turl&quot;:&quot;https://th.example/c&quot;,&quot;t&quot;:&quot;From m&quot;,&quot;desc&quot;:&quot;From m&quot;}"></a>
<div><span>big</span></div></div></li>
<li><div class="imgpt"><a class="iusc" m="{&quot;purl&quot;:&quot;/relative&quot;,&quot;murl&quot;:&quot;https://img.example/d.png&quot;,&quot;turl&quot;:&quot;https://th.example/d&quot;}"></a></div></li>
</ul></div>`
	got, err := ParseImages([]byte(page))
	if err != nil {
		t.Fatal(err)
	}
	want := []engine.Result{
		{URL: "https://page.example/a", SourceURL: "https://page.example/a", ImageURL: "https://img.example/a.jpg",
			ThumbnailURL: "https://th.example/th?id=1&pid=15.1", Title: "The caption", Snippet: "A description", Width: 640, Height: 480},
		{URL: "https://page.example/b", SourceURL: "https://page.example/b", ImageURL: "https://img.example/b.png",
			ThumbnailURL: "https://th.example/b", Title: "From the title"},
		{URL: "https://page.example/c", SourceURL: "https://page.example/c", ImageURL: "https://img.example/c.png",
			ThumbnailURL: "https://th.example/c", Title: "From m"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d images: %+v", len(got), got)
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.URL != w.URL || g.SourceURL != w.SourceURL || g.ImageURL != w.ImageURL || g.ThumbnailURL != w.ThumbnailURL ||
			g.Title != w.Title || g.Snippet != w.Snippet || g.Width != w.Width || g.Height != w.Height {
			t.Errorf("image %d:\n got %+v\nwant %+v", i+1, g, w)
		}
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string][2]int{
		"4535×3004":   {4535, 3004},
		" 640 × 480 ": {640, 480},
		"800x600":     {800, 600},
		"":            {0, 0},
		"×":           {0, 0},
		"-1×5":        {0, 0},
		"big":         {0, 0},
	} {
		if w, h := parseSize(in); w != want[0] || h != want[1] {
			t.Errorf("parseSize(%q) = %d, %d; want %v", in, w, h, want)
		}
	}
}

func TestEngineSearchImages(t *testing.T) {
	_, results := enginetest.Fixture(t, Name, "images_results.plain.html")
	ctx := context.Background()
	q := engine.Query{Text: "red panda", Category: engine.Images, Page: 2, SafeSearch: engine.SafeStrict}

	c := &pageClient{status: 200, body: results}
	got, err := New().Search(ctx, c, q)
	if err != nil || len(got) != 35 {
		t.Fatalf("got %d images, %v", len(got), err)
	}
	if want := imagesURL + "?q=red+panda&mmasync=1&first=36&count=35&adlt=strict"; c.got.URL != want {
		t.Errorf("asked %s, want %s", c.got.URL, want)
	}
	if !strings.Contains(c.got.Header.Get("Accept"), "text/html") {
		t.Errorf("Accept %q", c.got.Header.Get("Accept"))
	}

	for _, tc := range []struct {
		name   string
		client *pageClient
		want   engine.Outcome
	}{
		{"grid without images", &pageClient{status: 200, body: []byte(`<div class="dgControl"></div>`)}, engine.NoResults},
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
}
