// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/bing"
	"github.com/gureetk/seekgo/internal/engine/mojeek"
	"github.com/gureetk/seekgo/internal/engine/startpage"
	"github.com/gureetk/seekgo/internal/netx"
	"github.com/gureetk/seekgo/internal/scrub"
)

func TestTargets(t *testing.T) {
	files := map[string]bool{}
	probes := map[string]bool{}
	for _, tg := range targets {
		if files[tg.file] {
			t.Errorf("duplicate file %s", tg.file)
		}
		files[tg.file] = true
		if tg.probe {
			probes[tg.engine] = true
			if tg.label == "" {
				t.Errorf("%s: probe target without a label", tg.file)
			}
		}
		r, err := tg.build(defaultQuery, defaultNoResults)
		if err != nil || r == nil || !strings.HasPrefix(r.URL, "https://") {
			t.Errorf("%s: %v %v", tg.file, r, err)
		}
	}
	for _, e := range engineNames {
		if !probes[e] {
			t.Errorf("engine %s has no probe target", e)
		}
	}
}

// The capture asks Bing for the image pages that testdata/bing holds:
// page 1, page 2 and the no-results query, each as the engine itself asks.
func TestBingImageTargets(t *testing.T) {
	want := map[string][]string{
		"bing_images.html":      {"q=rust+programming", "first=1&", "count=35"},
		"bing_images_p2.html":   {"q=rust+programming", "first=36&", "count=35"},
		"bing_images_none.html": {"q=" + strings.ReplaceAll(defaultNoResults, " ", "+"), "first=1&", "count=35"},
	}
	for _, tg := range selected(&config{engines: []string{bing.Name}}, false) {
		parts, ok := want[tg.file]
		if !ok {
			continue
		}
		delete(want, tg.file)
		got, err := tg.build(defaultQuery, defaultNoResults)
		if err != nil {
			t.Errorf("%s: %v", tg.file, err)
			continue
		}
		q := query(defaultQuery, engine.Images, 1)
		switch tg.file {
		case "bing_images_p2.html":
			q.Page = 2
		case "bing_images_none.html":
			q.Text = defaultNoResults
		}
		if own, _ := bing.BuildRequest(q); own == nil || own.URL != got.URL {
			t.Errorf("%s: %s is not the engine's own request", tg.file, got.URL)
		}
		for _, part := range parts {
			if !strings.Contains(got.URL, part) {
				t.Errorf("%s: %s lacks %s", tg.file, got.URL, part)
			}
		}
	}
	for file := range want {
		t.Errorf("the capture has no target %s", file)
	}
}

func TestParseFlags(t *testing.T) {
	var out, errOut bytes.Buffer
	cfg, err := parseFlags([]string{"-version"}, &out, &errOut)
	if err != nil || cfg != nil || !strings.HasPrefix(out.String(), "fetchfixtures ") {
		t.Errorf("-version: %v %v %q", cfg, err, out.String())
	}
	cfg, err = parseFlags([]string{"-engine", "brave,bing,brave", "-hide", "Acme, Zurich", "-host-ip", "81.2.69.160", "-probe"}, &out, &errOut)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.engines, ",") != "brave,bing" || len(cfg.hide) != 2 || len(cfg.hostIPs) != 1 || !cfg.probe {
		t.Errorf("got %+v", cfg)
	}
	for _, bad := range [][]string{{"-engine", "google"}, {"-host-ip", "nope"}, {"-proxy", "ftp://x"}, {"extra"}} {
		if _, err := parseFlags(bad, &out, &errOut); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestVerdict(t *testing.T) {
	m := markers{results: []string{"b_algo"}, empty: []string{"no hits"}, block: []string{"captcha"}}
	for _, tc := range []struct {
		status int
		body   string
		want   string
	}{
		{200, `<li class="b_algo">`, "results"},
		{200, `<li class="b_algo"> captcha in a script`, "results"},
		{200, "no hits", "no results"},
		{200, "solve this captcha", "challenge"},
		{200, "something else", "no marker"},
		{429, "", "rate-limited"},
		{403, "", "blocked"},
		{303, "", "no results (303)"},
	} {
		if got := verdict(&netx.Response{StatusCode: tc.status, Body: []byte(tc.body)}, m); got != tc.want {
			t.Errorf("%d %q: %q, want %q", tc.status, tc.body, got, tc.want)
		}
	}
}

// The Bing markers give the right first look at the real pages.
func TestBingMarkersOnFixtures(t *testing.T) {
	for _, tc := range []struct {
		file string
		m    markers
		want string
	}{
		{"web_results.plain.html", bingWeb, "results"},
		{"web_page2.plain.html", bingWeb, "results"},
		{"web_none.plain.html", bingWeb, "no results"},
		{"web.full.html", bingWeb, "no results"},
		{"images_results.plain.html", bingImages, "results"},
		{"images_page2.plain.html", bingImages, "results"},
	} {
		b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "bing", tc.file))
		if err != nil {
			t.Fatal(err)
		}
		if got := verdict(&netx.Response{StatusCode: 200, Body: b}, tc.m); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.file, got, tc.want)
		}
	}
}

