// SPDX-License-Identifier: AGPL-3.0-or-later

package imgproxy

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/measure"
)

// The measuring run of the image proxy (M14): its memory while it holds
// as many pictures as it fetches at a time, MaxConcurrent, each as large
// as it accepts, MaxBodyBytes.
//
// TestMeasure, the parent, is the picture host. It sends each picture up
// to its last kilobyte and then waits, so that all of them are in the
// proxy's memory at once. The child is this test binary again, in a
// process of its own: the proxy, with the guard's last dial step pointed
// at the parent, as in the other tests here. The guard itself runs
// unchanged, which is why the server's own measuring run cannot do this:
// the proxy refuses a local picture host.
//
// The run sets no memory target. Run it with -v to see the figures:
//
//	SEEKGO_MEASURE=1 go test -count=1 -v -run '^TestMeasure$' ./internal/imgproxy

const measureSecret = "the measuring run's secret"

func TestMeasure(t *testing.T) {
	measure.SkipUnlessAsked(t)
	host := newHeldPictures(t, MaxConcurrent)
	cacheDir := t.TempDir()
	child := measure.StartChild(t, "TestMeasureChild", "imgproxy",
		"SEEKGO_MEASURE_PICTURES="+host.addr, "SEEKGO_MEASURE_DIR="+cacheDir)
	var addr string
	child.Ask(t, &addr, "addr")
	signer, err := NewSigner(measureSecret)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Transport: &http.Transport{Proxy: nil, MaxIdleConnsPerHost: MaxConcurrent},
		Timeout:   time.Minute,
	}
	defer client.CloseIdleConnections()

	var samples []measure.Sample
	sample := func(cmd, label string) {
		var s measure.Sample
		child.Ask(t, &s, cmd, label)
		samples = append(samples, s)
	}
	// load asks the proxy for every picture at once and reads each whole.
	load := func() *sync.WaitGroup {
		var wg sync.WaitGroup
		for i := 0; i < MaxConcurrent; i++ {
			// A host name each: at most MaxPerHost fetches go to one.
			path, err := signer.Sign(fmt.Sprintf("http://p%d.pictures.example/large.jpg", i))
			if err != nil {
				t.Fatal(err)
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				resp, err := client.Get("http://" + addr + path)
				if err != nil {
					t.Error(err)
					return
				}
				defer resp.Body.Close()
				n, err := io.Copy(io.Discard, resp.Body)
				if err != nil || resp.StatusCode != http.StatusOK || n != MaxBodyBytes {
					t.Errorf("picture: HTTP %d, %d bytes, %v", resp.StatusCode, n, err)
				}
			}()
		}
		return &wg
	}

	sample("sample", "started")
	wg := load()
	if err := host.waitHeld(time.Minute); err != nil {
		t.Fatalf("%v; child's stderr:\n%s", err, child.Stderr())
	}
	time.Sleep(300 * time.Millisecond) // the proxy reads what was sent
	sample("sample", fmt.Sprintf("holding %d pictures of %s", MaxConcurrent, measure.MB(MaxBodyBytes)))
	host.release()
	wg.Wait()
	// The proxy writes a picture to the disk cache after it has served
	// it, so the clients can have every picture before the files are in
	// place. The second round must find all of them there.
	if err := waitCached(cacheDir, MaxConcurrent, time.Minute); err != nil {
		t.Fatalf("%v; child's stderr:\n%s", err, child.Stderr())
	}
	sample("sample", "after serving them and writing them to the disk cache")
	sample("settle", "the same, after a collection")
	load().Wait()
	sample("sample", "after serving them again, from the disk cache")
	sample("settle", "the same, after a collection")
	if got := host.requests(); got != MaxConcurrent {
		t.Errorf("the picture host was asked %d times, want %d: the second round is the disk cache's", got, MaxConcurrent)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "the image proxy alone, fetching %d pictures of %s at once over HTTP\n", MaxConcurrent, measure.MB(MaxBodyBytes))
	fmt.Fprintf(&b, "%s %s/%s, GOGC and GOMEMLIMIT at their defaults", runtime.Version(), runtime.GOOS, runtime.GOARCH)
	if measure.RaceEnabled {
		fmt.Fprintf(&b, "\nRACE DETECTOR ON: these figures are several times the real ones")
	}
	fmt.Fprintf(&b, "\n\n%s", measure.Table(samples))
	t.Log("\n" + b.String())
}

// TestMeasureChild is the measured process. It does nothing unless
// TestMeasure started it.
func TestMeasureChild(t *testing.T) {
	if measure.Scenario() != "imgproxy" {
		t.Skip("run by TestMeasure, as a child process")
	}
	pictures := os.Getenv("SEEKGO_MEASURE_PICTURES")
	p, err := newProxy(
		Options{Secret: measureSecret, CacheDir: os.Getenv("SEEKGO_MEASURE_DIR"), Log: slog.New(slog.NewTextHandler(os.Stderr, nil))},
		fetcherOptions{
			// Every name is a public address, and every connection to
			// one goes to the parent.
			resolver: publicResolver{},
			dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, network, pictures)
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	if p.cache == nil {
		t.Fatal("no disk cache")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET "+Path, p)
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	err = measure.Serve(func(cmd string, _ []string) (any, error) {
		if cmd == "addr" {
			return ln.Addr().String(), nil
		}
		return nil, fmt.Errorf("unknown command %q", cmd)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// waitCached waits until the disk cache under dir holds n pictures, or
// for at most limit.
func waitCached(dir string, n int, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		got, err := cachedPictures(filepath.Join(dir, cacheSubdir))
		if err != nil {
			return err
		}
		if got >= n {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the disk cache holds %d pictures after %v, want %d", got, limit, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// cachedPictures counts the files in the cache's folders, leaving out the
// temporary files that a write renames into place.
func cachedPictures(dir string) (int, error) {
	n := 0
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() && !strings.HasPrefix(d.Name(), ".tmp-") {
			n++
		}
		return nil
	})
	return n, err
}

type publicResolver struct{}

func (publicResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("93.184.215.14")}, nil
}

// heldPictures is a picture host whose every answer is a JPEG of
// MaxBodyBytes. It sends each up to its last kilobyte, and the rest after
// release.
type heldPictures struct {
	addr string
	want int

	mu       sync.Mutex
	asked    int
	held     int
	allHeld  chan struct{}
	released chan struct{}
}

func newHeldPictures(t *testing.T, want int) *heldPictures {
	t.Helper()
	h := &heldPictures{want: want, allHeld: make(chan struct{}), released: make(chan struct{})}
	picture := make([]byte, MaxBodyBytes)
	copy(picture, "\xff\xd8\xff\xe0")
	const tail = 1024
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h.addr = ln.Addr().String()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.asked++
		h.mu.Unlock()
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Content-Length", strconv.Itoa(len(picture)))
		w.Write(picture[:len(picture)-tail])
		w.(http.Flusher).Flush()
		h.mu.Lock()
		if h.held++; h.held == h.want {
			close(h.allHeld)
		}
		h.mu.Unlock()
		select {
		case <-h.released:
		case <-r.Context().Done():
			return
		}
		w.Write(picture[len(picture)-tail:])
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return h
}

func (h *heldPictures) waitHeld(d time.Duration) error {
	select {
	case <-h.allHeld:
		return nil
	case <-time.After(d):
		h.mu.Lock()
		defer h.mu.Unlock()
		return fmt.Errorf("the picture host holds %d of %d pictures after %s", h.held, h.want, d)
	}
}

func (h *heldPictures) release() { close(h.released) }

func (h *heldPictures) requests() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.asked
}
