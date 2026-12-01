// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
)

var navRE = regexp.MustCompile(`(?s)<nav class="(?:tabs|pages)".*?</nav>`)

// navOf returns the tabs and the page links of a page.
func navOf(t *testing.T, body string) string {
	t.Helper()
	parts := navRE.FindAllString(body, -1)
	if len(parts) != 2 {
		t.Fatalf("%d nav elements, want the tabs and the pages:\n%s", len(parts), body)
	}
	return strings.Join(parts, "\n")
}

func navEngines(t *testing.T, s *Server) (bing, mojeek, other *staticEngine) {
	t.Helper()
	bing = &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")}
	mojeek = &staticEngine{id: "mojeek", name: "Mojeek", results: results("https://b.example/")}
	other = &staticEngine{id: "other", name: "Other", results: results("https://c.example/")}
	useEngines(t, s, bing, mojeek, other, &imageEngine{id: "brave", name: "Brave", results: images("a", 3)})
	return bing, mojeek, other
}

// server-3: the tab links and the page links repeat the language,
// safesearch and engines that the request gave, as the server read them.
// They used to drop all three, so page 2 and the other tab searched with
// the defaults again.
func TestNavRepeatsCheckedParams(t *testing.T) {
	s := newTestServer(t, nil)
	bing, mojeek, other := navEngines(t, s)
	w := get(t, s.Handler(), "/search?q=red+panda&pageno=2&language=DE-ch&safesearch=2&engines=Mojeek,nosuch,BING", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	nav := navOf(t, w.Body.String())
	// The checked values: the language as de-CH, the enabled engines that
	// were named, in search order.
	const repeat = `&amp;language=de-CH&amp;safesearch=2&amp;engines=bing%2cmojeek`
	for _, want := range []string{
		`<a href="/search?q=red%20panda` + repeat + `" aria-current="page">All</a>`,
		`<a href="/search?q=red%20panda&amp;categories=images` + repeat + `">Images</a>`,
		`<a class="step" href="/search?q=red%20panda` + repeat + `&amp;pageno=1" rel="prev">`,
		`<a href="/search?q=red%20panda` + repeat + `&amp;pageno=2" aria-current="page">2</a>`,
		`<a class="step" href="/search?q=red%20panda` + repeat + `&amp;pageno=3" rel="next">`,
	} {
		if !strings.Contains(nav, want) {
			t.Errorf("the links lack %q:\n%s", want, nav)
		}
	}
	if n, links := strings.Count(nav, repeat), strings.Count(nav, `href="/search?`); n != links || links != 7 {
		t.Errorf("%d of %d links repeat the parameters, want all 7:\n%s", n, links, nav)
	}
	for _, bad := range []string{"DE-ch", "nosuch", "Mojeek", "BING"} {
		if strings.Contains(nav, bad) {
			t.Errorf("the links hold %q, the text of the request:\n%s", bad, nav)
		}
	}

	// The next page's link searches as this page did.
	m := regexp.MustCompile(`<a class="step" href="([^"]+)" rel="next">`).FindStringSubmatch(nav)
	if m == nil {
		t.Fatal("no link to the next page")
	}
	if w := get(t, s.Handler(), html.UnescapeString(m[1]), nil); w.Code != http.StatusOK {
		t.Fatalf("the next page: status %d", w.Code)
	}
	for _, e := range []*staticEngine{bing, mojeek} {
		q := e.queries()
		if len(q) != 2 {
			t.Fatalf("%s was asked %d times, want 2", e.id, len(q))
		}
		if last := q[1]; last.Text != "red panda" || last.PageNumber() != 3 || last.Language != "de" || last.Region != "CH" || last.SafeSearch != engine.SafeStrict {
			t.Errorf("%s was asked %+v on the next page", e.id, last)
		}
	}
	if q := other.queries(); len(q) != 0 {
		t.Errorf("the engine that was not chosen was asked %d times", len(q))
	}
}

// Each parameter is repeated on its own, and only when the server took it:
// a value that is not on its list is not repeated, in any spelling.
func TestNavRepeatsOnlyWhatTheServerRead(t *testing.T) {
	s := newTestServer(t, nil)
	navEngines(t, s)
	plain := navOf(t, get(t, s.Handler(), "/search?q=red+panda&pageno=2", nil).Body.String())
	// A request without the three gets the links as they always were.
	for _, want := range []string{
		`<a href="/search?q=red%20panda" aria-current="page">All</a>`,
		`<a href="/search?q=red%20panda&amp;categories=images">Images</a>`,
		`<a class="step" href="/search?q=red%20panda&amp;pageno=1" rel="prev">`,
		`<a href="/search?q=red%20panda&amp;pageno=3">3</a>`,
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("the plain links lack %q:\n%s", want, plain)
		}
	}
	for params, want := range map[string]string{
		// Not taken: the links are the plain ones.
		"language=all&safesearch=9&engines=nosuch":                       "",
		"language=&safesearch=&engines=":                                 "",
		"language=auto&engines=,,":                                       "",
		`language=%3Cb%3E&safesearch=1%22%3E&engines=%22%3E%3Cscript%3E`: "",
		"language=english&safesearch=01&engines=brave%20bing":            "",
		// Taken, each on its own.
		"language=EN":                 "&amp;language=en",
		"language=pt-br":              "&amp;language=pt-BR",
		"safesearch=0":                "&amp;safesearch=0",
		"safesearch=%201%20":          "&amp;safesearch=1",
		"engines=%20MOJEEK%20":        "&amp;engines=mojeek",
		"engines=brave":               "&amp;engines=brave",
		"language=xx&engines=other,x": "&amp;language=xx&amp;engines=other",
		// The order in the links is the server's, not the request's.
		"engines=other,bing&safesearch=2&language=fr": "&amp;language=fr&amp;safesearch=2&amp;engines=bing%2cother",
	} {
		nav := navOf(t, get(t, s.Handler(), "/search?q=red+panda&pageno=2&"+params, nil).Body.String())
		if got := strings.ReplaceAll(nav, want, ""); want != "" && got != plain || want == "" && nav != plain {
			t.Errorf("%s: the links are not the plain ones with %q in each:\n%s", params, want, nav)
		}
		if want != "" && strings.Count(nav, want) != 7 {
			t.Errorf("%s: %d links repeat %q, want 7", params, strings.Count(nav, want), want)
		}
	}
}

