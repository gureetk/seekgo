// SPDX-License-Identifier: AGPL-3.0-or-later

package imgproxy

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeClock is a settable clock for the cache's TTL.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func openTestCache(t *testing.T, dir string, clock *fakeClock) *Cache {
	t.Helper()
	c := OpenCache(dir, discard())
	if c == nil {
		t.Fatal("OpenCache returned nil for a writable directory")
	}
	if clock != nil {
		c.now = clock.now
	}
	return c
}

// image returns a valid PNG of exactly n bytes, distinct per seed.
func image(n int, seed byte) *Image {
	body := make([]byte, n)
	copy(body, pngBytes)
	body[n-1] = seed
	return &Image{ContentType: "image/png", Body: body}
}

func TestCacheRoundTrip(t *testing.T) {
	dir := t.TempDir()
	c := openTestCache(t, dir, nil)
	const target = "https://tse1.mm.bing.net/th?id=OIP.abc"
	if _, ok := c.Get(target); ok {
		t.Fatal("hit on an empty cache")
	}
	want := image(500, 1)
	c.Put(target, want)
	got, ok := c.Get(target)
	if !ok || got.ContentType != want.ContentType || !bytes.Equal(got.Body, want.Body) {
		t.Fatalf("Get after Put = %v, %v", got, ok)
	}
	// The file is named by the SHA-256 of the URL, under the img
	// subdirectory, sharded by its first two hex digits.
	key := cacheKey(target)
	file, err := os.ReadFile(filepath.Join(dir, "img", key[:2], key))
	if err != nil {
		t.Errorf("cache file: %v", err)
	}
	// It holds the type, a newline, then the image, and nothing else.
	if !bytes.Equal(file, encodeEntry(want)) || !bytes.HasPrefix(file, []byte(want.ContentType+"\n")) {
		t.Errorf("cache file is %d bytes, starting %q; want %d bytes", len(file), file[:min(len(file), 16)], len(encodeEntry(want)))
	}
	if n, size := c.Size(); n != 1 || size != int64(len(encodeEntry(want))) || size != entrySize(want) {
		t.Errorf("Size = %d, %d", n, size)
	}
	// Overwriting one key does not count it twice.
	c.Put(target, image(700, 2))
	if n, size := c.Size(); n != 1 || size != int64(len(encodeEntry(image(700, 2)))) {
		t.Errorf("after overwrite: Size = %d, %d", n, size)
	}
}

// Put writes the image as it is, without joining it to its type line in
// a second buffer first: with several fetches being cached at once, that
// copy doubled what the proxy held.
func TestCachePutDoesNotCopyTheImage(t *testing.T) {
	c := openTestCache(t, t.TempDir(), nil)
	img := image(1<<20, 3)
	c.Put("https://img.example/warm-up", image(1<<20, 4)) // directories, the index
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	c.Put("https://img.example/large", img)
	runtime.ReadMemStats(&after)
	if grew := after.TotalAlloc - before.TotalAlloc; grew > uint64(len(img.Body))/4 {
		t.Errorf("Put allocated %d bytes for an image of %d", grew, len(img.Body))
	}
	got, ok := c.Get("https://img.example/large")
	if !ok || got.ContentType != img.ContentType || !bytes.Equal(got.Body, img.Body) {
		t.Fatal("the image did not come back whole")
	}
}

func TestCacheTTL(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)}
	c := openTestCache(t, t.TempDir(), clock)
	const target = "https://example.com/a.png"
	c.Put(target, image(100, 1))

	clock.advance(CacheTTL - time.Minute)
	if _, ok := c.Get(target); !ok {
		t.Error("a 6-day-old entry expired")
	}
	clock.advance(2 * time.Minute)
	if _, ok := c.Get(target); ok {
		t.Error("a 7-day-old entry was served")
	}
	key := cacheKey(target)
	if _, err := os.Stat(c.path(key)); !os.IsNotExist(err) {
		t.Errorf("expired file still on disk: %v", err)
	}
	if n, size := c.Size(); n != 0 || size != 0 {
		t.Errorf("Size = %d, %d after expiry", n, size)
	}
}

