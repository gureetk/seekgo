// SPDX-License-Identifier: AGPL-3.0-or-later

package health

import (
	"fmt"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
)

// clock is a settable time for tests.
type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newTracker(t *testing.T) (*Tracker, *clock) {
	t.Helper()
	c := &clock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
	return New(DefaultRules(), c.now), c
}

// one records a page-1 search in which only this engine took part.
func one(tr *Tracker, id string, o engine.Outcome) { oneStatus(tr, id, o, 0) }

// oneStatus is one with the HTTP status of an HTTPError.
func oneStatus(tr *Tracker, id string, o engine.Outcome, status int) {
	tr.Record(1, []Report{{Engine: id, Outcome: o, StatusCode: status, Took: 100 * time.Millisecond}})
}

// server-1: of a failure the tracker keeps the outcome, the HTTP status
// and the time, and a later failure replaces all three.
func TestLastErrorIsOutcomeAndStatus(t *testing.T) {
	tr, c := newTracker(t)
	if st := tr.Status("e"); st.LastError != "" || st.LastStatusCode != 0 || !st.LastErrorAt.IsZero() {
		t.Errorf("before any search: %+v", st)
	}
	oneStatus(tr, "e", engine.HTTPError, 503)
	first := c.t
	if st := tr.Status("e"); st.LastError != engine.HTTPError || st.LastStatusCode != 503 || !st.LastErrorAt.Equal(first) {
		t.Errorf("after a 503: %+v", st)
	}
	// A success leaves the last error as it is.
	c.t = c.t.Add(time.Minute)
	one(tr, "e", engine.OK)
	if st := tr.Status("e"); st.LastError != engine.HTTPError || st.LastStatusCode != 503 || !st.LastErrorAt.Equal(first) {
		t.Errorf("after a success: %+v", st)
	}
	c.t = c.t.Add(time.Minute)
	one(tr, "e", engine.Timeout)
	if st := tr.Status("e"); st.LastError != engine.Timeout || st.LastStatusCode != 0 || !st.LastErrorAt.Equal(c.t) {
		t.Errorf("after a timeout: %+v", st)
	}
}

func TestTableRows(t *testing.T) {
	for _, tc := range []struct {
		outcome      engine.Outcome
		status       int
		after        int
		first, limit time.Duration
	}{
		{engine.Captcha, 0, 1, 30 * time.Minute, 24 * time.Hour},
		{engine.Blocked, 0, 1, 5 * time.Minute, 6 * time.Hour},
		{engine.RateLimited, 0, 1, 5 * time.Minute, time.Hour},
		{engine.Timeout, 0, 3, 30 * time.Second, 5 * time.Minute},
		{engine.HTTPError, 503, 3, 30 * time.Second, 5 * time.Minute},
		{engine.HTTPError, 500, 3, 30 * time.Second, 5 * time.Minute},
		{engine.Failed, 0, 3, 30 * time.Second, 5 * time.Minute},
		{engine.ParseFailed, 0, 3, 10 * time.Minute, time.Hour},
		// Other 4xx: the engine changed or dislikes the request.
		{engine.HTTPError, 400, 3, 10 * time.Minute, time.Hour},
		{engine.HTTPError, 404, 3, 10 * time.Minute, time.Hour},
		{engine.HTTPError, 410, 3, 10 * time.Minute, time.Hour},
	} {
		t.Run(fmt.Sprintf("%s %d", tc.outcome, tc.status), func(t *testing.T) {
			one := func(tr *Tracker, id string, o engine.Outcome) { oneStatus(tr, id, o, tc.status) }
			tr, c := newTracker(t)
			for i := 1; i < tc.after; i++ {
				one(tr, "e", tc.outcome)
				if st := tr.Status("e"); st.State != Degraded {
					t.Fatalf("after %d: %s, want degraded", i, st.State)
				}
			}
			one(tr, "e", tc.outcome)
			until, ok := tr.Suspended("e")
			if !ok || !until.Equal(c.t.Add(tc.first)) {
				t.Fatalf("after %d: suspended %v until %v, want %v", tc.after, ok, until, c.t.Add(tc.first))
			}
			st := tr.Status("e")
			if st.State != Suspended || st.Reason != tc.outcome || !st.Until.Equal(until) {
				t.Errorf("status %+v", st)
			}
			if st.LastError != tc.outcome || !st.LastErrorAt.Equal(c.t) {
				t.Errorf("last error %q at %v", st.LastError, st.LastErrorAt)
			}

			// Each further failure, with no success between, doubles the
			// suspension up to the cap.
			want := tc.first
			for i := 0; i < 20; i++ {
				c.t = until
				if _, ok := tr.Suspended("e"); ok {
					t.Fatal("still suspended at its end")
				}
				one(tr, "e", tc.outcome)
				want = min(want*2, tc.limit)
				until, _ = tr.Suspended("e")
				if got := until.Sub(c.t); got != want {
					t.Fatalf("suspension %d: %s, want %s", i+2, got, want)
				}
			}
			if want != tc.limit {
				t.Errorf("never reached the cap %s", tc.limit)
			}

			// One success resets the backoff.
			c.t = until
			one(tr, "e", engine.OK)
			if st := tr.Status("e"); st.State != Healthy {
				t.Fatalf("after a success: %s", st.State)
			}
			for i := 0; i < tc.after; i++ {
				one(tr, "e", tc.outcome)
			}
			if until, _ := tr.Suspended("e"); until.Sub(c.t) != tc.first {
				t.Errorf("after the reset: %s, want %s", until.Sub(c.t), tc.first)
			}
		})
	}
}

