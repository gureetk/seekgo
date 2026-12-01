// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/gureetk/seekgo/internal/engine/enginetest"
)

// thumbHostThumbnail is the thumbnail of
// testdata/wikipedia/summary_thumb_host_synthetic.json, as Wikipedia gives it.
const thumbHostThumbnail = "https://thumb.wikimedia.org/wikipedia/commons/thumb/e/e6/Red_Panda_%2824986761703%29.jpg/330px-Red_Panda_%2824986761703%29.jpg?utm_source=en.wikipedia.org&utm_campaign=api&utm_content=thumbnail"

// signedTarget returns the address that a signed /img path carries.
func signedTarget(t *testing.T, path string) string {
	t.Helper()
	u, err := url.Parse(path)
	if err != nil || u.Path != "/img" || u.Query().Get("s") == "" {
		t.Fatalf("image address %q is not a signed /img path (%v)", path, err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(u.Query().Get("u"))
	if err != nil {
		t.Fatalf("image address %q: %v", path, err)
	}
	return string(raw)
}

// Wikipedia's page summaries name their thumbnails on thumb.wikimedia.org,
// with a query. The server signs that address, query included, and the
// page and the JSON answer show it.
func TestSearchWikipediaThumbHost(t *testing.T) {
	c := newWikiClient(t)
	_, c.summary = enginetest.Fixture(t, "wikipedia", "summary_thumb_host_synthetic.json")
	s := wikiServer(t, c, true, nil)

	body := searchBody(t, s, "red panda", "")
	i := strings.Index(body, `<img src="`)
	if i < 0 {
		t.Fatalf("the box has no picture:\n%s", body)
	}
	src := body[i+len(`<img src="`):]
	src = src[:strings.Index(src, `"`)]
	if got := signedTarget(t, src); got != thumbHostThumbnail {
		t.Errorf("the page's picture carries %q, want %q", got, thumbHostThumbnail)
	}
	if strings.Contains(body, "wikimedia.org") {
		t.Errorf("the page names an image host:\n%s", body)
	}

	w := get(t, s.Handler(), "/search?format=json&q=red+panda", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		Infoboxes []struct {
			Image string `json:"img_src"`
		} `json:"infoboxes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Infoboxes) != 1 {
		t.Fatalf("%d infoboxes, want 1: %s", len(out.Infoboxes), w.Body.String())
	}
	if got := signedTarget(t, out.Infoboxes[0].Image); got != thumbHostThumbnail {
		t.Errorf("the JSON picture carries %q, want %q", got, thumbHostThumbnail)
	}
}

// lockedBuffer is a log sink that the search's goroutines may write to.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) lines(substr string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, l := range strings.Split(b.buf.String(), "\n") {
		if strings.Contains(l, substr) {
			out = append(out, l)
		}
	}
	return out
}

// When a summary names a thumbnail that is refused, the box has no
// picture and the server logs one line at debug level with the refused
// host only: never the address and never the search text.
func TestSearchWikipediaLogsRefusedThumbnailHost(t *testing.T) {
	c := newWikiClient(t)
	c.summary = []byte(`{"type":"standard","title":"Example Lighthouse","extract":"Text.",` +
		`"thumbnail":{"source":"https://pictures.example.org/secret/path.jpg?key=abc"}}`)
	s := wikiServer(t, c, false, nil)
	var logs lockedBuffer
	s.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	body := searchBody(t, s, "example lighthouse", "")
	if !strings.Contains(body, "<h2>Example Lighthouse</h2>") {
		t.Fatalf("no box:\n%s", body)
	}
	if strings.Contains(body, `<img src="`) || strings.Contains(body, "pictures.example.org") {
		t.Errorf("the page shows the refused picture or its host:\n%s", body)
	}
	got := logs.lines("thumbnail refused")
	if len(got) != 1 {
		t.Fatalf("%d lines about the refused thumbnail, want 1: %q", len(got), got)
	}
	line := got[0]
	if !strings.Contains(line, "level=DEBUG") || !strings.Contains(line, "host=pictures.example.org") {
		t.Errorf("line %q, want a debug line with host=pictures.example.org", line)
	}
	for _, leak := range []string{"secret", "path.jpg", "key=abc", "https://", "lighthouse", "Lighthouse"} {
		if strings.Contains(line, leak) {
			t.Errorf("line %q holds %q", line, leak)
		}
	}

	// An accepted thumbnail logs nothing of the kind.
	ok := wikiServer(t, newWikiClient(t), false, nil)
	var okLogs lockedBuffer
	ok.log = slog.New(slog.NewTextHandler(&okLogs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	searchBody(t, ok, "example lighthouse", "")
	if got := okLogs.lines("thumbnail refused"); len(got) != 0 {
		t.Errorf("an accepted thumbnail logged %q", got)
	}
}