// The DuckDuckGo markers give the right first look at the real pages: the
// results page, the challenge page (sent with HTTP 202 for the no-results
// query) and the 303 that DuckDuckGo answers a query without results with.
func TestDuckDuckGoMarkersOnFixtures(t *testing.T) {
	for _, tc := range []struct {
		file   string
		status int
		want   string
	}{
		{"web_results.plain.html", 200, "results"},
		{"web_none-failed.plain.html", 202, "challenge"},
		{"", 303, "no results (303)"},
	} {
		var b []byte
		if tc.file != "" {
			var err error
			b, err = os.ReadFile(filepath.Join("..", "..", "testdata", "duckduckgo", tc.file))
			if err != nil {
				t.Fatal(err)
			}
		}
		if got := verdict(&netx.Response{StatusCode: tc.status, Body: b}, ddgWeb); got != tc.want {
			t.Errorf("%s (%d): %q, want %q", tc.file, tc.status, got, tc.want)
		}
	}
}

// The Mojeek markers give the right first look at the real pages and at
// the hand-made no-results page.
func TestMojeekMarkersOnFixtures(t *testing.T) {
	for _, tc := range []struct {
		file   string
		status int
		want   string
	}{
		{"web_results.plain.html", 200, "results"},
		{"web_page2.plain.html", 200, "results"},
		{"web_none.plain.html", 200, "no results"},
		{"web_none_synthetic.html", 200, "no results"},
		{"web_none-failed.plain.html", 200, "challenge"}, // the 403 page's text, whatever the status
		{"web_page2-failed.plain.html", 403, "blocked"},
	} {
		b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "mojeek", tc.file))
		if err != nil {
			t.Fatal(err)
		}
		if got := verdict(&netx.Response{StatusCode: tc.status, Body: b}, mojeekWeb); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.file, got, tc.want)
		}
	}
}

// fakeClient answers every request with the same page.
type fakeClient struct {
	body    string
	cookies []*http.Cookie
}

func (f fakeClient) Do(_ context.Context, r *netx.Request) (*netx.Response, error) {
	return &netx.Response{StatusCode: 200, Proto: "HTTP/2.0", URL: r.URL, Header: http.Header{"Content-Type": {"text/html"}},
		SetCookies: f.cookies, Body: []byte(f.body)}, nil
}

func newTestConfig(t *testing.T) (*config, *clients, *bytes.Buffer) {
	var errOut bytes.Buffer
	cfg, err := parseFlags([]string{"-engine", "bing", "-delay", "0", "-no-ip-lookup", "-out", t.TempDir()}, &bytes.Buffer{}, &errOut)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, &clients{}, &errOut
}

