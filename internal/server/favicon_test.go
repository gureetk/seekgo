// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/web"
)

// The SHA-256 of the three icon files, as the logo's author made them.
// They are committed byte for byte, so a changed file must change here too.
const (
	faviconICOSum  = "deea995a085afebf6b0279fa4fa7602a18d839e669d8cb84871bfc8f71b2f636"
	faviconSVGSum  = "d984606fe75c551a37dbffaa5a9e6eec5660d33094998248d6e521b444050883"
	appleTouchSum  = "fb0f152d07f6c63ad1a302e2897ab25fe5eb3428d299768753269e8c19012665"
	faviconCSPWant = "default-src 'none'; img-src 'self'; style-src 'self'; " +
		"form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
)

// Each page's head holds the three icon lines, once each and in this order,
// after the style sheet.
func TestEveryPageHeadHasTheIcons(t *testing.T) {
	s := newTestServer(t, nil)
	useHealth(s, &testClock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)})
	useEngines(t, s, &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")},
		&imageEngine{id: "brave", name: "Brave"})
	h := s.Handler()
	lines := []string{
		`<link rel="stylesheet" href="/static/style.css">`,
		`<link rel="icon" href="/favicon.ico" sizes="32x32">`,
		`<link rel="icon" href="/static/favicon.svg" type="image/svg+xml">`,
		`<link rel="apple-touch-icon" href="/static/apple-touch-icon.png">`,
	}
	for _, tc := range []struct{ name, target string }{
		{"home", "/"},
		{"results", "/search?q=rust"},
		{"images", "/search?q=rust&categories=images"},
		{"preferences", "/preferences"},
		{"engines", "/engines"},
		{"error page", "/search?q=" + strings.Repeat("a", 501)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := get(t, h, tc.target, nil)
			if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
				t.Fatalf("%s: Content-Type %q, status %d", tc.target, w.Header().Get("Content-Type"), w.Code)
			}
			body := w.Body.String()
			head, _, ok := strings.Cut(body, "</head>")
			if !ok {
				t.Fatal("no </head>")
			}
			at := -1
			for _, line := range lines {
				if n := strings.Count(head, line); n != 1 {
					t.Fatalf("head holds %q %d times, want once", line, n)
				}
				i := strings.Index(head, line)
				if i <= at {
					t.Errorf("%q is out of order", line)
				}
				at = i
			}
			checkNoScriptOrInlineStyle(t, body)
		})
	}
}

var reOwnHead = regexp.MustCompile(`(?i)<head[\s>]`)

// Every page template takes the shared head. A page with a head of its own
// would have no icon.
func TestEveryPageTemplateTakesTheSharedHead(t *testing.T) {
	entries, err := fs.ReadDir(web.FS, "templates")
	if err != nil {
		t.Fatal(err)
	}
	pages := 0
	for _, e := range entries {
		if e.Name() == "layout.html" {
			continue
		}
		b, err := fs.ReadFile(web.FS, "templates/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		pages++
		if !strings.Contains(string(b), `{{template "head" `) {
			t.Errorf("%s does not take the shared head", e.Name())
		}
		if reOwnHead.MatchString(string(b)) {
			t.Errorf("%s has a head of its own", e.Name())
		}
	}
	if pages < 6 {
		t.Errorf("found %d page templates, want at least 6", pages)
	}
}

// Each of the four icon addresses answers 200 with its own type, the cache
// header of /static/ and the committed bytes, and keeps the plan's headers.
func TestIconAddresses(t *testing.T) {
	if ContentSecurityPolicy != faviconCSPWant {
		t.Fatalf("ContentSecurityPolicy = %q, want the plan's %q", ContentSecurityPolicy, faviconCSPWant)
	}
	h := newTestServer(t, nil).Handler()
	for _, tc := range []struct{ target, typ, sum string }{
		{"/favicon.ico", "image/x-icon", faviconICOSum},
		{"/static/favicon.ico", "image/x-icon", faviconICOSum},
		{"/static/favicon.svg", "image/svg+xml", faviconSVGSum},
		{"/static/apple-touch-icon.png", "image/png", appleTouchSum},
	} {
		t.Run(tc.target, func(t *testing.T) {
			w := get(t, h, tc.target, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("status %d", w.Code)
			}
			if got := w.Header().Get("Content-Type"); got != tc.typ {
				t.Errorf("Content-Type = %q, want %q", got, tc.typ)
			}
			if got := w.Header().Get("Cache-Control"); got != "public, max-age=3600" {
				t.Errorf("Cache-Control = %q", got)
			}
			sum := sha256.Sum256(w.Body.Bytes())
			if got := hex.EncodeToString(sum[:]); got != tc.sum {
				t.Errorf("body SHA-256 = %s, want %s", got, tc.sum)
			}
			if got := w.Header().Get("Content-Length"); got != "" && got != strconv.Itoa(w.Body.Len()) {
				t.Errorf("Content-Length = %q for a body of %d bytes", got, w.Body.Len())
			}
			checkSecurityHeaders(t, w)
		})
	}
}

// /favicon.ico answers GET and HEAD, and nothing else.
func TestFaviconMethods(t *testing.T) {
	h := newTestServer(t, nil).Handler()
	head := httptest.NewRecorder()
	h.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/favicon.ico", nil))
	if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Type") != "image/x-icon" {
		t.Errorf("HEAD: status %d, %d body bytes, type %q", head.Code, head.Body.Len(), head.Header().Get("Content-Type"))
	}
	post := httptest.NewRecorder()
	h.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/favicon.ico", nil))
	if post.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: status %d, want 405", post.Code)
	}
}

// The OpenSearch description names the icon, with the full address.
func TestOpenSearchNamesTheIcon(t *testing.T) {
	w := get(t, newTestServer(t, nil).Handler(), "http://seek.example:8087/opensearch.xml", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	const want = `<Image height="16" width="16" type="image/x-icon">http://seek.example:8087/favicon.ico</Image>`
	if !strings.Contains(w.Body.String(), want) {
		t.Errorf("description lacks %s:\n%s", want, w.Body.String())
	}
	var doc openSearchDescription
	if err := xml.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Image.Height != 16 || doc.Image.Width != 16 || doc.Image.Type != "image/x-icon" ||
		doc.Image.URL != "http://seek.example:8087/favicon.ico" {
		t.Errorf("Image = %+v", doc.Image)
	}
	if len(doc.URLs) != 2 {
		t.Errorf("%d Url elements, want 2", len(doc.URLs))
	}
}

// Behind a trusted proxy the icon's address follows the forwarded base, as
// the search template does, and an untrusted peer cannot change it.
func TestOpenSearchIconForwarded(t *testing.T) {
	fwd := func(r *http.Request) {
		r.RemoteAddr = "10.0.0.5:4000"
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-Host", "search.example")
	}
	for _, tc := range []struct {
		name    string
		trusted []string
		want    string
	}{
		{"untrusted peer is ignored", nil, "http://example.com/favicon.ico"},
		{"trusted peer is used", []string{"10.0.0.0/8"}, "https://search.example/favicon.ico"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t, func(c *config.Config) { c.Server.TrustedProxies = tc.trusted })
			w := get(t, s.Handler(), "/opensearch.xml", fwd)
			var doc openSearchDescription
			if err := xml.Unmarshal(w.Body.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
			if doc.Image.URL != tc.want {
				t.Errorf("Image address = %q, want %q", doc.Image.URL, tc.want)
			}
		})
	}
}
