// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

func (f fakeClient) Mode() string { return netx.ModePlain }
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
	cl := &clients{made: map[mode]netx.Client{}, errs: map[mode]error{}}
	return cfg, cl, &errOut
}

func TestCaptureWritesRawAndScrubbed(t *testing.T) {
	cfg, cl, errOut := newTestConfig(t)
	settings := func(market string) string {
		return base64.StdEncoding.EncodeToString([]byte(`{"vertical":"web","market":"` + market + `"}`))
	}
	cl.made[plainMode] = fakeClient{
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
	if names, _ := os.ReadDir(filepath.Join(cfg.out, "scrubbed")); len(names) != 3 {
		t.Errorf("want 3 scrubbed bing files, got %d", len(names))
	}
	// The encoded block is counted, the long random value is listed for
	// each page, and the page is still written.
	if n := strings.Count(errOut.String(), "base64 JSON blocks: 1, 1 changed; random values left: 2 (1x data-settings, 1x data-x)"); n != 3 {
		t.Errorf("listed %d times, want 3:\n%s", n, errOut.String())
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
	cl.made[plainMode], cl.errs[plainMode] = nil, errors.New("no network")
	if err := capture(context.Background(), cfg, cl); err == nil || !strings.Contains(err.Error(), "3 of 3 failed") {
		t.Errorf("err = %v", err)
	}
	if !strings.Contains(errOut.String(), "no network") {
		t.Errorf("log: %s", errOut.String())
	}
}

func TestShortErr(t *testing.T) {
	for in, want := range map[string]string{
		`Get "https://www.bing.com/x": dial tcp: lookup www.bing.com: no such host`:    "error: DNS: no such host",
		"netx/full: failed to dial: dial tcp 1.2.3.4:443: connect: connection refused": "error: connection refused",
		"timeout: no recent network activity":                                          "error: timeout (no QUIC reply)",
		"netx/full: something odd happened in the middle of it":                        "error: something odd happened in the...",
	} {
		if got := shortErr(errors.New(in)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