func TestCaptureWritesRawAndScrubbed(t *testing.T) {
	cfg, cl, errOut := newTestConfig(t)
	settings := func(market string) string {
		return base64.StdEncoding.EncodeToString([]byte(`{"vertical":"web","market":"` + market + `"}`))
	}
	cl.client = fakeClient{
		body: `<li class="b_algo">Your IP 81.2.69.160 <a href="/search?q=x&cvid=0123456789ABCDEF0123">x</a> MUIDVALUE0123456789</li>` +
			`<img data-x="q8ZtR2vLm5XwB7nKp3YcH9sJd4FgT6aE1uQoW0iV"><div data-settings="` + settings("de-at") + `"></div>`,
		cookies: []*http.Cookie{{Name: "MUID", Value: "MUIDVALUE0123456789"}},
	}
	if err := capture(context.Background(), cfg, cl); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(cfg.out, "raw", "bing_web.html"))
	if err != nil || !bytes.Contains(raw, []byte("81.2.69.160")) {
		t.Fatalf("raw: %v", err)
	}
	if hdr, err := os.ReadFile(filepath.Join(cfg.out, "raw", "bing_web.html.headers")); err != nil || !bytes.Contains(hdr, []byte("> GET https://www.bing.com/search?q=rust+programming&adlt=moderate")) {
		t.Errorf("headers file: %v\n%s", err, hdr)
	}
	got, err := os.ReadFile(filepath.Join(cfg.out, "scrubbed", "bing_web.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"81.2.69.160", "MUIDVALUE0123456789", "0123456789ABCDEF0123"} {
		if bytes.Contains(got, []byte(leak)) {
			t.Errorf("scrubbed body holds %q:\n%s", leak, got)
		}
	}
	if !bytes.Contains(got, []byte(`class="b_algo"`)) {
		t.Errorf("scrubbed body lost its markup:\n%s", got)
	}
	if !bytes.Contains(got, []byte(`data-settings="`+settings("en-us")+`"`)) {
		t.Errorf("the market in the encoded block was not set to en-us:\n%s", got)
	}
	names, _ := os.ReadDir(filepath.Join(cfg.out, "scrubbed"))
	var got5 []string
	for _, n := range names {
		got5 = append(got5, n.Name())
	}
	if want := "bing_images.html bing_images_none.html bing_images_p2.html bing_web.html bing_web_none.html"; strings.Join(got5, " ") != want {
		t.Errorf("scrubbed bing files: %s, want %s", strings.Join(got5, " "), want)
	}
	// The encoded block is counted, the long random value is listed for
	// each page, and the page is still written.
	if n := strings.Count(errOut.String(), "base64 JSON blocks: 1, 1 changed; random values left: 2 (1x data-settings, 1x data-x); look at each kind before sharing; coordinate pairs left: none\n"); n != 5 {
		t.Errorf("listed %d times, want 5:\n%s", n, errOut.String())
	}
	// The closing line calls no folder safe: a person reads the lines.
	if want := "scrubbed bodies: " + filepath.Join(cfg.out, "scrubbed") + "; read each page's line above before sharing\n"; !strings.HasSuffix(errOut.String(), want) {
		t.Errorf("the closing line is not %q:\n%s", want, errOut.String())
	}
	if strings.Contains(errOut.String(), "safe to share") {
		t.Errorf("the output still calls something safe to share:\n%s", errOut.String())
	}
}