func TestCacheEvictsOldestFirst(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)}
	c := openTestCache(t, t.TempDir(), clock)
	entry := int64(len(encodeEntry(image(290, 0)))) // 300 bytes
	c.maxBytes, c.lowWater = 4*entry, 3*entry

	targets := []string{"https://a.example/1", "https://a.example/2", "https://a.example/3", "https://a.example/4", "https://a.example/5"}
	for i, tg := range targets {
		c.Put(tg, image(290, byte(i)))
		clock.advance(time.Second)
	}
	// The fifth Put took the total over the cap of four, so eviction ran
	// down to three, oldest first.
	for i, tg := range targets {
		_, ok := c.Get(tg)
		if want := i >= 2; ok != want {
			t.Errorf("entry %d present = %v, want %v", i+1, ok, want)
		}
		if _, err := os.Stat(c.path(cacheKey(tg))); (err == nil) != (i >= 2) {
			t.Errorf("entry %d on disk: %v", i+1, err)
		}
	}
	if n, size := c.Size(); n != 3 || size != 3*entry {
		t.Errorf("Size = %d, %d, want 3, %d", n, size, 3*entry)
	}
	// An image bigger than the whole cache is not stored.
	c.Put("https://a.example/huge", image(int(5*entry), 9))
	if _, ok := c.Get("https://a.example/huge"); ok {
		t.Error("an entry over the cap was stored")
	}
}

func TestCacheReopen(t *testing.T) {
	dir := t.TempDir()
	clock := &fakeClock{t: time.Now()}
	c := openTestCache(t, dir, clock)
	c.Put("https://example.com/fresh.png", image(100, 1))
	c.Put("https://example.com/old.png", image(100, 2))
	old := c.path(cacheKey("https://example.com/old.png"))
	past := time.Now().Add(-CacheTTL - time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	leftover := filepath.Join(dir, "img", "ab", ".tmp-12345")
	os.MkdirAll(filepath.Dir(leftover), 0o750)
	os.WriteFile(leftover, []byte("half a write"), 0o640)
	stray := filepath.Join(dir, "img", "notes.txt")
	os.WriteFile(stray, []byte("not ours"), 0o640)

	c2 := openTestCache(t, dir, nil)
	if _, ok := c2.Get("https://example.com/fresh.png"); !ok {
		t.Error("a fresh entry was lost on reopen")
	}
	if _, ok := c2.Get("https://example.com/old.png"); ok {
		t.Error("an expired entry was served after reopen")
	}
	for _, p := range []string{old, leftover} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s survived the scan: %v", p, err)
		}
	}
	if _, err := os.Stat(stray); err != nil {
		t.Errorf("the scan removed a file it does not own: %v", err)
	}
	if n, _ := c2.Size(); n != 1 {
		t.Errorf("reopened cache holds %d entries, want 1", n)
	}
}

func TestCacheRefusesDamagedFiles(t *testing.T) {
	c := openTestCache(t, t.TempDir(), nil)
	for name, data := range map[string]string{
		"html":      "image/png\n<html><script>alert(1)</script>",
		"svg":       "image/svg+xml\n<svg/>",
		"no type":   string(pngBytes),
		"empty":     "",
		"wrong png": "image/png\n" + string(jpegBytes),
	} {
		target := "https://example.com/" + name
		c.Put(target, image(100, 1))
		if err := os.WriteFile(c.path(cacheKey(target)), []byte(data), 0o640); err != nil {
			t.Fatal(err)
		}
		if img, ok := c.Get(target); ok {
			t.Errorf("%s: served %q", name, img.ContentType)
		}
		if _, err := os.Stat(c.path(cacheKey(target))); !os.IsNotExist(err) {
			t.Errorf("%s: damaged file kept", name)
		}
	}
}

