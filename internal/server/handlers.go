// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"bytes"
	"encoding/xml"
	"net/http"
	"strings"
)

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte("ok\n"))
}

// homeView is what home.html renders.
type homeView struct{ Chrome chrome }

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "home.html", homeView{Chrome: s.chromeFor(r)})
}

// render executes a template into a buffer first, so a template error
// gives a clean 500 rather than half a page.
func (s *Server) render(w http.ResponseWriter, name string, data any) {
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		s.log.Error("template", "name", name, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Referrer-Policy", referrerPolicy(name))
	_, _ = buf.WriteTo(w)
}

// staticTypes are the Content-Type of the icon files. The server names them
// itself and does not look them up from the system, because the container
// has no type table and Go's built-in one has no .ico.
var staticTypes = map[string]string{
	"favicon.ico":          "image/x-icon",
	"favicon.svg":          "image/svg+xml",
	"apple-touch-icon.png": "image/png",
}

// setStaticHeaders sets the cache header of /static/ and, for the icon
// files, their type.
func setStaticHeaders(w http.ResponseWriter, name string) {
	w.Header().Set("Cache-Control", "public, max-age=3600")
	if ct, ok := staticTypes[name]; ok {
		w.Header().Set("Content-Type", ct)
	}
}

func (s *Server) staticHandler() http.Handler {
	files := http.StripPrefix("/static/", http.FileServerFS(s.static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r) // no directory listings
			return
		}
		setStaticHeaders(w, strings.TrimPrefix(r.URL.Path, "/static/"))
		files.ServeHTTP(w, r)
	})
}

// handleFavicon serves /favicon.ico: the file of /static/favicon.ico, at the
// address that browsers ask for by themselves on an answer that has no
// head, such as the JSON answer or a picture opened on its own.
func (s *Server) handleFavicon(w http.ResponseWriter, r *http.Request) {
	setStaticHeaders(w, "favicon.ico")
	http.ServeFileFS(w, r, s.static, "favicon.ico")
}

type openSearchURL struct {
	Type     string `xml:"type,attr"`
	Method   string `xml:"method,attr,omitempty"`
	Rel      string `xml:"rel,attr,omitempty"`
	Template string `xml:"template,attr"`
}

// openSearchImage is the icon of the description: its text is the address.
type openSearchImage struct {
	Height int    `xml:"height,attr"`
	Width  int    `xml:"width,attr"`
	Type   string `xml:"type,attr"`
	URL    string `xml:",chardata"`
}

type openSearchDescription struct {
	XMLName       xml.Name        `xml:"http://a9.com/-/spec/opensearch/1.1/ OpenSearchDescription"`
	ShortName     string          `xml:"ShortName"`
	Description   string          `xml:"Description"`
	InputEncoding string          `xml:"InputEncoding"`
	Image         openSearchImage `xml:"Image"`
	URLs          []openSearchURL `xml:"Url"`
}

// handleOpenSearch serves the OpenSearch description, so browsers can add
// Seekgo as a search engine. Browsers want absolute URLs, so the base URL
// comes from the request, or from X-Forwarded-Proto and X-Forwarded-Host
// when the peer is a trusted proxy.
func (s *Server) handleOpenSearch(w http.ResponseWriter, r *http.Request) {
	base := s.baseURL(r)
	doc := openSearchDescription{
		ShortName:     "Seekgo",
		Description:   "Seekgo metasearch",
		InputEncoding: "UTF-8",
		Image:         openSearchImage{Height: 16, Width: 16, Type: "image/x-icon", URL: base + "/favicon.ico"},
		URLs: []openSearchURL{
			{Type: "text/html", Method: "get", Template: base + "/search?q={searchTerms}"},
			{Type: "application/opensearchdescription+xml", Rel: "self", Template: base + "/opensearch.xml"},
		},
	}
	out, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		s.log.Error("opensearch", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/opensearchdescription+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write([]byte(xml.Header))
	_, _ = w.Write(out)
	_, _ = w.Write([]byte("\n"))
}

func (s *Server) baseURL(r *http.Request) string {
	scheme, host := "http", r.Host
	if r.TLS != nil {
		scheme = "https"
	}
	if s.fromTrustedProxy(r) {
		if p := firstValue(r.Header.Get("X-Forwarded-Proto")); p == "http" || p == "https" {
			scheme = p
		}
		if h := firstValue(r.Header.Get("X-Forwarded-Host")); validHost(h) {
			host = h
		}
	}
	if !validHost(host) {
		host = "localhost"
	}
	return scheme + "://" + host
}

func firstValue(v string) string {
	v, _, _ = strings.Cut(v, ",")
	return strings.TrimSpace(v)
}

// validHost accepts a host name or IP literal with an optional port.
func validHost(h string) bool {
	if h == "" || len(h) > 255 {
		return false
	}
	for _, c := range h {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '.', c == '-', c == ':', c == '[', c == ']':
		default:
			return false
		}
	}
	return true
}
