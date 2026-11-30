// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
	"github.com/gureetk/seekgo/internal/measure"
)

// The measuring run of the whole server (M14). No sandbox or CI runner
// reaches a search engine, so the engines are answered from the saved
// pages of testdata/, and everything between is the real thing:
//
//   - TestMeasure, the parent, plays the engines: one TLS server that
//     answers for all five hosts from the saved pages, gzip-compressed,
//     behind an HTTP proxy that tunnels every CONNECT to it.
//   - The child is this test binary again, in a process of its own, so that
//     its memory is the server's and little else. It builds the server with
//     server.New from a config that has every engine on and that proxy as
//     outbound.proxy, and serves on a local port. Its plain client makes
//     real TLS connections, to the fake hosts.
//   - The parent then searches over HTTP as a browser would and asks the
//     child for its figures between the phases.
//
// The run sets no memory target: it fails when a search does, not on a
// figure. Run it with -v to see the figures:
//
//	go test -count=1 -v -run '^TestMeasure$' ./internal/server
//
// Under the race detector the figures are several times the real ones, so
// the run is shorter there and says so.

// measureSearches is the mixed run's length, and measureFill how many
// image searches the last phase adds: search.cache_entries' default, which
// search.cache_mb stops the cache well short of.
const (
	measureSearches = 100
	measureFill     = 500
)

func TestMeasure(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the measuring run reads /proc")
	}
	if testing.Short() {
		t.Skip("the measuring run is skipped with -short")
	}
	fake := newFakeEngines(t)
	runs := []struct {
		name string
		env  []string
		fill bool
	}{
		{"default", nil, true},
		{"GOGC50_GOMEMLIMIT40MiB", []string{"GOGC=50", "GOMEMLIMIT=40MiB"}, false},
	}
	for _, run := range runs {
		t.Run(run.name, func(t *testing.T) {
			measureServer(t, fake, run.env, run.fill && !measure.RaceEnabled)
		})
	}
}

