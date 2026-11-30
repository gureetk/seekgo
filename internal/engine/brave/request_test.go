// SPDX-License-Identifier: AGPL-3.0-or-later

package brave

import (
	"errors"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
)

func TestWebRequest(t *testing.T) {
	for page, want := range map[int]string{
		1: "https://search.brave.com/search?q=rust+programming&source=web",
		2: "https://search.brave.com/search?q=rust+programming&source=web&offset=1",
		9: "https://search.brave.com/search?q=rust+programming&source=web&offset=8",
	} {
		r, err := BuildRequest(engine.Query{Text: "rust programming", Page: page})
		if err != nil {
			t.Fatal(err)
		}
		if r.URL != want || r.Method != "" {
			t.Errorf("page %d:\n got %s %s\nwant %s", page, r.Method, r.URL, want)
		}
	}
	if _, err := BuildRequest(engine.Query{Text: "x", Page: 10}); !errors.Is(err, engine.ErrSkip) {
		t.Errorf("page 10: %v", err)
	}
	if Mode != "plain" || HTTP3 {
		t.Error("Brave uses the plain client without HTTP/3")
	}
}

func TestImagesRequest(t *testing.T) {
	r, err := BuildRequest(engine.Query{Text: "red fox", Category: engine.Images})
	if err != nil {
		t.Fatal(err)
	}
	if r.URL != "https://search.brave.com/images?q=red+fox&source=web" {
		t.Errorf("got %s", r.URL)
	}
	if r.Cookies["useLocation"] != "0" {
		t.Error("images lack the cookies")
	}
	if _, err := BuildRequest(engine.Query{Text: "x", Category: engine.Images, Page: 2}); !errors.Is(err, engine.ErrSkip) {
		t.Errorf("images page 2: %v", err)
	}
}

func TestCookies(t *testing.T) {
	for _, tc := range []struct {
		q    engine.Query
		want map[string]string
	}{
		{engine.Query{}, map[string]string{"safesearch": "off", "useLocation": "0", "summarizer": "0", "country": "all", "ui_lang": "en-us"}},
		{engine.Query{SafeSearch: engine.SafeStrict, Language: "en", Region: "GB"},
			map[string]string{"safesearch": "strict", "useLocation": "0", "summarizer": "0", "country": "gb", "ui_lang": "en-gb"}},
		{engine.Query{SafeSearch: engine.SafeModerate, Language: "de"},
			map[string]string{"safesearch": "moderate", "useLocation": "0", "summarizer": "0", "country": "all", "ui_lang": "de-de"}},
	} {
		got := Cookies(tc.q)
		if len(got) != len(tc.want) {
			t.Errorf("%+v: %v", tc.q, got)
		}
		for k, v := range tc.want {
			if got[k] != v {
				t.Errorf("%+v: %s = %q, want %q", tc.q, k, got[k], v)
			}
		}
	}
	r, _ := BuildRequest(engine.Query{Text: "x", Language: "fr", Region: "FR"})
	if g := r.Header.Get("Accept-Language"); g != "fr-FR,fr;q=0.9" {
		t.Errorf("Accept-Language %q", g)
	}
}
