// SPDX-License-Identifier: AGPL-3.0-or-later

package imgproxy

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Test images: the first bytes of each type, padded.
var (
	pngBytes  = append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), make([]byte, 64)...)
	jpegBytes = append([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0x10, 'J', 'F', 'I', 'F'}, make([]byte, 64)...)
	gifBytes  = append([]byte("GIF89a"), make([]byte, 64)...)
	webpBytes = append([]byte("RIFF\x24\x00\x00\x00WEBPVP8 "), make([]byte, 64)...)
	avifBytes = append([]byte("\x00\x00\x00\x1cftypmif1\x00\x00\x00\x00mif1avifmiaf"), make([]byte, 64)...)
)

// fakeResolver answers from a table. A host with several answers gives
// them in turn, one per lookup, to imitate DNS rebinding.
type fakeResolver struct {
	mu      sync.Mutex
	answers map[string][][]netip.Addr
	lookups []string
}

func (r *fakeResolver) LookupNetIP(_ context.Context, network, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lookups = append(r.lookups, host)
	seq := r.answers[host]
	if len(seq) == 0 {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	ans := seq[0]
	if len(seq) > 1 {
		r.answers[host] = seq[1:]
	}
	return ans, nil
}

func (r *fakeResolver) set(host string, answers ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ips []netip.Addr
	for _, a := range answers {
		ips = append(ips, netip.MustParseAddr(a))
	}
	r.answers[host] = append(r.answers[host], ips)
}

func (r *fakeResolver) lookupLog() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.lookups...)
}

// testNet stands in for the internet. Hosts resolve, through fakeResolver,
// to made-up public addresses, and the guard's last dial step routes those
// addresses to httptest servers. The guard itself runs unchanged, so a
// blocked address never reaches the dial step at all.
type testNet struct {
	t      *testing.T
	res    *fakeResolver
	mu     sync.Mutex
	routes map[netip.AddrPort]string
	dials  []string
}

func newTestNet(t *testing.T) *testNet {
	return &testNet{t: t, res: &fakeResolver{answers: map[string][][]netip.Addr{}}, routes: map[netip.AddrPort]string{}}
}

// serve starts handler as host on port 80, behind the public address ip,
// and returns the server.
func (n *testNet) serve(host, ip string, handler http.Handler) *httptest.Server {
	srv := httptest.NewServer(handler)
	n.t.Cleanup(srv.Close)
	n.route(host, ip, 80, srv.Listener.Addr().String())
	return srv
}

func (n *testNet) route(host, ip string, port uint16, real string) {
	n.res.set(host, ip)
	n.mu.Lock()
	n.routes[netip.AddrPortFrom(netip.MustParseAddr(ip), port)] = real
	n.mu.Unlock()
}

func (n *testNet) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	n.mu.Lock()
	n.dials = append(n.dials, addr)
	real, ok := n.routes[netip.MustParseAddrPort(addr)]
	n.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("testNet: no route to %s", addr)
	}
	var d net.Dialer
	return d.DialContext(ctx, network, real)
}

func (n *testNet) dialLog() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.dials...)
}

func (n *testNet) fetcher(roots *x509.CertPool) *fetcher {
	f := newFetcher(fetcherOptions{resolver: n.res, dial: n.dial, rootCAs: roots})
	n.t.Cleanup(f.transport.CloseIdleConnections)
	return f
}

func imageHandler(ct string, body []byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", ct)
		w.Write(body)
	})
}

