// SPDX-License-Identifier: AGPL-3.0-or-later

package imgproxy

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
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

// TestCacheEvictKeepsConcurrentPut: once evictLocked has renamed a victim
// to a .tmp- name and released c.mu, a Put of the same key writes a fresh
// file that the subsequent removal of the renamed victims must not touch.
func TestCacheEvictKeepsConcurrentPut(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)}
	c := openTestCache(t, t.TempDir(), clock)
	entry := int64(len(encodeEntry(image(200, 0))))
	c.maxBytes, c.lowWater = 2*entry, entry

	const target = "https://example.com/same"
	c.Put(target, image(200, 1))
	clock.advance(time.Second)
	c.Put("https://example.com/other", image(200, 2))

	// Lower cap so target (oldest) is evicted and renamed to .tmp-* under lock.
	c.mu.Lock()
	c.maxBytes, c.lowWater = entry, entry
	victims, err := c.evictLocked()
	c.mu.Unlock()
	if err != nil {
		t.Fatalf("evictLocked: %v", err)
	}
	if len(victims) != 1 || !strings.HasPrefix(filepath.Base(victims[0]), ".tmp-") {
		t.Fatalf("victims = %v, want one .tmp- file", victims)
	}

	// Put the same key before removeFiles deletes the renamed victim.
	c.mu.Lock()
	c.maxBytes, c.lowWater = 10*entry, 5*entry
	c.mu.Unlock()
	c.Put(target, image(200, 99))

	if err := removeFiles(victims); err != nil {
		t.Fatalf("removeFiles: %v", err)
	}
	got, ok := c.Get(target)
	if !ok || got.Body[199] != 99 {
		t.Fatalf("concurrent Put lost: ok=%v, got=%v", ok, got)
	}
}
