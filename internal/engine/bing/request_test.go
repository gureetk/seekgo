// SPDX-License-Identifier: AGPL-3.0-or-later

package bing

import (
	"errors"
	"net/url"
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
	for _, tc := range []struct {
		page, safe int
		want       string
	}{
		{0, engine.SafeOff, "https://www.bing.com/images/async?q=red+fox&mmasync=1&first=1&count=35&adlt=off"},
		{1, engine.SafeModerate, "https://www.bing.com/images/async?q=red+fox&mmasync=1&first=1&count=35&adlt=moderate"},
		{3, engine.SafeStrict, "https://www.bing.com/images/async?q=red+fox&mmasync=1&first=71&count=35&adlt=strict"},
		{1, 7, "https://www.bing.com/images/async?q=red+fox&mmasync=1&first=1&count=35&adlt=moderate"},
	} {
		r, err := BuildRequest(engine.Query{Text: "red fox", Category: engine.Images, Page: tc.page, SafeSearch: tc.safe})
		if err != nil {
			t.Fatal(err)
		}
		if r.URL != tc.want {
			t.Errorf("page %d, safe %d:\n got %s\nwant %s", tc.page, tc.safe, r.URL, tc.want)
		}
	}
}

// Bing images takes adlt as Bing web does, at every safe-search level.
func TestImagesSafeSearchMatchesWeb(t *testing.T) {
	for level, want := range map[int]string{engine.SafeOff: "off", engine.SafeModerate: "moderate", engine.SafeStrict: "strict", -1: "moderate", 3: "moderate"} {
		web, err1 := BuildRequest(engine.Query{Text: "x", SafeSearch: level})
		img, err2 := BuildRequest(engine.Query{Text: "x", Category: engine.Images, SafeSearch: level})
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		for name, r := range map[string]string{"web": web.URL, "images": img.URL} {
			u, err := url.Parse(r)
			if err != nil {
				t.Fatal(err)
			}
			if got := u.Query()["adlt"]; len(got) != 1 || got[0] != want {
				t.Errorf("level %d, %s: adlt %v, want %q", level, name, got, want)
			}
		}
	}
}