// TestSSRF is the table from the plan's Phase 7: every case must be
// refused before any connection is made.
func TestSSRF(t *testing.T) {
	n := newTestNet(t)
	n.res.set("loopback.example", "127.0.0.1")
	n.res.set("loopback6.example", "::1")
	n.res.set("ten.example", "10.1.2.3")
	n.res.set("172.example", "172.16.5.4")
	n.res.set("192.example", "192.168.0.10")
	n.res.set("linklocal.example", "169.254.10.10")
	n.res.set("linklocal6.example", "fe80::1")
	n.res.set("metadata.example", "169.254.169.254")
	n.res.set("cgnat.example", "100.64.1.1")
	n.res.set("ula.example", "fd00::5")
	n.res.set("mapped.example", "::ffff:10.0.0.1")
	n.res.set("mapped-meta.example", "::ffff:169.254.169.254")
	n.res.set("nat64.example", "64:ff9b::a00:1")
	n.res.set("nat64-local.example", "64:ff9b:1::808:808")
	n.res.set("nat64-local-mixed.example", "151.101.1.69", "64:ff9b:1::a00:1")
	n.res.set("benchmark.example", "2001:2::1")
	n.res.set("mixed.example", "151.101.1.69", "10.0.0.1")
	n.res.set("multicast.example", "224.0.0.251")
	n.res.set("unspecified.example", "0.0.0.0")
	n.res.set("img.example", "151.101.1.69")
	f := n.fetcher(nil)

	cases := []struct{ name, target string }{
		{"loopback literal", "http://127.0.0.1/a.png"},
		{"loopback literal, other", "http://127.8.9.10/a.png"},
		{"loopback name", "http://loopback.example/a.png"},
		{"IPv6 loopback literal", "http://[::1]/a.png"},
		{"IPv6 loopback name", "http://loopback6.example/a.png"},
		{"RFC 1918 10/8", "http://10.0.0.1/a.png"},
		{"RFC 1918 10/8 name", "http://ten.example/a.png"},
		{"RFC 1918 172.16/12 name", "http://172.example/a.png"},
		{"RFC 1918 192.168/16 literal", "https://192.168.1.1/a.png"},
		{"RFC 1918 192.168/16 name", "http://192.example/a.png"},
		{"link-local literal", "http://169.254.1.1/a.png"},
		{"link-local name", "http://linklocal.example/a.png"},
		{"IPv6 link-local name", "http://linklocal6.example/a.png"},
		{"metadata literal", "http://169.254.169.254/latest/meta-data/"},
		{"metadata name", "http://metadata.example/latest/meta-data/"},
		{"CGNAT", "http://cgnat.example/a.png"},
		{"IPv6 unique local literal", "http://[fd00::1]/a.png"},
		{"IPv6 unique local name", "http://ula.example/a.png"},
		{"IPv6 multicast literal", "http://[ff02::1]/a.png"},
		{"IPv6 unspecified literal", "http://[::]/a.png"},
		{"IPv4-mapped loopback literal", "http://[::ffff:127.0.0.1]/a.png"},
		{"IPv4-mapped private literal", "http://[::ffff:a00:1]/a.png"},
		{"IPv4-mapped private name", "http://mapped.example/a.png"},
		{"IPv4-mapped metadata name", "http://mapped-meta.example/a.png"},
		{"NAT64 private", "http://nat64.example/a.png"},
		{"local-use NAT64 literal", "http://[64:ff9b:1::808:808]/a.png"},
		{"local-use NAT64 literal, private", "https://[64:ff9b:1::a00:1]/a.png"},
		{"local-use NAT64 name", "http://nat64-local.example/a.png"},
		{"local-use NAT64 among public answers", "http://nat64-local-mixed.example/a.png"},
		{"benchmarking literal", "http://[2001:2::1]/a.png"},
		{"benchmarking name", "https://benchmark.example/a.png"},
		{"public and private answers", "http://mixed.example/a.png"},
		{"multicast name", "http://multicast.example/a.png"},
		{"unspecified name", "http://unspecified.example/a.png"},
		{"disallowed port", "http://img.example:8080/a.png"},
		{"disallowed port on https", "https://img.example:22/a.png"},
		{"port zero", "http://img.example:0/a.png"},
		{"decimal address", "http://2130706433/a.png"},
		{"short address", "http://127.1/a.png"},
		{"hex address", "http://0x7f000001/a.png"},
		{"localhost", "http://localhost/a.png"},
		{"fullwidth localhost", "http://ｌｏｃａｌｈｏｓｔ/a.png"},
		{"single label", "http://metadata/computeMetadata/v1/"},
		{"zoned link-local", "http://[fe80::1%25eth0]/a.png"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := len(n.dialLog())
			img, err := f.Fetch(context.Background(), c.target)
			if !errors.Is(err, ErrBlocked) {
				t.Errorf("err = %v, want ErrBlocked", err)
			}
			if img != nil {
				t.Error("returned an image")
			}
			if got := n.dialLog()[before:]; len(got) != 0 {
				t.Errorf("dialled %v", got)
			}
			if code := status(err); code != http.StatusForbidden {
				t.Errorf("status %d, want 403", code)
			}
		})
	}

	for _, target := range []string{"file:///etc/passwd", "gopher://img.example/", "ftp://img.example/a.png", "http://user:pw@img.example/a.png"} {
		if _, err := f.Fetch(context.Background(), target); !errors.Is(err, ErrBadTarget) {
			t.Errorf("Fetch(%q) = %v, want ErrBadTarget", target, err)
		}
	}
}

