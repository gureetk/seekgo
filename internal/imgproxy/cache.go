// SPDX-License-Identifier: AGPL-3.0-or-later

package imgproxy

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// The disk cache's limits, from the plan's image proxy design.
const (
	CacheTTL      = 7 * 24 * time.Hour
	CacheMaxBytes = 200 << 20
	// cacheLowWater is where eviction stops, so that one eviction makes
	// room for many writes.
	cacheLowWater = CacheMaxBytes / 10 * 9
	// cacheSubdir keeps the images apart from anything else Seekgo may
	// put in imgproxy.cache_dir.
	cacheSubdir = "img"
	// warnEvery limits how often a failing cache logs.
	warnEvery = time.Minute
)

// Cache keeps fetched images on disk, keyed by the SHA-256 of the target
// URL, for CacheTTL, evicting the oldest first once the files pass
// CacheMaxBytes. A nil *Cache is a cache that is off: Get misses and Put
// does nothing, so the proxy serves without it.
//
// Each file is the image's Content-Type, a newline, then the image. Files
// are written to a temporary name and renamed, so a reader never sees half
// a file. The rename and the index update happen under one hold of the
// lock, and so do dropping an entry and removing its file, so the index
// and the files on disk always agree.
type Cache struct {
	dir      string
	ttl      time.Duration
	maxBytes int64
	lowWater int64
	log      *slog.Logger
	now      func() time.Time

	mu       sync.Mutex
	entries  map[string]cacheEntry
	total    int64
	lastWarn time.Time
	// gen numbers the entries, so a reader that failed drops only the
	// entry it read, not a newer one for the same key.
	gen uint64
}

type cacheEntry struct {
	size int64
	mod  time.Time
	gen  uint64
}

// OpenCache opens or creates the cache under dir. If dir cannot be
// created or written, it logs a warning and returns nil: the proxy then
// serves without a disk cache instead of failing. An empty dir turns the
// cache off without a warning.
func OpenCache(dir string, log *slog.Logger) *Cache {
	if dir == "" {
		log.Info("image cache off: imgproxy.cache_dir is empty")
		return nil
	}
	c := &Cache{
		dir:      filepath.Join(dir, cacheSubdir),
		ttl:      CacheTTL,
		maxBytes: CacheMaxBytes,
		lowWater: cacheLowWater,
		log:      log,
		now:      time.Now,
		entries:  map[string]cacheEntry{},
	}
	if err := c.open(); err != nil {
		log.Warn("image cache off: cache directory is not writable; serving images without a disk cache",
			"dir", dir, "err", err)
		return nil
	}
	return c
}

func (c *Cache) open() error {
	if err := os.MkdirAll(c.dir, 0o750); err != nil {
		return err
	}
	probe, err := os.CreateTemp(c.dir, ".tmp-probe-*")
	if err != nil {
		return err
	}
	name := probe.Name()
	_, werr := probe.Write([]byte("probe"))
	cerr := probe.Close()
	os.Remove(name)
	if err := errors.Join(werr, cerr); err != nil {
		return err
	}
	return c.scan()
}

// scan loads the index from the files on disk, dropping expired entries
// and leftovers from an interrupted write, then evicts down to the cap.
func (c *Cache) scan() error {
	now := c.now()
	err := filepath.WalkDir(c.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == c.dir {
				return err
			}
			return nil // an unreadable shard is skipped, not fatal
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".tmp-") {
			os.Remove(path)
			return nil
		}
		if !isKey(name) || filepath.Base(filepath.Dir(path)) != name[:2] || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if now.Sub(info.ModTime()) > c.ttl {
			os.Remove(path)
			return nil
		}
		c.addLocked(name, info.Size(), info.ModTime())
		return nil
	})
	if err != nil {
		return err
	}
	c.mu.Lock()
	victims, err := c.evictLocked()
	c.mu.Unlock()
	if err := errors.Join(err, removeFiles(victims)); err != nil {
		c.warn("image cache eviction failed", err)
	}
	return nil
}

func isKey(s string) bool {
	if len(s) != 2*sha256.Size {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !(s[i] >= '0' && s[i] <= '9' || s[i] >= 'a' && s[i] <= 'f') {
			return false
		}
	}
	return true
}

func cacheKey(target string) string {
	sum := sha256.Sum256([]byte(target))
	return hex.EncodeToString(sum[:])
}

