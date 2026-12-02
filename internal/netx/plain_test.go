// SPDX-License-Identifier: AGPL-3.0-or-later

package netx

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/netx/netxtest"
)

func newPlain(t *testing.T, opts Options) *Plain {
	t.Helper()
	c, err := NewPlain(opts)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func gzipped(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPlainHeadersCookiesAndGzip(t *testing.T) {
	page := []byte(strings.Repeat("<li>result</li>", 200))
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "text/html")
		w.Write(gzipped(t, page))
	}))
	defer srv.Close()

	c := newPlain(t, Options{})
	resp, err := c.Do(context.Background(), &Request{
		URL:     srv.URL + "/search?q=x",
		Header:  http.Header{"Accept-Language": {"en-US,en;q=0.5"}, "Accept-Encoding": {"br, zstd"}},
		Cookies: map[string]string{"useLocation": "0", "country": "all"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Proto != "HTTP/1.1" {
		t.Errorf("status %d %s", resp.StatusCode, resp.Proto)
	}
	if !bytes.Equal(resp.Body, page) {
		t.Errorf("body not decoded: %d bytes", len(resp.Body))
	}
	for name, want := range map[string]string{
		"User-Agent":      DefaultUserAgent,
		"Accept-Encoding": "gzip",
		"Accept-Language": "en-US,en;q=0.5",
		"Cookie":          "country=all; useLocation=0",
	} {
		if g := got.Get(name); g != want {
			t.Errorf("%s = %q, want %q", name, g, want)
		}
	}
	if resp.URL != srv.URL+"/search?q=x" {
		t.Errorf("URL = %q", resp.URL)
	}
}

func TestPlainUserAgent(t *testing.T) {
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.UserAgent()
	}))
	defer srv.Close()

	c := newPlain(t, Options{UserAgent: "custom/1"})
	if _, err := c.Do(context.Background(), &Request{URL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	if ua != "custom/1" {
		t.Errorf("configured UA: got %q", ua)
	}
	// A request's own User-Agent wins, for APIs that ask for a
	// descriptive one.
	if _, err := c.Do(context.Background(), &Request{URL: srv.URL, Header: http.Header{"User-Agent": {"Seekgo/dev"}}}); err != nil {
		t.Fatal(err)
	}
	if ua != "Seekgo/dev" {
		t.Errorf("request UA: got %q", ua)
	}
}

func TestPlainPostForm(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method %s", r.Method)
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		fmt.Fprintf(w, "q=%s kl=%s b=%q", r.PostForm.Get("q"), r.PostForm.Get("kl"), r.PostForm.Get("b"))
	}))
	defer srv.Close()

	c := newPlain(t, Options{})
	resp, err := c.Do(context.Background(), &Request{
		Method: http.MethodPost,
		URL:    srv.URL + "/html/",
		Header: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}},
		Body:   []byte("q=rust+programming&b=&kl=wt-wt"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(resp.Body), `q=rust programming kl=wt-wt b=""`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// redirectServer redirects /r/N to /r/N-1 and answers /r/0 with "done".
// Every hop sets a cookie named hopN.
func redirectServer(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/r/"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "hop" + strconv.Itoa(n), Value: "v" + strconv.Itoa(n)})
		if n == 0 {
			io.WriteString(w, "done")
			return
		}
		http.Redirect(w, r, "/r/"+strconv.Itoa(n-1), http.StatusFound)
	}))
}

