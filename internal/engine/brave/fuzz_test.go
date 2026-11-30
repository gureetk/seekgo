// SPDX-License-Identifier: AGPL-3.0-or-later

package brave

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
)

// FuzzParseImages is the whole way from a page to image results: the
// payload reader, then the walk to the results. Whatever Brave sends, it
// must not panic or hang, and it answers with results, with none, with a
// captcha or with a parse error. FuzzParseLiteral, in payload_test.go,
// fuzzes the reader's syntax alone.
func FuzzParseImages(f *testing.F) {
	for _, name := range []string{"images_results.full-h3.html", "images_none.full-h3.html", "web.plain.html"} {
		_, page := enginetest.Fixture(f, Name, name)
		f.Add(page)
	}
	page := func(data string) []byte {
		return []byte(`<script>__sveltekit.start(app, element, {node_ids: [0, 2], data: ` + data + `, form: null});</script>`)
	}
	for _, data := range []string{
		`[null,{type:"data",data:{body:{response:{type:"images",results:[]}}}}]`,
		`[null,{type:"data",data:{body:{response:{type:"images",results:[{title:"A  title",url:"https://example.org/page",source:"example.org",description:"text",properties:{url:"https://example.org/a.jpg",width:640,height:480},thumbnail:{src:"https://imgs.search.brave.com/abc"}}]}}}}]`,
		`[null,(function(a,b){return {type:"data",data:{body:{response:{type:"images",results:[{title:void 0,url:a,properties:{url:b,width:1e9,height:-1},thumbnail:{src:b}},{url:"https://search.brave.com/go/v1/x",properties:{url:a},thumbnail:{src:a}}]}}}}}("https://example.org/p","https://example.org/i.png"))]`,
		`[{type:"data",data:{challengeSet:[1,2]}},null]`,
		`[null,{type:"data",data:{body:{response:{type:"web",results:{}}}}}]`,
		`[null,{type:"data",data:{body:{response:{results:[{url:1,properties:[],thumbnail:"x"},null,"s",[[]]]}}}}]`,
		`[`,
	} {
		f.Add(page(data))
	}
	f.Add([]byte(``))
	f.Fuzz(func(t *testing.T, body []byte) {
		res, err := ParseImages(body)
		if err != nil {
			var pe *engine.ParseError
			if !errors.Is(err, engine.ErrCaptcha) && !errors.As(err, &pe) || len(res) != 0 {
				t.Fatalf("%d results and %T %v", len(res), err, err)
			}
			return
		}
		for _, r := range res {
			for _, addr := range []string{r.URL, r.SourceURL, r.ImageURL, r.ThumbnailURL} {
				u, err := url.Parse(addr)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
					t.Fatalf("address %q in %+v", addr, r)
				}
			}
			if r.Width < 0 || r.Height < 0 || (r.Width == 0) != (r.Height == 0) ||
				r.Title != strings.Join(strings.Fields(r.Title), " ") || r.Snippet != strings.Join(strings.Fields(r.Snippet), " ") {
				t.Fatalf("result %+v", r)
			}
		}
	})
}
