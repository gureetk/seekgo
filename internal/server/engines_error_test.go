// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/netx"
)

// panicEngine panics in every search.
type panicEngine struct{ staticEngine }

func (e *panicEngine) Search(context.Context, netx.Client, engine.Query) ([]engine.Result, error) {
	panic("boom in the parser")
}

// server-1: of an engine's last error /engines shows the outcome, the HTTP
// status when there is one, and the time. The page is open to every
// visitor, and the error's own text can hold the server's address and
// port, the host of outbound.proxy or, after a panic, the whole stack.
// That text is in the log at warn level, and nowhere on the page.
func TestEnginesPageShowsNoErrorText(t *testing.T) {
	var logs bytes.Buffer
	cfg := config.Defaults()
	cfg.Imgproxy.CacheDir = t.TempDir()
	cfg.Limits = config.LimitsConfig{Search: "off", Images: "off"}
	s, err := New(cfg, slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})), "test")
	if err != nil {
		t.Fatal(err)
	}
	useHealth(s, &testClock{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)})
	useEngines(t, s,
		&staticEngine{id: "reset", name: "Reset", err: &url.Error{Op: "Get", URL: "https://e.example/search?q=red+panda",
			Err: errors.New("read tcp 10.1.2.3:48572->203.0.113.9:443: read: connection reset by peer")}},
		&staticEngine{id: "proxy", name: "Proxy", err: errors.New("proxyconnect tcp: dial tcp 10.9.8.7:3128: connect: connection refused")},
		&staticEngine{id: "down", name: "Down", err: &engine.StatusError{Engine: "down", StatusCode: http.StatusServiceUnavailable}},
		&staticEngine{id: "limited", name: "Limited", err: engine.ErrRateLimited},
		&panicEngine{staticEngine{id: "crash", name: "Crash"}},
		&staticEngine{id: "fine", name: "Fine", results: results("https://a.example/")},
	)
	if w := get(t, s.Handler(), "/search?q=red+panda", nil); w.Code != http.StatusOK {
		t.Fatalf("search: %d", w.Code)
	}

	w := get(t, s.Handler(), "/engines", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	body := w.Body.String()
	const at = " (2026-11-30 12:00:00 UTC)</dd>"
	for id, want := range map[string]string{
		"reset":   "error" + at,
		"proxy":   "error" + at,
		"down":    "HTTP error, status 503" + at,
		"limited": "rate limited" + at,
		"crash":   "error" + at,
		"fine":    "none</dd>",
	} {
		if sec := engineSection(t, body, id); !strings.Contains(sec, "<dt>last error</dt><dd>"+want) {
			t.Errorf("%s: the last error is not %q:\n%s", id, want, sec)
		}
	}
	for _, text := range []string{
		"10.1.2.3", "48572", "203.0.113.9", "10.9.8.7", "3128", "read tcp", "proxyconnect", "connection re",
		"[url]", "Service Unavailable", "boom", "goroutine", ".go:", "panic", "red panda", "red+panda",
	} {
		if strings.Contains(body, text) {
			t.Errorf("/engines shows %q", text)
		}
	}

	// The log has each error's full text at warn level, with the stack of
	// the panic, and without the search text.
	log := logs.String()
	line := func(id string) string {
		for _, l := range strings.Split(log, "\n") {
			if strings.Contains(l, "level=WARN") && strings.Contains(l, "msg=engine ") && strings.Contains(l, "engine="+id+" ") {
				return l
			}
		}
		t.Errorf("no warning for %s in the log:\n%s", id, log)
		return ""
	}
	for id, wants := range map[string][]string{
		"reset":   {"outcome=error", `Get \"[url]\": read tcp 10.1.2.3:48572->203.0.113.9:443: read: connection reset by peer`},
		"proxy":   {"outcome=error", "proxyconnect tcp: dial tcp 10.9.8.7:3128: connect: connection refused"},
		"down":    {`outcome="HTTP error"`, "HTTP 503 Service Unavailable"},
		"limited": {`outcome="rate limited"`},
		"crash":   {"outcome=error", "panic: boom in the parser", "goroutine ", "engines_error_test.go:"},
	} {
		l := line(id)
		for _, want := range wants {
			if !strings.Contains(l, want) {
				t.Errorf("the warning for %s lacks %q:\n%s", id, want, l)
			}
		}
	}
	if strings.Contains(log, "red panda") || strings.Contains(log, "red+panda") {
		t.Errorf("the log holds the search text:\n%s", log)
	}

	// The health status itself keeps nothing but the outcome, the HTTP
	// status and the time, so no other page can show the text later.
	if st := s.health.Status("reset"); st.LastError != engine.Failed || st.LastStatusCode != 0 || st.LastErrorAt.IsZero() {
		t.Errorf("reset: %+v", st)
	}
	if st := s.health.Status("down"); st.LastError != engine.HTTPError || st.LastStatusCode != http.StatusServiceUnavailable {
		t.Errorf("down: %+v", st)
	}
}