func TestPlainRedirectCap(t *testing.T) {
	srv := redirectServer(t)
	defer srv.Close()
	c := newPlain(t, Options{})

	resp, err := c.Do(context.Background(), &Request{URL: srv.URL + "/r/5"})
	if err != nil {
		t.Fatalf("5 redirects: %v", err)
	}
	if string(resp.Body) != "done" || resp.URL != srv.URL+"/r/0" {
		t.Errorf("body %q, URL %q", resp.Body, resp.URL)
	}
	var names []string
	for _, ck := range resp.SetCookies {
		names = append(names, ck.Name+"="+ck.Value)
	}
	if got, want := strings.Join(names, " "), "hop5=v5 hop4=v4 hop3=v3 hop2=v2 hop1=v1 hop0=v0"; got != want {
		t.Errorf("SetCookies = %q, want %q", got, want)
	}

	if _, err := c.Do(context.Background(), &Request{URL: srv.URL + "/r/6"}); !errors.Is(err, ErrTooManyRedirects) {
		t.Errorf("6 redirects: err = %v, want ErrTooManyRedirects", err)
	}
}

func TestPlainNoRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "kl", Value: "wt-wt"})
		http.Redirect(w, r, "/elsewhere", http.StatusSeeOther)
	}))
	defer srv.Close()
	c := newPlain(t, Options{})
	resp, err := c.Do(context.Background(), &Request{Method: http.MethodPost, URL: srv.URL + "/html/", NoRedirects: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/elsewhere" {
		t.Errorf("status %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if len(resp.SetCookies) != 1 || resp.SetCookies[0].Value != "wt-wt" {
		t.Errorf("SetCookies = %v", resp.SetCookies)
	}
}

func TestPlainBodyCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		body := bytes.Repeat([]byte("a"), n)
		if r.URL.Query().Get("gzip") == "1" {
			w.Header().Set("Content-Encoding", "gzip")
			body = gzipped(t, body)
		}
		w.Write(body)
	}))
	defer srv.Close()
	c := newPlain(t, Options{})
	get := func(q string) (*Response, error) {
		return c.Do(context.Background(), &Request{URL: srv.URL + "/?" + q})
	}

	resp, err := get("n=" + strconv.Itoa(MaxBodySize))
	if err != nil || len(resp.Body) != MaxBodySize {
		t.Fatalf("exactly the cap: err %v", err)
	}
	if _, err := get("n=" + strconv.Itoa(MaxBodySize+1)); !errors.Is(err, ErrBodyTooLarge) {
		t.Errorf("one byte over: err = %v, want ErrBodyTooLarge", err)
	}
	// The cap counts decoded bytes, so a small gzip body that inflates
	// past it fails too.
	if _, err := get("gzip=1&n=" + strconv.Itoa(3*MaxBodySize)); !errors.Is(err, ErrBodyTooLarge) {
		t.Errorf("gzip bomb: err = %v, want ErrBodyTooLarge", err)
	}
}

func TestPlainHTTP2OverTLS(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Proto)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	// Without the test server's root the handshake must fail.
	if _, err := newPlain(t, Options{}).Do(context.Background(), &Request{URL: srv.URL}); err == nil {
		t.Error("untrusted certificate accepted")
	}

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	resp, err := newPlain(t, Options{RootCAs: pool}).Do(context.Background(), &Request{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Proto != "HTTP/2.0" || string(resp.Body) != "HTTP/2.0" {
		t.Errorf("proto %s, server saw %s", resp.Proto, resp.Body)
	}
}

func TestPlainHTTPProxy(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s %s", r.Host, r.URL.RequestURI())
	}))
	defer target.Close()
	proxyURL, rec := netxtest.HTTPProxy(t, target.URL)

	c := newPlain(t, Options{Proxy: proxyURL})
	resp, err := c.Do(context.Background(), &Request{URL: "http://engine.test/search?q=1"})
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Body) != "engine.test /search?q=1" || resp.Header.Get("Via") != "netxtest" {
		t.Errorf("body %q, Via %q", resp.Body, resp.Header.Get("Via"))
	}
	if h := rec.Hosts(); len(h) != 1 || h[0] != "engine.test" {
		t.Errorf("proxy saw %v", h)
	}
}

