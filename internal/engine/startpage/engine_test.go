// SPDX-License-Identifier: AGPL-3.0-or-later

package startpage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/enginetest"
	"github.com/gureetk/seekgo/internal/netx"
)

// A fake Startpage on an httptest server, reached with the real plain
// client. Each route answers with its handlers in turn; the last one
// repeats. No test reaches the real site.

const (
	chalData   = "made-up-random-data-for-the-fake-startpage-0123456789abcdef"
	chalID     = "019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a5b"
	chalCookie = "anubis-cookie-verification"
	passCookie = "anubis-auth"
)

// seen is one request the fake received.
type seen struct {
	method, path, query string
	form                url.Values
	cookies             map[string]string
	header              http.Header
}

type fakeStartpage struct {
	t      *testing.T
	routes map[string][]http.HandlerFunc
	mu     sync.Mutex
	calls  map[string]int
	seen   map[string][]seen
	url    string
}

// route names a request: home, search (the POST), get (the search as a
// GET), pass (the answer to a challenge) or captcha.
func route(r *http.Request) string {
	switch {
	case r.URL.Path == "/":
		return "home"
	case r.URL.Path == searchPath && r.Method == http.MethodPost:
		return "search"
	case r.URL.Path == searchPath:
		return "get"
	case r.URL.Path == PassChallengePath:
		return "pass"
	}
	return r.URL.Path
}

func newFake(t *testing.T, routes map[string][]http.HandlerFunc) *fakeStartpage {
	f := &fakeStartpage{t: t, routes: routes, calls: map[string]int{}, seen: map[string][]seen{}}
	srv := enginetest.Server(t, http.HandlerFunc(f.serve))
	f.url = srv.URL
	return f
}

func (f *fakeStartpage) serve(w http.ResponseWriter, r *http.Request) {
	name := route(r)
	body, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(body))
	cookies := map[string]string{}
	for _, c := range r.Cookies() {
		cookies[c.Name] = c.Value
	}
	f.mu.Lock()
	n := f.calls[name]
	f.calls[name]++
	f.seen[name] = append(f.seen[name], seen{r.Method, r.URL.Path, r.URL.RawQuery, form, cookies, r.Header.Clone()})
	hs := f.routes[name]
	f.mu.Unlock()
	if len(hs) == 0 {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		http.Error(w, "unexpected", http.StatusNotFound)
		return
	}
	hs[min(n, len(hs)-1)](w, r)
}

func (f *fakeStartpage) count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[name]
}

func (f *fakeStartpage) last(name string) seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.seen[name]
	if len(s) == 0 {
		f.t.Fatalf("no %s request", name)
	}
	return s[len(s)-1]
}

func page(t *testing.T, name string) http.HandlerFunc {
	_, body := enginetest.Fixture(t, Name, name)
	return func(w http.ResponseWriter, _ *http.Request) { w.Write(body) }
}

// challenge answers with a made-up Anubis page of the given difficulty and
// sets the cookie Anubis sets with it.
func challenge(difficulty int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: chalCookie, Value: "chal-1", Path: "/"})
		io.WriteString(w, anubisPage("fast", difficulty, chalData, chalID, ""))
	}
}

// pass checks a handed-in answer as Anubis would, and as a test must, then
// sets the pass cookie and redirects to redir.
func pass(t *testing.T, difficulty int, redir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		sum := sha256.Sum256([]byte(chalData + q.Get("nonce")))
		if q.Get("response") != hex.EncodeToString(sum[:]) || !strings.HasPrefix(q.Get("response"), strings.Repeat("0", difficulty)) {
			t.Errorf("pass: wrong answer %s for nonce %s", q.Get("response"), q.Get("nonce"))
		}
		if _, err := strconv.Atoi(q.Get("elapsedTime")); err != nil || q.Get("id") != chalID || q.Get("redir") != redir {
			t.Errorf("pass: %s", r.URL.RawQuery)
		}
		if c, err := r.Cookie(chalCookie); err != nil || c.Value != "chal-1" {
			t.Errorf("pass: without the challenge's cookie")
		}
		http.SetCookie(w, &http.Cookie{Name: passCookie, Value: "pass-1", Path: "/", MaxAge: 3600})
		http.SetCookie(w, &http.Cookie{Name: chalCookie, Value: "", Path: "/", MaxAge: -1})
		http.Redirect(w, r, redir, http.StatusFound)
	}
}

func redirect(to string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, to, http.StatusFound) }
}

