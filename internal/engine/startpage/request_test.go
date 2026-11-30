// SPDX-License-Identifier: AGPL-3.0-or-later

package startpage

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
)

func TestSearchForm(t *testing.T) {
	got, err := SearchForm(engine.Query{Text: "rust programming", SafeSearch: engine.SafeModerate}, "Ab1+/=")
	want := "query=rust+programming&cat=web&t=device&sc=Ab1%2B%2F%3D&with_date=&abd=1&abe=1&qsr=all&qadf=moderate" +
		"&language=english&lui=english&segment=startpage.udog"
	if err != nil || got != want {
		t.Errorf("page 1:\n got %s, %v\nwant %s", got, err, want)
	}
	got, _ = SearchForm(engine.Query{Text: "x", Page: 3, SafeSearch: engine.SafeStrict}, "sc")
	if want := "query=x&cat=web&t=device&sc=sc&with_date=&abd=1&abe=1&qsr=all&qadf=heavy&language=english&lui=english&segment=startpage.udog&page=3"; got != want {
		t.Errorf("page 3:\n got %s\nwant %s", got, want)
	}
	got, _ = SearchForm(engine.Query{Text: "x", Page: 1, SafeSearch: engine.SafeOff}, "sc")
	if want := "query=x&cat=web&t=device&sc=sc&with_date=&abd=1&abe=1&qsr=all&qadf=none&language=english&lui=english&segment=startpage.udog"; got != want {
		t.Errorf("safe search off:\n got %s\nwant %s", got, want)
	}
	for _, q := range []engine.Query{
		{Text: "x", Category: engine.Images},
		{Text: "x", Page: MaxPages + 1},
	} {
		if _, err := SearchForm(q, "sc"); !errors.Is(err, engine.ErrSkip) {
			t.Errorf("%+v: %v, want ErrSkip", q, err)
		}
	}
	if _, err := SearchForm(engine.Query{Text: "x", Page: MaxPages}, "sc"); err != nil {
		t.Errorf("page %d: %v", MaxPages, err)
	}
}

func TestSearchRequest(t *testing.T) {
	r, err := SearchRequest(engine.Query{Text: "x"}, "sc")
	if err != nil {
		t.Fatal(err)
	}
	if r.Method != http.MethodPost || r.URL != "https://www.startpage.com/sp/search" || !r.NoRedirects {
		t.Errorf("%s %s, no redirects %t", r.Method, r.URL, r.NoRedirects)
	}
	for k, v := range map[string]string{
		"Content-Type":   "application/x-www-form-urlencoded",
		"Origin":         "https://www.startpage.com",
		"Referer":        "https://www.startpage.com/",
		"Sec-Fetch-Site": "same-origin",
	} {
		if got := r.Header.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if r.Cookies[PreferencesCookie] != Preferences("none") {
		t.Errorf("cookies %v", r.Cookies)
	}
	// The cookie's disable_family_filter is the search's qadf word.
	for level, word := range map[int]string{engine.SafeOff: "none", engine.SafeModerate: "moderate", engine.SafeStrict: "heavy", 7: "moderate"} {
		r, err := SearchRequest(engine.Query{Text: "x", SafeSearch: level}, "sc")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(r.Body), "&qadf="+word+"&") || r.Cookies[PreferencesCookie] != Preferences(word) {
			t.Errorf("safe search %d: body %s, cookie %s", level, r.Body, r.Cookies[PreferencesCookie])
		}
	}
	h := HomeRequest()
	if h.Method != http.MethodGet || h.URL != "https://www.startpage.com/" || !h.NoRedirects || h.Header.Get("Sec-Fetch-Site") != "none" {
		t.Errorf("home: %s %s %v", h.Method, h.URL, h.Header)
	}
}

// The preferences cookie: pairs written key EEE value, joined by N1N, in
// the order the director's tool sent them, with the search's qadf word in
// disable_family_filter, as SearXNG writes it.
func TestPreferences(t *testing.T) {
	want := "date_timeEEEworldN1Ndisable_family_filterEEEheavyN1Ndisable_open_in_new_windowEEE0N1Nenable_post_methodEEE1" +
		"N1Nenable_proxy_safety_suggestEEE1N1Nenable_stay_controlEEE1N1Ninstant_answersEEE1N1Nlang_homepageEEEs/device/en/" +
		"N1Nnum_of_resultsEEE10N1NsuggestionsEEE1N1Nwt_unitEEEcelsiusN1NlanguageEEEenglishN1Nlanguage_uiEEEenglish"
	if got := Preferences("heavy"); got != want {
		t.Errorf("Preferences(heavy) =\n%s\nwant\n%s", got, want)
	}
}
