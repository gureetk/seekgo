// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
	"github.com/gureetk/seekgo/internal/health"
)

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestFailedPagesSave(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "debug")
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.FixedZone("x", 3600))
	f := &FailedPages{Dir: dir, Now: func() time.Time { return now }}
	name, err := f.Save("bing", []byte("<html>page</html>"))
	if err != nil {
		t.Fatal(err)
	}
	if name != "bing-20261129T110000.000Z.html" {
		t.Errorf("name %q: want the UTC time", name)
	}
	st, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v, want 0600", st.Mode().Perm())
	}
	if d, _ := os.Stat(dir); d.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v, want 0700", d.Mode().Perm())
	}
	if b, _ := os.ReadFile(filepath.Join(dir, name)); string(b) != "<html>page</html>" {
		t.Errorf("content %q", b)
	}
	// The same millisecond again does not overwrite the first.
	again, err := f.Save("bing", []byte("second"))
	if err != nil || again == name {
		t.Errorf("second save: %q, %v", again, err)
	}
}

func TestFailedPagesKeepsTheNewestFive(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	f := &FailedPages{Dir: dir, Now: func() time.Time { return now }}
	// Another engine's pages and other files are left alone.
	if _, err := f.Save("mojeek", []byte("m")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bing-notes.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var saved []string
	for i := range 8 {
		now = now.Add(time.Minute)
		name, err := f.Save("bing", []byte{byte('0' + i)})
		if err != nil {
			t.Fatal(err)
		}
		saved = append(saved, name)
	}
	got := listDir(t, dir)
	want := append([]string{"bing-notes.txt"}, saved[3:]...)
	want = append(want, "mojeek-20261129T120000.000Z.html")
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("files:\n got %v\nwant %v", got, want)
	}
}

func TestFailedPagesOddEngineID(t *testing.T) {
	f := &FailedPages{Dir: t.TempDir(), Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }}
	name, err := f.Save("../Evil/x", nil)
	if err != nil || name != "_evil_x-20260102T030405.000Z.html" {
		t.Errorf("%q, %v", name, err)
	}
}

func TestFailedPagesUnwritableDir(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f := &FailedPages{Dir: filepath.Join(file, "debug")}
	if name, err := f.Save("bing", []byte("x")); err == nil || name != "" {
		t.Errorf("%q, %v", name, err)
	}
}

func TestSearcherSavesParseErrorPages(t *testing.T) {
	garbage := enginetest.New(t, "garbage", enginetest.Garbage())
	ok := enginetest.New(t, "ok", enginetest.Results("https://a.example/"))
	var got []string
	tr := health.New(health.DefaultRules(), nil)
	s := &Searcher{
		FanOut: fanOut(t, 2*time.Second),
		Cache:  NewCache[*Results](time.Hour, 10),
		Health: tr,
		SavePage: func(id string, page []byte) string {
			got = append(got, id+":"+string(page))
			return id + ".html"
		},
	}
	s.Search(context.Background(), []engine.Engine{garbage, ok}, q)
	if len(got) != 1 || got[0][:8] != "garbage:" || len(got[0]) <= 8 {
		t.Fatalf("saved %q", got)
	}
	if st := tr.Status("garbage"); st.SavedPage != "garbage.html" || st.LastError == "" {
		t.Errorf("status %+v", st)
	}
	// A later failure with no page clears the name.
	tr.Record(1, []health.Report{{Engine: "garbage", Outcome: engine.Timeout, Error: "timed out"}})
	if st := tr.Status("garbage"); st.SavedPage != "" {
		t.Errorf("saved page %q beside a timeout", st.SavedPage)
	}
}
