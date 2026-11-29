// SPDX-License-Identifier: AGPL-3.0-or-later

package imgproxy

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// diskBytes adds up the cache files on disk, leaving out temporary ones.
func diskBytes(t *testing.T, dir string) int64 {
	t.Helper()
	var n int64
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasPrefix(d.Name(), ".tmp-") {
			info, _ := d.Info()
			n += info.Size()
		}
		return nil
	})
	return n
}

// TestCacheSameKeysConcurrently has every goroutine write and read the
// same few keys while eviction runs, so a Put of a key races both another
// Put of it and its eviction. The index and the disk must still agree.
func TestCacheSameKeysConcurrently(t *testing.T) {
	c := openTestCache(t, t.TempDir(), nil)
	entry := int64(len(encodeEntry(image(200, 0))))
	c.maxBytes, c.lowWater = 6*entry, 4*entry
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				tg := "https://example.com/" + string(rune('a'+(i+g)%10))
				c.Put(tg, image(200, byte(g)))
				if img, ok := c.Get(tg); ok && len(img.Body) != 200 {
					t.Errorf("got %d bytes", len(img.Body))
				}
			}
		}(g)
	}
	wg.Wait()
	n, size := c.Size()
	if size > c.maxBytes || int64(n)*entry != size {
		t.Errorf("Size = %d entries, %d bytes; cap %d", n, size, c.maxBytes)
	}
	if on := diskBytes(t, c.dir); on != size {
		t.Errorf("%d bytes on disk, index says %d", on, size)
	}
}

// TestCacheFailedReadKeepsANewerEntry: a reader that read a bad file drops
// that entry only, not one a Put wrote for the same key meanwhile.
func TestCacheFailedReadKeepsANewerEntry(t *testing.T) {
	c := openTestCache(t, t.TempDir(), nil)
	const target = "https://example.com/a"
	key := cacheKey(target)
	c.Put(target, image(200, 1))
	old := c.entries[key].gen
	c.Put(target, image(200, 2))

	c.dropIfSame(key, old)
	if img, ok := c.Get(target); !ok || img.Body[199] != 2 {
		t.Fatal("the newer entry was dropped")
	}

	// The reader's own entry is dropped, with its file.
	c.dropIfSame(key, c.entries[key].gen)
	if _, err := os.Stat(c.path(key)); !os.IsNotExist(err) {
		t.Errorf("file left behind: %v", err)
	}
	if n, size := c.Size(); n != 0 || size != 0 {
		t.Errorf("Size = %d, %d", n, size)
	}
}
