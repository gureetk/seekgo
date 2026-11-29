// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/config"
)

func TestImgRefusesBadOrMissingSignature(t *testing.T) {
	s := newTestServer(t, func(c *config.Config) { c.Server.Secret = "server secret for the img test" })
	h := s.Handler()

	signed, err := s.img.Sign("https://example.com/cat.jpg")
	if err != nil {
		t.Fatal(err)
	}
	q, err := url.ParseQuery(strings.SplitN(signed, "?", 2)[1])
	if err != nil {
		t.Fatal(err)
	}
	u := q.Get("u")
	forged, _ := newTestServer(t, func(c *config.Config) { c.Server.Secret = "some other secret" }).img.Sign("https://example.com/cat.jpg")
	forgedSig, _ := url.ParseQuery(strings.SplitN(forged, "?", 2)[1])

	for _, c := range []struct {
		name, target string
		want         int
	}{
		{"no query", "/img", http.StatusBadRequest},
		{"no signature", "/img?u=" + u, http.StatusBadRequest},
		{"no target", "/img?s=" + q.Get("s"), http.StatusBadRequest},
		{"bad signature", "/img?u=" + u + "&s=AAAA", http.StatusForbidden},
		{"other server's signature", "/img?u=" + u + "&s=" + forgedSig.Get("s"), http.StatusForbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := get(t, h, c.target, nil)
			if w.Code != c.want {
				t.Errorf("status %d, want %d", w.Code, c.want)
			}
			if strings.Contains(w.Body.String(), "example.com") {
				t.Errorf("error body names the target: %q", w.Body.String())
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Error("error is cacheable")
			}
			checkSecurityHeaders(t, w)
		})
	}

	w := get(t, h, signed, nil)
	if w.Code == http.StatusBadRequest || w.Code == http.StatusForbidden {
		t.Errorf("a good signature was refused: %d", w.Code)
	}
}

func TestImgIsGetOnly(t *testing.T) {
	s := newTestServer(t, nil)
	signed, _ := s.img.Sign("https://example.com/cat.jpg")
	r := get(t, s.Handler(), signed, func(r *http.Request) { r.Method = http.MethodPost })
	if r.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /img: status %d", r.Code)
	}
}
