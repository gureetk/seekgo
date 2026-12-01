// SPDX-License-Identifier: AGPL-3.0-or-later

// Package health keeps each engine's health: healthy, degraded (failures
// since its last success, still asked) or suspended until a time.
//
// A captcha, a block or a rate-limit answer suspends an engine at once.
// Timeouts, 5xx answers, connection errors, other 4xx answers and pages
// not understood suspend it only after a few in a row, so one slow reply or one odd
// query cannot take an engine out. Each kind of failure has its own Rule.
// Suspensions back off exponentially, and one success resets them. A
// search that found nothing is a success.
//
// State lives in memory, so a restart clears it.
package health

import (
	"slices"
	"sync"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
)

// State is an engine's health.
type State string

// States.
const (
	Healthy   State = "healthy"
	Degraded  State = "degraded"
	Suspended State = "suspended"
)

// Window is how many of an engine's latest searches its success rate and
// median latency cover.
const Window = 20

// SoftBlockAfter is how many page-1 searches in a row an engine may find
// nothing while another engine has results before it gets a soft-block
// warning. The warning never suspends it.
const SoftBlockAfter = 5

// Rule is when one kind of failure suspends an engine, and for how long.
type Rule struct {
	// After is how many failures of this kind in a row suspend the
	// engine.
	After int
	// First is the first suspension. Each further one, with no success
	// between, lasts twice as long as the one before, up to Cap.
	First time.Duration
	Cap   time.Duration
}

// Rules has one Rule for each kind of failure.
type Rules struct {
	Captcha     Rule
	Blocked     Rule
	RateLimited Rule
	// Timeout covers timeouts, 5xx and other non-4xx HTTP statuses, and
	// connection errors.
	Timeout Rule
	// Parse covers pages not understood, and 4xx statuses other than
	// 403 and 429: the engine changed or dislikes the request, so asking
	// again soon does not help.
	Parse Rule
}

// DefaultRules are the plan's starting values.
func DefaultRules() Rules {
	return Rules{
		Captcha:     Rule{After: 1, First: 30 * time.Minute, Cap: 24 * time.Hour},
		Blocked:     Rule{After: 1, First: 5 * time.Minute, Cap: 6 * time.Hour},
		RateLimited: Rule{After: 1, First: 5 * time.Minute, Cap: time.Hour},
		Timeout:     Rule{After: 3, First: 30 * time.Second, Cap: 5 * time.Minute},
		Parse:       Rule{After: 3, First: 10 * time.Minute, Cap: time.Hour},
	}
}

// Suspension returns how long the level-th suspension in a row lasts: 1
// is First, and each level after doubles it, up to Cap.
func (r Rule) Suspension(level int) time.Duration {
	d := r.First
	for i := 1; i < level; i++ {
		if d >= r.Cap/2 {
			return r.Cap
		}
		d *= 2
	}
	return min(d, r.Cap)
}

// kind is a class of failure with its own Rule.
type kind int

const (
	kindCaptcha kind = iota
	kindBlocked
	kindRateLimited
	kindTimeout
	kindParse
	numKinds
)

func (r Rules) rule(k kind) Rule {
	return [numKinds]Rule{r.Captcha, r.Blocked, r.RateLimited, r.Timeout, r.Parse}[k]
}

// kindOf returns the kind of failure an outcome is, with status the HTTP
// status of an HTTPError. ok is false for a success and for outcomes that
// count neither way.
func kindOf(o engine.Outcome, status int) (k kind, ok bool) {
	switch o {
	case engine.Captcha:
		return kindCaptcha, true
	case engine.Blocked:
		return kindBlocked, true
	case engine.RateLimited:
		return kindRateLimited, true
	case engine.HTTPError:
		if status >= 400 && status < 500 {
			return kindParse, true
		}
		return kindTimeout, true
	case engine.Timeout, engine.Failed:
		return kindTimeout, true
	case engine.ParseFailed:
		return kindParse, true
	}
	return 0, false
}

func success(o engine.Outcome) bool { return o == engine.OK || o == engine.NoResults }

// Report is how one engine did in one real fan-out.
type Report struct {
	Engine  string
	Outcome engine.Outcome
	Took    time.Duration
	// StatusCode is the HTTP status of an HTTPError, which picks its
	// row: 4xx is a parse error, anything else a timeout. 0 otherwise.
	// The error's own text is not reported: it can hold the server's
	// addresses, and /engines, which is open to every visitor, shows
	// what the tracker keeps. The log has the text.
	StatusCode int
	// SavedPage is the file name of the saved copy of a page not
	// understood, or empty.
	SavedPage string
}

// Tracker keeps every engine's health. It is safe for concurrent use.
type Tracker struct {
	rules Rules
	now   func() time.Time

	mu      sync.Mutex
	engines map[string]*record
}

type record struct {
	// streak counts the failures of each kind since the last success.
	streak [numKinds]int
	// level counts the suspensions of each kind since the last success.
	level [numKinds]int

	until  time.Time
	reason engine.Outcome

	// lastErr is the outcome of the latest failure, lastStatus its HTTP
	// status or 0, lastErrAt its time and lastSaved its saved page.
	lastErr    engine.Outcome
	lastStatus int
	lastErrAt  time.Time
	lastSaved  string

	recent [Window]sample
	n      int // samples in recent, up to Window
	next   int // where the next sample goes

	// empty counts the page-1 searches in a row in which the engine found
	// nothing while another engine had results.
	empty int
}

