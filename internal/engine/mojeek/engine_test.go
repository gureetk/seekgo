// SPDX-License-Identifier: AGPL-3.0-or-later

package mojeek

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/health"
	"github.com/gureetk/seekgo/internal/netx"
)

// fakeMojeek answers the handshake's and the search's requests, and
// records them. No test reaches the real site.
type fakeMojeek struct {
	t         *testing.T
	challenge []byte
	// gate, when set, holds the challenge request until it is closed.
	gate chan struct{}
	// step, when set, holds each challenge request until it takes a value.
	step chan struct{}
	// verify answers the verify call.
	verify func(r *netx.Request) *netx.Response
	// search answers a search.
	search func(r *netx.Request) *netx.Response

	mu       sync.Mutex
	requests []*netx.Request
}

func (f *fakeMojeek) Do(ctx context.Context, r *netx.Request) (*netx.Response, error) {
	f.mu.Lock()
	f.requests = append(f.requests, r)
	f.mu.Unlock()
	switch {
	case r.URL == challengeURL:
		if f.gate != nil {
			select {
			case <-f.gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if f.step != nil {
			select {
			case <-f.step:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return &netx.Response{StatusCode: 200, URL: r.URL, Body: f.challenge}, nil
	case r.URL == verifyURL:
		return f.verify(r), nil
	case strings.HasPrefix(r.URL, searchURL):
		return f.search(r), nil
	}
	f.t.Errorf("unexpected request %s", r.URL)
	return nil, errors.New("unexpected request")
}

func (f *fakeMojeek) sent(prefix string) []*netx.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*netx.Request
	for _, r := range f.requests {
		if strings.HasPrefix(r.URL, prefix) {
			out = append(out, r)
		}
	}
	return out
}

// verifyOK checks the verify call like Mojeek would not, but as a test
// must: a multipart POST whose altcha part holds the challenge and the
// right counter. It sets the token cookie.
func verifyOK(t *testing.T, counter int) func(r *netx.Request) *netx.Response {
	return func(r *netx.Request) *netx.Response {
		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if r.Method != http.MethodPost || err != nil {
			t.Errorf("verify: %s %q", r.Method, r.Header.Get("Content-Type"))
		}
		form, err := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"]).ReadForm(1 << 20)
		if err != nil || len(form.Value["altcha"]) != 1 {
			t.Errorf("verify body: %v %v", form, err)
			return &netx.Response{StatusCode: 400}
		}
		raw, err := base64.StdEncoding.DecodeString(form.Value["altcha"][0])
		var p struct {
			Challenge struct {
				Parameters map[string]any `json:"parameters"`
				Signature  string         `json:"signature"`
			} `json:"challenge"`
			Solution struct {
				Counter int `json:"counter"`
				Time    int `json:"time"`
			} `json:"solution"`
		}
		if err != nil || json.Unmarshal(raw, &p) != nil || p.Challenge.Signature == "" {
			t.Errorf("altcha part: %s %v", raw, err)
		}
		if p.Solution.Counter != counter || p.Solution.Time < 100 {
			t.Errorf("solution %+v, want counter %d", p.Solution, counter)
		}
		return &netx.Response{StatusCode: 200, URL: r.URL, Body: []byte(`{"ok":true,"verified":true}`),
			SetCookies: []*http.Cookie{{Name: TokenCookie, Value: "tok-1", MaxAge: 3600}}}
	}
}

// cheapChallenge solves at counter 0 with one PBKDF2 iteration.
var cheapChallenge = []byte(`{"parameters":{"algorithm":"PBKDF2/SHA-256","cost":1,"keyLength":32,"keyPrefix":"","nonce":"00","salt":"00"},"signature":"s"}`)

func resultsPage(t *testing.T) func(r *netx.Request) *netx.Response {
	body := readFixture(t, "web_results.plain.html")
	return func(r *netx.Request) *netx.Response {
		if r.Cookies[TokenCookie] != "tok-1" {
			return &netx.Response{StatusCode: 403, URL: r.URL, Body: readFixture(t, "web_page2-failed.plain.html")}
		}
		return &netx.Response{StatusCode: 200, URL: r.URL, Body: body}
	}
}

func waitToken(t *testing.T, e *Engine, c netx.Client) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := e.hs.Token(c); ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no token: %v", e.hs.Err())
}

// The whole handshake on the hand-made challenge, then a search with its
// token.
func TestSearchAfterHandshake(t *testing.T) {
	f := &fakeMojeek{t: t, challenge: readFixture(t, "challenge_synthetic.json"), verify: verifyOK(t, syntheticCounter), search: resultsPage(t)}
	e := New()
	stop := e.Warm(f, nil)
	defer stop()
	waitToken(t, e, f)
	got, err := e.Search(context.Background(), f, engine.Query{Text: "rust programming", Page: 2})
	if err != nil || len(got) != 10 {
		t.Fatalf("got %d results, %v", len(got), err)
	}
	s := f.sent(searchURL)
	if len(s) != 1 || !strings.HasSuffix(s[0].URL, "&s=11") || s[0].Cookies["lb"] != "en" {
		t.Errorf("search request %+v", s)
	}
	if n := len(f.sent(challengeURL)); n != 1 {
		t.Errorf("%d handshakes", n)
	}
}

// A search during the first handshake fails at once as warming up, which
// health ignores, and the handshake runs once for all of them, in the
// background.
func TestSearchWithoutTokenDoesNotWait(t *testing.T) {
	f := &fakeMojeek{t: t, challenge: cheapChallenge, gate: make(chan struct{}), verify: verifyOK(t, 0), search: resultsPage(t)}
	e := New()
	defer e.hs.Close()
	start := time.Now()
	var wg sync.WaitGroup
	var failed atomic.Int64
	tr := health.New(health.DefaultRules(), time.Now)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := e.Search(context.Background(), f, engine.Query{Text: "x"})
			o := engine.Classify(res, err)
			if errors.Is(err, engine.ErrNotReady) && !errors.Is(err, netx.ErrChallengeFailed) && o == engine.NotReady {
				failed.Add(1)
			}
			tr.Record(1, []health.Report{{Engine: Name, Outcome: o}})
		}()
	}
	wg.Wait()
	if d := time.Since(start); d > time.Second || failed.Load() != 10 {
		t.Errorf("%d of 10 searches warming up at once, in %v", failed.Load(), d)
	}
	if st := tr.Status(Name); st.State != health.Healthy || st.Searches != 0 || st.LastError != "" {
		t.Errorf("health recorded the warm-up: %+v", st)
	}
	if n := len(f.sent(searchURL)); n != 0 {
		t.Errorf("%d searches sent without a token", n)
	}
	close(f.gate)
	waitToken(t, e, f)
	if n := len(f.sent(challengeURL)); n != 1 {
		t.Errorf("%d handshakes for 10 searches, want 1", n)
	}
	if res, err := e.Search(context.Background(), f, engine.Query{Text: "x"}); err != nil || len(res) != 10 {
		t.Errorf("after the handshake: %d results, %v", len(res), err)
	}
}

