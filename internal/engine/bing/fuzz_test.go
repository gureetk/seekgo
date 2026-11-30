// SPDX-License-Identifier: AGPL-3.0-or-later

package bing

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
)

// The fuzz tests of the parsers: whatever Bing sends, a parser must not
// panic or hang, and what it returns must be what its comment promises.
// CI replays the seeds, the saved pages among them, as ordinary tests.

// isParseError reports an error that is an *engine.ParseError.
func isParseError(err error) bool {
	var pe *engine.ParseError
	return errors.As(err, &pe) && errors.Is(err, engine.ErrParse)
}

func isClean(s string) bool { return s == strings.Join(strings.Fields(s), " ") }

func FuzzParseWeb(f *testing.F) {
	for _, name := range []string{"web_results.plain.html", "web_none.plain.html", "web_page2.plain.html", "web.full.html"} {
		_, page := enginetest.Fixture(f, Name, name)
		f.Add(page)
	}
	for _, s := range []string{
		``,
		`<ol id="b_results"><li class="b_no"></li></ol>`,
		`<ol id="b_results"><li class="b_algo"><h2><a href="https://www.bing.com/ck/a?!&&p=x&u=a1aHR0cHM6Ly9leGFtcGxlLm9yZy8&ntb=1">A  title</a></h2><p><span class="algoSlug_icon">i</span>Some text <a class="b_algoReadMore">Read more</a></p></li></ol>`,
		`<ol id="b_results"><li class="b_algo"><h2><a href="https://www.bing.com/ck/a?u=a1!!!">bad</a></h2></li><li class="b_algo"><h2><a>none</a></h2></li></ol>`,
		`<ol id="b_results"><li class="b_algo"><h2><a href="https://example.org/direct">d</a></h2><p>one</p><p>two</p></li>`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		res, err := ParseWeb(body)
		if err != nil {
			if !isParseError(err) || len(res) != 0 {
				t.Fatalf("%d results and %T %v", len(res), err, err)
			}
			return
		}
		for _, r := range res {
			if r.URL == "" || !isClean(r.Title) || !isClean(r.Snippet) {
				t.Fatalf("result %+v", r)
			}
		}
	})
}

func FuzzParseImages(f *testing.F) {
	for _, name := range []string{"images_results.plain.html", "images_page2.plain.html", "images_none.plain.html"} {
		_, page := enginetest.Fixture(f, Name, name)
		f.Add(page)
	}
	for _, s := range []string{
		``,
		`<div class="dgControl"></div>`,
		`<div class="dgControl"><ul class="dgControl_list"><li><a class="iusc" m='{"purl":"https://example.org/page","murl":"https://example.org/a.jpg","turl":"https://ts1.mm.bing.net/th?id=1","t":"A title","desc":"A text"}'></a><div class="infnmpt"><a title="Caption">Caption</a></div><div class="imgpt"><div><span>640×480 · jpeg</span></div></div></li></ul></div>`,
		`<div class="dgControl"><ul class="dgControl_list"><li><a class="iusc" m='{"purl":"javascript:alert(1)","murl":"//x","turl":""}'></a></li><li><a class="iusc" m='not json'></a></li></ul></div>`,
		`<div class="dgControl"><ul class="dgControl_list"><li><a class="iusc" m='{"purl":"http://a.example/","murl":"http://a.example/i","turl":"http://a.example/t"}'></a><div class="imgpt"><div><span>99999999999999999999x-1</span></div></div></li></ul></div>`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		res, err := ParseImages(body)
		if err != nil {
			if !isParseError(err) || len(res) != 0 {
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
			if r.Width < 0 || r.Height < 0 || (r.Width == 0) != (r.Height == 0) || !isClean(r.Title) || !isClean(r.Snippet) {
				t.Fatalf("result %+v", r)
			}
		}
	})
}
