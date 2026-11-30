// SPDX-License-Identifier: AGPL-3.0-or-later

package mojeek

import (
	"errors"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
)

func TestSearchRequest(t *testing.T) {
	for _, tc := range []struct {
		q    engine.Query
		want string
	}{
		{engine.Query{Text: "rust programming"}, "https://www.mojeek.com/search?q=rust+programming&safe=0"},
		{engine.Query{Text: "x", SafeSearch: engine.SafeModerate}, "https://www.mojeek.com/search?q=x&safe=1"},
		{engine.Query{Text: "x", SafeSearch: engine.SafeStrict, Page: 2}, "https://www.mojeek.com/search?q=x&safe=1&s=11"},
		{engine.Query{Text: "x", Page: 3}, "https://www.mojeek.com/search?q=x&safe=0&s=21"},
		{engine.Query{Text: "x", Page: 10}, "https://www.mojeek.com/search?q=x&safe=0&s=91"},
	} {
		r, err := BuildRequest(tc.q)
		if err != nil {
			t.Fatal(err)
		}
		if r.URL != tc.want {
			t.Errorf("%+v:\n got %s\nwant %s", tc.q, r.URL, tc.want)
		}
		if _, ok := r.Cookies[TokenCookie]; ok {
			t.Error("the builder must leave the token to the caller")
		}
	}
	r, _ := BuildRequest(engine.Query{Text: "x"})
	if len(r.Cookies) != 1 || r.Cookies["lb"] != "en" {
		t.Errorf("default cookies %v", r.Cookies)
	}
	r, _ = BuildRequest(engine.Query{Text: "x", Language: "de", Region: "DE"})
	if r.Cookies["lb"] != "de" || r.Cookies["arc"] != "de" {
		t.Errorf("cookies %v", r.Cookies)
	}
	for name, q := range map[string]engine.Query{"page 11": {Text: "x", Page: 11}, "images": {Text: "x", Category: engine.Images}} {
		if _, err := BuildRequest(q); !errors.Is(err, engine.ErrSkip) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestHandshakeRequests(t *testing.T) {
	if r := ChallengeRequest(); r.URL != "https://www.mojeek.com/captcha/challenge" || r.Method != "" {
		t.Errorf("challenge: %s %s", r.Method, r.URL)
	}
	if r := PreferencesRequest(); r.URL != "https://www.mojeek.com/preferences" {
		t.Errorf("preferences: %s", r.URL)
	}
}