func TestFetchServesAllowedTypes(t *testing.T) {
	n := newTestNet(t)
	var got http.Header
	var mu sync.Mutex
	images := map[string][]byte{"image/png": pngBytes, "image/jpeg": jpegBytes, "image/gif": gifBytes, "image/webp": webpBytes, "image/avif": avifBytes}
	n.serve("img.example", "151.101.1.69", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = r.Header.Clone()
		mu.Unlock()
		ct := r.URL.Query().Get("type")
		w.Header().Set("Content-Type", ct+"; charset=binary")
		if ct == "image/jpg" {
			ct = "image/jpeg"
		}
		w.Write(images[ct])
	}))
	f := n.fetcher(nil)

	for _, ct := range []string{"image/png", "image/jpeg", "image/gif", "image/webp", "image/avif", "image/jpg"} {
		img, err := f.Fetch(context.Background(), "http://img.example/i?type="+url.QueryEscape(ct))
		if err != nil {
			t.Errorf("%s: %v", ct, err)
			continue
		}
		want := mediaType(ct)
		if img.ContentType != want || !bytes.Equal(img.Body, images[want]) {
			t.Errorf("%s: got %s, %d bytes", ct, img.ContentType, len(img.Body))
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if got.Get("User-Agent") != DefaultUserAgent || got.Get("Accept") != acceptHeader {
		t.Errorf("request headers: %v", got)
	}
	for _, h := range []string{"Cookie", "Referer", "X-Forwarded-For", "Forwarded"} {
		if got.Get(h) != "" {
			t.Errorf("sent %s: %q", h, got.Get(h))
		}
	}
}

func TestFetchRefusesBadAnswers(t *testing.T) {
	n := newTestNet(t)
	mux := http.NewServeMux()
	mux.Handle("/html", imageHandler("text/html", []byte("<html><script>alert(1)</script>")))
	mux.Handle("/svg", imageHandler("image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)))
	mux.Handle("/none", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header()["Content-Type"] = nil
		w.Write(pngBytes)
	}))
	mux.Handle("/lying-png", imageHandler("image/png", []byte("<html>not a png</html>")))
	mux.Handle("/jpeg-as-png", imageHandler("image/png", jpegBytes))
	mux.Handle("/empty-png", imageHandler("image/png", nil))
	mux.Handle("/bad-mime", imageHandler("image/png; =", pngBytes))
	mux.Handle("/big-declared", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", fmt.Sprint(MaxBodyBytes+1))
		w.Write(pngBytes)
	}))
	mux.Handle("/big-chunked", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes)
		w.(http.Flusher).Flush() // no Content-Length: chunked
		chunk := make([]byte, 64<<10)
		for sent := len(pngBytes); sent <= MaxBodyBytes; sent += len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	mux.Handle("/exact-limit", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		body := make([]byte, MaxBodyBytes)
		copy(body, pngBytes)
		w.Write(body)
	}))
	mux.Handle("/missing", http.NotFoundHandler())
	mux.Handle("/error", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.WriteHeader(http.StatusInternalServerError)
		w.Write(pngBytes)
	}))
	n.serve("img.example", "151.101.1.69", mux)
	f := n.fetcher(nil)

	for path, want := range map[string]error{
		"/html":         ErrType,
		"/svg":          ErrType,
		"/none":         ErrType,
		"/lying-png":    ErrType,
		"/jpeg-as-png":  ErrType,
		"/empty-png":    ErrType,
		"/bad-mime":     ErrType,
		"/big-declared": ErrTooLarge,
		"/big-chunked":  ErrTooLarge,
		"/missing":      ErrUpstream,
		"/error":        ErrUpstream,
	} {
		img, err := f.Fetch(context.Background(), "http://img.example"+path)
		if !errors.Is(err, want) || img != nil {
			t.Errorf("%s: err = %v, want %v", path, err, want)
		}
		if code := status(err); code != http.StatusBadGateway {
			t.Errorf("%s: status %d, want 502", path, code)
		}
	}
	if img, err := f.Fetch(context.Background(), "http://img.example/exact-limit"); err != nil || len(img.Body) != MaxBodyBytes {
		t.Errorf("a body of exactly the limit was refused: %v", err)
	}
}