// unwritableDir returns a cache_dir that cannot be used even by root: a
// path whose parent is a regular file.
func unwritableDir(t *testing.T) string {
	f := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(f, []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(f, "cache")
}

func TestCacheUnwritableDirectory(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	c := OpenCache(unwritableDir(t), log)
	if c != nil {
		t.Fatal("OpenCache returned a cache for an unwritable directory")
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "without a disk cache") {
		t.Errorf("no warning logged:\n%s", logs.String())
	}
	// A nil cache is a cache that is off.
	c.Put("https://example.com/a.png", image(100, 1))
	if _, ok := c.Get("https://example.com/a.png"); ok {
		t.Error("a nil cache hit")
	}
	if n, size := c.Size(); n != 0 || size != 0 {
		t.Error("a nil cache has a size")
	}

	logs.Reset()
	if OpenCache("", log) != nil || strings.Contains(logs.String(), "WARN") {
		t.Errorf("an empty cache_dir: %s", logs.String())
	}
}

func TestCacheWriteFailureIsSoft(t *testing.T) {
	var logs bytes.Buffer
	dir := t.TempDir()
	c := OpenCache(dir, slog.New(slog.NewTextHandler(&logs, nil)))
	if c == nil {
		t.Fatal("no cache")
	}
	// The directory goes away under the running server.
	os.RemoveAll(filepath.Join(dir, "img"))
	os.WriteFile(filepath.Join(dir, "img"), []byte("in the way"), 0o640)

	for i := 0; i < 3; i++ {
		c.Put("https://example.com/a.png", image(100, byte(i)))
	}
	if _, ok := c.Get("https://example.com/a.png"); ok {
		t.Error("hit after failed writes")
	}
	if got := strings.Count(logs.String(), "image cache write failed"); got != 1 {
		t.Errorf("%d write warnings, want 1 a minute:\n%s", got, logs.String())
	}
}

func TestProxyUsesCache(t *testing.T) {
	n := newTestNet(t)
	var hits atomic.Int32
	n.serve("img.example", "151.101.1.69", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/gif")
		w.Write(gifBytes)
	}))
	p, err := newProxy(Options{Secret: "cache test secret", CacheDir: t.TempDir()}, fetcherOptions{resolver: n.res, dial: n.dial})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.fetch.transport.CloseIdleConnections)
	signed, _ := p.Sign("http://img.example/a.gif")
	for i := 0; i < 3; i++ {
		w := httptest.NewRecorder()
		p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, signed, nil))
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/gif" ||
			w.Header().Get("X-Content-Type-Options") != "nosniff" || !bytes.Equal(w.Body.Bytes(), gifBytes) {
			t.Errorf("request %d: %d %v", i, w.Code, w.Header())
		}
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("upstream hit %d times, want 1", got)
	}
	// A failed fetch is not cached.
	bad, _ := p.Sign("http://img.example:8080/a.gif")
	w := httptest.NewRecorder()
	p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, bad, nil))
	if _, ok := p.cache.Get("http://img.example:8080/a.gif"); ok || w.Code != http.StatusForbidden {
		t.Errorf("refused fetch: status %d, cached %v", w.Code, ok)
	}
}

// TestProxyServesWithUnwritableCache is the plan's Phase 7 check: an
// unwritable cache directory logs a warning and the proxy still serves.
func TestProxyServesWithUnwritableCache(t *testing.T) {
	n := newTestNet(t)
	n.serve("img.example", "151.101.1.69", imageHandler("image/jpeg", jpegBytes))
	var logs bytes.Buffer
	p, err := newProxy(Options{Secret: "cache test secret", CacheDir: unwritableDir(t), Log: newTestLogger(&logs)},
		fetcherOptions{resolver: n.res, dial: n.dial})
	if err != nil {
		t.Fatalf("an unwritable cache stopped the proxy: %v", err)
	}
	t.Cleanup(p.fetch.transport.CloseIdleConnections)
	if !strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("no warning:\n%s", logs.String())
	}
	signed, _ := p.Sign("http://img.example/a.jpg")
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, signed, nil))
		if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), jpegBytes) {
			t.Errorf("request %d: status %d", i, w.Code)
		}
	}
}

