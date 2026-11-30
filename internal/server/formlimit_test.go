// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// hugeBody is a form body of size bytes, made as it is read, that counts
// how much of it was read.
type hugeBody struct {
	size int64
	read atomic.Int64
}

func (b *hugeBody) Read(p []byte) (int, error) {
	done := b.read.Load()
	if done >= b.size {
		return 0, io.EOF
	}
	n := int(min(int64(len(p)), b.size-done))
	for i := range p[:n] {
		p[i] = 'a'
	}
	if done == 0 && n >= 2 {
		copy(p, "q=")
	}
	b.read.Add(int64(n))
	return n, nil
}

// A form body over the limit is refused with 400 once the limit is passed:
// the handler reads one byte more than the limit and nothing after it,
// whether the request says how long its body is or not. That holds for
// each of the server's three forms.
func TestFormBodyOverLimitIsNotReadWhole(t *testing.T) {
	const size = 64 << 20
	for _, path := range []string{"/search", "/preferences", "/engines"} {
		for _, declared := range []bool{true, false} {
			s := newTestServer(t, nil)
			engine := &staticEngine{id: "bing", name: "Bing", results: results("https://a.example/")}
			useEngines(t, s, engine)
			body := &hugeBody{size: size}
			r := httptest.NewRequest(http.MethodPost, path, body)
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Sec-Fetch-Site", "same-origin") // the two forms that check it get that far
			if declared {
				r.ContentLength = size
			} else {
				r.ContentLength = -1
				r.TransferEncoding = []string{"chunked"}
			}
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, r)
			if w.Code != http.StatusBadRequest {
				t.Errorf("POST %s, length declared %v: status %d, want 400", path, declared, w.Code)
			}
			if got := body.read.Load(); got > maxFormBytes+1 {
				t.Errorf("POST %s, length declared %v: read %d bytes of the body, want at most %d", path, declared, got, maxFormBytes+1)
			}
			if len(engine.queries()) != 0 {
				t.Errorf("POST %s: an engine was asked", path)
			}
			if c := w.Header().Get("Set-Cookie"); c != "" {
				t.Errorf("POST %s: a cookie was set: %s", path, c)
			}
		}
	}
}

// The same over a real connection: the server answers 400 and closes the
// connection instead of taking the rest of the body in, so the client
// cannot send it.
func TestFormBodyOverLimitOverTheWire(t *testing.T) {
	const size = 512 << 20
	s := newTestServer(t, nil)
	var status atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w}
		s.Handler().ServeHTTP(rec, r)
		status.Store(int64(rec.code))
	}))
	defer srv.Close()

	body := &hugeBody{size: size}
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/search", body)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: time.Minute}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err == nil {
		// The answer can arrive before the client notices that the
		// connection is gone; either way it must be the 400.
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("status %d, want 400", resp.StatusCode)
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for status.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := status.Load(); got != http.StatusBadRequest {
		t.Errorf("the server answered %d, want 400 (client error: %v)", got, err)
	}
	// What the client could send is what the connection's buffers took,
	// a few megabytes at most.
	if sent := body.read.Load(); sent > size/4 {
		t.Errorf("the client sent %d MB of %d MB: the server took the body in", sent>>20, size>>20)
	} else {
		t.Logf("the client had sent %d KB of %d MB when the server closed the connection", sent>>10, size>>20)
	}
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.code = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	if r.code == 0 {
		r.code = http.StatusOK
	}
	return r.ResponseWriter.Write(p)
}
