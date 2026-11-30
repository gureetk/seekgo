// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"unsafe"

	"github.com/gureetk/seekgo/internal/engine"
)

// MemSize estimates the bytes of memory that r holds: its structs, its
// slices and the text of its strings, each rounded up as the allocator
// rounds a small object. A text that two fields of one result share, as an
// image's URL and SourceURL do, counts once. Engine names are constants
// and count nothing, and an engine's error counts nothing either: a search
// with one is not kept.
//
// It is an estimate for sizing the cache, not an exact figure: the heap's
// own bookkeeping comes on top.
func (r *Results) MemSize() int {
	if r == nil {
		return 0
	}
	n := allocSize(int(unsafe.Sizeof(*r)))
	n += textSize(r.Query.Text) + textSize(r.Query.Language) + textSize(r.Query.Region)
	n += allocSize(cap(r.Results) * int(unsafe.Sizeof(engine.Result{})))
	for i := range r.Results {
		res := &r.Results[i]
		texts := [...]string{res.URL, res.Title, res.Snippet, res.ThumbnailURL, res.ImageURL, res.SourceURL}
		for j, s := range texts {
			shared := false
			for _, earlier := range texts[:j] {
				if len(s) > 0 && len(earlier) == len(s) && unsafe.StringData(earlier) == unsafe.StringData(s) {
					shared = true
					break
				}
			}
			if !shared {
				n += textSize(s)
			}
		}
		n += allocSize(cap(res.Hits) * int(unsafe.Sizeof(engine.Hit{})))
	}
	n += allocSize(cap(r.Unresponsive) * int(unsafe.Sizeof(Unresponsive{})))
	n += allocSize(cap(r.Engines) * int(unsafe.Sizeof(EngineRun{})))
	return n
}

// textSize is the memory of a string's text.
func textSize(s string) int { return allocSize(len(s)) }

// allocSize rounds an allocation of n bytes up as Go's allocator does,
// near enough: to a multiple of 16 bytes up to 1 KB, and of an eighth of
// its size above.
func allocSize(n int) int {
	switch {
	case n <= 0:
		return 0
	case n <= 1024:
		return (n + 15) &^ 15
	}
	step := 128
	for step*16 < n {
		step *= 2
	}
	return (n + step - 1) / step * step
}
