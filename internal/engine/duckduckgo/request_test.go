// SPDX-License-Identifier: AGPL-3.0-or-later

package duckduckgo

import (
	"errors"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
)

func TestRequest(t *testing.T) {
	r, err := BuildRequest(engine.Query{Text: "rust programming"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Method != "POST" || r.URL != "https://html.duckduckgo.com/html/" || !r.NoRedirects {
		t.Errorf("got %s %s, NoRedirects %v", r.Method, r.URL, r.NoRedirects)
	}
	if got, want := string(r.Body), "q=rust+programming&b=&kl=wt-wt"; got != want {
		t.Errorf("form %q, want %q", got, want)
	}
	for k, v := range map[string]string{
		"Referer":         "https://html.duckduckgo.com/",
		"Sec-Fetch-Dest":  "document",
		"Sec-Fetch-Mode":  "navigate",
		"Sec-Fetch-Site":  "same-origin",
		"Sec-Fetch-User":  "?1",
		"Content-Type":    "application/x-www-form-urlencoded",
		"Accept-Language": "en-US,en;q=0.5",
	} {
		if g := r.Header.Get(k); g != v {
			t.Errorf("%s = %q, want %q", k, g, v)
		}
	}
	if r.Cookies != nil {
		t.Errorf("no region: cookies %v", r.Cookies)
	}
}

func TestRegion(t *testing.T) {
	r, err := BuildRequest(engine.Query{Text: "x", Language: "de", Region: "DE"})
	if err != nil {
		t.Fatal(err)
	}
	if string(r.Body) != "q=x&b=&kl=de-de" || r.Cookies["kl"] != "de-de" {
		t.Errorf("form %q, cookies %v", r.Body, r.Cookies)
	}
	if got := Region("", "GB"); got != "uk-en" {
		t.Errorf("GB: %q", got)
	}
	if got := Region("fr", ""); got != AllRegions {
		t.Errorf("no region: %q", got)
	}
}

func TestSkips(t *testing.T) {
	for name, q := range map[string]engine.Query{
		"page 2":    {Text: "x", Page: 2},
		"images":    {Text: "x", Category: engine.Images},
		"500 chars": {Text: strings.Repeat("é", 500)},
	} {
		if _, err := BuildRequest(q); !errors.Is(err, engine.ErrSkip) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := BuildRequest(engine.Query{Text: strings.Repeat("é", 499)}); err != nil {
		t.Errorf("499 chars: %v", err)
	}
}
