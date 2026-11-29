// SPDX-License-Identifier: AGPL-3.0-or-later

package bing

import (
	"errors"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/internal/browser"
)

func TestWebRequest(t *testing.T) {
	for _, tc := range []struct {
		q    engine.Query
		want string
	}{
		{engine.Query{Text: "rust programming", SafeSearch: engine.SafeModerate},
			"https://www.bing.com/search?q=rust+programming&adlt=moderate"},
		{engine.Query{Text: "a&b", SafeSearch: engine.SafeOff},
			"https://www.bing.com/search?q=a%26b&adlt=off"},
		{engine.Query{Text: "x", SafeSearch: engine.SafeStrict, Language: "de", Region: "DE"},
			"https://www.bing.com/search?q=x&adlt=strict&setlang=de&cc=de"},
		// No cc for us, cn and ru.
		{engine.Query{Text: "x", Language: "en", Region: "US"},
			"https://www.bing.com/search?q=x&adlt=off&setlang=en"},
		{engine.Query{Text: "x", Region: "CN"}, "https://www.bing.com/search?q=x&adlt=off"},
		{engine.Query{Text: "x", Region: "RU", SafeSearch: 7}, "https://www.bing.com/search?q=x&adlt=moderate"},
	} {
		r, err := BuildRequest(tc.q)
		if err != nil {
			t.Fatal(err)
		}
		if r.URL != tc.want {
			t.Errorf("%+v:\n got %s\nwant %s", tc.q, r.URL, tc.want)
		}
		if r.Method != "" || r.Body != nil || r.Cookies != nil || r.NoRedirects {
			t.Errorf("%+v: want a plain GET, got %+v", tc.q, r)
		}
	}

	r, _ := BuildRequest(engine.Query{Text: "x", Language: "fr", Region: "FR"})
	for k, v := range map[string]string{
		"Accept":          browser.FirefoxAccept,
		"Accept-Language": "fr-FR,fr;q=0.5",
		"Sec-Fetch-Mode":  "navigate",
		"User-Agent":      "",
	} {
		if g := r.Header.Get(k); g != v {
			t.Errorf("%s = %q, want %q", k, g, v)
		}
	}
	if Mode != "plain" || Name != "bing" {
		t.Error("mode or name")
	}
}

func TestWebPageOneOnly(t *testing.T) {
	if _, err := BuildRequest(engine.Query{Text: "x", Page: 2}); !errors.Is(err, engine.ErrSkip) {
		t.Errorf("page 2: %v", err)
	}
	if _, err := BuildRequest(engine.Query{Text: "x", Category: "video"}); !errors.Is(err, engine.ErrSkip) {
		t.Errorf("unknown category: %v", err)
	}
}

func TestImagesRequest(t *testing.T) {
	for page, want := range map[int]string{
		0: "https://www.bing.com/images/async?q=red+fox&mmasync=1&first=1&count=35",
		1: "https://www.bing.com/images/async?q=red+fox&mmasync=1&first=1&count=35",
		3: "https://www.bing.com/images/async?q=red+fox&mmasync=1&first=71&count=35",
	} {
		r, err := BuildRequest(engine.Query{Text: "red fox", Category: engine.Images, Page: page})
		if err != nil {
			t.Fatal(err)
		}
		if r.URL != want {
			t.Errorf("page %d:\n got %s\nwant %s", page, r.URL, want)
		}
	}
}
