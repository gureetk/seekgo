// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/config"
)

func init() {
	// Keep tests away from a real /etc/seekgo/config.toml.
	config.DefaultPath = filepath.Join(os.TempDir(), "seekgo-test-no-such-config.toml")
}

func noEnv(string) string { return "" }

// syncBuffer is a bytes.Buffer safe for the logger's writes and the test's reads.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func runArgs(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(context.Background(), args, &out, &errb, noEnv)
	return code, out.String(), errb.String()
}

func TestHealthURL(t *testing.T) {
	for in, want := range map[string]string{
		"127.0.0.1:8087":  "http://127.0.0.1:8087/healthz",
		"0.0.0.0:8087":    "http://127.0.0.1:8087/healthz",
		":8087":           "http://127.0.0.1:8087/healthz",
		"[::]:8087":       "http://[::1]:8087/healthz",
		"10.0.0.2:9000":   "http://10.0.0.2:9000/healthz",
		"localhost:12345": "http://localhost:12345/healthz",
	} {
		got, err := healthURL(in)
		if err != nil || got != want {
			t.Errorf("healthURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestCheckHealth(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("ok\n"))
	}))
	defer ok.Close()
	if err := checkHealth(context.Background(), ok.Listener.Addr().String()); err != nil {
		t.Errorf("healthy server: %v", err)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer bad.Close()
	if err := checkHealth(context.Background(), bad.Listener.Addr().String()); err == nil {
		t.Error("503 counted as healthy")
	}

	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	if err := checkHealth(context.Background(), addr); err == nil {
		t.Error("closed port counted as healthy")
	}
}

func TestCheckConfigPrintsDefaults(t *testing.T) {
	code, out, errs := runArgs(t, "-check-config")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	for _, want := range []string{"config file: none", `listen = "127.0.0.1:8087"`, "[engines.brave]"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// The client and http3 keys were removed in M19.
	for _, not := range []string{"client =", "http3 ="} {
		if strings.Contains(out, not) {
			t.Errorf("output has %q:\n%s", not, out)
		}
	}
}

// M19: a config that still holds a removed key fails -check-config with
// the same message as a start, which says that the line can be deleted.
func TestCheckConfigRefusesRemovedKeys(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.toml")
	os.WriteFile(p, []byte("[outbound]\nclient = \"plain\"\n\n[engines.brave]\nclient = \"\"\nhttp3 = false\n"), 0o600)
	code, out, errs := runArgs(t, "-config", p, "-check-config")
	if code != 1 || out != "" {
		t.Errorf("exit %d, stdout %q", code, out)
	}
	for _, want := range []string{
		"unknown key(s): outbound.client, engines.brave.client, engines.brave.http3",
		"the client and http3 settings were removed", "can be deleted",
	} {
		if !strings.Contains(errs, want) {
			t.Errorf("stderr lacks %q: %q", want, errs)
		}
	}
}

func TestCheckConfigWithListenFlag(t *testing.T) {
	code, out, _ := runArgs(t, "-listen", "0.0.0.0:9999", "-check-config")
	if code != 0 || !strings.Contains(out, `listen = "0.0.0.0:9999"`) {
		t.Errorf("exit %d, output:\n%s", code, out)
	}
}

func TestBadConfigFails(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.toml")
	os.WriteFile(p, []byte("[server]\nlisen = \"x\"\n"), 0o600)
	code, _, errs := runArgs(t, "-config", p, "-check-config")
	if code != 1 || !strings.Contains(errs, "unknown key") {
		t.Errorf("exit %d, stderr %q", code, errs)
	}
}

func TestCheckConfigKeyAndSecret(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.toml")
	if err := os.WriteFile(good, []byte("[server]\nsecret = \"secret-0123456789abcdef\"\n[api]\nenabled = true\nkey = \"key-0123456789abcdef\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runArgs(t, "-config", good, "-check-config")
	if code != 0 || strings.Contains(out, "0123456789abcdef") || strings.Count(out, "<redacted>") != 2 {
		t.Errorf("exit %d:\n%s", code, out)
	}
	short := filepath.Join(dir, "short.toml")
	if err := os.WriteFile(short, []byte("[server]\nsecret = \"tooshort\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errs := runArgs(t, "-config", short, "-check-config")
	if code != 1 || !strings.Contains(errs, "server.secret") || strings.Contains(errs, "tooshort") {
		t.Errorf("short secret: exit %d: %s", code, errs)
	}
}

func TestBadFlags(t *testing.T) {
	if code, _, _ := runArgs(t, "-nope"); code != 2 {
		t.Errorf("unknown flag: exit %d, want 2", code)
	}
	if code, _, _ := runArgs(t, "extra"); code != 2 {
		t.Errorf("extra argument: exit %d, want 2", code)
	}
	if code, _, _ := runArgs(t, "-listen", "bad", "-check-config"); code != 1 {
		t.Errorf("bad -listen: exit %d, want 1", code)
	}
}

func TestVersion(t *testing.T) {
	code, out, _ := runArgs(t, "-version")
	if code != 0 || !strings.HasPrefix(out, "seekgo ") {
		t.Errorf("exit %d, output %q", code, out)
	}
}

// TestRunServesAndStops starts the real server, probes it with
// -healthcheck, then cancels it like SIGTERM would.
func TestRunServesAndStops(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	// Serving starts the engines' background work (Mojeek's handshake).
	// A proxy on a closed local port keeps it off the internet.
	pl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxy := "http://" + pl.Addr().String()
	pl.Close()

	ctx, cancel := context.WithCancel(context.Background())
	var logs syncBuffer
	done := make(chan int, 1)
	cacheDir := t.TempDir() // never the host's /var/cache/seekgo
	env := func(k string) string {
		switch k {
		case "SEEKGO_IMGPROXY_CACHE_DIR":
			return cacheDir
		case "SEEKGO_OUTBOUND_PROXY":
			return proxy
		}
		return ""
	}
	go func() { done <- run(ctx, []string{"-listen", addr}, &bytes.Buffer{}, &logs, env) }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		code, _, _ := runArgs(t, "-listen", addr, "-healthcheck")
		if code == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server never became healthy; logs:\n%s", logs.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit %d; logs:\n%s", code, logs.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not return after cancel")
	}
	l := logs.String()
	for _, want := range []string{"seekgo started", "listen=" + addr, `config="none (built-in defaults)"`, "stopped"} {
		if !strings.Contains(l, want) {
			t.Errorf("logs lack %q:\n%s", want, l)
		}
	}
}
