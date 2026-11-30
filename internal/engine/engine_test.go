// SPDX-License-Identifier: AGPL-3.0-or-later

package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/netx"
)

// stub is an Engine that returns fixed results.
type stub struct {
	info    Info
	results []Result
	err     error
}

func (s stub) Info() Info { return s.info }
func (s stub) Search(context.Context, netx.Client, Query) ([]Result, error) {
	return s.results, s.err
}

var _ Engine = stub{}

func TestInfoServes(t *testing.T) {
	web := Info{ID: "bing", Categories: []Category{Web, Images}, MaxPage: map[Category]int{Web: 1}}
	for _, c := range []struct {
		q    Query
		want bool
	}{
		{Query{}, true},
		{Query{Page: 1}, true},
		{Query{Page: 2}, false},
		{Query{Category: Images, Page: 9}, true},
		{Query{Category: "video"}, false},
	} {
		if got := web.Serves(c.q); got != c.want {
			t.Errorf("Serves(%+v) = %v, want %v", c.q, got, c.want)
		}
	}
	if (Query{}).CategoryOrWeb() != Web || (Query{Category: Images}).CategoryOrWeb() != Images {
		t.Error("CategoryOrWeb")
	}
}

func TestResultEngines(t *testing.T) {
	r := Result{Hits: []Hit{{"brave", 2}, {"bing", 1}}}
	if got := strings.Join(r.Engines(), ","); got != "brave,bing" {
		t.Errorf("Engines() = %s", got)
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

var _ net.Error = timeoutErr{}

func TestClassify(t *testing.T) {
	some := []Result{{URL: "https://example.org/"}}
	for _, c := range []struct {
		results []Result
		err     error
		want    Outcome
	}{
		{some, nil, OK},
		{nil, nil, NoResults},
		{[]Result{}, nil, NoResults},
		{nil, ErrSkip, Skipped},
		{nil, fmt.Errorf("mojeek: no token yet: %w", ErrNotReady), NotReady},
		{nil, fmt.Errorf("bing: %w", ErrCaptcha), Captcha},
		{nil, fmt.Errorf("mojeek: solve: %w", netx.ErrChallengeFailed), Captcha},
		{nil, ErrBlocked, Blocked},
		{nil, ErrRateLimited, RateLimited},
		{nil, ErrTimeout, Timeout},
		{nil, fmt.Errorf("get: %w", context.DeadlineExceeded), Timeout},
		{nil, &net.OpError{Op: "dial", Err: timeoutErr{}}, Timeout},
		{nil, NewParseError("bing", "no b_algo", []byte("<html>")), ParseFailed},
		{nil, &StatusError{Engine: "brave", StatusCode: 502}, HTTPError},
		{nil, errors.New("connection refused"), Failed},
		{nil, context.Canceled, Failed},
	} {
		if got := Classify(c.results, c.err); got != c.want {
			t.Errorf("Classify(%d results, %v) = %q, want %q", len(c.results), c.err, got, c.want)
		}
	}
	for o, want := range map[Outcome]bool{OK: false, NoResults: false, Skipped: false, NotReady: true, Captcha: true, Timeout: true, Failed: true} {
		if o.Unresponsive() != want {
			t.Errorf("%q.Unresponsive() = %v", o, !want)
		}
	}
}

func TestCheckStatus(t *testing.T) {
	for code, want := range map[int]error{200: nil, 204: nil, 403: ErrBlocked, 429: ErrRateLimited} {
		err := CheckStatus("bing", &netx.Response{StatusCode: code})
		if !errors.Is(err, want) || (want == nil) != (err == nil) {
			t.Errorf("CheckStatus(%d) = %v, want %v", code, err, want)
		}
	}
	for _, code := range []int{302, 404, 500, 503} {
		var se *StatusError
		err := CheckStatus("bing", &netx.Response{StatusCode: code})
		if !errors.As(err, &se) || se.StatusCode != code || Classify(nil, err) != HTTPError {
			t.Errorf("CheckStatus(%d) = %v", code, err)
		}
	}
}

func TestParseErrorKeepsTheStart(t *testing.T) {
	body := []byte(strings.Repeat("x", MaxSavedBody+10))
	e := NewParseError("brave", "no results and no marker", body)
	if len(e.Body) != MaxSavedBody || !e.Truncated || !errors.Is(e, ErrParse) {
		t.Errorf("len %d, truncated %v, is ErrParse %v", len(e.Body), e.Truncated, errors.Is(e, ErrParse))
	}
	body[0] = 'y'
	if e.Body[0] != 'x' {
		t.Error("the copy shares the page's memory")
	}
	short := NewParseError("brave", "r", []byte("<p>"))
	if string(short.Body) != "<p>" || short.Truncated {
		t.Errorf("short: %q %v", short.Body, short.Truncated)
	}
	if !strings.Contains(short.Error(), "brave") || !strings.Contains(short.Error(), "r (3 bytes kept)") {
		t.Errorf("Error() = %s", short.Error())
	}
}

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	both := []Category{Web, Images}
	for _, e := range []stub{
		{info: Info{ID: "bing", Categories: both}},
		{info: Info{ID: "duckduckgo", Categories: []Category{Web}}},
		{info: Info{ID: "brave", Categories: both}},
	} {
		if err := r.Register(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Register(stub{info: Info{ID: "bing"}}); err == nil {
		t.Error("registered bing twice")
	}
	if err := r.Register(stub{}); err == nil {
		t.Error("registered an empty ID")
	}
	if got := strings.Join(r.IDs(), ","); got != "bing,duckduckgo,brave" {
		t.Errorf("IDs() = %s", got)
	}
	if e, ok := r.Get("brave"); !ok || e.Info().ID != "brave" {
		t.Error("Get(brave)")
	}
	if _, ok := r.Get("mojeek"); ok {
		t.Error("Get(mojeek) found one")
	}
	ids := func(es []Engine) string {
		var s []string
		for _, e := range es {
			s = append(s, e.Info().ID)
		}
		return strings.Join(s, ",")
	}
	order := []string{"brave", "mojeek", "bing", "duckduckgo", "brave"}
	if got := ids(r.Select("", order)); got != "brave,bing,duckduckgo" {
		t.Errorf("Select(web) = %s", got)
	}
	if got := ids(r.Select(Images, order)); got != "brave,bing" {
		t.Errorf("Select(images) = %s", got)
	}
}