func TestCacheConcurrentUse(t *testing.T) {
	c := openTestCache(t, t.TempDir(), nil)
	entry := int64(len(encodeEntry(image(200, 0))))
	c.maxBytes, c.lowWater = 20*entry, 15*entry
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				tg := "https://example.com/" + string(rune('a'+g)) + "/" + string(rune('a'+i%26))
				c.Put(tg, image(200, byte(i)))
				c.Get(tg)
			}
		}(g)
	}
	wg.Wait()
	n, size := c.Size()
	if size > c.maxBytes || int64(n)*entry != size {
		t.Errorf("Size = %d entries, %d bytes; cap %d", n, size, c.maxBytes)
	}
	var onDisk int64
	filepath.WalkDir(c.dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			info, _ := d.Info()
			onDisk += info.Size()
		}
		return nil
	})
	if onDisk != size {
		t.Errorf("%d bytes on disk, index says %d", onDisk, size)
	}
}

func TestProxyStreamCacheChecks(t *testing.T) {
	n := newTestNet(t)
	var hits atomic.Int32
	n.serve("img.example", "151.101.1.69", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes)
	}))
	p, err := newProxy(Options{Secret: "stream test secret", CacheDir: t.TempDir()}, fetcherOptions{resolver: n.res, dial: n.dial})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.fetch.transport.CloseIdleConnections)

	const target = "http://img.example/a.png"
	signed, _ := p.Sign(target)

	// Warm the cache.
	w := httptest.NewRecorder()
	p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, signed, nil))
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), pngBytes) || hits.Load() != 1 {
		t.Fatalf("warm: code=%d hits=%d", w.Code, hits.Load())
	}

	// Damaged, oversized, and long-type-line cache files are dropped and
	// trigger a fresh upstream fetch instead of serving bad data.
	oversized := append([]byte("image/png\n"), make([]byte, MaxBodyBytes+1)...)
	copy(oversized[len("image/png\n"):], pngBytes)
	longType := append([]byte(strings.Repeat("a", 65)+"\n"), pngBytes...)
	badFiles := map[string][]byte{
		"wrong magic":    []byte("image/png\nnot a png"),
		"oversized body": oversized,
		"long type line": longType,
	}
	wantHits := int32(1)
	for name, data := range badFiles {
		if err := os.WriteFile(p.cache.path(cacheKey(target)), data, 0o640); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, signed, nil))
		wantHits++
		if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), pngBytes) || hits.Load() != wantHits {
			t.Errorf("%s: code=%d len=%d hits=%d, want 200 %d %d", name, w.Code, w.Body.Len(), hits.Load(), len(pngBytes), wantHits)
		}
	}
}

type discardResponseWriter struct {
	h http.Header
	n int64
}

func (d *discardResponseWriter) Header() http.Header { return d.h }
func (d *discardResponseWriter) WriteHeader(int)     {}
func (d *discardResponseWriter) Write(p []byte) (int, error) {
	d.n += int64(len(p))
	return len(p), nil
}

func TestProxyStreamsCacheWithoutFullAlloc(t *testing.T) {
	n := newTestNet(t)
	p, err := newProxy(Options{Secret: "stream alloc secret", CacheDir: t.TempDir()}, fetcherOptions{resolver: n.res, dial: n.dial})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.fetch.transport.CloseIdleConnections)

	const target = "http://img.example/large.png"
	img := image(1<<20, 7)
	p.cache.Put(target, img)
	signed, _ := p.Sign(target)

	// Warm up one request, then measure allocations on the next hit.
	req := httptest.NewRequest(http.MethodGet, signed, nil)
	p.ServeHTTP(&discardResponseWriter{h: http.Header{}}, req)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	dw := &discardResponseWriter{h: http.Header{}}
	p.ServeHTTP(dw, req)
	runtime.ReadMemStats(&after)

	if dw.n != int64(len(img.Body)) {
		t.Fatalf("wrote %d bytes, want %d", dw.n, len(img.Body))
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > uint64(len(img.Body))/4 {
		t.Errorf("streaming cache hit allocated %d bytes for an image of %d", grew, len(img.Body))
	}
}