// measureServer is one run: a child with env, the searches, the report.
func measureServer(t *testing.T, fake *fakeEngines, env []string, fill bool) {
	env = append([]string{
		"SSL_CERT_FILE=" + fake.caFile,
		"SEEKGO_MEASURE_PROXY=" + fake.proxyURL,
		"SEEKGO_MEASURE_DIR=" + t.TempDir(),
	}, env...)
	fake.reset()
	child := measure.StartChild(t, "TestMeasureChild", "server", env...)
	var addr string
	child.Ask(t, &addr, "addr")
	base := "http://" + addr
	client := &http.Client{
		Transport: &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 8},
		Timeout:   time.Minute,
	}
	defer client.CloseIdleConnections()

	// The server asks Mojeek for its token when it starts. The first
	// sample is taken once that is over.
	select {
	case <-fake.verified():
	case <-time.After(time.Minute):
		t.Fatalf("Mojeek's handshake did not reach the fake host; child's stderr:\n%s", child.Stderr())
	}
	time.Sleep(200 * time.Millisecond)
	var samples []measure.Sample
	sample := func(cmd, label string) measure.Sample {
		var s measure.Sample
		child.Ask(t, &s, cmd, label)
		samples = append(samples, s)
		return s
	}
	sample("sample", "started, before any search")

	// One search of each kind as JSON, to see that every engine answers
	// from its saved page before anything is measured.
	web := measureCheck(t, client, base, "seekgo measure check", "", []string{"bing", "duckduckgo", "mojeek", "startpage"})
	images := measureCheck(t, client, base, "seekgo measure check", "images", []string{"bing", "brave"})

	searches := measureSearches
	if measure.RaceEnabled {
		searches = 10
	}
	start := time.Now()
	for i := 0; i < searches; i++ {
		measureSearch(t, client, base, i)
	}
	took := time.Since(start)
	sample("sample", fmt.Sprintf("after %d searches, web and images in turn", searches))

	atOnce := func(first int, imagesOnly bool) {
		var wg sync.WaitGroup
		for i := first; i < first+5; i++ {
			n := i
			if imagesOnly {
				n = 2*i + 1 // odd numbers search images
			}
			wg.Add(1)
			go func() { defer wg.Done(); measureSearch(t, client, base, n) }()
		}
		wg.Wait()
	}
	atOnce(searches, false)
	sample("sample", "after 5 at once, web and images")
	atOnce(searches+5, true)
	sample("sample", "after 5 image searches at once")
	settled := sample("settle", "the same, after a collection")

	var c measureCache
	child.Ask(t, &c, "cache")
	if c.WebResults == 0 || c.ImageResults == 0 || c.WebBytes == 0 || c.ImageBytes == 0 {
		t.Errorf("cached pages: %+v", c)
	}

	var filled measure.Sample
	var kept measureKept
	if fill {
		for i := 0; i < measureFill; i++ {
			measureSearch(t, client, base, 1_000_001+2*i) // odd: images
		}
		filled = sample("settle", fmt.Sprintf("after %d more image searches and a collection", measureFill))
		child.Ask(t, &kept, "kept")
		// The cache is bounded by size (search.cache_mb), so it holds
		// fewer pages than searches were made, and all of them of images.
		if kept.Bytes > kept.MaxBytes || kept.Bytes < kept.MaxBytes-int64(c.ImageBytes) ||
			kept.Entries != int(kept.Bytes/int64(c.ImageBytes)) || kept.Entries >= measureFill {
			t.Errorf("after the fill the cache holds %d searches of %d bytes, bound %d, with %d bytes for a page of image results",
				kept.Entries, kept.Bytes, kept.MaxBytes, c.ImageBytes)
		}
	}
	if u := fake.unexpectedRequests(); len(u) > 0 {
		t.Errorf("requests that no saved page answers: %v", u)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "the whole server on the saved pages: 5 engines, real plain client over TLS\n")
	fmt.Fprintf(&b, "%s %s/%s, GOGC=%s GOMEMLIMIT=%s", runtime.Version(), runtime.GOOS, runtime.GOARCH, envOr(env, "GOGC", "100 (default)"), envOr(env, "GOMEMLIMIT", "off (default)"))
	if measure.RaceEnabled {
		fmt.Fprintf(&b, "\nRACE DETECTOR ON: these figures are several times the real ones, and the run is cut short")
	}
	fmt.Fprintf(&b, "\n\n%s\n", measure.Table(samples))
	fmt.Fprintf(&b, "%d searches one after another took %s, %s each\n", searches, took.Round(time.Millisecond), (took / time.Duration(searches)).Round(100*time.Microsecond))
	fmt.Fprintf(&b, "one web search: %d results from %d engines, %s as HTML\n", web.results, web.engines, kb(web.pageBytes))
	fmt.Fprintf(&b, "one image search: %d pictures from %d engines, %s as HTML\n", images.results, images.engines, kb(images.pageBytes))
	fmt.Fprintf(&b, "one cached page of web results: %d results, %s in memory (Results.MemSize)\n", c.WebResults, kb(c.WebBytes))
	fmt.Fprintf(&b, "one cached page of image results: %d results, %s in memory (Results.MemSize)\n", c.ImageResults, kb(c.ImageBytes))
	fmt.Fprintf(&b, "cache after the searches: %d entries, %s by MemSize\n", c.Entries, measure.MB(c.Bytes))
	if fill {
		fmt.Fprintf(&b, "cache after %d more image searches: %d entries, %s by MemSize, under search.cache_mb = %d; heap alloc went from %s to %s\n",
			measureFill, kept.Entries, measure.MB(kept.Bytes), kept.MaxBytes>>20,
			measure.MB(settled.HeapAlloc), measure.MB(filled.HeapAlloc))
	}
	t.Log("\n" + b.String())
}

func kb(n int) string { return strconv.FormatFloat(float64(n)/1024, 'f', 1, 64) + " KB" }

func envOr(env []string, name, def string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return def
}

// measureQuery is the i-th search of a run: even numbers search the web,
// odd ones images, each with a text of its own so that none is answered
// from the cache.
func measureQuery(i int) string {
	v := url.Values{"q": {"seekgo measure " + strconv.Itoa(i)}}
	if i%2 == 1 {
		v.Set("categories", "images")
	}
	return "/search?" + v.Encode()
}

// measureSearch asks for the i-th search's page and checks that it shows
// results and that every engine answered.
func measureSearch(t *testing.T, client *http.Client, base string, i int) {
	body, err := measureGet(client, base+measureQuery(i))
	if err != nil {
		t.Errorf("search %d: %v", i, err)
		return
	}
	marker := `class="result"`
	if i%2 == 1 {
		marker = `class="tile"`
	}
	if !bytes.Contains(body, []byte(marker)) || bytes.Contains(body, []byte(`class="notice"`)) {
		t.Errorf("search %d: the page has no %s, or a notice about an engine", i, marker)
	}
}

func measureGet(client *http.Client, u string) ([]byte, error) {
	resp, err := client.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %.200s", resp.StatusCode, body)
	}
	return body, nil
}

type measureChecked struct{ results, engines, pageBytes int }

