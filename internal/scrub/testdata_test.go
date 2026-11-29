// SPDX-License-Identifier: AGPL-3.0-or-later
package scrub

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestRepoTestdataHasNoPublicIP walks the repo's testdata/ and fails on
// any public IP address in any file, golden files included. The repo is
// public, so a fixture must never carry the capturing host's address.
func TestRepoTestdataHasNoPublicIP(t *testing.T) {
	root := filepath.Join("..", "..", "testdata")
	s := New(Options{})
	n := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		n++
		rel, _ := filepath.Rel(root, path)
		if err := s.Check(Page{Name: rel}, b); err != nil {
			t.Error(err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatalf("no files under %s", root)
	}
}

// The walk above relies on Check finding a bare address.
func TestCheckFindsPublicIP(t *testing.T) {
	if err := New(Options{}).Check(Page{Name: "x"}, []byte(`<p>from 8.8.4.4 and 2a00:1450:4001:82a::200e</p>`)); err == nil {
		t.Error("a public address went unnoticed")
	}
}
