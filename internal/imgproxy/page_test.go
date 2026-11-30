// SPDX-License-Identifier: AGPL-3.0-or-later

package imgproxy

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// thumbLatency is how long the fake host takes to answer each thumbnail:
// about what an image CDN on another continent takes.
const thumbLatency = 200 * time.Millisecond

// pageDeadline is "a few seconds", the time a page of thumbnails may
// take to fill.
const pageDeadline = 3 * time.Second

// One images page asks the proxy for 35 thumbnails or more, and Brave's
// all come from one host (imgs.search.brave.com). With 2 fetches at a
// time for a host, 35 take 18 rounds: 3.6 s at thumbLatency, past
// pageDeadline, and the last ones near QueueTimeout once the host is
// slower. MaxPerHost is 6, what a browser allows itself, which makes it
// 6 rounds.
func TestOneHostImagePage(t *testing.T) {
	const thumbs = 35
	n := newTestNet(t)
	var inFlight, maxInFlight atomic.Int64
	n.serve("thumbs.example", "151.101.1.70", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			m := maxInFlight.Load()
			if cur <= m || maxInFlight.CompareAndSwap(m, cur) {
				break
			}
		}
		time.Sleep(thumbLatency)
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes)
	}))
	p, err := newProxy(Options{Secret: "page test secret"}, fetcherOptions{resolver: n.res, dial: n.dial})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.fetch.transport.CloseIdleConnections)

	paths := make([]string, thumbs)
	for i := range paths {
		if paths[i], err = p.Sign(fmt.Sprintf("http://thumbs.example/th?id=%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	codes := make([]int, thumbs)
	var wg sync.WaitGroup
	for i, path := range paths {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			codes[i] = w.Code
		}()
	}
	wg.Wait()
	took := time.Since(start)
	t.Logf("%d thumbnails from one host, %v each, %d at a time: %v", thumbs, thumbLatency, maxInFlight.Load(), took.Round(10*time.Millisecond))

	for i, c := range codes {
		if c != http.StatusOK {
			t.Errorf("thumbnail %d: status %d", i, c)
		}
	}
	if m := maxInFlight.Load(); m > MaxPerHost {
		t.Errorf("%d fetches to one host at once, want at most %d", m, MaxPerHost)
	}
	if took > pageDeadline {
		t.Errorf("the page took %v, want under %v", took.Round(10*time.Millisecond), pageDeadline)
	}
}