func TestInARowMeansNoSuccessBetween(t *testing.T) {
	tr, _ := newTracker(t)
	for i := 0; i < 10; i++ {
		one(tr, "e", engine.Timeout)
		one(tr, "e", engine.Timeout)
		one(tr, "e", engine.NoResults)
	}
	if _, ok := tr.Suspended("e"); ok {
		t.Fatal("two timeouts at a time suspended the engine")
	}
	if st := tr.Status("e"); st.State != Healthy {
		t.Errorf("%s after a success", st.State)
	}
}

func TestEmptyResultsDoNotSuspend(t *testing.T) {
	tr, _ := newTracker(t)
	for i := 0; i < 100; i++ {
		one(tr, "e", engine.NoResults)
	}
	st := tr.Status("e")
	if st.State != Healthy || st.SuccessRate != 1 || st.LastError != "" {
		t.Errorf("%+v", st)
	}
}

func TestIgnoredOutcomes(t *testing.T) {
	tr, _ := newTracker(t)
	for _, o := range []engine.Outcome{engine.Skipped, engine.Suspended, engine.RateCapped, engine.NotReady, ""} {
		one(tr, "e", o)
	}
	if st := tr.Status("e"); st.State != Healthy || st.Searches != 0 {
		t.Errorf("%+v", st)
	}
}

func TestFourXXAndFiveXXCountApart(t *testing.T) {
	tr, _ := newTracker(t)
	// Two 404s and two 503s in turn: neither row reaches three.
	for _, st := range []int{404, 503, 404, 503} {
		oneStatus(tr, "e", engine.HTTPError, st)
	}
	if _, ok := tr.Suspended("e"); ok {
		t.Fatal("suspended with two of each")
	}
	oneStatus(tr, "e", engine.HTTPError, 404)
	if st := tr.Status("e"); st.State != Suspended || !st.Until.Equal(tr.Now().Add(10*time.Minute)) {
		t.Errorf("a third 404: %+v, want the parse row's 10m", st)
	}
}

func TestEnginesAreSeparate(t *testing.T) {
	tr, _ := newTracker(t)
	tr.Record(1, []Report{{Engine: "a", Outcome: engine.Captcha}, {Engine: "b", Outcome: engine.OK}})
	if _, ok := tr.Suspended("a"); !ok {
		t.Error("a is not suspended")
	}
	if _, ok := tr.Suspended("b"); ok {
		t.Error("b is suspended")
	}
	if st := tr.Status("never"); st.State != Healthy || st.Searches != 0 {
		t.Errorf("an engine with no record: %+v", st)
	}
}

func TestLongerSuspensionWins(t *testing.T) {
	tr, c := newTracker(t)
	one(tr, "e", engine.Captcha) // 30 min
	one(tr, "e", engine.RateLimited)
	if until, _ := tr.Suspended("e"); !until.Equal(c.t.Add(30 * time.Minute)) {
		t.Errorf("a shorter suspension cut the longer one: until %v", until)
	}
	if st := tr.Status("e"); st.Reason != engine.Captcha || st.LastError != engine.RateLimited {
		t.Errorf("%+v", st)
	}
}