// A page with an ad and a coordinate pair under another name is written,
// with both in its report line, and the closing line names it. Every
// value here is made up.
func TestCaptureReportsAdsAndCoordinatePairs(t *testing.T) {
	cfg, cl, errOut := newTestConfig(t)
	cl.client = fakeClient{body: `<ol id="b_results"><li class="b_ad b_adTop"><ul><li class="b_adLastChild">` +
		`<a href="https://www.bing.com/aclk?ld=e8abc">Shop</a></li></ul></li>` +
		`<li class="b_algo" data-center="12.34,56.78"><a href="https://example.org/">x</a></li></ol>`}
	if err := capture(context.Background(), cfg, cl); err != nil {
		t.Fatal(err)
	}
	out := errOut.String()
	if n := strings.Count(out, "; coordinate pairs left: 1 (1x data-center); look at each before sharing; ads: 1, chosen by place: do not share this page\n"); n != 5 {
		t.Errorf("listed %d times, want 5:\n%s", n, out)
	}
	if strings.Contains(out, "safe to share") {
		t.Errorf("the output still calls something safe to share:\n%s", out)
	}
	if want := "; read each page's line above before sharing; do not share bing_web.html, bing_web_none.html, bing_images.html, bing_images_p2.html, bing_images_none.html: they hold ads chosen by place\n"; !strings.HasSuffix(out, want) {
		t.Errorf("the closing line does not end with %q:\n%s", want, out)
	}
	if _, err := os.Stat(filepath.Join(cfg.out, "scrubbed", "bing_web.html")); err != nil {
		t.Errorf("a page with an ad was not written: %v", err)
	}
}

