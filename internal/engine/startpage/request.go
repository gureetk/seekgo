// SPDX-License-Identifier: AGPL-3.0-or-later

package startpage

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/internal/browser"
	"github.com/gureetk/seekgo/internal/netx"
)

// The requests, as the director's capture tool sent them from the user's
// network (M15 brief): the home page for the sc code, then the search as a
// form POST. Startpage's results come from Google's index.

// Name is the engine's config name.
const Name = "startpage"

// Mode is the client mode Startpage uses: two runs of the director's tool
// showed that Go's plain client gets results.
const Mode = netx.ModePlain

// MaxPages is the last page Startpage is asked for.
const MaxPages = 10

const (
	// Base is Startpage's address.
	Base       = "https://www.startpage.com"
	searchPath = "/sp/search"
	// captchaPath is where Startpage sends a client it wants a human for.
	captchaPath = "/sp/captcha"
)

// Preferences returns the value of the preferences cookie for a search
// whose safe-search word (qadf) is qadf: pairs written key + EEE + value,
// joined by N1N, in the order the director's tool sent them. As in
// SearXNG's searx/engines/startpage.py (request), disable_family_filter
// holds the same word as qadf: none, moderate or heavy.
func Preferences(qadf string) string {
	return joinPreferences(
		"date_time", "world",
		"disable_family_filter", qadf,
		"disable_open_in_new_window", "0",
		"enable_post_method", "1",
		"enable_proxy_safety_suggest", "1",
		"enable_stay_control", "1",
		"instant_answers", "1",
		"lang_homepage", "s/device/en/",
		"num_of_results", "10",
		"suggestions", "1",
		"wt_unit", "celsius",
		"language", "english",
		"language_ui", "english",
	)
}

func joinPreferences(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, pairs[i]+"EEE"+pairs[i+1])
	}
	return strings.Join(parts, "N1N")
}

// PreferencesCookie is the name of the preferences cookie.
const PreferencesCookie = "preferences"

// safeSearch is the qadf word for each safe-search level, as in SearXNG's
// searx/engines/startpage.py (safesearch_dict).
var safeSearch = map[int]string{
	engine.SafeOff:      "none",
	engine.SafeModerate: "moderate",
	engine.SafeStrict:   "heavy",
}

// qadf returns q's safe-search word. An unknown level counts as moderate.
func qadf(q engine.Query) string {
	if w, ok := safeSearch[q.SafeSearch]; ok {
		return w
	}
	return safeSearch[engine.SafeModerate]
}

// navigation returns the headers of a page that Firefox opens from another
// Startpage page.
func navigation() http.Header {
	h := browser.FirefoxNavigation(browser.AcceptLanguage("", ""))
	h.Set("Sec-Fetch-Site", "same-origin")
	h.Set("Referer", Base+"/")
	return h
}

// HomeRequest returns the request for the home page, whose search form
// holds the sc code. Like every request of the engine, it does not follow
// redirects.
func HomeRequest() *netx.Request {
	return &netx.Request{
		Method:      http.MethodGet,
		URL:         Base + "/",
		Header:      browser.FirefoxNavigation(browser.AcceptLanguage("", "")),
		NoRedirects: true,
	}
}

// SearchForm returns the form of a web search for q with the sc code, in
// the order the director's tool sent it. Images and pages past MaxPages
// give engine.ErrSkip.
func SearchForm(q engine.Query, sc string) (string, error) {
	if q.Category != "" && q.Category != engine.Web {
		return "", engine.ErrSkip
	}
	page := q.PageNumber()
	if page > MaxPages {
		return "", engine.ErrSkip
	}
	pairs := []string{
		"query", q.Text,
		"cat", "web",
		"t", "device",
		"sc", sc,
		"with_date", "",
		"abd", "1",
		"abe", "1",
		"qsr", "all",
		"qadf", qadf(q),
		"language", "english",
		"lui", "english",
		"segment", "startpage.udog",
	}
	if page > 1 {
		pairs = append(pairs, "page", strconv.Itoa(page))
	}
	return browser.Query(pairs...), nil
}

// SearchRequest returns the POST of a web search for q with the sc code. It
// carries the preferences cookie for q's safe-search word; the handshake's
// cookies are added to it.
func SearchRequest(q engine.Query, sc string) (*netx.Request, error) {
	form, err := SearchForm(q, sc)
	if err != nil {
		return nil, err
	}
	h := navigation()
	h.Set("Content-Type", "application/x-www-form-urlencoded")
	h.Set("Origin", Base)
	return &netx.Request{
		Method:      http.MethodPost,
		URL:         Base + searchPath,
		Header:      h,
		Cookies:     map[string]string{PreferencesCookie: Preferences(qadf(q))},
		Body:        []byte(form),
		NoRedirects: true,
	}, nil
}

// followRequest returns the GET of a redirect target on Startpage, with
// the cookies of the request that was redirected.
func followRequest(url string, cookies map[string]string) *netx.Request {
	return &netx.Request{
		Method:      http.MethodGet,
		URL:         url,
		Header:      navigation(),
		Cookies:     cookies,
		NoRedirects: true,
	}
}