func TestRetry(t *testing.T) {
	tr, c := newTracker(t)
	if tr.Retry("e") {
		t.Error("Retry of an engine that is not suspended")
	}
	one(tr, "e", engine.Blocked)
	if !tr.Retry("e") {
		t.Fatal("Retry did not clear the suspension")
	}
	if _, ok := tr.Suspended("e"); ok {
		t.Fatal("still suspended")
	}
	if st := tr.Status("e"); st.State != Degraded {
		t.Errorf("after Retry: %s, want degraded until a success", st.State)
	}
	// The count of failures is kept: the next block suspends for longer.
	one(tr, "e", engine.Blocked)
	if until, _ := tr.Suspended("e"); until.Sub(c.t) != 10*time.Minute {
		t.Errorf("second block: %s, want 10m", until.Sub(c.t))
	}
}

func TestSuccessRateAndMedianLatency(t *testing.T) {
	tr, _ := newTracker(t)
	for i := 1; i <= 4; i++ {
		tr.Record(1, []Report{{Engine: "e", Outcome: engine.OK, Took: time.Duration(i) * 100 * time.Millisecond}})
	}
	tr.Record(1, []Report{{Engine: "e", Outcome: engine.Timeout, Took: 4 * time.Second}})
	st := tr.Status("e")
	if st.Searches != 5 || st.SuccessRate != 0.8 || st.MedianLatency != 300*time.Millisecond {
		t.Errorf("searches %d, rate %v, median %s", st.Searches, st.SuccessRate, st.MedianLatency)
	}
	tr.Record(1, []Report{{Engine: "e", Outcome: engine.OK, Took: 500 * time.Millisecond}})
	if st := tr.Status("e"); st.MedianLatency != 350*time.Millisecond {
		t.Errorf("median of an even count: %s", st.MedianLatency)
	}
	// Only the latest Window searches count.
	for i := 0; i < Window; i++ {
		tr.Record(1, []Report{{Engine: "e", Outcome: engine.Timeout, Took: time.Second}})
	}
	if st := tr.Status("e"); st.Searches != Window || st.SuccessRate != 0 || st.MedianLatency != time.Second {
		t.Errorf("after a full window of timeouts: %+v", st)
	}
}

func TestSoftBlockWarning(t *testing.T) {
	tr, _ := newTracker(t)
	empty := func(page int, others engine.Outcome) {
		tr.Record(page, []Report{{Engine: "e", Outcome: engine.NoResults}, {Engine: "other", Outcome: others}})
	}
	for i := 1; i < SoftBlockAfter; i++ {
		empty(1, engine.OK)
	}
	// Neither a later page nor a search in which no engine found
	// anything adds to the count.
	empty(2, engine.OK)
	empty(1, engine.NoResults)
	empty(1, engine.Timeout)
	if st := tr.Status("e"); st.SoftBlock || st.EmptyInARow != SoftBlockAfter-1 {
		t.Fatalf("%+v", st)
	}
	empty(1, engine.OK)
	st := tr.Status("e")
	if !st.SoftBlock || st.State != Healthy {
		t.Fatalf("after %d: %+v", SoftBlockAfter, st)
	}
	if _, ok := tr.Suspended("e"); ok {
		t.Error("the warning suspended the engine")
	}
	// Any result resets it, on any page.
	tr.Record(3, []Report{{Engine: "e", Outcome: engine.OK}})
	if st := tr.Status("e"); st.SoftBlock || st.EmptyInARow != 0 {
		t.Errorf("after a result: %+v", st)
	}
}

func TestSuspensionBackoff(t *testing.T) {
	r := Rule{After: 1, First: 30 * time.Second, Cap: 5 * time.Minute}
	for level, want := range map[int]time.Duration{
		0: 30 * time.Second, 1: 30 * time.Second, 2: time.Minute, 3: 2 * time.Minute,
		4: 4 * time.Minute, 5: 5 * time.Minute, 1000: 5 * time.Minute,
	} {
		if got := r.Suspension(level); got != want {
			t.Errorf("level %d: %s, want %s", level, got, want)
		}
	}
	huge := Rule{After: 1, First: time.Hour, Cap: 30 * 24 * time.Hour}
	if got := huge.Suspension(1 << 20); got != huge.Cap {
		t.Errorf("a high level: %s", got)
	}
}