// measureCheck searches once as JSON until every engine of want answers,
// which Mojeek does once its token is stored, and then once for the page.
func measureCheck(t *testing.T, client *http.Client, base, text, category string, want []string) measureChecked {
	t.Helper()
	v := url.Values{"q": {text}}
	if category != "" {
		v.Set("categories", category)
	}
	page := base + "/search?" + v.Encode()
	deadline := time.Now().Add(time.Minute)
	for {
		body, err := measureGet(client, page+"&format=json")
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Results []struct {
				Engines []string `json:"engines"`
			} `json:"results"`
			Unresponsive [][2]string `json:"unresponsive_engines"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range out.Results {
			for _, id := range r.Engines {
				if !slices.Contains(got, id) {
					got = append(got, id)
				}
			}
		}
		slices.Sort(got)
		if len(out.Unresponsive) == 0 && slices.Equal(got, want) {
			html, err := measureGet(client, page)
			if err != nil {
				t.Fatal(err)
			}
			return measureChecked{results: len(out.Results), engines: len(got), pageBytes: len(html)}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s search: results from %v, want %v; unresponsive %v", category, got, want, out.Unresponsive)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// measureKept is the child's answer to "kept": what the search cache
// holds, and its bound by size.
type measureKept struct {
	Entries  int   `json:"entries"`
	Bytes    int64 `json:"bytes"`
	MaxBytes int64 `json:"max_bytes"`
}

// measureCache is the child's answer to "cache".
type measureCache struct {
	Entries      int   `json:"entries"`
	Bytes        int64 `json:"bytes"`
	WebResults   int   `json:"web_results"`
	WebBytes     int   `json:"web_bytes"`
	ImageResults int   `json:"image_results"`
	ImageBytes   int   `json:"image_bytes"`
}

// TestMeasureChild is the measured process. It does nothing unless
// TestMeasure started it.
func TestMeasureChild(t *testing.T) {
	if measure.Scenario() != "server" {
		t.Skip("run by TestMeasure, as a child process")
	}
	cfg := config.Defaults()
	cfg.Server.Secret = "the measuring run's secret"
	cfg.Imgproxy.CacheDir = os.Getenv("SEEKGO_MEASURE_DIR")
	cfg.Outbound.Proxy = os.Getenv("SEEKGO_MEASURE_PROXY")
	// The run sends in seconds what a visitor sends in an hour.
	cfg.Outbound.Rate = "1000000/s"
	cfg.Limits.Search, cfg.Limits.Images = "off", "off"
	cfg.API.Enabled = true // for the parent's check of the engines
	for id, e := range cfg.Engines {
		e.Enabled = true // Startpage too, which is off by default
		cfg.Engines[id] = e
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg, slog.New(slog.NewTextHandler(os.Stderr, nil)), "measure")
	if err != nil {
		t.Fatal(err)
	}
	// Remember the last search of each category as the handler made it,
	// to find its page in the cache.
	var mu sync.Mutex
	last := map[engine.Category]func() (*searchRun, error){}
	live := s.webSearch
	s.webSearch = func(ctx context.Context, q engine.Query, opts searchOptions) (webPage, error) {
		mu.Lock()
		last[q.CategoryOrWeb()] = func() (*searchRun, error) { return s.runSearch(context.Background(), q, opts) }
		mu.Unlock()
		return live(ctx, q, opts)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- s.Serve(ctx, ln) }()

	err = measure.Serve(func(cmd string, _ []string) (any, error) {
		switch cmd {
		case "addr":
			return ln.Addr().String(), nil
		case "kept":
			return measureKept{
				Entries: s.searcher.Cache.Len(), Bytes: s.searcher.Cache.Bytes(),
				MaxBytes: int64(cfg.Search.CacheMB) << 20,
			}, nil
		case "cache":
			c := measureCache{Entries: s.searcher.Cache.Len(), Bytes: s.searcher.Cache.Bytes()}
			for cat, into := range map[engine.Category][2]*int{
				engine.Web:    {&c.WebResults, &c.WebBytes},
				engine.Images: {&c.ImageResults, &c.ImageBytes},
			} {
				mu.Lock()
				again := last[cat]
				mu.Unlock()
				if again == nil {
					return nil, fmt.Errorf("no %s search yet", cat)
				}
				run, err := again()
				if err != nil {
					return nil, err
				}
				*into[0], *into[1] = len(run.res.Results), run.res.MemSize()
			}
			return c, nil
		}
		return nil, fmt.Errorf("unknown command %q", cmd)
	})
	cancel()
	if serr := <-served; serr != nil {
		t.Error(serr)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// fakeEngines plays every engine's host from the saved pages.
type fakeEngines struct {
	t        *testing.T
	proxyURL string
	caFile   string
	pages    map[string]fakePage

	mu         sync.Mutex
	verifiedCh chan struct{}
	unexpected []string
}

type fakePage struct{ plain, gz []byte }

// measureChallenge is an ALTCHA challenge that the first try solves:
// Mojeek's proof of work costs processor time, which this run does not
// measure.
const measureChallenge = `{"parameters":{"algorithm":"PBKDF2/SHA-256","cost":1,"keyLength":32,"keyPrefix":"","nonce":"00","salt":"00"},"signature":"s"}`

var fakeHosts = []string{"www.bing.com", "search.brave.com", "html.duckduckgo.com", "www.mojeek.com", "www.startpage.com"}

func newFakeEngines(t *testing.T) *fakeEngines {
	t.Helper()
	f := &fakeEngines{t: t, pages: map[string]fakePage{}, verifiedCh: make(chan struct{})}
	for _, name := range []string{
		"bing/web_results.plain.html", "bing/images_results.plain.html", "bing/images_page2.plain.html",
		"brave/images_results.full-h3.html",
		"duckduckgo/web_results.plain.html",
		"mojeek/web_results.plain.html", "mojeek/verify.plain.txt",
		"startpage/home.plain.html", "startpage/web_results.plain.html",
	} {
		dir, file, _ := strings.Cut(name, "/")
		_, body := enginetest.Fixture(t, dir, file)
		f.pages[name] = newFakePage(t, body)
	}
	f.pages["challenge"] = newFakePage(t, []byte(measureChallenge))

	cert, pemBytes := fakeCertificate(t)
	f.caFile = filepath.Join(t.TempDir(), "fake-engines-ca.pem")
	if err := os.WriteFile(f.caFile, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewUnstartedServer(f)
	upstream.EnableHTTP2 = true
	upstream.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	upstream.StartTLS()
	t.Cleanup(upstream.Close)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	f.proxyURL = "http://" + ln.Addr().String()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go tunnel(conn, upstream.Listener.Addr().String())
		}
	}()
	return f
}

func newFakePage(t *testing.T, body []byte) fakePage {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return fakePage{plain: body, gz: buf.Bytes()}
}

// fakeCertificate makes a certificate for the engines' host names that is
// its own root. The child trusts it through SSL_CERT_FILE.
func fakeCertificate(t *testing.T) (tls.Certificate, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Seekgo measuring run"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              fakeHosts,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key},
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// tunnel answers one CONNECT, whatever host it names, with a tunnel to
// the fake engines' TLS server.
func tunnel(conn net.Conn, upstream string) {
	defer conn.Close()
	br := bufio.NewReader(conn)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	if req.Method != http.MethodConnect {
		io.WriteString(conn, "HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\n\r\n")
		return
	}
	up, err := net.Dial("tcp", upstream)
	if err != nil {
		io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return
	}
	defer up.Close()
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { io.Copy(up, br); done <- struct{}{} }()
	go func() { io.Copy(conn, up); done <- struct{}{} }()
	<-done
}

func (f *fakeEngines) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verifiedCh = make(chan struct{})
	f.unexpected = nil
}

// verified is closed once Mojeek's verify call has been answered.
func (f *fakeEngines) verified() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.verifiedCh
}

func (f *fakeEngines) unexpectedRequests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.unexpected)
}

func (f *fakeEngines) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	io.Copy(io.Discard, r.Body)
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	page, ctype := "", "text/html; charset=utf-8"
	switch host + " " + r.Method + " " + r.URL.Path {
	case "www.bing.com GET /search":
		page = "bing/web_results.plain.html"
	case "www.bing.com GET /images/async":
		page = "bing/images_results.plain.html"
		if r.URL.Query().Get("first") != "1" {
			page = "bing/images_page2.plain.html"
		}
	case "search.brave.com GET /images":
		page = "brave/images_results.full-h3.html"
	case "html.duckduckgo.com POST /html/":
		page = "duckduckgo/web_results.plain.html"
	case "www.mojeek.com GET /captcha/challenge":
		page, ctype = "challenge", "application/json"
	case "www.mojeek.com POST /captcha/verify":
		page, ctype = "mojeek/verify.plain.txt", "application/json"
		http.SetCookie(w, &http.Cookie{Name: "chllg", Value: "measuring-run-token", Path: "/", MaxAge: 3600})
		defer func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			select {
			case <-f.verifiedCh:
			default:
				close(f.verifiedCh)
			}
		}()
	case "www.mojeek.com GET /search":
		if c, err := r.Cookie("chllg"); err != nil || c.Value == "" {
			http.Error(w, "403 Forbidden: no token", http.StatusForbidden)
			return
		}
		page = "mojeek/web_results.plain.html"
	case "www.startpage.com GET /":
		page = "startpage/home.plain.html"
	case "www.startpage.com POST /sp/search":
		page = "startpage/web_results.plain.html"
	default:
		f.mu.Lock()
		f.unexpected = append(f.unexpected, host+" "+r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	p := f.pages[page]
	w.Header().Set("Content-Type", ctype)
	body := p.plain
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		// The engines compress their pages, and so does this.
		w.Header().Set("Content-Encoding", "gzip")
		body = p.gz
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Write(body)
}