func TestFetchRedirects(t *testing.T) {
	n := newTestNet(t)
	var hops []http.Header
	var mu sync.Mutex
	mux := http.NewServeMux()
	redirect := func(to string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.SetCookie(w, &http.Cookie{Name: "track", Value: "me"})
			http.Redirect(w, r, to, http.StatusFound)
		})
	}
	mux.Handle("/to-private", redirect("http://internal.example/secret.png"))
	mux.Handle("/to-loopback", redirect("http://127.0.0.1/a.png"))
	mux.Handle("/to-metadata", redirect("http://169.254.169.254/latest/meta-data/"))
	mux.Handle("/to-mapped", redirect("http://[::ffff:192.168.1.1]/a.png"))
	mux.Handle("/to-port", redirect("http://cdn.example:8080/a.png"))
	mux.Handle("/to-file", redirect("file:///etc/passwd"))
	mux.Handle("/to-localhost", redirect("http://localhost/a.png"))
	mux.Handle("/to-cdn", redirect("http://cdn.example/a.png"))
	for i := 1; i <= 4; i++ {
		next := fmt.Sprintf("/chain%d", i-1)
		if i == 1 {
			next = "http://cdn.example/a.png"
		}
		mux.Handle(fmt.Sprintf("/chain%d", i), redirect(next))
	}
	n.serve("img.example", "151.101.1.69", mux)
	n.serve("cdn.example", "151.101.2.70", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hops = append(hops, r.Header.Clone())
		mu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes)
	}))
	n.res.set("internal.example", "10.0.0.5")
	f := n.fetcher(nil)

	for _, path := range []string{"/to-private", "/to-loopback", "/to-metadata", "/to-mapped", "/to-port", "/to-localhost"} {
		before := len(n.dialLog())
		if _, err := f.Fetch(context.Background(), "http://img.example"+path); !errors.Is(err, ErrBlocked) {
			t.Errorf("%s: err = %v, want ErrBlocked", path, err)
		}
		for _, d := range n.dialLog()[before:] {
			if !strings.HasPrefix(d, "151.101.1.69:") {
				t.Errorf("%s: dialled %s", path, d)
			}
		}
	}
	if _, err := f.Fetch(context.Background(), "http://img.example/to-file"); err == nil {
		t.Error("a redirect to file: was followed")
	}

	// A good redirect is followed, without the first host's cookie and
	// without a Referer.
	if _, err := f.Fetch(context.Background(), "http://img.example/to-cdn"); err != nil {
		t.Fatalf("redirect to a public host: %v", err)
	}
	mu.Lock()
	h := hops[len(hops)-1]
	mu.Unlock()
	if h.Get("Cookie") != "" || h.Get("Referer") != "" {
		t.Errorf("redirect hop sent Cookie %q, Referer %q", h.Get("Cookie"), h.Get("Referer"))
	}

	// At most three redirects.
	if _, err := f.Fetch(context.Background(), "http://img.example/chain3"); err != nil {
		t.Errorf("three redirects: %v", err)
	}
	if _, err := f.Fetch(context.Background(), "http://img.example/chain4"); err == nil || !strings.Contains(err.Error(), "redirects") {
		t.Errorf("four redirects: err = %v", err)
	}
}

