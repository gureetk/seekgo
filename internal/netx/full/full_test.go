// SPDX-License-Identifier: AGPL-3.0-or-later

package full

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"

	"github.com/gureetk/seekgo/internal/netx"
	"github.com/gureetk/seekgo/internal/netx/netxtest"
)

// testCA is a CA with one leaf certificate for localhost.
type testCA struct {
	cert       *x509.Certificate
	key        *ecdsa.PrivateKey
	certPEM    []byte
	leafPEM    []byte
	leafKeyPEM []byte
	leafTLS    tls.Certificate
	pool       *x509.CertPool
}

var (
	// sysCA is the only root in the test process's "host" roots
	// (SSL_CERT_FILE), so it covers the HTTP/3 path, which takes no
	// RootCAs. otherCA is trusted only through Options.RootCAs.
	sysCA, otherCA *testCA
	// wrongHost is a certificate from sysCA, a trusted root, for a host
	// name other than localhost.
	wrongHost tls.Certificate
)

func newTestCA(name string) (*testCA, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, err
	}
	ca := &testCA{cert: caCert, key: caKey}
	ca.certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	if ca.leafTLS, ca.leafPEM, ca.leafKeyPEM, err = ca.leaf("localhost"); err != nil {
		return nil, err
	}
	ca.pool = x509.NewCertPool()
	ca.pool.AddCert(caCert)
	return ca, nil
}

// leaf issues a server certificate for host, signed by the CA.
func (ca *testCA) leaf(host string) (tls.Certificate, []byte, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	c, err := tls.X509KeyPair(certPEM, keyPEM)
	return c, certPEM, keyPEM, err
}

func TestMain(m *testing.M) {
	var err error
	if sysCA, err = newTestCA("seekgo test system root"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if otherCA, err = newTestCA("seekgo test other root"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if wrongHost, _, _, err = sysCA.leaf("wrong.example"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	dir, err := os.MkdirTemp("", "netx-full-test")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	file := filepath.Join(dir, "roots.pem")
	if err := os.WriteFile(file, sysCA.certPEM, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// Go reads these once, on first use, so set them before anything
	// verifies a certificate.
	os.Setenv("SSL_CERT_FILE", file)
	os.Setenv("SSL_CERT_DIR", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// echoHandler answers with what the client sent, and serves the paths the
// tests need: /r/N redirect chains, /size?n= bodies, /enc?e= encodings.
func echoHandler(proto func(*http.Request) string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "proto=%s method=%s\n", proto(r), r.Method)
		for _, k := range []string{"User-Agent", "Accept-Encoding", "Accept-Language", "Cookie", "Sec-Ch-Ua", "Sec-Fetch-Site", "Referer", "X-Engine", "Content-Type"} {
			fmt.Fprintf(w, "%s=%s\n", k, r.Header.Get(k))
		}
		if r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			fmt.Fprintf(w, "body=%s\n", b)
		}
	})
	mux.HandleFunc("/r/", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/r/"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "hop" + strconv.Itoa(n), Value: "v" + strconv.Itoa(n)})
		if n == 0 {
			fmt.Fprintf(w, "done %s", proto(r))
			return
		}
		http.Redirect(w, r, "/r/"+strconv.Itoa(n-1), http.StatusFound)
	})
	mux.HandleFunc("/see-other", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "kl", Value: "wt-wt"})
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	mux.HandleFunc("/size", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		body := bytes.Repeat([]byte("a"), n)
		if r.URL.Query().Get("gzip") == "1" {
			w.Header().Set("Content-Encoding", "gzip")
			body = encode("gzip", body)
		}
		w.Write(body)
	})
	mux.HandleFunc("/enc", func(w http.ResponseWriter, r *http.Request) {
		e := r.URL.Query().Get("e")
		w.Header().Set("Content-Encoding", e)
		w.Write(encode(e, []byte("decoded with "+e)))
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(5 * time.Second):
		case <-r.Context().Done():
		}
	})
	return mux
}

func encode(e string, b []byte) []byte {
	var buf bytes.Buffer
	switch e {
	case "gzip":
		w := gzip.NewWriter(&buf)
		w.Write(b)
		w.Close()
	case "deflate":
		w := zlib.NewWriter(&buf)
		w.Write(b)
		w.Close()
	case "br":
		w := brotli.NewWriter(&buf)
		w.Write(b)
		w.Close()
	case "zstd":
		w, _ := zstd.NewWriter(&buf)
		w.Write(b)
		w.Close()
	default:
		return b
	}
	return buf.Bytes()
}

