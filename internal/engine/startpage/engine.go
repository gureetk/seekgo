// SPDX-License-Identifier: AGPL-3.0-or-later

package startpage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/netx"
)

// Engine is Startpage as an engine.Engine: web search, pages 1 to
// MaxPages. A search needs the sc code of the home page's search form and
// the cookies of any challenge passed on the way. The handshake that gets
// them runs once for all the searches waiting for it, and its session is
// kept for SessionLife, in memory only.
//
// Any answer can be Anubis's proof-of-work page in place of the page asked
// for. The engine solves it, hands the answer in, keeps every cookie that
// sets, and sends the request once more. A redirect to the same path, such
// as the search again as a GET, is followed once. These are
// engine.ErrCaptcha: a redirect to /sp/captcha, a home page without an sc
// code, a challenge that comes back after it was answered, and one the
// solver refuses.
type Engine struct {
	base string
	now  func() time.Time

	mu     sync.Mutex
	sess   *session
	flight *flight
}

// SessionLife is how long the sc code and the cookies are used.
const SessionLife = time.Hour

// HandshakeTimeout bounds one handshake. It runs apart from the searches
// that wait for it, so one that gives up does not stop it for the others.
const HandshakeTimeout = netx.DefaultHandshakeTimeout

// session is what a handshake earns.
type session struct {
	sc      string
	cookies map[string]string
	expires time.Time
}

// flight is a handshake in progress, and its outcome once done is closed.
type flight struct {
	done chan struct{}
	sess *session
	err  error
}

var _ engine.Engine = (*Engine)(nil)

// New returns the Startpage engine, with no session yet.
func New() *Engine { return newEngine(Base) }

func newEngine(base string) *Engine {
	return &Engine{base: strings.TrimRight(base, "/"), now: time.Now}
}

// Info describes Startpage.
func (*Engine) Info() engine.Info {
	return engine.Info{
		ID:         Name,
		Name:       "Startpage",
		Categories: []engine.Category{engine.Web},
		MaxPage:    map[engine.Category]int{engine.Web: MaxPages},
	}
}

// Search asks Startpage for q with c and parses the answer.
func (e *Engine) Search(ctx context.Context, c netx.Client, q engine.Query) ([]engine.Result, error) {
	resp, _, err := e.Fetch(ctx, c, q)
	if err != nil {
		return nil, err
	}
	if err := engine.CheckStatus(Name, resp); err != nil {
		e.dropOn(err)
		return nil, err
	}
	return ParseWeb(resp.Body)
}