// TestDNSRebinding checks that the guard connects to the address it
// checked, and that each new connection is checked again: a name that
// answers public first and loopback next cannot reach loopback.
func TestDNSRebinding(t *testing.T) {
	n := newTestNet(t)
	n.serve("rebind.example", "151.101.1.69", imageHandler("image/png", pngBytes))
	n.res.set("rebind.example", "127.0.0.1")
	f := n.fetcher(nil)

	if _, err := f.Fetch(context.Background(), "http://rebind.example/a.png"); err != nil {
		t.Fatalf("first fetch: %v", err)
	}
	if got := n.dialLog(); len(got) != 1 || got[0] != "151.101.1.69:80" {
		t.Fatalf("dialled %v, want only the checked address", got)
	}
	f.transport.CloseIdleConnections()
	if _, err := f.Fetch(context.Background(), "http://rebind.example/a.png"); !errors.Is(err, ErrBlocked) {
		t.Errorf("second fetch: err = %v, want ErrBlocked", err)
	}
	if got := n.dialLog(); len(got) != 1 {
		t.Errorf("dialled %v after the answer changed", got)
	}
	// One lookup per connection, all by the guard: net/http never
	// resolves the name a second time behind its back.
	if got := n.res.lookupLog(); len(got) != 2 {
		t.Errorf("lookups %v, want two", got)
	}
}

// TestHostNamesDialledAsChecked covers GO-2026-5026's class of bug: the
// name that is looked up and checked is the same ASCII name the request
// carries.
func TestHostNamesDialledAsChecked(t *testing.T) {
	n := newTestNet(t)
	var hosts []string
	var mu sync.Mutex
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hosts = append(hosts, r.Host)
		mu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes)
	})
	n.serve("xn--bcher-kva.example", "151.101.1.69", h)
	n.serve("img.example", "151.101.2.70", h)
	f := n.fetcher(nil)

	for target, want := range map[string]string{
		"http://bücher.example/a.png": "xn--bcher-kva.example",
		"http://BÜCHER.example/a.png": "xn--bcher-kva.example",
		"http://ｉｍｇ.example/a.png":    "img.example",
		"http://IMG.Example./a.png":   "img.example",
	} {
		before := len(n.res.lookupLog())
		f.transport.CloseIdleConnections()
		if _, err := f.Fetch(context.Background(), target); err != nil {
			t.Errorf("%s: %v", target, err)
			continue
		}
		if got := n.res.lookupLog()[before:]; len(got) != 1 || got[0] != want {
			t.Errorf("%s: looked up %v, want [%s]", target, got, want)
		}
		mu.Lock()
		if got := hosts[len(hosts)-1]; got != want {
			t.Errorf("%s: Host header %q, want %q", target, got, want)
		}
		mu.Unlock()
	}

	// The dialer refuses a host that skipped normalisation.
	g := &guard{resolver: n.res, dial: n.dial}
	if _, err := g.DialContext(context.Background(), "tcp", "bücher.example:80"); !errors.Is(err, ErrBlocked) {
		t.Errorf("dialer took a Unicode host: %v", err)
	}
	if _, err := g.DialContext(context.Background(), "udp", "img.example:80"); !errors.Is(err, ErrBlocked) {
		t.Errorf("dialer took udp: %v", err)
	}
	if _, err := g.DialContext(context.Background(), "tcp", "img.example:8080"); !errors.Is(err, ErrBlocked) {
		t.Errorf("dialer took port 8080: %v", err)
	}
}

func TestFetchTimeout(t *testing.T) {
	n := newTestNet(t)
	release := make(chan struct{})
	defer close(release)
	n.serve("slow.example", "151.101.1.69", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	f := n.fetcher(nil)
	f.timeout = 100 * time.Millisecond

	start := time.Now()
	_, err := f.Fetch(context.Background(), "http://slow.example/a.png")
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(start))
	}
	if code := status(err); code != http.StatusGatewayTimeout {
		t.Errorf("status %d, want 504 (err %v)", code, err)
	}
	if r := reason(err); r != "timeout" {
		t.Errorf("reason %q", r)
	}
}