// A failed handshake leaves Mojeek warming up, with the reason, until
// FailuresForCaptcha handshakes in a row have failed; then a search
// without a token is a captcha with the last error. The handshake is tried
// again by itself; a search does not start one.
func TestSearchAfterFailedHandshakes(t *testing.T) {
	for name, verify := range map[string]func(*netx.Request) *netx.Response{
		"rejected": func(r *netx.Request) *netx.Response {
			return &netx.Response{StatusCode: 200, Body: []byte(`{"ok":true,"verified":false}`)}
		},
		"no cookie": func(r *netx.Request) *netx.Response {
			return &netx.Response{StatusCode: 200, Body: readFixture(t, "verify.plain.txt")}
		},
		"HTTP 403": func(r *netx.Request) *netx.Response {
			return &netx.Response{StatusCode: 403, Body: readFixture(t, "web_none-failed.plain.html")}
		},
	} {
		f := &fakeMojeek{t: t, challenge: cheapChallenge, step: make(chan struct{}), verify: verify, search: resultsPage(t)}
		e := New()
		e.hs.SetRetry(time.Millisecond, time.Millisecond)
		e.Warm(f, nil)
		for n := 1; n <= FailuresForCaptcha; n++ {
			f.step <- struct{}{} // let handshake n get its challenge
			deadline := time.Now().Add(10 * time.Second)
			for e.hs.Failures() < n && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if got := e.hs.Failures(); got != n {
				t.Fatalf("%s: %d failed handshakes, want %d", name, got, n)
			}
			res, err := e.Search(context.Background(), f, engine.Query{Text: "x"})
			want, wantErr := engine.NotReady, engine.ErrNotReady
			if n >= FailuresForCaptcha {
				want, wantErr = engine.Captcha, netx.ErrChallengeFailed
			}
			if got := engine.Classify(res, err); got != want || !errors.Is(err, wantErr) || !strings.Contains(err.Error(), "last") {
				t.Errorf("%s, after %d failures: %q, %v; want %q", name, n, got, err, want)
			}
		}
		if n := len(f.sent(searchURL)); n != 0 {
			t.Errorf("%s: %d searches sent without a token", name, n)
		}
		e.hs.Close()
		if n := len(f.sent(challengeURL)); n != FailuresForCaptcha && n != FailuresForCaptcha+1 {
			t.Errorf("%s: %d handshakes, want %d and the retry that Close stopped", name, n, FailuresForCaptcha)
		}
	}
}

