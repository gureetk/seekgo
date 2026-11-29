// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// DefaultKeepFailedPages is how many saved pages FailedPages keeps for
// each engine when Keep is 0.
const DefaultKeepFailedPages = 5

// failedPageTime is the UTC time in a saved page's name. It sorts as
// text, so the newest name sorts last.
const failedPageTime = "20060102T150405.000Z"

// FailedPages saves copies of the pages an engine's parser did not
// understand (an engine.ParseError's page), for debugging. Each goes to
// Dir as <engine>-<UTC time>.html with mode 0600, and only the newest
// Keep for each engine are kept. A page holds the search text, and can
// hold the server's address and place. It is safe for concurrent use.
type FailedPages struct {
	Dir string
	// Keep is how many pages to keep for each engine. 0 means
	// DefaultKeepFailedPages.
	Keep int
	// Now is the clock. Nil means time.Now.
	Now func() time.Time

	mu sync.Mutex
}

// safeEngineID keeps a file name to the characters engine IDs use.
var safeEngineID = regexp.MustCompile(`[^a-z0-9_]+`)

// Save writes page as a new file and returns its name, then removes the
// engine's oldest saved pages past Keep.
func (f *FailedPages) Save(engineID string, page []byte) (string, error) {
	now := time.Now
	if f.Now != nil {
		now = f.Now
	}
	id := safeEngineID.ReplaceAllString(strings.ToLower(engineID), "_")
	if id == "" {
		id = "engine"
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.MkdirAll(f.Dir, 0o700); err != nil {
		return "", fmt.Errorf("search: saving a failed page: %w", err)
	}
	base := id + "-" + now().UTC().Format(failedPageTime)
	var name string
	for n := 1; ; n++ {
		name = base + ".html"
		if n > 1 {
			name = fmt.Sprintf("%s-%d.html", base, n)
		}
		file, err := os.OpenFile(filepath.Join(f.Dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) && n < 100 {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("search: saving a failed page: %w", err)
		}
		_, err = file.Write(page)
		if cerr := file.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(file.Name())
			return "", fmt.Errorf("search: saving a failed page: %w", err)
		}
		break
	}
	return name, f.prune(id)
}

// prune removes the engine's saved pages past Keep, oldest first.
func (f *FailedPages) prune(id string) error {
	keep := f.Keep
	if keep <= 0 {
		keep = DefaultKeepFailedPages
	}
	entries, err := os.ReadDir(f.Dir)
	if err != nil {
		return fmt.Errorf("search: pruning failed pages: %w", err)
	}
	mine := regexp.MustCompile(`^` + regexp.QuoteMeta(id) + `-\d{8}T\d{6}\.\d{3}Z(-\d+)?\.html$`)
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && mine.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	var errs []error
	for _, name := range names[:max(len(names)-keep, 0)] {
		if err := os.Remove(filepath.Join(f.Dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("search: pruning failed pages: %w", err)
	}
	return nil
}