func TestFetchConcurrencyCaps(t *testing.T) {
	n := newTestNet(t)
	release := make(chan struct{})
	var mu sync.Mutex
	inFlight, maxInFlight := 0, 0
	perHost, maxPerHost := map[string]int{}, map[string]int{}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		inFlight++
		perHost[r.Host]++
		maxInFlight = max(maxInFlight, inFlight)
		maxPerHost[r.Host] = max(maxPerHost[r.Host], perHost[r.Host])
		mu.Unlock()
		<-release
		mu.Lock()
		inFlight--
		perHost[r.Host]--
		mu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes)
	})
	const hosts, perEach = 6, 4
	for i := 0; i < hosts; i++ {
		n.serve(fmt.Sprintf("h%d.example", i), fmt.Sprintf("151.101.3.%d", i+1), h)
	}
	f := n.fetcher(nil)

	var wg sync.WaitGroup
	var failed atomic.Int32
	for i := 0; i < hosts*perEach; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := f.Fetch(context.Background(), fmt.Sprintf("http://h%d.example/%d.png", i%hosts, i)); err != nil {
				failed.Add(1)
				t.Errorf("fetch %d: %v", i, err)
			}
		}(i)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		cur := inFlight
		mu.Unlock()
		if cur >= MaxConcurrent || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // give any fetch over the cap time to show up
	mu.Lock()
	if inFlight != MaxConcurrent {
		t.Errorf("%d fetches in flight, want %d", inFlight, MaxConcurrent)
	}
	mu.Unlock()
	close(release)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if maxInFlight != MaxConcurrent {
		t.Errorf("at most %d fetches at once, want %d", maxInFlight, MaxConcurrent)
	}
	for host, m := range maxPerHost {
		if m > MaxPerHost {
			t.Errorf("%s: %d fetches at once, want at most %d", host, m, MaxPerHost)
		}
	}
	f.limit.mu.Lock()
	if len(f.limit.hosts) != 0 {
		t.Errorf("limiter kept %d idle hosts", len(f.limit.hosts))
	}
	f.limit.mu.Unlock()
}

func TestFetchQueueTimeout(t *testing.T) {
	n := newTestNet(t)
	release := make(chan struct{})
	started := make(chan struct{}, MaxPerHost)
	n.serve("busy.example", "151.101.1.69", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-release
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes)
	}))
	f := n.fetcher(nil)
	f.queueTimeout = 50 * time.Millisecond

	var wg sync.WaitGroup
	for i := 0; i < MaxPerHost; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f.Fetch(context.Background(), "http://busy.example/a.png")
		}()
	}
	for i := 0; i < MaxPerHost; i++ {
		<-started
	}
	_, err := f.Fetch(context.Background(), "http://busy.example/b.png")
	if !errors.Is(err, ErrBusy) || status(err) != http.StatusServiceUnavailable {
		t.Errorf("err = %v (status %d), want ErrBusy and 503", err, status(err))
	}
	close(release)
	wg.Wait()
}

func TestFetchHTTPS(t *testing.T) {
	n := newTestNet(t)
	srv := httptest.NewTLSServer(imageHandler("image/webp", webpBytes))
	t.Cleanup(srv.Close)
	// httptest's certificate names example.com.
	n.route("example.com", "151.101.1.69", 443, srv.Listener.Addr().String())
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())

	img, err := n.fetcher(roots).Fetch(context.Background(), "https://example.com/a.webp")
	if err != nil || img.ContentType != "image/webp" {
		t.Fatalf("got %v, %v", img, err)
	}
	// Without the test root, the certificate is refused.
	if _, err := n.fetcher(nil).Fetch(context.Background(), "https://example.com/a.webp"); err == nil {
		t.Error("an untrusted certificate was accepted")
	}
}

