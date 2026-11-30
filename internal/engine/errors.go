// SPDX-License-Identifier: AGPL-3.0-or-later

package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"

	"github.com/gureetk/seekgo/internal/netx"
)

// The typed errors an engine's Search returns, wrapped or not. A page with
// the engine's no-results marker is not an error: Search returns no
// results and a nil error, and Classify calls that NoResults. ErrSkip (in
// query.go) is not a failure either.
var (
	// ErrCaptcha means the engine answered with a challenge. A challenge
	// that the client could not solve (netx.ErrChallengeFailed) counts
	// as one too.
	ErrCaptcha = errors.New("engine: captcha")
	// ErrBlocked means a 403 or an access-denied page.
	ErrBlocked = errors.New("engine: blocked")
	// ErrRateLimited means a 429.
	ErrRateLimited = errors.New("engine: rate limited")
	// ErrTimeout means the engine did not answer in time.
	ErrTimeout = errors.New("engine: timed out")
	// ErrParse means the page has neither results nor the engine's
	// no-results marker. Return it as a *ParseError, which keeps a copy
	// of the page.
	ErrParse = errors.New("engine: page not understood")
	// ErrNotReady means the engine was not asked because it is still
	// preparing, such as Mojeek before its first token. It does not count
	// against the engine's health.
	ErrNotReady = errors.New("engine: warming up")
)

// MaxSavedBody is how much of a page a ParseError keeps.
const MaxSavedBody = 64 << 10

// ParseError is ErrParse with the reason and the start of the page, for
// debugging.
type ParseError struct {
	Engine string
	Reason string
	// Body is the first MaxSavedBody bytes of the page.
	Body []byte
	// Truncated reports that the page was longer than Body.
	Truncated bool
}

// NewParseError returns a *ParseError that keeps a copy of the start of
// body.
func NewParseError(engine, reason string, body []byte) *ParseError {
	e := &ParseError{Engine: engine, Reason: reason}
	n := min(len(body), MaxSavedBody)
	e.Body = append([]byte(nil), body[:n]...)
	e.Truncated = len(body) > n
	return e
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("engine: %s: page not understood: %s (%d bytes kept)", e.Engine, e.Reason, len(e.Body))
}

// Unwrap makes errors.Is(err, ErrParse) true.
func (e *ParseError) Unwrap() error { return ErrParse }

// StatusError is an HTTP status that CheckStatus has no typed error for,
// such as a 5xx.
type StatusError struct {
	Engine     string
	StatusCode int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("engine: %s: HTTP %d %s", e.Engine, e.StatusCode, http.StatusText(e.StatusCode))
}

// CheckStatus turns a response's status into an error: nil for 2xx,
// ErrBlocked for 403, ErrRateLimited for 429 and a *StatusError for any
// other. netx leaves statuses to the engine, so each Search calls this
// before it parses.
func CheckStatus(engine string, r *netx.Response) error {
	switch c := r.StatusCode; {
	case c >= 200 && c < 300:
		return nil
	case c == http.StatusForbidden:
		return fmt.Errorf("engine: %s: HTTP 403: %w", engine, ErrBlocked)
	case c == http.StatusTooManyRequests:
		return fmt.Errorf("engine: %s: HTTP 429: %w", engine, ErrRateLimited)
	default:
		return &StatusError{Engine: engine, StatusCode: c}
	}
}

// Outcome is how one engine's part of a search ended.
type Outcome string

// Outcomes. OK, NoResults and Skipped are normal; the others make the
// engine unresponsive for that search.
const (
	OK          Outcome = "ok"
	NoResults   Outcome = "no results"
	Skipped     Outcome = "skipped"
	Captcha     Outcome = "captcha"
	Blocked     Outcome = "blocked"
	RateLimited Outcome = "rate limited"
	Timeout     Outcome = "timeout"
	ParseFailed Outcome = "parse error"
	HTTPError   Outcome = "HTTP error"
	Failed      Outcome = "error"
	// Suspended is an engine that the health layer left out of a search
	// before the fan-out. It was not asked.
	Suspended Outcome = "suspended"
	// RateCapped is an engine left out of a search because it had no
	// token under outbound.rate. It was not asked, and it does not count
	// against its health.
	RateCapped Outcome = "rate capped"
	// NotReady is an engine that returned ErrNotReady: it is still
	// warming up, was not asked, and it does not count against its health.
	NotReady Outcome = "warming up"
)

// Unresponsive reports an outcome that lists the engine as unresponsive.
func (o Outcome) Unresponsive() bool {
	switch o {
	case OK, NoResults, Skipped:
		return false
	}
	return true
}

// Classify returns the outcome of a Search that returned results and err.
func Classify(results []Result, err error) Outcome {
	var status *StatusError
	var netErr net.Error
	switch {
	case err == nil && len(results) > 0:
		return OK
	case err == nil:
		return NoResults
	case errors.Is(err, ErrSkip):
		return Skipped
	case errors.Is(err, ErrNotReady):
		return NotReady
	case errors.Is(err, ErrCaptcha), errors.Is(err, netx.ErrChallengeFailed):
		return Captcha
	case errors.Is(err, ErrBlocked):
		return Blocked
	case errors.Is(err, ErrRateLimited):
		return RateLimited
	case errors.Is(err, ErrTimeout), errors.Is(err, context.DeadlineExceeded),
		errors.As(err, &netErr) && netErr.Timeout():
		return Timeout
	case errors.Is(err, ErrParse):
		return ParseFailed
	case errors.As(err, &status):
		return HTTPError
	}
	return Failed
}