// With the POST preference the small forms of the tabs and of the pages
// carry the same parameters as hidden fields, on the images page too.
func TestNavRepeatsInPostForms(t *testing.T) {
	s := newTestServer(t, nil)
	navEngines(t, s)
	post := withPrefs("v=1&method=post")
	for _, target := range []string{"/search?q=red+panda&pageno=2", "/search?q=red+panda&categories=images&pageno=2"} {
		plain := navOf(t, get(t, s.Handler(), target, post).Body.String())
		nav := navOf(t, get(t, s.Handler(), target+"&language=DE-ch&safesearch=0&engines=nosuch,Brave,bing", post).Body.String())
		fields := []string{
			`<input type="hidden" name="language" value="de-CH">`,
			`<input type="hidden" name="safesearch" value="0">`,
			`<input type="hidden" name="engines" value="bing,brave">`,
		}
		got := nav
		for _, f := range fields {
			if n := strings.Count(nav, f); n != 3 {
				t.Errorf("%s: %d forms have %s, want the 2 tabs and the pages", target, n, f)
			}
			got = strings.ReplaceAll(strings.ReplaceAll(got, "\n"+f, ""), f, "")
		}
		if got != plain {
			t.Errorf("%s: the forms are not the plain ones with the three fields:\n%s\nplain:\n%s", target, nav, plain)
		}
		if strings.Contains(nav, "href=") || strings.Contains(nav, "DE-ch") || strings.Contains(nav, "nosuch") {
			t.Errorf("%s: a link, or the text of the request, in the forms:\n%s", target, nav)
		}
	}
}