func TestProxyServesImages(t *testing.T) {
	n := newTestNet(t)
	n.serve("img.example", "151.101.1.69", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write(pngBytes)
		default:
			w.Header().Set("Content-Type", "image/svg+xml")
			io.WriteString(w, "<svg/>")
		}
	}))
	n.res.set("private.example", "192.168.1.20")
	var logs bytes.Buffer
	p, err := newProxy(Options{Secret: "proxy test secret", Log: newTestLogger(&logs)},
		fetcherOptions{resolver: n.res, dial: n.dial})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.fetch.transport.CloseIdleConnections)
	sign := func(target string) string {
		s, err := p.Sign(target)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	serve := func(target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		return w
	}

	w := serve(sign("http://img.example/a.png"))
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), pngBytes) {
		t.Fatalf("status %d, %d bytes", w.Code, w.Body.Len())
	}
	for k, v := range map[string]string{
		"Content-Type":           "image/png",
		"Content-Length":         fmt.Sprint(len(pngBytes)),
		"Cache-Control":          CacheControl,
		"X-Content-Type-Options": "nosniff",
	} {
		if got := w.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if w.Header().Get("Set-Cookie") != "" {
		t.Error("the proxy set a cookie")
	}

	for target, want := range map[string]int{
		sign("http://img.example/b.svg"):        http.StatusBadGateway,
		sign("http://private.example/a.png"):    http.StatusForbidden,
		sign("http://169.254.169.254/a.png"):    http.StatusForbidden,
		sign("http://img.example:8080/a.png"):   http.StatusForbidden,
		"/img?u=aHR0cDovLzEyNy4wLjAuMS8&s=AAAA": http.StatusForbidden,
		"/img":                                  http.StatusBadRequest,
	} {
		w := serve(target)
		if w.Code != want {
			t.Errorf("%s: status %d, want %d", target, w.Code, want)
		}
		if w.Header().Get("Content-Type") == "image/svg+xml" {
			t.Errorf("%s: served SVG", target)
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: no nosniff", target)
		}
	}
	if strings.Contains(logs.String(), "a.png") || strings.Contains(logs.String(), "b.svg") {
		t.Errorf("the log holds image paths:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "host=private.example") || !strings.Contains(logs.String(), "reason=blocked") {
		t.Errorf("the log lacks the failure:\n%s", logs.String())
	}
}

// Options.UserAgent replaces DefaultUserAgent.
func TestProxyUserAgentOption(t *testing.T) {
	n := newTestNet(t)
	var mu sync.Mutex
	var ua string
	n.serve("img.example", "151.101.1.69", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ua = r.Header.Get("User-Agent")
		mu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes)
	}))
	p, err := newProxy(Options{Secret: "ua test secret", UserAgent: "Seekgo-test/1"}, fetcherOptions{resolver: n.res, dial: n.dial})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.fetch.transport.CloseIdleConnections)
	u, err := p.Sign("http://img.example/a.png")
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, u, nil))
	mu.Lock()
	defer mu.Unlock()
	if w.Code != http.StatusOK || ua != "Seekgo-test/1" {
		t.Errorf("status %d, User-Agent %q", w.Code, ua)
	}
}

func TestReadBody(t *testing.T) {
	// Known Content-Length matching body allocates one buffer of len+1.
	want := make([]byte, 128<<10)
	copy(want, jpegBytes)
	want[len(want)-1] = 0xD9
	got, err := readBody(bytes.NewReader(want), int64(len(want)))
	if err != nil {
		t.Fatalf("exact length: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("exact length: body mismatch")
	}
	if cap(got) != len(want)+1 {
		t.Errorf("exact length: cap = %d, want %d (single allocation)", cap(got), len(want)+1)
	}

	// Lying short Content-Length still reads the rest up to MaxBodyBytes+1.
	got, err = readBody(bytes.NewReader(want), 16)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("short header: len=%d, err=%v", len(got), err)
	}

	// Body larger than MaxBodyBytes is capped at MaxBodyBytes+1 regardless of Content-Length.
	tooBig := make([]byte, MaxBodyBytes+100)
	for _, cl := range []int64{-1, 16, MaxBodyBytes} {
		got, err := readBody(bytes.NewReader(tooBig), cl)
		if err != nil {
			t.Fatalf("cl=%d: err = %v", cl, err)
		}
		if len(got) != MaxBodyBytes+1 {
			t.Errorf("cl=%d: len = %d, want %d", cl, len(got), MaxBodyBytes+1)
		}
	}

	// Zero Content-Length with empty body.
	got, err = readBody(bytes.NewReader(nil), 0)
	if err != nil || len(got) != 0 {
		t.Errorf("zero length: len=%d, err=%v", len(got), err)
	}
}
