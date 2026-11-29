// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"bytes"
	"log/slog"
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
	// A good signature must not reach the network from a test: sign a
	// target the guard refuses, and expect anything but 400.
	signed, _ = s.img.Sign("http://127.0.0.1/cat.jpg")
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

	if w := get(t, h, signed, nil); w.Code == http.StatusBadRequest {
		t.Errorf("a good signature was refused: %d", w.Code)
	}
}

// TestImgFetchesThroughTheGuard checks the wiring: a well-signed URL
// reaches the fetch, whose SSRF guard refuses a loopback target. Tests
// never touch the network, so the target is one the guard blocks.
func TestImgFetchesThroughTheGuard(t *testing.T) {
	var logs bytes.Buffer
	cfg := config.Defaults()
	cfg.Imgproxy.CacheDir = t.TempDir()
	cfg.Server.Secret = "server secret for the img test"
	s, err := New(cfg, slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})), "test")
	if err != nil {
		t.Fatal(err)
	}
	signed, err := s.img.Sign("http://127.0.0.1/cat.jpg")
	if err != nil {
		t.Fatal(err)
	}
	w := get(t, s.Handler(), signed, nil)
	if w.Code != http.StatusForbidden {
		t.Errorf("status %d, want 403", w.Code)
	}
	checkSecurityHeaders(t, w)
	if !strings.Contains(logs.String(), "image fetch failed") || !strings.Contains(logs.String(), "reason=blocked") {
		t.Errorf("the fetch did not run or was not refused by the guard:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), "cat.jpg") {
		t.Errorf("the log holds the image path:\n%s", logs.String())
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