// startH2 starts an HTTP/2 TLS server on localhost with cert.
// It returns the base URL with the host name localhost.
func startH2(t *testing.T, cert tls.Certificate) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(echoHandler(func(r *http.Request) string { return r.Proto }))
	srv.EnableHTTP2 = true
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	return "https://localhost:" + port
}

func newClient(t *testing.T, opts netx.Options, h3 bool) *Client {
	t.Helper()
	c, err := New(opts, h3)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func do(t *testing.T, c *Client, r *netx.Request) *netx.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := c.Do(ctx, r)
	if err != nil {
		t.Fatalf("%s: %v", r.URL, err)
	}
	return resp
}

// firstH3Deadline is how long a test waits for the first answer from its
// own HTTP/3 server, longer than do's 10 s for a slow handshake on a
// loaded runner.
const firstH3Deadline = 20 * time.Second

// firstH3 makes a test's first request to its own HTTP/3 server on a new
// client, and retries it once on another new client. It returns the client
// that answered, for the test's later requests.
//
// On a loaded CI runner the first QUIC handshake with the test's server
// (golang.org/x/net/quic) sometimes never completes. Reproduced locally
// with the CPUs kept busy (2 runs in 40): the client resends its Initial
// packets after about 9 ms, before the server's answer arrives; the server
// then drops every Handshake packet the client sends as undecryptable,
// while the client counts the connection as up and waits for the answer
// to its request. Waiting 40 s did not help, so the retry opens a new
// connection. Only the test's own deadlines change: the client's
// timeouts are the product's.
func firstH3(t *testing.T, r *netx.Request) (*Client, *netx.Response) {
	t.Helper()
	var err error
	for attempt := 1; attempt <= 2; attempt++ {
		c := newClient(t, netx.Options{}, true)
		ctx, cancel := context.WithTimeout(context.Background(), firstH3Deadline)
		var resp *netx.Response
		resp, err = c.Do(ctx, r)
		cancel()
		if err == nil {
			return c, resp
		}
		t.Logf("%s, attempt %d: %v", r.URL, attempt, err)
	}
	t.Fatalf("%s: no answer in 2 attempts: %v", r.URL, err)
	return nil, nil
}