func TestPlainSOCKS5Proxy(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s %s", r.Host, r.URL.RequestURI())
	}))
	defer target.Close()
	addr, rec := netxtest.SOCKS5(t, target.Listener.Addr().String())

	for _, scheme := range []string{"socks5", "socks5h"} {
		c := newPlain(t, Options{Proxy: scheme + "://" + addr, ForceIPv4: true})
		resp, err := c.Do(context.Background(), &Request{URL: "http://engine.test:8080/search?q=1"})
		if err != nil {
			t.Fatalf("%s: %v", scheme, err)
		}
		if string(resp.Body) != "engine.test:8080 /search?q=1" {
			t.Errorf("%s: body %q", scheme, resp.Body)
		}
	}
	// The proxy, not the client, resolves the name.
	if h := rec.Hosts(); len(h) != 2 || h[0] != "engine.test:8080" {
		t.Errorf("proxy saw %v", h)
	}
}

func TestPlainRedirectPrivacyAndSafety(t *testing.T) {
	// Two local servers on 127.0.0.1 (different ports): same IP, so the
	// redirect is followed, and Referer must be stripped.
	var gotReferer string
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReferer = r.Header.Get("Referer")
		io.WriteString(w, "ok")
	}))
	defer second.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, second.URL+"/dest", http.StatusFound)
	}))
	defer first.Close()

	c := newPlain(t, Options{})
	resp, err := c.Do(context.Background(), &Request{
		URL:    first.URL + "/search?q=my+secret+search",
		Header: http.Header{"Referer": {first.URL + "/home"}},
	})
	if err != nil {
		t.Fatalf("same-IP redirect: %v", err)
	}
	if string(resp.Body) != "ok" {
		t.Errorf("body = %q, want ok", resp.Body)
	}
	if gotReferer != "" {
		t.Errorf("Referer was sent on redirect: %q", gotReferer)
	}

	// Same-site redirect across subdomains (www.bing.test -> cn.bing.test)
	// via local HTTP proxy is followed and strips Referer; redirect to
	// another site (example.org) is refused with an error naming no URL.
	var proxyGotReferer string
	var evilHits atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Host == "www.bing.test" && r.URL.Path == "/same":
			http.Redirect(w, r, "http://cn.bing.test/landed", http.StatusFound)
		case r.Host == "cn.bing.test":
			proxyGotReferer = r.Header.Get("Referer")
			io.WriteString(w, "cn-ok")
		case r.Host == "www.bing.test" && r.URL.Path == "/other":
			http.Redirect(w, r, "http://example.org/steal?q=my+secret+search", http.StatusFound)
		case r.Host == "example.org":
			evilHits.Add(1)
			io.WriteString(w, "evil")
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()
	proxyURL, _ := netxtest.HTTPProxy(t, backend.URL)
	pc := newPlain(t, Options{Proxy: proxyURL})

	resp, err = pc.Do(context.Background(), &Request{URL: "http://www.bing.test/same?q=my+secret+search"})
	if err != nil {
		t.Fatalf("same-site subdomain redirect: %v", err)
	}
	if string(resp.Body) != "cn-ok" || proxyGotReferer != "" {
		t.Errorf("body=%q, Referer=%q", resp.Body, proxyGotReferer)
	}

	_, err = pc.Do(context.Background(), &Request{URL: "http://www.bing.test/other?q=my+secret+search"})
	if err == nil {
		t.Fatal("cross-site redirect was followed")
	}
	if evilHits.Load() != 0 {
		t.Error("cross-site host was contacted")
	}
	for _, leak := range []string{"example.org", "bing.test", "secret", "http://"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("refused redirect error names %q: %v", leak, err)
		}
	}

	// Redirect from https to http (even on the same host) is refused with
	// an error naming no URL.
	var plainHits atomic.Int32
	plainDst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		plainHits.Add(1)
		io.WriteString(w, "plain")
	}))
	defer plainDst.Close()
	tlsSrc := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plainDst.URL+"/downgraded?q=secret", http.StatusFound)
	}))
	defer tlsSrc.Close()

	pool := x509.NewCertPool()
	pool.AddCert(tlsSrc.Certificate())
	_, err = newPlain(t, Options{RootCAs: pool}).Do(context.Background(), &Request{URL: tlsSrc.URL + "/search?q=secret"})
	if err == nil {
		t.Fatal("https to http redirect was followed")
	}
	if plainHits.Load() != 0 {
		t.Error("http downgrade destination was contacted")
	}
	for _, leak := range []string{"http://", "https://", "127.0.0.1", "secret", "downgraded"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("https downgrade error names %q: %v", leak, err)
		}
	}
}