func TestCoordReport(t *testing.T) {
	if got := coordReport(nil); got != "coordinate pairs left: none" {
		t.Errorf("none: %q", got)
	}
	got := coordReport([]scrub.OpaqueKind{{Name: "center", Count: 2}, {Name: "size", Count: 1}})
	if want := "coordinate pairs left: 3 (2x center, 1x size); look at each before sharing"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestOpaqueReport(t *testing.T) {
	if got := opaqueReport(nil); got != "random values left: none" {
		t.Errorf("none: %q", got)
	}
	var kinds []scrub.OpaqueKind
	for i := range maxOpaqueKinds + 2 {
		kinds = append(kinds, scrub.OpaqueKind{Name: fmt.Sprintf("k%d", i), Count: 2})
	}
	got := opaqueReport(kinds)
	if !strings.HasPrefix(got, "random values left: 28 (2x k0, 2x k1,") || !strings.Contains(got, "2x k11, and 2 more kinds)") {
		t.Errorf("got %q", got)
	}
}

func TestCaptureFailsOnFetchError(t *testing.T) {
	cfg, cl, errOut := newTestConfig(t)
	cl.err = errors.New("no network")
	if err := capture(context.Background(), cfg, cl); err == nil || !strings.Contains(err.Error(), "5 of 5 failed") {
		t.Errorf("err = %v", err)
	}
	if !strings.Contains(errOut.String(), "no network") {
		t.Errorf("log: %s", errOut.String())
	}
}

func TestShortErr(t *testing.T) {
	for in, want := range map[string]string{
		`Get "https://www.bing.com/x": dial tcp: lookup www.bing.com: no such host`: "error: DNS: no such host",
		"dial tcp 1.2.3.4:443: connect: connection refused":                         "error: connection refused",
		"something odd happened in the middle of it":                                "error: something odd happened in the...",
	} {
		if got := shortErr(errors.New(in)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// fakeMojeekSite answers Mojeek's handshake and searches as Mojeek does,
// and records the searches. Its search pages echo the token, so a test can
// see that the scrub removes it. No test reaches the real site.
type fakeMojeekSite struct {
	verifyStatus int // 200 when 0

	mu         sync.Mutex
	challenges int
	searches   []time.Time
	tokens     []string
}

// fakeToken is the token the fake's verify call sets. It is made up.
const fakeToken = "Tk9fake0token1abcdefXYZ"

func (f *fakeMojeekSite) Do(_ context.Context, r *netx.Request) (*netx.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	resp := &netx.Response{StatusCode: 200, Proto: "HTTP/1.1", URL: r.URL, Header: http.Header{}}
	switch {
	case strings.HasSuffix(r.URL, "/captcha/challenge"):
		f.challenges++
		// Solved by counter 0 with one PBKDF2 iteration.
		resp.Body = []byte(`{"parameters":{"algorithm":"PBKDF2/SHA-256","cost":1,"keyLength":32,"keyPrefix":"","nonce":"00","salt":"00"},"signature":"s"}`)
	case strings.HasSuffix(r.URL, "/captcha/verify"):
		if f.verifyStatus != 0 {
			resp.StatusCode = f.verifyStatus
			resp.Body = []byte("<title>403 - Forbidden</title>")
			break
		}
		resp.Body = []byte(`{"ok":true,"verified":true}`)
		resp.SetCookies = []*http.Cookie{{Name: mojeek.TokenCookie, Value: fakeToken, MaxAge: 3600}}
	case strings.Contains(r.URL, "/search?"):
		f.searches = append(f.searches, time.Now())
		f.tokens = append(f.tokens, r.Cookies[mojeek.TokenCookie])
		if r.Cookies[mojeek.TokenCookie] != fakeToken {
			resp.StatusCode = 403
			resp.Body = []byte("<title>403 - Forbidden</title> sending automated queries")
			break
		}
		resp.Body = []byte(`<ul class="results-standard"><li><a class="ob" href="https://www.rust-lang.org/">Rust</a></li></ul><script>var t="` + fakeToken + `";</script>`)
	case strings.HasSuffix(r.URL, "/preferences"):
		resp.Body = []byte(`<form action="/preferences"></form>`)
	default:
		resp.StatusCode = 404
	}
	return resp, nil
}

func newMojeekConfig(t *testing.T, args ...string) (*config, *clients, *bytes.Buffer, *bytes.Buffer, *fakeMojeekSite) {
	t.Helper()
	var out, errOut bytes.Buffer
	args = append([]string{"-engine", "mojeek", "-delay", "0", "-mojeek-delay", "50ms", "-no-ip-lookup", "-out", t.TempDir()}, args...)
	cfg, err := parseFlags(args, &out, &errOut)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeMojeekSite{}
	return cfg, &clients{client: f}, &out, &errOut, f
}

// A capture runs Mojeek's handshake once with the server's solver, saves
// its challenge and verify answers, and sends the three searches with the
// token, at least -mojeek-delay apart. The token is never printed and
// never written to scrubbed/.
func TestCaptureMojeekWithToken(t *testing.T) {
	cfg, cl, out, errOut, f := newMojeekConfig(t)
	if err := capture(context.Background(), cfg, cl); err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if f.challenges != 1 {
		t.Errorf("%d handshakes, want 1", f.challenges)
	}
	if len(f.searches) != 3 {
		t.Fatalf("%d searches, want 3", len(f.searches))
	}
	for i, tok := range f.tokens {
		if tok != fakeToken {
			t.Errorf("search %d went without the token", i+1)
		}
		if i > 0 {
			if gap := f.searches[i].Sub(f.searches[i-1]); gap < 50*time.Millisecond {
				t.Errorf("searches %d and %d %v apart, want at least 50ms", i, i+1, gap)
			}
		}
	}
	want := []string{"mojeek_challenge.json", "mojeek_preferences.html", "mojeek_verify.txt", "mojeek_web.html", "mojeek_web_none.html", "mojeek_web_p2.html"}
	entries, err := os.ReadDir(filepath.Join(cfg.out, "scrubbed"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
		b, err := os.ReadFile(filepath.Join(cfg.out, "scrubbed", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte(fakeToken)) {
			t.Errorf("scrubbed/%s holds the token", e.Name())
		}
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("scrubbed/ holds %v, want %v", got, want)
	}
	if b, err := os.ReadFile(filepath.Join(cfg.out, "raw", "mojeek_web.html")); err != nil || !bytes.Contains(b, []byte(`class="ob"`)) {
		t.Errorf("raw/mojeek_web.html: %v", err)
	}
	if strings.Contains(out.String()+errOut.String(), fakeToken) {
		t.Errorf("the token was printed:\n%s%s", out, errOut)
	}
	if !strings.Contains(errOut.String(), "mojeek_verify.txt") || !strings.Contains(errOut.String(), "token") {
		t.Errorf("no verify line:\n%s", errOut)
	}
}

// When the handshake fails, Mojeek's searches are not sent.
func TestCaptureMojeekWithoutToken(t *testing.T) {
	cfg, cl, _, errOut, f := newMojeekConfig(t)
	f.verifyStatus = 403
	err := capture(context.Background(), cfg, cl)
	if err == nil || !strings.Contains(err.Error(), "3 of 4 failed") {
		t.Errorf("err = %v", err)
	}
	if len(f.searches) != 0 {
		t.Errorf("%d searches sent without a token", len(f.searches))
	}
	if !strings.Contains(errOut.String(), "not sent: no token") {
		t.Errorf("log:\n%s", errOut)
	}
	if _, err := os.Stat(filepath.Join(cfg.out, "scrubbed", "mojeek_verify.txt")); err != nil {
		t.Errorf("the refused verify answer was not kept: %v", err)
	}
}

// The probe has a row for the verify call: a whole handshake, with
// "token" when the verify call set one. It never shows the token.
func TestProbeMojeekVerify(t *testing.T) {
	cfg, cl, out, errOut, _ := newMojeekConfig(t, "-probe")
	if err := probe(context.Background(), cfg, cl); err != nil {
		t.Fatal(err)
	}
	var row string
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(l, "mojeek verify") {
			row = l
		}
	}
	if !strings.Contains(row, "200 h1 27 B token") || strings.Count(row, "token") != 1 {
		t.Errorf("verify row %q in:\n%s", row, out)
	}
	if strings.Contains(out.String()+errOut.String(), fakeToken) {
		t.Errorf("the token was printed:\n%s%s", out, errOut)
	}
	if got := verifyVerdict(&netx.Response{StatusCode: 200, Body: []byte(`{"ok":true,"verified":false}`)}); got != "rejected" {
		t.Errorf("rejected verify: %q", got)
	}
}

// fakeStartpage answers Startpage's home page and search with the saved
// pages, or the search with a redirect to its captcha page. No test reaches
// the real site.
type fakeStartpage struct {
	t       *testing.T
	home    []byte
	results []byte
	captcha bool
}

func (f fakeStartpage) Do(_ context.Context, r *netx.Request) (*netx.Response, error) {
	switch {
	case r.Method == http.MethodGet && r.URL == startpage.Base+"/":
		return &netx.Response{StatusCode: 200, Proto: "HTTP/2.0", URL: r.URL, Body: f.home}, nil
	case r.Method == http.MethodPost && r.URL == startpage.Base+"/sp/search" && f.captcha:
		return &netx.Response{StatusCode: 302, Proto: "HTTP/2.0", URL: r.URL, Header: http.Header{"Location": {"/sp/captcha?x=1"}}}, nil
	case r.Method == http.MethodPost && r.URL == startpage.Base+"/sp/search":
		if !strings.Contains(string(r.Body), "sc=") || r.Cookies[startpage.PreferencesCookie] == "" {
			f.t.Errorf("search without sc or preferences: %s %v", r.Body, r.Cookies)
		}
		return &netx.Response{StatusCode: 200, Proto: "HTTP/2.0", URL: r.URL, Body: f.results}, nil
	}
	f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
	return nil, errors.New("unexpected request")
}

// Startpage's probe row runs the engine's own handshake, then the search,
// and judges it by its markers.
func TestProbeStartpage(t *testing.T) {
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "startpage", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, c := range []struct {
		site fakeStartpage
		want string
	}{
		{fakeStartpage{t: t, home: read("home.plain.html"), results: read("web_results.plain.html")}, "200 h2 239 KB results"},
		{fakeStartpage{t: t, home: read("home.plain.html"), results: read("web_none.plain.html")}, "200 h2 158 KB no results"},
		{fakeStartpage{t: t, home: read("home.plain.html"), captcha: true}, "captcha: redirected to /sp/captcha"},
	} {
		var out bytes.Buffer
		cfg, err := parseFlags([]string{"-engine", "startpage", "-delay", "0", "-no-ip-lookup", "-probe"}, &out, &bytes.Buffer{})
		if err != nil {
			t.Fatal(err)
		}
		if err := probe(context.Background(), cfg, &clients{client: c.site}); err != nil {
			t.Fatal(err)
		}
		var row string
		for _, l := range strings.Split(out.String(), "\n") {
			if strings.HasPrefix(l, "startpage web") {
				row = l
			}
		}
		if !strings.Contains(row, c.want) {
			t.Errorf("row %q, want %q, in:\n%s", row, c.want, out.String())
		}
	}
}

// The probe prints one answer for each of its rows, from the one client:
// a header with two columns, and no mark for a client mode.
func TestProbeHasOneColumn(t *testing.T) {
	var out bytes.Buffer
	cfg, err := parseFlags([]string{"-engine", "bing,duckduckgo", "-delay", "0", "-no-ip-lookup", "-probe"}, &out, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if err := probe(context.Background(), cfg, &clients{client: fakeClient{body: `<li class="b_algo">`}}); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	var table []string
	for i, l := range lines {
		if strings.HasPrefix(l, "target") {
			table = lines[i:]
		}
		if strings.HasPrefix(l, "*") || strings.Contains(l, "mode") {
			t.Errorf("line %q names a client mode", l)
		}
	}
	want := [][]string{
		{"target", "answer"},
		{"bing", "web", "200", "h2", "19", "B", "results"},
		{"bing", "images", "200", "h2", "19", "B", "no", "marker"},
		{"duckduckgo", "web", "200", "h2", "19", "B", "no", "marker"},
	}
	if len(table) != len(want) {
		t.Fatalf("table %q, want %d lines, in:\n%s", table, len(want), out.String())
	}
	for i, l := range table {
		if got := strings.Fields(l); !slices.Equal(got, want[i]) {
			t.Errorf("line %d: %q, want %q", i, got, want[i])
		}
	}
}

func TestLookupHostIPv4(t *testing.T) {
	var v4Hits, v6Hits atomic.Int32
	v4 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		v4Hits.Add(1)
		fmt.Fprint(w, "203.0.113.10\n")
	}))
	defer v4.Close()
	v6 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		v6Hits.Add(1)
		fmt.Fprint(w, "2001:db8::10\n")
	}))
	defer v6.Close()

	var errOut bytes.Buffer
	cfg := &config{ipv4: true, stderr: &errOut, lookupURL: [2]string{v4.URL, v6.URL}}
	got := lookupHost(context.Background(), cfg, &clients{opts: netx.Options{ForceIPv4: true}})
	if v4Hits.Load() != 1 || v6Hits.Load() != 0 {
		t.Errorf("-ipv4: hits v4=%d v6=%d, want 1 and 0", v4Hits.Load(), v6Hits.Load())
	}
	wantV4 := []netip.Addr{netip.MustParseAddr("203.0.113.10")}
	if !slices.Equal(got, wantV4) {
		t.Errorf("-ipv4: got %v, want %v", got, wantV4)
	}

	// Without -ipv4, both services are queried.
	cfg.ipv4 = false
	got = lookupHost(context.Background(), cfg, &clients{})
	if v4Hits.Load() != 2 || v6Hits.Load() != 1 {
		t.Errorf("dual-stack: hits v4=%d v6=%d, want 2 and 1", v4Hits.Load(), v6Hits.Load())
	}
	wantBoth := []netip.Addr{netip.MustParseAddr("203.0.113.10"), netip.MustParseAddr("2001:db8::10")}
	if !slices.Equal(got, wantBoth) {
		t.Errorf("dual-stack: got %v, want %v", got, wantBoth)
	}
}