func search(t *testing.T, e *Engine, q engine.Query) ([]engine.Result, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return e.Search(ctx, enginetest.Client(t), q)
}

var rust = engine.Query{Text: "rust programming", SafeSearch: engine.SafeModerate}

// The handshake gets the sc code from the home page; the search posts it
// with the form, the preferences cookie, Origin and Referer. The session is
// kept: page 2 needs no second handshake.
func TestSearch(t *testing.T) {
	f := newFake(t, map[string][]http.HandlerFunc{
		"home":   {page(t, "home.plain.html")},
		"search": {page(t, "web_results.plain.html")},
	})
	e := newEngine(f.url)
	got, err := search(t, e, rust)
	if err != nil || len(got) != 10 {
		t.Fatalf("got %d results, %v", len(got), err)
	}
	_, home := enginetest.Fixture(t, Name, "home.plain.html")
	sc, _ := ParseHome(home)
	s := f.last("search")
	if s.form.Get("sc") != sc || s.form.Get("query") != "rust programming" || s.form.Get("qadf") != "moderate" || s.form.Has("page") {
		t.Errorf("search form %v", s.form)
	}
	if s.cookies[PreferencesCookie] != Preferences("moderate") || !strings.Contains(s.cookies[PreferencesCookie], "disable_family_filterEEEmoderateN1N") {
		t.Errorf("search cookies %v", s.cookies)
	}
	if s.header.Get("Origin") != f.url || s.header.Get("Referer") != f.url+"/" {
		t.Errorf("Origin %q, Referer %q", s.header.Get("Origin"), s.header.Get("Referer"))
	}
	// Page 2 with safe search off: the cookie is built for each search,
	// with the search's own qadf word.
	if _, err := search(t, e, engine.Query{Text: "rust programming", Page: 2, SafeSearch: engine.SafeOff}); err != nil {
		t.Fatal(err)
	}
	s = f.last("search")
	if f.count("home") != 1 || s.form.Get("page") != "2" || s.form.Get("qadf") != "none" || s.cookies[PreferencesCookie] != Preferences("none") {
		t.Errorf("home %d times, page %q, qadf %q, cookie %q", f.count("home"), s.form.Get("page"), s.form.Get("qadf"), s.cookies[PreferencesCookie])
	}
}

// A challenge on the home page is solved and handed in, and the home page
// asked again with every cookie. The searches carry the pass cookie.
func TestChallengeOnHome(t *testing.T) {
	f := newFake(t, map[string][]http.HandlerFunc{
		"home":   {challenge(2), page(t, "home.plain.html")},
		"pass":   {pass(t, 2, "/")},
		"search": {page(t, "web_results.plain.html")},
	})
	e := newEngine(f.url)
	if got, err := search(t, e, rust); err != nil || len(got) != 10 {
		t.Fatalf("got %d results, %v", len(got), err)
	}
	if f.count("home") != 2 || f.count("pass") != 1 {
		t.Errorf("home %d times, pass %d times", f.count("home"), f.count("pass"))
	}
	if h := f.last("home"); h.cookies[passCookie] != "pass-1" || h.cookies[chalCookie] != "" {
		t.Errorf("second home request cookies %v", h.cookies)
	}
	if s := f.last("search"); s.cookies[passCookie] != "pass-1" {
		t.Errorf("search cookies %v", s.cookies)
	}
}

// A challenge on a search: solved, handed in, the POST sent again, and its
// 302 to the same search as a GET followed once.
func TestChallengeOnSearch(t *testing.T) {
	f := newFake(t, map[string][]http.HandlerFunc{
		"home":   {page(t, "home.plain.html")},
		"search": {challenge(2), redirect(searchPath + "?query=rust+programming&cat=web&sc=x")},
		"pass":   {pass(t, 2, searchPath)},
		"get":    {page(t, "web_results.plain.html")},
	})
	e := newEngine(f.url)
	if got, err := search(t, e, rust); err != nil || len(got) != 10 {
		t.Fatalf("got %d results, %v", len(got), err)
	}
	if f.count("search") != 2 || f.count("pass") != 1 || f.count("get") != 1 {
		t.Errorf("search %d, pass %d, get %d", f.count("search"), f.count("pass"), f.count("get"))
	}
	g := f.last("get")
	if g.cookies[passCookie] != "pass-1" || g.query != "query=rust+programming&cat=web&sc=x" {
		t.Errorf("GET %s with cookies %v", g.query, g.cookies)
	}
	// The pass cookie stays in the session for the next search.
	f.routes["search"] = []http.HandlerFunc{page(t, "web_results.plain.html")}
	if _, err := search(t, e, rust); err != nil {
		t.Fatal(err)
	}
	if s := f.last("search"); s.cookies[passCookie] != "pass-1" || f.count("home") != 1 {
		t.Errorf("next search cookies %v, home %d times", s.cookies, f.count("home"))
	}
}

