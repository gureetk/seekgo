// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/gureetk/seekgo/internal/engine"
)

// The preferences cookie holds only the values that differ from the
// defaults, as short text with a version, such as
// "v=1&theme=dark&safe=2&off=bing.mojeek&method=post&proxy=off&infobox=off".
// Nothing is kept on the server.
const (
	prefsCookie    = "seekgo_prefs"
	prefsVersion   = "v=1"
	maxPrefsCookie = 512
	prefsMaxAge    = 365 * 24 * 60 * 60 // one year, in seconds
)

// prefs are a visitor's preferences. The zero value is not the default:
// use defaultPrefs.
type prefs struct {
	// Theme is "dark" or "light", or "" to follow the system.
	Theme string
	// Safe is the default safe-search level of the visitor's searches.
	Safe int
	// Off lists the enabled engines the visitor switched off, in search
	// order.
	Off []string
	// Post makes every search form post, so the search text is in no URL.
	Post bool
	// DirectImages loads pictures from the engines' own addresses: the
	// image proxy is off for this visitor.
	DirectImages bool
	// NoInfobox switches the infobox off.
	NoInfobox bool
}

func defaultPrefs() prefs { return prefs{Safe: engine.SafeModerate} }

func (p prefs) isDefault() bool {
	return p.Theme == "" && p.Safe == engine.SafeModerate && len(p.Off) == 0 &&
		!p.Post && !p.DirectImages && !p.NoInfobox
}

// encode writes the cookie's value: the version, then each value that
// differs from the default.
func (p prefs) encode() string {
	parts := []string{prefsVersion}
	if p.Theme != "" {
		parts = append(parts, "theme="+p.Theme)
	}
	if p.Safe != engine.SafeModerate {
		parts = append(parts, "safe="+strconv.Itoa(p.Safe))
	}
	if len(p.Off) > 0 {
		parts = append(parts, "off="+strings.Join(p.Off, "."))
	}
	if p.Post {
		parts = append(parts, "method=post")
	}
	if p.DirectImages {
		parts = append(parts, "proxy=off")
	}
	if p.NoInfobox {
		parts = append(parts, "infobox=off")
	}
	return strings.Join(parts, "&")
}

// decodePrefs reads a cookie's value. Each value is checked against its
// list of allowed values, and an engine must be one of enabled; anything
// else is ignored. A value that is too long or of another version gives
// the defaults.
func decodePrefs(v string, enabled []string) prefs {
	p := defaultPrefs()
	parts := strings.Split(v, "&")
	if len(v) > maxPrefsCookie || parts[0] != prefsVersion {
		return p
	}
	for _, part := range parts[1:] {
		key, val, _ := strings.Cut(part, "=")
		switch key {
		case "theme":
			p.Theme = parseTheme(val)
		case "safe":
			p.Safe = parseSafeSearch(val, engine.SafeModerate)
		case "off":
			names := strings.Split(val, ".")
			p.Off = nil
			for _, id := range enabled {
				if slices.Contains(names, id) {
					p.Off = append(p.Off, id)
				}
			}
		case "method":
			p.Post = val == "post"
		case "proxy":
			p.DirectImages = val == "off"
		case "infobox":
			p.NoInfobox = val == "off"
		}
	}
	return p
}

// parseTheme reads a theme: dark or light, or "" (the system's) for
// anything else.
func parseTheme(v string) string {
	if v == "dark" || v == "light" {
		return v
	}
	return ""
}

// prefsFromForm reads the Preferences form. Every value is checked as in
// the cookie. A checkbox sends a hidden "off" beside its "on", so a field
// that is missing altogether keeps its default.
func prefsFromForm(f url.Values, enabled []string) prefs {
	p := defaultPrefs()
	p.Theme = parseTheme(f.Get("theme"))
	p.Safe = parseSafeSearch(f.Get("safesearch"), engine.SafeModerate)
	if f.Has("engines_listed") {
		on := f["engine"]
		for _, id := range enabled {
			if !slices.Contains(on, id) {
				p.Off = append(p.Off, id)
			}
		}
	}
	p.Post = f.Get("method") == "post"
	p.DirectImages = checkbox(f, "image_proxy") == "off"
	p.NoInfobox = checkbox(f, "infobox") == "off"
	return p
}

// checkbox returns "on" when the box was ticked, "off" when it was sent
// unticked (its hidden field alone), or "".
func checkbox(f url.Values, name string) string {
	switch v := f[name]; {
	case slices.Contains(v, "on"):
		return "on"
	case slices.Contains(v, "off"):
		return "off"
	}
	return ""
}

// prefsFor returns the visitor's preferences from the cookie, or the
// defaults.
func (s *Server) prefsFor(r *http.Request) prefs {
	c, err := r.Cookie(prefsCookie)
	if err != nil {
		return defaultPrefs()
	}
	return decodePrefs(c.Value, s.engines.order)
}

// onEngines returns the enabled engines that p leaves on, in search order,
// or nil when it switches none off. A choice that leaves no engine for a
// category is ignored for it later, by chooseEngines.
func (s *Server) onEngines(p prefs) []string {
	if len(p.Off) == 0 {
		return nil
	}
	var on []string
	for _, id := range s.engines.order {
		if !slices.Contains(p.Off, id) {
			on = append(on, id)
		}
	}
	return on
}

// setPrefsCookie saves p, or deletes the cookie when every value is at its
// default.
func (s *Server) setPrefsCookie(w http.ResponseWriter, r *http.Request, p prefs) {
	c := &http.Cookie{
		Name:     prefsCookie,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   strings.HasPrefix(s.baseURL(r), "https://"),
	}
	if v := p.encode(); !p.isDefault() && len(v) <= maxPrefsCookie {
		c.Value, c.MaxAge = v, prefsMaxAge
	} else {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

// chrome is what every page's frame takes from the visitor's preferences.
type chrome struct {
	// Theme is "dark" or "light" for the data-theme attribute, or "" to
	// follow the system.
	Theme string
	// Post makes every search form post.
	Post bool
}

func (p prefs) chrome() chrome { return chrome{Theme: p.Theme, Post: p.Post} }

// chromeFor returns the frame for the visitor's preferences.
func (s *Server) chromeFor(r *http.Request) chrome { return s.prefsFor(r).chrome() }

// headData is what the "head" template takes.
type headData struct {
	Title string
	Theme string
	// Referrer is the page's Referrer-Policy, for its meta.
	Referrer string
}

// barData is what the "bar" templates take.
type barData struct {
	Query string
	Post  bool
}

// navData is what the "tabs" and "pager" templates take.
type navData struct {
	Query  string
	Images bool
	Pages  pager
	Post   bool
	// Repeat are the search's other parameters that each link and each
	// small form carries on, beside q, categories and pageno.
	Repeat []navParam
}

// navParam is one parameter of navData.Repeat: a name of the server's own
// and a value that the server has checked.
type navParam struct{ Name, Value string }

// frameFuncs are the template functions that build those.
var frameFuncs = map[string]any{
	"head": func(title string, c chrome) headData {
		return headData{Title: title, Theme: c.Theme, Referrer: ReferrerPolicy}
	},
	// formhead is head for the two pages that hold a checked form.
	"formhead": func(title string, c chrome) headData {
		return headData{Title: title, Theme: c.Theme, Referrer: ReferrerPolicyForms}
	},
	"bar": func(query string, c chrome) barData { return barData{Query: query, Post: c.Post} },
	"nav": func(query string, images bool, p pager, c chrome, repeat []navParam) navData {
		return navData{Query: query, Images: images, Pages: p, Post: c.Post, Repeat: repeat}
	},
}