func TestSameSite(t *testing.T) {
	for _, tc := range []struct {
		first, next string
		want        bool
	}{
		{"www.bing.com", "cn.bing.com", true},
		{"bing.com", "www.bing.com", true},
		{"WWW.BING.COM", "cn.bing.com.", true},
		{"bing.com", "example.org", false},
		{"bing.com", "evilbing.com", false},
		{"localhost", "localhost", true},
		{"localhost", "evil.localhost", false},
		{"127.0.0.1", "127.0.0.1", true},
		{"127.0.0.1", "127.0.0.2", false},
		{"127.0.0.1", "::1", false},
		{"127.0.0.1", "localhost", false},
		{"::1", "0:0:0:0:0:0:0:1", true},
		{"", "bing.com", false},
	} {
		if got := sameSite(tc.first, tc.next); got != tc.want {
			t.Errorf("sameSite(%q, %q) = %v, want %v", tc.first, tc.next, got, tc.want)
		}
	}
}

func TestParseProxy(t *testing.T) {
	for _, s := range []string{"", "http://p:3128", "https://p", "socks5://u:pw@p:1080", "socks5h://p:1080"} {
		if _, err := ParseProxy(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	for _, s := range []string{"ftp://p", "p:3128", "socks4://p", "http://", "://x"} {
		if _, err := ParseProxy(s); err == nil {
			t.Errorf("%q: accepted", s)
		}
	}
	for _, s := range []string{
		"ftp://user:SecretPass@p",
		"http://user:SecretPass@proxy.example:badport",
		"http://user:SecretPass@proxy.example:8080/%ZZ",
		"http://user:SecretPass%ZZ@proxy.example:8080",
	} {
		_, err := ParseProxy(s)
		if err == nil {
			t.Errorf("%q: accepted", s)
			continue
		}
		if strings.Contains(err.Error(), "SecretPass") {
			t.Errorf("%q: password leaked in error: %v", s, err)
		}
	}
	if _, err := NewPlain(Options{Proxy: "ftp://p"}); err == nil {
		t.Error("NewPlain accepted a bad proxy")
	}
}

func TestForceIPv4(t *testing.T) {
	d := newBaseDialer(true)
	for in, want := range map[string]string{"tcp": "tcp4", "tcp6": "tcp4", "udp": "udp4", "tcp4": "tcp4", "unix": "unix"} {
		if got := d.network(in); got != want {
			t.Errorf("network(%q) = %q, want %q", in, got, want)
		}
	}
	if got := newBaseDialer(false).network("tcp"); got != "tcp" {
		t.Errorf("not forced: %q", got)
	}

	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("no IPv6 loopback here: %v", err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Listener = ln
	srv.Start()
	defer srv.Close()
	if _, err := newPlain(t, Options{}).Do(context.Background(), &Request{URL: srv.URL}); err != nil {
		t.Fatalf("IPv6 without ForceIPv4: %v", err)
	}
	if _, err := newPlain(t, Options{ForceIPv4: true}).Do(context.Background(), &Request{URL: srv.URL}); err == nil {
		t.Error("ForceIPv4 reached an IPv6 address")
	}
}

func TestPlainContextDeadline(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := newPlain(t, Options{}).Do(ctx, &Request{URL: srv.URL})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want DeadlineExceeded", err)
	}
}

func TestPlainBadRequest(t *testing.T) {
	c := newPlain(t, Options{})
	if _, err := c.Do(context.Background(), &Request{Method: "BAD METHOD", URL: "http://x"}); err == nil {
		t.Error("bad method accepted")
	}
	if _, err := c.Do(context.Background(), &Request{URL: "ftp://x/"}); err == nil {
		t.Error("ftp URL accepted")
	}
}

func TestCookieHeader(t *testing.T) {
	if got := CookieHeader(nil); got != "" {
		t.Errorf("nil: %q", got)
	}
	got := CookieHeader(map[string]string{"ui_lang": "en-us", "country": "all", "safesearch": "moderate"})
	if want := "country=all; safesearch=moderate; ui_lang=en-us"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestTokenStore(t *testing.T) {
	s := NewTokenStore()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }

	if _, ok := s.Get("mojeek"); ok {
		t.Fatal("empty store returned a token")
	}
	cookies := map[string]string{"chllg": "tok"}
	s.Set("mojeek", Token{Cookies: cookies, Expires: now.Add(time.Hour)})
	cookies["chllg"] = "changed"
	tok, ok := s.Get("mojeek")
	if !ok || tok.Cookies["chllg"] != "tok" {
		t.Fatalf("got %v %v", tok, ok)
	}
	tok.Cookies["chllg"] = "changed"
	if tok, _ := s.Get("mojeek"); tok.Cookies["chllg"] != "tok" {
		t.Error("Get returned the stored map")
	}

	now = now.Add(time.Hour)
	if _, ok := s.Get("mojeek"); ok {
		t.Error("expired token returned")
	}
	s.Set("mojeek", Token{Cookies: cookies, Expires: now.Add(time.Hour)})
	s.Delete("mojeek")
	if _, ok := s.Get("mojeek"); ok {
		t.Error("deleted token returned")
	}
	if (Token{Expires: now.Add(time.Hour)}).Valid(now) {
		t.Error("token with no cookies is valid")
	}
}

// A compressed page that never stops growing is cut at the cap. The client
// gives up once it has decoded MaxBodySize bytes: it does not read on, and
// it allocates a few times the cap, not what the server offers.
func TestPlainCompressedBodyIsCut(t *testing.T) {
	const giveUp = 2 << 30 // the server stops by itself after 2 GB
	var fed atomic.Int64   // bytes the server has compressed so far
	stopped := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(stopped)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Encoding", "gzip")
		zw := gzip.NewWriter(w)
		chunk := bytes.Repeat([]byte("<p>the same line again</p>\n"), 2048)
		for fed.Load() < giveUp && r.Context().Err() == nil {
			if _, err := zw.Write(chunk); err != nil {
				return
			}
			if err := zw.Flush(); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			fed.Add(int64(len(chunk)))
		}
	}))
	defer srv.Close()
	c := newPlain(t, Options{})

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	resp, err := c.Do(ctx, &Request{URL: srv.URL})
	runtime.ReadMemStats(&after)
	if !errors.Is(err, ErrBodyTooLarge) || resp != nil {
		t.Fatalf("err = %v, response %v; want ErrBodyTooLarge and none", err, resp != nil)
	}
	select {
	case <-stopped:
	case <-time.After(30 * time.Second):
		t.Fatal("the server is still sending: the client did not drop the connection")
	}
	if n := fed.Load(); n >= giveUp {
		t.Errorf("the server sent all %d MB: the client read the page whole", n>>20)
	} else {
		t.Logf("the server had compressed %d MB of page when the client stopped at %d MB", n>>20, MaxBodySize>>20)
	}
	// Reading 2 MB into a growing buffer allocates some 10 MB, and the
	// server's side of this test about as much again.
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 32*MaxBodySize {
		t.Errorf("the request allocated %d MB for a cap of %d MB", grew>>20, MaxBodySize>>20)
	}
}