func TestFullHTTP2ProfileHeadersAndCookies(t *testing.T) {
	base := startH2(t, sysCA.leafTLS)
	c := newClient(t, netx.Options{UserAgent: "ignored/1"}, false)
	resp := do(t, c, &netx.Request{
		URL: base + "/search?q=x",
		Header: http.Header{
			"Accept-Language": {"en-GB,en;q=0.8"},
			"User-Agent":      {"engine-cannot-set-this"},
			"Accept-Encoding": {"identity"},
			"X-Engine":        {"brave"},
		},
		Cookies: map[string]string{"safesearch": "moderate", "country": "all"},
	})
	if resp.StatusCode != 200 || resp.Proto != "HTTP/2.0" {
		t.Fatalf("status %d, proto %q", resp.StatusCode, resp.Proto)
	}
	body := string(resp.Body)
	for _, want := range []string{
		"proto=HTTP/2.0 method=GET",
		"User-Agent=" + UserAgent,
		"Accept-Encoding=gzip, deflate, br, zstd",
		"Accept-Language=en-GB,en;q=0.8",
		"Cookie=country=all; safesearch=moderate",
		`Sec-Ch-Ua="Google Chrome";v="135"`,
		"Sec-Fetch-Site=none",
		"X-Engine=brave",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
	if resp.URL != base+"/search?q=x" {
		t.Errorf("URL = %q", resp.URL)
	}
	if c.Mode() != netx.ModeFull || c.HTTP3() {
		t.Error("mode")
	}
}

func TestFullHTTP3(t *testing.T) {
	base := startH3(t, sysCA.leafTLS)
	c, resp := firstH3(t, &netx.Request{URL: base + "/", Cookies: map[string]string{"ui_lang": "en-us"}})
	if resp.Proto != "HTTP/3.0" || !strings.Contains(string(resp.Body), "proto=HTTP/3.0") {
		t.Fatalf("proto %q, body:\n%s", resp.Proto, resp.Body)
	}
	if !strings.Contains(string(resp.Body), "Cookie=ui_lang=en-us") {
		t.Errorf("cookie not sent:\n%s", resp.Body)
	}
	// Redirect hops stay on HTTP/3, and their cookies are kept.
	resp = do(t, c, &netx.Request{URL: base + "/r/2"})
	if string(resp.Body) != "done HTTP/3.0" || len(resp.SetCookies) != 3 {
		t.Errorf("body %q, %d cookies", resp.Body, len(resp.SetCookies))
	}
	// Compressed bodies decode over HTTP/3 too.
	resp = do(t, c, &netx.Request{URL: base + "/enc?e=br"})
	if string(resp.Body) != "decoded with br" {
		t.Errorf("br over HTTP/3: %q", resp.Body)
	}
	if !c.HTTP3() {
		t.Error("HTTP3() false")
	}
}

func TestFullHTTP3VerifiesCertificates(t *testing.T) {
	base := startH3(t, otherCA.leafTLS)
	c := newClient(t, netx.Options{}, true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.Do(ctx, &netx.Request{URL: base + "/"}); err == nil {
		t.Error("HTTP/3 accepted a certificate from an untrusted root")
	}
}

func TestFullVerifiesCertificates(t *testing.T) {
	base := startH2(t, otherCA.leafTLS)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := newClient(t, netx.Options{}, false).Do(ctx, &netx.Request{URL: base + "/"}); err == nil {
		t.Fatal("accepted a certificate from an untrusted root")
	}
	resp := do(t, newClient(t, netx.Options{RootCAs: otherCA.pool}, false), &netx.Request{URL: base + "/"})
	if resp.StatusCode != 200 {
		t.Errorf("with RootCAs: status %d", resp.StatusCode)
	}
}

// A certificate from a trusted root, but for another host name, must be
// refused on both protocols. With the pinning bypass, this and the
// untrusted-root tests are what show that certificates are still checked.
// Keep all of them when azuretls-client is upgraded.
func TestFullRefusesWrongHostName(t *testing.T) {
	for _, h3 := range []bool{false, true} {
		t.Run(fmt.Sprintf("http3=%v", h3), func(t *testing.T) {
			var base string
			if h3 {
				base = startH3(t, wrongHost)
			} else {
				base = startH2(t, wrongHost)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := newClient(t, netx.Options{}, h3).Do(ctx, &netx.Request{URL: base + "/"})
			if err == nil {
				t.Fatal("accepted a certificate for another host name")
			}
			if !strings.Contains(err.Error(), "wrong.example") {
				t.Errorf("refused, but not for the host name: %v", err)
			}
		})
	}
}

func TestFullPostForm(t *testing.T) {
	base := startH2(t, sysCA.leafTLS)
	c := newClient(t, netx.Options{}, false)
	resp := do(t, c, &netx.Request{
		Method: http.MethodPost,
		URL:    base + "/form",
		Header: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}},
		Body:   []byte("q=rust&b="),
	})
	body := string(resp.Body)
	for _, want := range []string{"method=POST", "Content-Type=application/x-www-form-urlencoded", "body=q=rust&b="} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
}

func TestFullRedirects(t *testing.T) {
	base := startH2(t, sysCA.leafTLS)
	c := newClient(t, netx.Options{}, false)

	resp := do(t, c, &netx.Request{URL: base + "/r/5"})
	if string(resp.Body) != "done HTTP/2.0" || resp.URL != base+"/r/0" {
		t.Fatalf("body %q, URL %q", resp.Body, resp.URL)
	}
	var names []string
	for _, ck := range resp.SetCookies {
		names = append(names, ck.Name+"="+ck.Value)
	}
	if got, want := strings.Join(names, " "), "hop5=v5 hop4=v4 hop3=v3 hop2=v2 hop1=v1 hop0=v0"; got != want {
		t.Errorf("SetCookies = %q, want %q", got, want)
	}

	ctx := context.Background()
	if _, err := c.Do(ctx, &netx.Request{URL: base + "/r/6"}); !errors.Is(err, netx.ErrTooManyRedirects) {
		t.Errorf("6 redirects: err = %v", err)
	}

	resp = do(t, c, &netx.Request{Method: http.MethodPost, URL: base + "/see-other", NoRedirects: true})
	if resp.StatusCode != http.StatusSeeOther || len(resp.SetCookies) != 1 || resp.SetCookies[0].Value != "wt-wt" {
		t.Errorf("NoRedirects: status %d, cookies %v", resp.StatusCode, resp.SetCookies)
	}
}

func TestFullNoCookieJar(t *testing.T) {
	base := startH2(t, sysCA.leafTLS)
	c := newClient(t, netx.Options{}, false)
	do(t, c, &netx.Request{URL: base + "/r/0"}) // the server sets hop0
	resp := do(t, c, &netx.Request{URL: base + "/"})
	if !strings.Contains(string(resp.Body), "Cookie=\n") {
		t.Errorf("a cookie from an earlier response was sent:\n%s", resp.Body)
	}
}

func TestFullBodyCap(t *testing.T) {
	for _, h3 := range []bool{false, true} {
		t.Run(fmt.Sprintf("http3=%v", h3), func(t *testing.T) {
			var base string
			if h3 {
				base = startH3(t, sysCA.leafTLS)
			} else {
				base = startH2(t, sysCA.leafTLS)
			}
			var c *Client
			if !h3 {
				c = newClient(t, netx.Options{}, h3)
			}
			// Over HTTP/3 the bodies at the cap are sent gzipped, and the
			// plain one is kept under one QUIC flow-control window
			// (512 KiB). azuretls-client's Chrome profile advertises 6 MiB
			// per stream to the server while its QUIC stack enforces a
			// window that starts at 512 KiB, so a server that sends a big
			// plain body fast trips FLOW_CONTROL_ERROR. The cap itself is
			// the same code for both protocols.
			enc := ""
			if h3 {
				enc = "gzip=1&"
				var resp *netx.Response
				c, resp = firstH3(t, &netx.Request{URL: base + "/size?n=" + strconv.Itoa(256<<10)})
				if len(resp.Body) != 256<<10 {
					t.Errorf("256 KiB plain body: %d bytes", len(resp.Body))
				}
			}
			resp := do(t, c, &netx.Request{URL: base + "/size?" + enc + "n=" + strconv.Itoa(netx.MaxBodySize)})
			if len(resp.Body) != netx.MaxBodySize {
				t.Errorf("exactly the cap: %d bytes", len(resp.Body))
			}
			ctx := context.Background()
			if _, err := c.Do(ctx, &netx.Request{URL: base + "/size?" + enc + "n=" + strconv.Itoa(netx.MaxBodySize+1)}); !errors.Is(err, netx.ErrBodyTooLarge) {
				t.Errorf("one byte over: err = %v", err)
			}
			if _, err := c.Do(ctx, &netx.Request{URL: base + "/size?gzip=1&n=" + strconv.Itoa(4*netx.MaxBodySize)}); !errors.Is(err, netx.ErrBodyTooLarge) {
				t.Errorf("gzip bomb: err = %v", err)
			}
		})
	}
}

func TestFullEncodings(t *testing.T) {
	base := startH2(t, sysCA.leafTLS)
	c := newClient(t, netx.Options{}, false)
	for _, e := range []string{"gzip", "deflate", "br", "zstd"} {
		resp := do(t, c, &netx.Request{URL: base + "/enc?e=" + e})
		if string(resp.Body) != "decoded with "+e {
			t.Errorf("%s: %q", e, resp.Body)
		}
	}
}

func TestFullProxies(t *testing.T) {
	base := startH2(t, sysCA.leafTLS)
	target := strings.TrimPrefix(base, "https://")
	_, port, _ := net.SplitHostPort(target)
	targetAddr := "127.0.0.1:" + port

	httpProxy, httpRec := netxtest.HTTPProxy(t, "http://"+targetAddr)
	socks, socksRec := netxtest.SOCKS5(t, targetAddr)
	for name, proxy := range map[string]string{"http": httpProxy, "socks5": "socks5://" + socks} {
		c := newClient(t, netx.Options{Proxy: proxy, ForceIPv4: true}, false)
		resp := do(t, c, &netx.Request{URL: "https://localhost:" + port + "/"})
		if !strings.Contains(string(resp.Body), "proto=HTTP/2.0") {
			t.Errorf("%s: body %q", name, resp.Body)
		}
	}
	if h := httpRec.Hosts(); len(h) != 1 || h[0] != "localhost:"+port {
		t.Errorf("HTTP proxy saw %v", h)
	}
	if h := socksRec.Hosts(); len(h) != 1 || h[0] != "localhost:"+port {
		t.Errorf("SOCKS5 proxy saw %v", h)
	}

	if _, err := New(netx.Options{Proxy: httpProxy}, true); !errors.Is(err, ErrHTTP3Proxy) {
		t.Errorf("HTTP/3 with a proxy: err = %v", err)
	}
	if _, err := New(netx.Options{Proxy: "ftp://p"}, false); err == nil {
		t.Error("bad proxy accepted")
	}
}

func TestFullContextDeadline(t *testing.T) {
	base := startH2(t, sysCA.leafTLS)
	c := newClient(t, netx.Options{}, false)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := c.Do(ctx, &netx.Request{URL: base + "/slow"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want DeadlineExceeded", err)
	}
	if _, err := c.Do(context.Background(), &netx.Request{URL: "not a url"}); err == nil {
		t.Error("bad URL accepted")
	}
}

func TestOrderedHeaders(t *testing.T) {
	got := orderedHeaders(&netx.Request{
		Header: http.Header{
			"Referer":         {"https://search.brave.com/"},
			"Sec-Fetch-Site":  {"same-origin"},
			"User-Agent":      {"x"},
			"Accept-Encoding": {"identity"},
			"X-B":             {"2"},
			"X-A":             {"1"},
			"Cookie":          {"dropped=1"},
		},
		Cookies: map[string]string{"b": "2", "a": "1"},
	})
	var names []string
	vals := map[string]string{}
	for _, h := range got {
		names = append(names, h[0])
		vals[h[0]] = strings.Join(h[1:], ",")
	}
	want := "sec-ch-ua sec-ch-ua-mobile sec-ch-ua-platform upgrade-insecure-requests user-agent accept sec-fetch-site sec-fetch-mode sec-fetch-user sec-fetch-dest referer accept-encoding accept-language cookie x-a x-b priority"
	if g := strings.Join(names, " "); g != want {
		t.Errorf("order:\n got %s\nwant %s", g, want)
	}
	for k, v := range map[string]string{
		"user-agent":      UserAgent,
		"accept-encoding": "gzip, deflate, br, zstd",
		"sec-fetch-site":  "same-origin",
		"referer":         "https://search.brave.com/",
		"cookie":          "a=1; b=2",
	} {
		if vals[k] != v {
			t.Errorf("%s = %q, want %q", k, vals[k], v)
		}
	}
}

func TestDecodeBody(t *testing.T) {
	var raw bytes.Buffer
	fw, _ := newRawDeflate(&raw)
	fw.Write([]byte("raw deflate"))
	fw.Close()
	if b, err := decodeBody(&raw, "deflate"); err != nil || string(b) != "raw deflate" {
		t.Errorf("raw deflate: %q %v", b, err)
	}
	if b, err := decodeBody(strings.NewReader("plain"), "identity"); err != nil || string(b) != "plain" {
		t.Errorf("identity: %q %v", b, err)
	}
	if _, err := decodeBody(strings.NewReader("x"), "compress"); err == nil {
		t.Error("unsupported encoding accepted")
	}
	if _, err := decodeBody(strings.NewReader("not gzip"), "gzip"); err == nil {
		t.Error("bad gzip accepted")
	}
	bomb := encode("zstd", bytes.Repeat([]byte("z"), 3*netx.MaxBodySize))
	if _, err := decodeBody(bytes.NewReader(bomb), "zstd"); !errors.Is(err, netx.ErrBodyTooLarge) {
		t.Errorf("zstd bomb: %v", err)
	}
	bomb = encode("br", bytes.Repeat([]byte("b"), 3*netx.MaxBodySize))
	if _, err := decodeBody(bytes.NewReader(bomb), "br"); !errors.Is(err, netx.ErrBodyTooLarge) {
		t.Errorf("br bomb: %v", err)
	}
}

func newRawDeflate(w io.Writer) (*flate.Writer, error) {
	return flate.NewWriter(w, flate.DefaultCompression)
}
