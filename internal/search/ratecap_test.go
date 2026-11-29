// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
)

func TestFanOutRateCap(t *testing.T) {
	ok := enginetest.New(t, "ok", enginetest.Results("https://a.example/"))
	capped := enginetest.New(t, "capped", enginetest.Results("https://b.example/"))
	onePage := enginetest.New(t, "onepage", enginetest.Results("https://c.example/"))
	onePage.MaxPage = map[engine.Category]int{engine.Web: 1}
	var mu sync.Mutex
	var taken []string
	f := fanOut(t, 2*time.Second)
	f.Take = func(id string) bool {
		mu.Lock()
		defer mu.Unlock()
		taken = append(taken, id)
		return id != "capped"
	}
	page2 := q
	page2.Page = 2
	r := f.Search(context.Background(), []engine.Engine{ok, capped, onePage}, page2)
	if got := runByID(t, r, "capped"); got.Outcome != engine.RateCapped || capped.Calls.Load() != 0 {
		t.Errorf("capped: %+v, %d calls", got, capped.Calls.Load())
	}
	if got := unresponsive(r); got != "capped=rate capped" {
		t.Errorf("unresponsive: %s", got)
	}
	if runByID(t, r, "ok").Outcome != engine.OK || runByID(t, r, "onepage").Outcome != engine.Skipped {
		t.Errorf("runs %+v", r.Runs)
	}
	// A skipped engine sends nothing, so it takes no token.
	if len(taken) != 2 || taken[0] != "ok" || taken[1] != "capped" {
		t.Errorf("tokens taken for %v", taken)
	}
}