func TestProxySharesConcurrentFetch(t *testing.T) {
	n := newTestNet(t)
	var hits atomic.Int32
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	canceled := make(chan struct{}, 4)
	n.serve("img.example", "151.101.1.69", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		started <- struct{}{}
		select {
		case <-release:
			w.Header().Set("Content-Type", "image/png")
			w.Write(pngBytes)
		case <-r.Context().Done():
			canceled <- struct{}{}
		}
	}))
	p, err := newProxy(Options{Secret: "shared fetch secret", CacheDir: t.TempDir()}, fetcherOptions{resolver: n.res, dial: n.dial})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.fetch.transport.CloseIdleConnections)

	// 1. Five concurrent requests for the same uncached URL share one fetch.
	// The first caller cancels while others wait; it stops waiting and the
	// shared fetch still completes for the remaining callers.
	signed, _ := p.Sign("http://img.example/shared.png")
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	done1 := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, signed, nil).WithContext(ctx1))
		done1 <- w.Code
	}()
	<-started

	var wg sync.WaitGroup
	codes := make([]int, 4)
	bodies := make([][]byte, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w := httptest.NewRecorder()
			p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, signed, nil))
			codes[i] = w.Code
			bodies[i] = w.Body.Bytes()
		}(i)
	}
	// Wait until the other callers have joined the same flight.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		fl := p.flights["http://img.example/shared.png"]
		nWait := 0
		if fl != nil {
			nWait = fl.waiters
		}
		p.mu.Unlock()
		if nWait == 5 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel1()
	select {
	case <-done1:
	case <-time.After(2 * time.Second):
		t.Fatal("first caller did not stop waiting after cancellation")
	}
	close(release)
	wg.Wait()
	if got := hits.Load(); got != 1 {
		t.Errorf("upstream hits = %d, want 1", got)
	}
	for i := range codes {
		if codes[i] != http.StatusOK || !bytes.Equal(bodies[i], pngBytes) {
			t.Errorf("waiter %d: code=%d len=%d", i, codes[i], len(bodies[i]))
		}
	}
	if _, ok := p.cache.Get("http://img.example/shared.png"); !ok {
		t.Error("shared fetch result was not cached")
	}

	// 2. When every waiter cancels, the underlying fetch is cancelled too.
	release = make(chan struct{})
	signed2, _ := p.Sign("http://img.example/cancel-all.png")
	ctxA, cancelA := context.WithCancel(context.Background())
	doneA := make(chan struct{})
	go func() {
		defer close(doneA)
		w := httptest.NewRecorder()
		p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, signed2, nil).WithContext(ctxA))
	}()
	<-started
	cancelA()
	select {
	case <-doneA:
	case <-time.After(2 * time.Second):
		t.Fatal("caller did not exit after cancel")
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream fetch was not cancelled after last waiter left")
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestProxyFetchPanic(t *testing.T) {
	const panicType = "image/x-test-panic"
	imageTypes[panicType] = func([]byte) bool { panic("boom in image check") }
	t.Cleanup(func() { delete(imageTypes, panicType) })

	n := newTestNet(t)
	var sharedHits atomic.Int32
	sharedStarted := make(chan struct{}, 4)
	sharedRelease := make(chan struct{})
	n.serve("panic.example", "151.101.1.69", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/secret-thumb-path/item.img":
			w.Header().Set("Content-Type", panicType)
			w.Write([]byte("trigger"))
		case "/shared-panic-path/item.img":
			sharedHits.Add(1)
			sharedStarted <- struct{}{}
			<-sharedRelease
			w.Header().Set("Content-Type", panicType)
			w.Write([]byte("trigger"))
		case "/good.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write(pngBytes)
		default:
			http.NotFound(w, r)
		}
	}))

	var logs syncBuffer
	p, err := newProxy(Options{
		Secret:   "panic test secret",
		CacheDir: t.TempDir(),
		Log:      newTestLogger(&logs),
	}, fetcherOptions{resolver: n.res, dial: n.dial})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.fetch.transport.CloseIdleConnections)

	srv := httptest.NewServer(p)
	defer srv.Close()

	// 1. A single request whose fetch panics gets 502 and leaves the server up.
	const panicTarget = "http://panic.example/secret-thumb-path/item.img?token=secret-query-value"
	signedPanic, err := p.Sign(panicTarget)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Get(srv.URL + signedPanic)
	if err != nil {
		t.Fatalf("GET panicking target: %v", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("panicking target status = %d, want 502", resp.StatusCode)
	}
	if _, ok := p.cache.Get(panicTarget); ok {
		t.Error("panicked fetch was cached")
	}
	p.mu.Lock()
	left := len(p.flights)
	p.mu.Unlock()
	if left != 0 {
		t.Errorf("p.flights has %d entries after panic, want 0", left)
	}

	// 2. A following request for an ordinary picture still gets 200.
	const goodTarget = "http://panic.example/good.png"
	signedGood, err := p.Sign(goodTarget)
	if err != nil {
		t.Fatal(err)
	}
	resp, err = srv.Client().Get(srv.URL + signedGood)
	if err != nil {
		t.Fatalf("GET good target after panic: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, pngBytes) {
		t.Fatalf("good target after panic: status=%d len=%d, want 200 %d", resp.StatusCode, len(body), len(pngBytes))
	}

	// 3. Several waiters on one panicking target share the flight and each gets 502.
	const sharedTarget = "http://panic.example/shared-panic-path/item.img?token=shared-secret-query"
	signedShared, err := p.Sign(sharedTarget)
	if err != nil {
		t.Fatal(err)
	}
	const waiters = 4
	codes := make([]int, waiters)
	errs := make([]error, waiters)
	var wg sync.WaitGroup
	for i := 0; i < waiters; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r, err := srv.Client().Get(srv.URL + signedShared)
			if err != nil {
				errs[i] = err
				return
			}
			io.Copy(io.Discard, r.Body)
			r.Body.Close()
			codes[i] = r.StatusCode
		}(i)
	}
	<-sharedStarted
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		fl := p.flights[sharedTarget]
		nWait := 0
		if fl != nil {
			nWait = fl.waiters
		}
		p.mu.Unlock()
		if nWait == waiters {
			break
		}
		time.Sleep(time.Millisecond)
	}
	close(sharedRelease)
	wg.Wait()

	if got := sharedHits.Load(); got != 1 {
		t.Errorf("shared panicking upstream hits = %d, want 1", got)
	}
	for i := range codes {
		if errs[i] != nil {
			t.Errorf("waiter %d error: %v", i, errs[i])
		} else if codes[i] != http.StatusBadGateway {
			t.Errorf("waiter %d status = %d, want 502", i, codes[i])
		}
	}
	if _, ok := p.cache.Get(sharedTarget); ok {
		t.Error("shared panicked fetch was cached")
	}
	p.mu.Lock()
	left = len(p.flights)
	p.mu.Unlock()
	if left != 0 {
		t.Errorf("p.flights has %d entries after shared panic, want 0", left)
	}

	// 4. Logs record one ERROR line per panicking flight with host, panic and
	// stack, debug reason=panic, and never the path or query.
	out := logs.String()
	if n := strings.Count(out, "level=ERROR"); n != 2 {
		t.Errorf("got %d ERROR log lines for 2 panicking flights, want 2:\n%s", n, out)
	}
	for _, want := range []string{"host=panic.example", "boom in image check", "stack=", "reason=panic"} {
		if !strings.Contains(out, want) {
			t.Errorf("logs missing %q:\n%s", want, out)
		}
	}
	for _, forbid := range []string{"secret-thumb-path", "secret-query-value", "shared-panic-path", "shared-secret-query"} {
		if strings.Contains(out, forbid) {
			t.Errorf("logs leaked %q:\n%s", forbid, out)
		}
	}
}