// A 302 to the same search as a GET is followed once, also without a
// challenge before it.
func TestRedirectToSameSearch(t *testing.T) {
	f := newFake(t, map[string][]http.HandlerFunc{
		"home":   {page(t, "home.plain.html")},
		"search": {redirect(searchPath + "?query=rust")},
		"get":    {redirect(searchPath + "?query=rust&again=1")},
	})
	_, err := search(t, newEngine(f.url), rust)
	var status *engine.StatusError
	if !errors.As(err, &status) || status.StatusCode != http.StatusFound || f.count("get") != 1 {
		t.Errorf("a second redirect: %v, GET %d times", err, f.count("get"))
	}
	f.routes["get"] = []http.HandlerFunc{page(t, "web_none.plain.html")}
	got, err := search(t, newEngine(f.url), rust)
	if err != nil || len(got) != 0 || f.count("get") != 2 {
		t.Errorf("no results page: %d results, %v, GET %d times", len(got), err, f.count("get"))
	}

	// A redirect that changes the scheme (https -> http) on the same host and
	// path is not considered the same request and is not followed.
	e := New()
	req := &netx.Request{URL: "https://www.startpage.com/sp/search"}
	sameScheme, _ := url.Parse("https://www.startpage.com/sp/search?query=rust")
	diffScheme, _ := url.Parse("http://www.startpage.com/sp/search?query=rust")
	if !e.same(sameScheme, req) {
		t.Error("same scheme was rejected")
	}
	if e.same(diffScheme, req) {
		t.Error("different scheme (https -> http) was accepted by same()")
	}
}

// A redirect to /sp/captcha is a captcha, on a search and on the home page,
// and the session is dropped.
func TestCaptchaRedirect(t *testing.T) {
	f := newFake(t, map[string][]http.HandlerFunc{
		"home":   {page(t, "home.plain.html")},
		"search": {redirect(captchaPath + "?r=1")},
	})
	e := newEngine(f.url)
	if _, err := search(t, e, rust); !errors.Is(err, engine.ErrCaptcha) {
		t.Errorf("search: %v", err)
	}
	if f.count("/sp/captcha") != 0 {
		t.Error("the captcha redirect was followed")
	}
	if _, _ = search(t, e, rust); f.count("home") != 2 {
		t.Errorf("home %d times; the session was kept after a captcha", f.count("home"))
	}

	f = newFake(t, map[string][]http.HandlerFunc{"home": {redirect(captchaPath)}})
	if _, err := search(t, newEngine(f.url), rust); !errors.Is(err, engine.ErrCaptcha) || f.count("search") != 0 {
		t.Errorf("home: %v, search %d times", err, f.count("search"))
	}
}

// A home page without an sc code is a captcha.
func TestHomeWithoutSC(t *testing.T) {
	f := newFake(t, map[string][]http.HandlerFunc{
		"home": {func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `<html><body><form id="search" action="/sp/search"><input name="query"></form></body></html>`)
		}},
	})
	_, err := search(t, newEngine(f.url), rust)
	if !errors.Is(err, engine.ErrCaptcha) || engine.Classify(nil, err) != engine.Captcha || f.count("search") != 0 {
		t.Errorf("%v, search %d times", err, f.count("search"))
	}
}

// A challenge that comes back after it was answered is a captcha, on a
// search and on the home page.
func TestChallengeComesBack(t *testing.T) {
	f := newFake(t, map[string][]http.HandlerFunc{
		"home":   {page(t, "home.plain.html")},
		"search": {challenge(1)},
		"pass":   {pass(t, 1, searchPath)},
	})
	_, err := search(t, newEngine(f.url), rust)
	if !errors.Is(err, engine.ErrCaptcha) || !strings.Contains(err.Error(), "came back") || f.count("search") != 2 || f.count("pass") != 1 {
		t.Errorf("search: %v, search %d, pass %d", err, f.count("search"), f.count("pass"))
	}
	f = newFake(t, map[string][]http.HandlerFunc{
		"home": {challenge(1)},
		"pass": {pass(t, 1, "/")},
	})
	if _, err := search(t, newEngine(f.url), rust); !errors.Is(err, engine.ErrCaptcha) || !strings.Contains(err.Error(), "came back") ||
		f.count("home") != 2 || f.count("pass") != 1 {
		t.Errorf("home: %v, home %d, pass %d", err, f.count("home"), f.count("pass"))
	}
}

