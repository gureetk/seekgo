// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/gureetk/seekgo/internal/engine"
)

// prefsView is what preferences.html renders.
type prefsView struct {
	Chrome  chrome
	Engines []prefsEngine
	// Theme is system, dark or light.
	Theme   string
	Safe    int
	Post    bool
	Proxy   bool
	Infobox bool
}

// prefsEngine is one row of the engines table. Order and weight come from
// the server's config and are shown, not edited.
type prefsEngine struct {
	ID, Name string
	// Kinds names the kinds of search the engine serves, such as "web,
	// images".
	Kinds  string
	Order  int
	Weight string
	On     bool
}

// handlePreferences shows the Preferences page with the visitor's
// current values.
func (s *Server) handlePreferences(w http.ResponseWriter, r *http.Request) {
	p := s.prefsFor(r)
	v := prefsView{
		Chrome:  p.chrome(),
		Theme:   p.Theme,
		Safe:    p.Safe,
		Post:    p.Post,
		Proxy:   !p.DirectImages,
		Infobox: !p.NoInfobox,
	}
	if v.Theme == "" {
		v.Theme = "system"
	}
	for i, id := range s.engines.order {
		v.Engines = append(v.Engines, prefsEngine{
			ID:     id,
			Name:   s.engineName(id),
			Kinds:  s.engineKinds(id),
			Order:  i + 1,
			Weight: formatWeight(s.cfg.Engines[id].Weight),
			On:     !slices.Contains(p.Off, id),
		})
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "preferences.html", v)
}

// handlePreferencesPost is the Preferences form: Save keeps the form's
// values in the cookie and Reset deletes it. Both go back to
// /preferences. Any other action changes nothing.
func (s *Server) handlePreferencesPost(w http.ResponseWriter, r *http.Request) {
	if !s.checkForm(w, r) {
		return
	}
	switch r.PostForm.Get("action") {
	case "save":
		s.setPrefsCookie(w, r, prefsFromForm(r.PostForm, s.engines.order))
	case "reset":
		s.setPrefsCookie(w, r, defaultPrefs())
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/preferences", http.StatusSeeOther)
}

// engineKinds names the kinds of search an engine serves, from the
// catalog.
func (s *Server) engineKinds(id string) string {
	e, ok := s.engines.registry.Get(id)
	if !ok {
		return ""
	}
	var kinds []string
	for _, c := range []engine.Category{engine.Web, engine.Images} {
		if slices.Contains(safeInfo(e).Categories, c) {
			kinds = append(kinds, s.msg("prefs.kind_"+string(c)))
		}
	}
	return strings.Join(kinds, ", ")
}

// formatWeight shows a weight with at least one decimal, such as 1.0 or
// 0.5.
func formatWeight(w float64) string {
	out := strconv.FormatFloat(w, 'f', -1, 64)
	if !strings.Contains(out, ".") {
		out += ".0"
	}
	return out
}