// Fetch runs the handshake when there is no session, sends the search for
// q and returns the final answer and the search request, without looking
// at the answer's status. fetchfixtures' probe uses it.
func (e *Engine) Fetch(ctx context.Context, c netx.Client, q engine.Query) (*netx.Response, *netx.Request, error) {
	if _, err := SearchForm(q, ""); err != nil {
		return nil, nil, err // skipped before any request
	}
	s, err := e.session(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	req, err := SearchRequest(q, s.sc)
	if err != nil {
		return nil, nil, err
	}
	e.rebase(req)
	jar := maps.Clone(s.cookies)
	resp, err := e.fetch(ctx, c, req, jar)
	e.keepCookies(s, jar)
	if err != nil {
		e.dropOn(err)
		return nil, req, err
	}
	return resp, req, nil
}

// session returns the current session, or waits for a handshake: the one
// in progress, or a new one.
func (e *Engine) session(ctx context.Context, c netx.Client) (*session, error) {
	e.mu.Lock()
	if s := e.sess; s != nil && e.now().Before(s.expires) {
		e.mu.Unlock()
		return s, nil
	}
	f := e.flight
	if f == nil {
		f = &flight{done: make(chan struct{})}
		e.flight = f
		go e.handshake(c, f)
	}
	e.mu.Unlock()
	select {
	case <-f.done:
		return f.sess, f.err
	case <-ctx.Done():
		return nil, fmt.Errorf("startpage: waiting for the handshake: %w", ctx.Err())
	}
}

// handshake runs one handshake for f and keeps its session.
func (e *Engine) handshake(c netx.Client, f *flight) {
	ctx, cancel := context.WithTimeout(context.Background(), HandshakeTimeout)
	defer cancel()
	s, err := e.newSession(ctx, c)
	e.mu.Lock()
	f.sess, f.err = s, err
	if err == nil {
		e.sess = s
	}
	e.flight = nil
	e.mu.Unlock()
	close(f.done)
}

// newSession gets the home page and reads its sc code.
func (e *Engine) newSession(ctx context.Context, c netx.Client) (*session, error) {
	req := HomeRequest()
	e.rebase(req)
	jar := map[string]string{}
	resp, err := e.fetch(ctx, c, req, jar)
	if err != nil {
		return nil, err
	}
	if err := engine.CheckStatus(Name, resp); err != nil {
		return nil, fmt.Errorf("startpage: home page: %w", err)
	}
	sc, err := ParseHome(resp.Body)
	if err != nil {
		return nil, err
	}
	return &session{sc: sc, cookies: jar, expires: e.now().Add(SessionLife)}, nil
}

// captcha returns an error wrapping engine.ErrCaptcha.
func captcha(format string, args ...any) error {
	return fmt.Errorf("startpage: %s: %w", fmt.Sprintf(format, args...), engine.ErrCaptcha)
}

// fetch sends req with the cookies of jar and gets past what Startpage puts
// in the way: an Anubis page is solved and handed in, and req sent once
// more; a redirect to req's own path is followed once; a redirect to
// /sp/captcha is a captcha. Every cookie Startpage sets goes into jar.
func (e *Engine) fetch(ctx context.Context, c netx.Client, req *netx.Request, jar map[string]string) (*netx.Response, error) {
	resp, err := e.send(ctx, c, req, jar)
	if err != nil {
		return nil, err
	}
	if IsAnubis(resp.Body) {
		if err := e.pass(ctx, c, req, resp, jar); err != nil {
			return nil, err
		}
		if resp, err = e.send(ctx, c, req, jar); err != nil {
			return nil, err
		}
		if IsAnubis(resp.Body) {
			return nil, captcha("the challenge came back after it was answered")
		}
	}
	if !isRedirect(resp.StatusCode) {
		return resp, nil
	}
	to, err := e.location(req, resp)
	if err != nil {
		return nil, err
	}
	if !e.same(to, req) {
		return resp, nil // engine.CheckStatus reports it
	}
	if resp, err = e.send(ctx, c, followRequest(to.String(), nil), jar); err != nil {
		return nil, err
	}
	if IsAnubis(resp.Body) {
		return nil, captcha("the challenge came back after it was answered")
	}
	if isRedirect(resp.StatusCode) {
		if _, err := e.location(req, resp); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

func isRedirect(code int) bool { return code >= 300 && code < 400 && code != http.StatusNotModified }

// location returns where a redirect leads. A redirect to /sp/captcha is a
// captcha.
func (e *Engine) location(req *netx.Request, resp *netx.Response) (*url.URL, error) {
	from, err := url.Parse(req.URL)
	if err != nil {
		return nil, err
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || resp.Header.Get("Location") == "" {
		return nil, &engine.StatusError{Engine: Name, StatusCode: resp.StatusCode}
	}
	to := from.ResolveReference(loc)
	if strings.HasPrefix(to.Path, captchaPath) {
		return nil, captcha("redirected to %s", captchaPath)
	}
	return to, nil
}

// same reports a redirect to req's own scheme, host and path, such as the
// search again as a GET.
func (e *Engine) same(to *url.URL, req *netx.Request) bool {
	from, err := url.Parse(req.URL)
	return err == nil && to.Scheme == from.Scheme && to.Host == from.Host && to.Path == from.Path
}

// send sends a copy of req with the cookies of jar besides its own, which
// win, and keeps every cookie the answer sets in jar.
func (e *Engine) send(ctx context.Context, c netx.Client, req *netx.Request, jar map[string]string) (*netx.Response, error) {
	r := *req
	r.Cookies = maps.Clone(jar)
	if r.Cookies == nil {
		r.Cookies = map[string]string{}
	}
	maps.Copy(r.Cookies, req.Cookies)
	resp, err := c.Do(ctx, &r)
	if err != nil {
		return nil, err
	}
	e.addCookies(jar, resp.SetCookies)
	return resp, nil
}

// pass solves the challenge in resp, which answered req, and hands the
// answer in. The answer to that is a redirect, which is not followed.
func (e *Engine) pass(ctx context.Context, c netx.Client, req *netx.Request, resp *netx.Response, jar map[string]string) error {
	ch, err := ParseAnubis(resp.Body)
	if err != nil {
		return err
	}
	start := time.Now()
	sol, err := SolveAnubis(ctx, ch)
	if err != nil {
		return err
	}
	from, err := url.Parse(req.URL)
	if err != nil {
		return err
	}
	p := followRequest(e.base+ch.PassPath(sol, from.RequestURI(), time.Since(start)), nil)
	p.Header.Set("Referer", req.URL)
	pr, err := e.send(ctx, c, p, jar)
	if err != nil {
		return err
	}
	if pr.StatusCode >= 400 {
		return captcha("the challenge's answer was refused with HTTP %d", pr.StatusCode)
	}
	return nil
}

// addCookies keeps the cookies a server set, and drops those it deleted.
func (e *Engine) addCookies(jar map[string]string, cookies []*http.Cookie) {
	now := e.now()
	for _, ck := range cookies {
		if ck.Value == "" || ck.MaxAge < 0 || !ck.Expires.IsZero() && ck.Expires.Before(now) {
			delete(jar, ck.Name)
			continue
		}
		jar[ck.Name] = ck.Value
	}
}

// keepCookies makes jar the cookies of the current session, if that is
// still s and they changed.
func (e *Engine) keepCookies(s *session, jar map[string]string) {
	if maps.Equal(s.cookies, jar) {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sess == s {
		e.sess = &session{sc: s.sc, cookies: jar, expires: s.expires}
	}
}

// dropOn forgets the session after a captcha or a block, so that the next
// search starts a new handshake.
func (e *Engine) dropOn(err error) {
	if !errors.Is(err, engine.ErrCaptcha) && !errors.Is(err, engine.ErrBlocked) {
		return
	}
	e.mu.Lock()
	e.sess = nil
	e.mu.Unlock()
}

// rebase points a request built for Base at the engine's own base, which
// tests set to a fake server.
func (e *Engine) rebase(req *netx.Request) {
	if e.base == Base {
		return
	}
	req.URL = e.base + strings.TrimPrefix(req.URL, Base)
	for _, h := range []string{"Origin", "Referer"} {
		if v := req.Header.Get(h); v != "" {
			req.Header.Set(h, e.base+strings.TrimPrefix(v, Base))
		}
	}
}