// A challenge the solver refuses is a captcha, and nothing is handed in.
func TestChallengeTooHard(t *testing.T) {
	f := newFake(t, map[string][]http.HandlerFunc{
		"home": {page(t, "home.plain.html")},
		"search": {func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, anubisPage("fast", MaxDifficulty+1, chalData, chalID, ""))
		}},
	})
	if _, err := search(t, newEngine(f.url), rust); !errors.Is(err, engine.ErrCaptcha) || f.count("pass") != 0 {
		t.Errorf("%v, pass %d times", err, f.count("pass"))
	}
}

// The handshake runs once for all the searches waiting for it.
func TestHandshakeOnce(t *testing.T) {
	gate := make(chan struct{})
	home := page(t, "home.plain.html")
	f := newFake(t, map[string][]http.HandlerFunc{
		"home":   {func(w http.ResponseWriter, r *http.Request) { <-gate; home(w, r) }},
		"search": {page(t, "web_results.plain.html")},
	})
	e := newEngine(f.url)
	const n = 6
	var wg sync.WaitGroup
	var ok atomic.Int32
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got, err := search(t, e, rust); err == nil && len(got) == 10 {
				ok.Add(1)
			}
		}()
	}
	time.Sleep(100 * time.Millisecond) // let them all wait
	close(gate)
	wg.Wait()
	if ok.Load() != n || f.count("home") != 1 || f.count("search") != n {
		t.Errorf("%d of %d searches worked; home %d times, search %d", ok.Load(), n, f.count("home"), f.count("search"))
	}
}

// A search that gives up waiting does not stop the handshake: the next one
// uses its session.
func TestWaitingSearchGivesUp(t *testing.T) {
	gate := make(chan struct{})
	home := page(t, "home.plain.html")
	f := newFake(t, map[string][]http.HandlerFunc{
		"home":   {func(w http.ResponseWriter, r *http.Request) { <-gate; home(w, r) }},
		"search": {page(t, "web_results.plain.html")},
	})
	e := newEngine(f.url)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := e.Search(ctx, enginetest.Client(t), rust)
	if !errors.Is(err, context.DeadlineExceeded) || engine.Classify(nil, err) != engine.Timeout {
		t.Errorf("waiting search: %v", err)
	}
	close(gate)
	if _, err := search(t, e, rust); err != nil || f.count("home") != 1 {
		t.Errorf("next search: %v, home %d times", err, f.count("home"))
	}
}

// The session is used for an hour, then a new handshake runs.
func TestSessionLife(t *testing.T) {
	f := newFake(t, map[string][]http.HandlerFunc{
		"home":   {page(t, "home.plain.html")},
		"search": {page(t, "web_results.plain.html")},
	})
	e := newEngine(f.url)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return now }
	for _, step := range []time.Duration{0, SessionLife - time.Minute, 2 * time.Minute} {
		now = now.Add(step)
		if _, err := search(t, e, rust); err != nil {
			t.Fatal(err)
		}
	}
	if f.count("home") != 2 {
		t.Errorf("home %d times, want 2", f.count("home"))
	}
}

// Images and pages past the last are skipped before any request.
func TestSkip(t *testing.T) {
	f := newFake(t, map[string][]http.HandlerFunc{})
	e := newEngine(f.url)
	for _, q := range []engine.Query{{Text: "x", Category: engine.Images}, {Text: "x", Page: MaxPages + 1}} {
		if _, err := search(t, e, q); !errors.Is(err, engine.ErrSkip) {
			t.Errorf("%+v: %v", q, err)
		}
	}
	if f.count("home") != 0 {
		t.Error("a skipped search made a request")
	}
}

func TestEngineInfo(t *testing.T) {
	i := New().Info()
	if i.ID != Name || i.Name != "Startpage" || len(i.Categories) != 1 || i.Categories[0] != engine.Web || i.MaxPage[engine.Web] != MaxPages {
		t.Errorf("%+v", i)
	}
	if !i.Serves(engine.Query{Text: "x", Page: 10}) || i.Serves(engine.Query{Text: "x", Page: 11}) || i.Serves(engine.Query{Text: "x", Category: engine.Images}) {
		t.Error("Serves")
	}
}