// A 403 or a challenge with a token drops the token and starts a new
// handshake.
func TestSearchRejectedToken(t *testing.T) {
	for name, tc := range map[string]struct {
		resp *netx.Response
		want error
	}{
		"403":       {&netx.Response{StatusCode: 403, Body: []byte("<title>403 - Forbidden</title>")}, engine.ErrBlocked},
		"challenge": {&netx.Response{StatusCode: 200, URL: base + "/captcha/?r=1", Body: []byte(`<altcha-widget></altcha-widget>`)}, engine.ErrCaptcha},
	} {
		f := &fakeMojeek{t: t, challenge: cheapChallenge, verify: verifyOK(t, 0)}
		f.search = func(r *netx.Request) *netx.Response { return tc.resp }
		e := New()
		e.Warm(f, nil)
		waitToken(t, e, f)
		_, err := e.Search(context.Background(), f, engine.Query{Text: "x"})
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
		deadline := time.Now().Add(10 * time.Second)
		for len(f.sent(challengeURL)) < 2 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if n := len(f.sent(challengeURL)); n != 2 {
			t.Errorf("%s: %d handshakes, want a new one", name, n)
		}
		e.hs.Close()
	}
}

func TestTokenExpiry(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	s := Solver{Now: func() time.Time { return now }}
	for name, tc := range map[string]struct {
		ck   *http.Cookie
		want time.Time
	}{
		"max-age":           {&http.Cookie{Name: TokenCookie, Value: "v", MaxAge: 600}, now.Add(10 * time.Minute)},
		"max-age too short": {&http.Cookie{Name: TokenCookie, Value: "v", MaxAge: 1}, now.Add(MinTokenLife)},
		"max-age too long":  {&http.Cookie{Name: TokenCookie, Value: "v", MaxAge: 7 * 24 * 3600}, now.Add(MaxTokenLife)},
		"max-age overflow":  {&http.Cookie{Name: TokenCookie, Value: "v", MaxAge: math.MaxInt}, now.Add(MaxTokenLife)},
		"expires":           {&http.Cookie{Name: TokenCookie, Value: "v", Expires: now.Add(2 * time.Hour)}, now.Add(2 * time.Hour)},
		"expires too short": {&http.Cookie{Name: TokenCookie, Value: "v", Expires: now.Add(10 * time.Second)}, now.Add(MinTokenLife)},
		"expires too long":  {&http.Cookie{Name: TokenCookie, Value: "v", Expires: now.Add(72 * time.Hour)}, now.Add(MaxTokenLife)},
		"session":           {&http.Cookie{Name: TokenCookie, Value: "v"}, now.Add(DefaultTokenLife)},
	} {
		tok, err := s.token(&netx.Response{SetCookies: []*http.Cookie{{Name: "other", Value: "x"}, tc.ck}})
		if err != nil || !tok.Expires.Equal(tc.want) || tok.Cookies[TokenCookie] != "v" {
			t.Errorf("%s: %+v %v (want expires %v)", name, tok, err, tc.want)
		}
	}
	if _, err := s.token(&netx.Response{SetCookies: []*http.Cookie{{Name: TokenCookie, Value: "v", MaxAge: -1}}}); !errors.Is(err, netx.ErrChallengeFailed) {
		t.Errorf("deleted cookie: %v", err)
	}
}

func TestEngineInfo(t *testing.T) {
	i := New().Info()
	if i.ID != Name || i.Name != "Mojeek" || !i.Serves(engine.Query{Page: 10}) || i.Serves(engine.Query{Page: 11}) ||
		i.Serves(engine.Query{Category: engine.Images}) {
		t.Errorf("info %+v", i)
	}
}
