// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
	"github.com/gureetk/seekgo/internal/health"
)

func TestSearcherReportsEachRealFanOut(t *testing.T) {
	ok := enginetest.New(t, "ok", enginetest.Results("https://a.example/"))
	empty := enginetest.New(t, "empty", enginetest.NoResults())
	captcha := enginetest.New(t, "captcha", enginetest.Captcha())
	one := enginetest.New(t, "onepage", enginetest.Results("https://b.example/"))
	one.MaxPage = map[engine.Category]int{engine.Web: 1}
	tr := health.New(health.DefaultRules(), nil)
	s := &Searcher{FanOut: fanOut(t, 2*time.Second), Cache: NewCache[*Results](time.Hour, 10), Health: tr}
	engines := []engine.Engine{ok, empty, one}

	if _, shared, _ := s.Search(context.Background(), engines, q); shared {
		t.Fatal("the first search was shared")
	}
	if st := tr.Status("ok"); st.Searches != 1 || st.SuccessRate != 1 {
		t.Errorf("ok: %+v", st)
	}
	if st := tr.Status("empty"); st.Searches != 1 || st.State != health.Healthy || st.EmptyInARow != 1 {
		t.Errorf("an empty result is a success: %+v", st)
	}

	// A cache hit is not recorded.
	if _, shared, _ := s.Search(context.Background(), engines, q); !shared {
		t.Fatal("the second search was not a cache hit")
	}
	if st := tr.Status("ok"); st.Searches != 1 {
		t.Errorf("a cache hit was recorded: %d searches", st.Searches)
	}

	// A skipped engine counts neither way.
	page2 := q
	page2.Page = 2
	s.Search(context.Background(), engines, page2)
	if st := tr.Status("onepage"); st.Searches != 1 {
		t.Errorf("a skipped engine was recorded: %d searches", st.Searches)
	}
	if st := tr.Status("ok"); st.Searches != 2 {
		t.Errorf("page 2 was not recorded: %d searches", st.Searches)
	}

	// A failure suspends, with its error kept.
	s.Search(context.Background(), []engine.Engine{ok, captcha}, q)
	if st := tr.Status("captcha"); st.State != health.Suspended || st.Reason != engine.Captcha || st.LastError == "" {
		t.Errorf("captcha: %+v", st)
	}
}

func TestSearcherDoesNotReportSharedRuns(t *testing.T) {
	slow := enginetest.New(t, "slow", enginetest.Slow(300*time.Millisecond, enginetest.Results("https://a.example/")))
	tr := health.New(health.DefaultRules(), nil)
	s := &Searcher{FanOut: fanOut(t, 2*time.Second), Cache: NewCache[*Results](time.Hour, 10), Health: tr}
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Search(context.Background(), []engine.Engine{slow}, q)
		}()
	}
	wg.Wait()
	if st := tr.Status("slow"); slow.Calls.Load() != 1 || st.Searches != 1 {
		t.Errorf("%d calls, %d searches recorded", slow.Calls.Load(), st.Searches)
	}
}

func TestSearcherDoesNotReportCancelledSearches(t *testing.T) {
	fast := enginetest.New(t, "fast", enginetest.Results("https://a.example/"))
	slow := enginetest.New(t, "slow", enginetest.Slow(time.Second, enginetest.Results("https://b.example/")))
	tr := health.New(health.DefaultRules(), nil)
	// Without a cache the caller's context reaches the fan-out.
	s := &Searcher{FanOut: fanOut(t, 2*time.Second), Health: tr}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	s.Search(ctx, []engine.Engine{fast, slow}, q)
	for _, id := range []string{"fast", "slow"} {
		if st := tr.Status(id); st.Searches != 0 {
			t.Errorf("%s: a cancelled search was recorded: %+v", id, st)
		}
	}

	// Under the cache the caller who leaves does not cancel the run, so
	// it counts.
	s.Cache = NewCache[*Results](time.Hour, 10)
	ctx, cancel = context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	s.Search(ctx, []engine.Engine{fast, slow}, q)
	deadline := time.Now().Add(3 * time.Second)
	for tr.Status("slow").Searches == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if st := tr.Status("slow"); st.Searches != 1 || st.SuccessRate != 1 {
		t.Errorf("slow, under the cache: %+v", st)
	}
}

func TestSearcherReportsTimeouts(t *testing.T) {
	hang := enginetest.New(t, "hang", enginetest.Slow(time.Minute, enginetest.Results("https://a.example/")))
	tr := health.New(health.DefaultRules(), nil)
	s := &Searcher{FanOut: fanOut(t, 100*time.Millisecond), Health: tr}
	for range 3 {
		s.Search(context.Background(), []engine.Engine{hang}, q)
	}
	if st := tr.Status("hang"); st.State != health.Suspended || st.Reason != engine.Timeout {
		t.Errorf("after 3 timeouts: %+v", st)
	}
}

// Of an error the searcher reports the outcome and the HTTP status, and
// none of its text.
func TestSearcherReportsOutcomeAndStatusOnly(t *testing.T) {
	broken := enginetest.New(t, "broken", enginetest.Status(http.StatusServiceUnavailable))
	tr := health.New(health.DefaultRules(), nil)
	s := &Searcher{FanOut: fanOut(t, 2*time.Second), Health: tr}
	s.Search(context.Background(), []engine.Engine{broken}, q)
	st := tr.Status("broken")
	if st.LastError != engine.HTTPError || st.LastStatusCode != http.StatusServiceUnavailable {
		t.Errorf("last error %q, status %d", st.LastError, st.LastStatusCode)
	}
}

func TestRedactError(t *testing.T) {
	err := &url.Error{Op: "Get", URL: "https://e.example/search?q=secret+words&x=1", Err: errors.New("connection refused for secret words")}
	got := RedactError(err, "secret words")
	if strings.Contains(got, "secret") || !strings.Contains(got, "[url]") || !strings.Contains(got, "[query]") {
		t.Errorf("%q", got)
	}
}

func TestSearcherSortsHTTPErrorsByStatus(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		status int
		want   time.Duration
	}{
		{http.StatusNotFound, 10 * time.Minute},           // parse-error row
		{http.StatusServiceUnavailable, 30 * time.Second}, // timeout row
	} {
		e := enginetest.New(t, "e", enginetest.Status(tc.status))
		tr := health.New(health.DefaultRules(), func() time.Time { return now })
		s := &Searcher{FanOut: fanOut(t, 2*time.Second), Health: tr}
		for range 3 {
			s.Search(context.Background(), []engine.Engine{e}, q)
		}
		until, ok := tr.Suspended("e")
		if !ok || until.Sub(now) != tc.want {
			t.Errorf("HTTP %d: suspended %v for %s, want %s", tc.status, ok, until.Sub(now), tc.want)
		}
	}
}