type sample struct {
	ok   bool
	took time.Duration
}

// New returns a Tracker with these rules. now is the clock; nil means
// time.Now.
func New(rules Rules, now func() time.Time) *Tracker {
	if now == nil {
		now = time.Now
	}
	return &Tracker{rules: rules, now: now, engines: map[string]*record{}}
}

// Now returns the Tracker's clock reading, so a page can show how long a
// suspension has left.
func (t *Tracker) Now() time.Time { return t.now() }

func (t *Tracker) get(id string) *record {
	r, ok := t.engines[id]
	if !ok {
		r = &record{}
		t.engines[id] = r
	}
	return r
}

// Record takes the reports of one real fan-out for this page: one for
// each engine asked. An outcome that is neither a success nor a failure
// (skipped, suspended, rate capped, warming up) is ignored.
func (t *Tracker) Record(page int, reports []Report) {
	now := t.now()
	found := 0
	for _, rep := range reports {
		if rep.Outcome == engine.OK {
			found++
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, rep := range reports {
		k, failed := kindOf(rep.Outcome, rep.StatusCode)
		if !failed && !success(rep.Outcome) {
			continue
		}
		r := t.get(rep.Engine)
		r.recent[r.next] = sample{ok: !failed, took: rep.Took}
		r.next = (r.next + 1) % Window
		r.n = min(r.n+1, Window)

		switch {
		case rep.Outcome == engine.OK:
			r.empty = 0
		case rep.Outcome == engine.NoResults && page <= 1 && found > 0:
			r.empty++
		}
		if !failed {
			r.streak, r.level = [numKinds]int{}, [numKinds]int{}
			continue
		}
		r.lastErr, r.lastStatus, r.lastErrAt, r.lastSaved = rep.Outcome, rep.StatusCode, now, rep.SavedPage
		r.streak[k]++
		rule := t.rules.rule(k)
		if r.streak[k] < rule.After {
			continue
		}
		r.level[k]++
		if end := now.Add(rule.Suspension(r.level[k])); end.After(r.until) {
			r.until, r.reason = end, rep.Outcome
		}
	}
}

// Suspended reports whether the engine is suspended now, and until when.
func (t *Tracker) Suspended(id string) (until time.Time, ok bool) {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if r, found := t.engines[id]; found && now.Before(r.until) {
		return r.until, true
	}
	return time.Time{}, false
}

// Retry clears the engine's suspension, so the next search asks it. It
// keeps the count of failures, so a failure at once suspends it again,
// for longer. It reports whether the engine was suspended.
func (t *Tracker) Retry(id string) bool {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	r, ok := t.engines[id]
	if !ok || !now.Before(r.until) {
		return false
	}
	r.until = time.Time{}
	return true
}

// Status is a snapshot of one engine's health.
type Status struct {
	Engine string
	State  State
	// Until is the end of the suspension, and Reason the outcome that
	// caused it, while State is Suspended.
	Until  time.Time
	Reason engine.Outcome
	// LastError is the outcome of the latest failure, LastStatusCode its
	// HTTP status (0 when it had none) and LastErrorAt its time.
	// LastError is empty if the engine has not failed. Nothing else of
	// the error is kept.
	LastError      engine.Outcome
	LastStatusCode int
	LastErrorAt    time.Time
	// SavedPage is the file name of the page saved with the last error,
	// or empty.
	SavedPage string
	// Searches is how many of the latest searches SuccessRate and
	// MedianLatency cover, up to Window. Both are 0 when it is 0.
	Searches      int
	SuccessRate   float64
	MedianLatency time.Duration
	// EmptyInARow is the count behind SoftBlock: page-1 searches in a
	// row in which the engine found nothing while another engine had
	// results.
	EmptyInARow int
	SoftBlock   bool
}

// Status returns the engine's health now. An engine with no record yet is
// healthy.
func (t *Tracker) Status(id string) Status {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	st := Status{Engine: id, State: Healthy}
	r, ok := t.engines[id]
	if !ok {
		return st
	}
	switch {
	case now.Before(r.until):
		st.State, st.Until, st.Reason = Suspended, r.until, r.reason
	case r.streak != [numKinds]int{}:
		st.State = Degraded
	}
	st.LastError, st.LastStatusCode, st.LastErrorAt, st.SavedPage = r.lastErr, r.lastStatus, r.lastErrAt, r.lastSaved
	st.EmptyInARow = r.empty
	st.SoftBlock = r.empty >= SoftBlockAfter
	st.Searches = r.n
	if r.n == 0 {
		return st
	}
	took := make([]time.Duration, 0, r.n)
	oks := 0
	for _, s := range r.recent[:r.n] {
		if s.ok {
			oks++
		}
		took = append(took, s.took)
	}
	st.SuccessRate = float64(oks) / float64(r.n)
	slices.Sort(took)
	if m := len(took) / 2; len(took)%2 == 1 {
		st.MedianLatency = took[m]
	} else {
		st.MedianLatency = (took[m-1] + took[m]) / 2
	}
	return st
}