func (c *Cache) path(key string) string { return filepath.Join(c.dir, key[:2], key) }

// cachedFile is an open cache file whose type line, first bytes and size
// have been validated. Callers must Close it.
type cachedFile struct {
	contentType string
	size        int64
	file        *os.File
	key         string
	gen         uint64
}

func (cf *cachedFile) Close() error { return cf.file.Close() }

// openCached opens and validates the cached file for target, if there is a
// fresh valid one. The file is positioned at the start of the image body.
func (c *Cache) openCached(target string) (*cachedFile, bool) {
	if c == nil {
		return nil, false
	}
	key := cacheKey(target)
	c.mu.Lock()
	e, ok := c.entries[key]
	if ok && c.now().Sub(e.mod) > c.ttl {
		_ = c.removeLocked(key)
		ok = false
	}
	c.mu.Unlock()
	if !ok {
		return nil, false
	}

	// Open and validate outside the lock. A rename is atomic, so this sees
	// either the file it looked up or a newer one, never half of one.
	f, err := os.Open(c.path(key))
	if err != nil {
		c.dropIfSame(key, e.gen)
		if !errors.Is(err, fs.ErrNotExist) {
			c.warn("image cache read failed", err)
		}
		return nil, false
	}
	cf, err := validateEntry(f)
	if err != nil {
		f.Close()
		c.dropIfSame(key, e.gen)
		return nil, false
	}
	cf.key, cf.gen = key, e.gen
	return cf, true
}

// Get returns the cached image for target, if there is a fresh one.
func (c *Cache) Get(target string) (*Image, bool) {
	cf, ok := c.openCached(target)
	if !ok {
		return nil, false
	}
	defer cf.Close()
	body := make([]byte, cf.size)
	if _, err := io.ReadFull(cf.file, body); err != nil {
		c.dropIfSame(cf.key, cf.gen)
		return nil, false
	}
	return &Image{ContentType: cf.contentType, Body: body}, true
}

// dropIfSame drops the entry for key, and removes its file, if it is
// still the entry of generation gen. A newer Put of the same key keeps
// its entry and its file.
func (c *Cache) dropIfSame(key string, gen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok && e.gen == gen {
		_ = c.removeLocked(key)
	}
}

// Put stores img for target. A failure is logged, at most once a minute,
// and otherwise ignored: the image has been served already.
func (c *Cache) Put(target string, img *Image) {
	if c == nil {
		return
	}
	size := entrySize(img)
	if size > c.maxBytes {
		return
	}
	key := cacheKey(target)
	now := c.now()
	tmp, err := c.writeTemp(key, img, now)
	if err != nil {
		c.warn("image cache write failed; serving without caching", err)
		return
	}
	var victims []string
	var eerr error
	c.mu.Lock()
	if err = os.Rename(tmp, c.path(key)); err != nil {
		os.Remove(tmp)
	} else {
		c.dropLocked(key)
		c.addLocked(key, size, now)
		victims, eerr = c.evictLocked()
	}
	c.mu.Unlock()
	if err != nil {
		c.warn("image cache write failed; serving without caching", err)
		return
	}
	if err := errors.Join(eerr, removeFiles(victims)); err != nil {
		c.warn("image cache eviction failed", err)
	}
}

