// SPDX-License-Identifier: AGPL-3.0-or-later
package enginetest

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
)

var update = flag.Bool("update", false, "rewrite the parsers' golden files in testdata/")

// TestdataDir returns the absolute path of the repo's testdata directory.
func TestdataDir(t testing.TB) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("enginetest: cannot find the source directory")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "testdata")
}

// Fixture returns the path and the contents of testdata/<engine>/<name>.
func Fixture(t testing.TB, engineID, name string) (string, []byte) {
	t.Helper()
	path := filepath.Join(TestdataDir(t), engineID, name)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, b
}

// GoldenResult is one result as a golden file holds it.
type GoldenResult struct {
	URL          string `json:"url"`
	Title        string `json:"title"`
	Snippet      string `json:"snippet"`
	ThumbnailURL string `json:"thumbnail_url,omitempty"`
	ImageURL     string `json:"image_url,omitempty"`
	SourceURL    string `json:"source_url,omitempty"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
}

// GoldenPath returns the golden file of a fixture: <name>.html becomes
// <name>.golden.json beside it.
func GoldenPath(fixture string) string {
	return strings.TrimSuffix(fixture, filepath.Ext(fixture)) + ".golden.json"
}

// Golden compares results with the golden file of the fixture at path. Run
// go test with -update to rewrite the file, then review the diff by hand.
func Golden(t testing.TB, fixture string, results []engine.Result) {
	t.Helper()
	g := make([]GoldenResult, len(results))
	for i, r := range results {
		g[i] = GoldenResult{
			URL: r.URL, Title: r.Title, Snippet: r.Snippet,
			ThumbnailURL: r.ThumbnailURL, ImageURL: r.ImageURL, SourceURL: r.SourceURL,
			Width: r.Width, Height: r.Height,
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(g); err != nil {
		t.Fatal(err)
	}
	path := GoldenPath(fixture)
	if *update {
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test with -update to write it)", err)
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Errorf("results differ from %s (run go test with -update and review the diff):\n%s", filepath.Base(path), buf.String())
	}
}
