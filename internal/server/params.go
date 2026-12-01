// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gureetk/seekgo/internal/engine"
)

// /search takes SearXNG's parameter names, by GET and by POST, for the page
// and for JSON: q, categories, pageno, language, safesearch, engines and
// format. Every other parameter is ignored, and so is a value that is not
// on its list of allowed values: the search goes on with the default.

// searchOptions are a search's settings beyond the query.
type searchOptions struct {
	// only lists the engines that the engines parameter chose, in search
	// order, or is nil for every enabled engine. A choice that leaves no
	// engine for the query's category is ignored for that category.
	only []string
	// directImages gives image results their own thumbnail addresses, and
	// the infobox its picture's, unsigned: the visitor switched the image
	// proxy off.
	directImages bool
	// noInfobox draws no box and sends nothing to Wikipedia.
	noInfobox bool
}

// parseCategories reads SearXNG's categories parameter, a comma-separated
// list: the first of general and images in it counts, and anything else
// is ignored. Without either the search is a web search.
func parseCategories(v string) engine.Category {
	for _, c := range strings.Split(v, ",") {
		switch strings.ToLower(strings.TrimSpace(c)) {
		case "general":
			return engine.Web
		case "images":
			return engine.Images
		}
	}
	return engine.Web
}

// languageRE is a language of 2 or 3 letters with an optional two-letter
// region, such as de or en-GB.
var languageRE = regexp.MustCompile(`^([A-Za-z]{2,3})(?:-([A-Za-z]{2}))?$`)

// parseLanguage reads the language parameter into a lower-case language
// and an upper-case region. all, auto, an empty value and anything that is
// not a language give neither, which leaves each engine at its default.
func parseLanguage(v string) (lang, region string) {
	v = strings.TrimSpace(v)
	if strings.EqualFold(v, "all") || strings.EqualFold(v, "auto") {
		return "", ""
	}
	m := languageRE.FindStringSubmatch(v)
	if m == nil {
		return "", ""
	}
	return strings.ToLower(m[1]), strings.ToUpper(m[2])
}

// parseSafeSearch reads safesearch: 0, 1 or 2. Anything else gives def.
func parseSafeSearch(v string, def int) int {
	switch strings.TrimSpace(v) {
	case "0":
		return engine.SafeOff
	case "1":
		return engine.SafeModerate
	case "2":
		return engine.SafeStrict
	}
	return def
}

// parseEngines reads the engines parameter, a comma-separated list of
// engine names. Only engines that are enabled on this server count, in
// search order. It returns nil, which asks every enabled engine, when none
// is left.
func (s *Server) parseEngines(v string) []string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	asked := map[string]bool{}
	for _, name := range strings.Split(v, ",") {
		asked[strings.ToLower(strings.TrimSpace(name))] = true
	}
	var out []string
	for _, id := range s.engines.order {
		if asked[id] {
			out = append(out, id)
		}
	}
	return out
}

// navParams returns what the tab links and the page links repeat of a
// search's parameters: language, safesearch and engines, each only when
// the request gave it and the server took it. The value is the one the
// server read, never the text of the request: a language as de or de-CH,
// a safesearch of 0, 1 or 2, and the enabled engines that were named, in
// search order. A request without them gives nil, and the links stay as
// they were.
func (s *Server) navParams(form url.Values) []navParam {
	var out []navParam
	if lang, region := parseLanguage(form.Get("language")); lang != "" {
		if region != "" {
			lang += "-" + region
		}
		out = append(out, navParam{"language", lang})
	}
	if safe := parseSafeSearch(form.Get("safesearch"), -1); safe >= 0 {
		out = append(out, navParam{"safesearch", strconv.Itoa(safe)})
	}
	if only := s.parseEngines(form.Get("engines")); only != nil {
		out = append(out, navParam{"engines", strings.Join(only, ",")})
	}
	return out
}

// chooseEngines narrows engines, the enabled engines for one category, to
// those in only. If none of them is in only, the choice is ignored and
// every one is kept.
func chooseEngines(engines []engine.Engine, only []string) []engine.Engine {
	if only == nil {
		return engines
	}
	var out []engine.Engine
	for _, e := range engines {
		if slices.Contains(only, safeInfo(e).ID) {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		return engines
	}
	return out
}

// apiKeyHash returns the SHA-256 of the configured API key, or nil when no
// key is set. Keys are compared by their hashes, in constant time, so the
// comparison tells nothing about the key's length either.
func apiKeyHash(key string) []byte {
	if key == "" {
		return nil
	}
	h := sha256.Sum256([]byte(key))
	return h[:]
}

// keyInURL reports whether the URL's query string holds an api_key. Such
// a request is refused: a key in a URL ends up in logs and browser
// history.
func keyInURL(u *url.URL) bool {
	return u.Query().Has("api_key")
}

// apiKeyOK reports whether a format=json request may go on: no key is set,
// or the request carries it as Authorization: Bearer <key>, as X-API-Key:
// <key> or as an api_key field in a POST body. The first of those that is
// present is the one compared. r.ParseForm must have run.
func (s *Server) apiKeyOK(r *http.Request) bool {
	if s.apiKey == nil {
		return true
	}
	got := presentedKey(r)
	if got == "" {
		return false
	}
	h := sha256.Sum256([]byte(got))
	return subtle.ConstantTimeCompare(h[:], s.apiKey) == 1
}

func presentedKey(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); len(auth) > len("Bearer ") && strings.EqualFold(auth[:len("Bearer ")], "Bearer ") {
		return strings.TrimSpace(auth[len("Bearer "):])
	}
	if k := strings.TrimSpace(r.Header.Get("X-API-Key")); k != "" {
		return k
	}
	return r.PostForm.Get("api_key")
}