// writeTemp writes img's entry to a temporary file beside key's file, with
// its time set to now, and returns the temporary file's path. Put renames
// it into place under the lock. The type line and the image are written
// one after the other: joining them first would copy the whole image, for
// each fetch that is being cached at that moment.
func (c *Cache) writeTemp(key string, img *Image, now time.Time) (string, error) {
	dir := filepath.Dir(c.path(key))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	_, werr := io.WriteString(f, img.ContentType+"\n")
	if werr == nil {
		_, werr = f.Write(img.Body)
	}
	cerr := f.Close()
	if err := errors.Join(werr, cerr); err != nil {
		os.Remove(tmp)
		return "", err
	}
	// The TTL counts from the write. Set it from c.now so tests with a
	// fake clock see the same time on disk as in the index.
	if err := os.Chtimes(tmp, now, now); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

// addLocked adds an entry to the index with a new generation.
func (c *Cache) addLocked(key string, size int64, mod time.Time) {
	c.gen++
	c.entries[key] = cacheEntry{size: size, mod: mod, gen: c.gen}
	c.total += size
}

func (c *Cache) dropLocked(key string) {
	if e, ok := c.entries[key]; ok {
		c.total -= e.size
		delete(c.entries, key)
	}
}

// removeLocked drops key from the index and removes its file, under the
// same hold of the lock. A file that is already gone is not an error.
func (c *Cache) removeLocked(key string) error {
	c.dropLocked(key)
	if err := os.Remove(c.path(key)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// evictLocked drops the oldest entries until the total is at the
// low-water mark, renaming each victim file to a .tmp- name in the same
// folder so the caller can remove them after releasing c.mu without racing
// a concurrent Put of the same key. It does nothing while the total is
// under the cap, and returns the renamed paths and any rename errors.
func (c *Cache) evictLocked() ([]string, error) {
	if c.total <= c.maxBytes {
		return nil, nil
	}
	keys := make([]string, 0, len(c.entries))
	for k := range c.entries {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := c.entries[keys[i]], c.entries[keys[j]]
		if !a.mod.Equal(b.mod) {
			return a.mod.Before(b.mod)
		}
		return keys[i] < keys[j]
	})
	var victims []string
	var errs []error
	for _, k := range keys {
		if c.total <= c.lowWater {
			break
		}
		c.dropLocked(k)
		c.gen++
		p := c.path(k)
		tmp := filepath.Join(filepath.Dir(p), fmt.Sprintf(".tmp-evict-%d", c.gen))
		if err := os.Rename(p, tmp); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		victims = append(victims, tmp)
	}
	return victims, errors.Join(errs...)
}

func removeFiles(paths []string) error {
	var errs []error
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (c *Cache) warn(msg string, err error) {
	c.mu.Lock()
	now := c.now()
	if !c.lastWarn.IsZero() && now.Sub(c.lastWarn) < warnEvery {
		c.mu.Unlock()
		return
	}
	c.lastWarn = now
	c.mu.Unlock()
	c.log.Warn(msg, "dir", c.dir, "err", err)
}

// Size returns the number of cached images and their bytes on disk.
func (c *Cache) Size() (n int, total int64) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.total
}

// entrySize is the size of img's cache file: its Content-Type, a newline,
// then the image.
func entrySize(img *Image) int64 { return int64(len(img.ContentType)) + 1 + int64(len(img.Body)) }

const (
	maxTypeLine = 64
	sniffBytes  = 256
)

// validateEntry reads the type line and first bytes of an open cache file,
// checks them with the same rules as a fetch and takes the body length from
// the file's size, so a damaged or planted file is never served and a valid
// file can be streamed without loading its body into memory.
func validateEntry(f *os.File) (*cachedFile, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("imgproxy: cache entry is not a regular file")
	}
	var buf [maxTypeLine + 1 + sniffBytes]byte
	n, err := io.ReadFull(f, buf[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	i := bytes.IndexByte(buf[:n], '\n')
	if i <= 0 || i > maxTypeLine {
		return nil, errors.New("imgproxy: cache entry has no type line")
	}
	ct := string(buf[:i])
	check, ok := imageTypes[ct]
	if !ok {
		return nil, fmt.Errorf("imgproxy: cache entry is not a valid %q image", ct)
	}
	bodyOffset := int64(i + 1)
	bodySize := info.Size() - bodyOffset
	if bodySize < 0 || bodySize > MaxBodyBytes {
		return nil, fmt.Errorf("imgproxy: cache entry is not a valid %q image", ct)
	}
	head := buf[i+1 : n]
	if int64(len(head)) > bodySize {
		head = head[:bodySize]
	}
	// isAVIF scans the whole ftyp box when its declared size fits in the
	// body; extend head only when an AVIF ftyp box runs past sniffBytes.
	if ct == "image/avif" && len(head) >= 16 && string(head[4:8]) == "ftyp" {
		boxSize := int64(binary.BigEndian.Uint32(head[0:4]))
		if boxSize > int64(len(head)) && boxSize <= bodySize {
			full := make([]byte, boxSize)
			copy(full, head)
			if _, err := io.ReadFull(f, full[len(head):]); err != nil {
				return nil, err
			}
			head = full
		}
	}
	if !check(head) {
		return nil, fmt.Errorf("imgproxy: cache entry is not a valid %q image", ct)
	}
	if _, err := f.Seek(bodyOffset, io.SeekStart); err != nil {
		return nil, err
	}
	return &cachedFile{contentType: ct, size: bodySize, file: f}, nil
}
