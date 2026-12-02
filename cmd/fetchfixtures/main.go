// SPDX-License-Identifier: AGPL-3.0-or-later

// Command fetchfixtures sends each engine's real requests with the client
// that engine uses and saves what comes back, for parser tests.
//
// It writes two folders under -out: raw/, the responses with their
// headers, which stay on the host, and scrubbed/, bodies with addresses,
// cookie values, session tokens and places removed. A body that still
// holds one after the scrub is not written, and the run fails. No folder
// is called safe to share: the report line of each page says what a
// person must look at first. For each body it writes, it lists the random-looking
// values still in it, by the name before each kind, so that a person looks
// at each kind before the page is shared, and counts the base64 blocks that
// hold JSON, which the scrub decodes and scrubs too. It also counts quoted
// pairs of numbers that look like a place, and ads: an ad is chosen by
// where the request came from, so a page with one is named as not to be
// shared.
//
// Mojeek's searches need a token: fetchfixtures runs Mojeek's handshake
// once, with the same solver as the server, saves its challenge and verify
// answers, and sends Mojeek's three searches with the token, at least
// -mojeek-delay apart. The token is never printed and never written to
// scrubbed/.
//
// With -probe it saves nothing: it sends one request per engine and
// category and prints a table of what each got. Mojeek's verify row runs a
// whole handshake.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/gureetk/seekgo/internal/cacerts"
	"github.com/gureetk/seekgo/internal/engine"
	"github.com/gureetk/seekgo/internal/engine/bing"
	"github.com/gureetk/seekgo/internal/engine/brave"
	"github.com/gureetk/seekgo/internal/engine/duckduckgo"
	"github.com/gureetk/seekgo/internal/engine/mojeek"
	"github.com/gureetk/seekgo/internal/engine/startpage"
	"github.com/gureetk/seekgo/internal/netx"
	"github.com/gureetk/seekgo/internal/scrub"
)

var version = "dev"

// Defaults for the two queries: one with results, one without.
const (
	defaultQuery     = "rust programming"
	defaultNoResults = "qxzvbnmlkjh wpqrtyzxv fjdkslaqp"
)

// target is one request fetchfixtures can send.
type target struct {
	engine string
	label  string // for the probe table
	file   string // fixture file name
	probe  bool   // part of the probe
	// probeOnly targets are not captured as they are: Mojeek's challenge
	// and verify answers come from the handshake that its token targets
	// run first.
	probeOnly bool
	// token targets carry Mojeek's token, and are sent at least
	// -mojeek-delay apart.
	token bool
	// build returns the request, given the query with results and the one
	// without.
	build func(q, none string) (*netx.Request, error)
	// do, when set, sends the target in place of build, given the query
	// with results and the one without, and returns the request it judges
	// by.
	do      func(ctx context.Context, c netx.Client, q, none string) (*netx.Response, *netx.Request, error)
	markers markers
	// judge, when set, gives the first look in place of the markers.
	judge func(*netx.Response) string
}

// markers are plain substrings that suggest what a page is. They are a
// first look for the probe, not a parser.
type markers struct {
	results []string
	empty   []string
	block   []string
}

func query(text string, cat engine.Category, page int) engine.Query {
	return engine.Query{Text: text, Category: cat, Page: page, SafeSearch: engine.SafeModerate}
}

func web(fn func(engine.Query) (*netx.Request, error), page int, none bool) func(q, n string) (*netx.Request, error) {
	return func(q, n string) (*netx.Request, error) {
		if none {
			q = n
		}
		return fn(query(q, engine.Web, page))
	}
}

func images(fn func(engine.Query) (*netx.Request, error), page int, none bool) func(q, n string) (*netx.Request, error) {
	return func(q, n string) (*netx.Request, error) {
		if none {
			q = n
		}
		return fn(query(q, engine.Images, page))
	}
}

var (
	// Bing's no-results page puts li.b_no in ol#b_results. It also sends
	// that page to a Chrome-like client for an ordinary query.
	bingWeb    = markers{results: []string{`class="b_algo"`}, empty: []string{`class="b_no"`}, block: []string{"captcha"}}
	bingImages = markers{results: []string{`class="iusc"`}, block: []string{"captcha"}}
	ddgWeb     = markers{results: []string{"web-result"}, block: []string{"challenge-form", "anomaly-modal"}}
	// Brave's image page data, as M10's parser reads it.
	braveImages = markers{results: []string{"results:[{"}, empty: []string{"noResults:!0", "noResults:true"}, block: []string{"captcha"}}
	// Startpage's page data: the web-google entry, or the no-results notice.
	startpageWeb = markers{results: []string{`"display_type":"web-google"`}, empty: []string{`"display_type":"notice-noresults`},
		block: []string{`id="anubis_challenge"`}}
	// Mojeek's results are ul.results-standard items with an a.ob link.
	// Its real no-results page has an empty div.results where the list
	// would be; a list without any item is the hand-made stand-in. Its 403
	// page and its challenge are the blocks.
	mojeekWeb = markers{results: []string{`class="ob"`}, empty: []string{`class="results"`, `class="results-standard"`},
		block: []string{"sending automated queries", "<altcha-widget", `"/captcha/`}}
	mojeekChallenge = markers{results: []string{`"algorithm"`}, block: []string{"captcha"}}
)

var targets = []target{
	{engine: bing.Name, label: "bing web", file: "bing_web.html", probe: true, build: web(bing.BuildRequest, 1, false), markers: bingWeb},
	{engine: bing.Name, file: "bing_web_none.html", build: web(bing.BuildRequest, 1, true), markers: bingWeb},
	{engine: bing.Name, label: "bing images", file: "bing_images.html", probe: true, build: images(bing.BuildRequest, 1, false), markers: bingImages},
	// Bing images page 2, and the no-results query, which Bing still
	// answered with images. Bing web has no page 2 target: the engine asks
	// for page 1 only, so its BuildRequest builds no such request.
	{engine: bing.Name, file: "bing_images_p2.html", build: images(bing.BuildRequest, 2, false), markers: bingImages},
	{engine: bing.Name, file: "bing_images_none.html", build: images(bing.BuildRequest, 1, true), markers: bingImages},

	{engine: duckduckgo.Name, label: "duckduckgo web", file: "duckduckgo_web.html", probe: true, build: web(duckduckgo.BuildRequest, 1, false), markers: ddgWeb},
	{engine: duckduckgo.Name, file: "duckduckgo_web_none.html", build: web(duckduckgo.BuildRequest, 1, true), markers: ddgWeb},

	// Brave serves images only, on the plain client, as seekgo asks them.
	{engine: brave.Name, label: "brave images", file: "brave_images.html", probe: true, build: images(brave.BuildRequest, 1, false), markers: braveImages},
	{engine: brave.Name, file: "brave_images_none.html", build: images(brave.BuildRequest, 1, true), markers: braveImages},

	{engine: mojeek.Name, label: "mojeek challenge", file: mojeekChallengeFile, probe: true, probeOnly: true,
		build:   func(_, _ string) (*netx.Request, error) { return mojeek.ChallengeRequest(), nil },
		markers: mojeekChallenge},
	{engine: mojeek.Name, label: "mojeek verify", file: mojeekVerifyFile, probe: true, probeOnly: true,
		build: func(_, _ string) (*netx.Request, error) { return mojeek.ChallengeRequest(), nil },
		do:    probeVerify, judge: verifyVerdict},
	{engine: mojeek.Name, file: "mojeek_preferences.html",
		build:   func(_, _ string) (*netx.Request, error) { return mojeek.PreferencesRequest(), nil },
		markers: markers{results: []string{"<form"}}},
	{engine: mojeek.Name, label: "mojeek web, no token", file: "mojeek_web_nocookie.html", probe: true, probeOnly: true, build: web(mojeek.BuildRequest, 1, false), markers: mojeekWeb},
	{engine: mojeek.Name, file: "mojeek_web.html", token: true, build: web(mojeek.BuildRequest, 1, false), markers: mojeekWeb},
	{engine: mojeek.Name, file: "mojeek_web_p2.html", token: true, build: web(mojeek.BuildRequest, 2, false), markers: mojeekWeb},
	{engine: mojeek.Name, file: "mojeek_web_none.html", token: true, build: web(mojeek.BuildRequest, 1, true), markers: mojeekWeb},

	// Startpage's row runs the engine's own handshake (the home page for
	// the sc code, and any challenge on the way) before the search. Its
	// request here is the search without an sc code.
	{engine: startpage.Name, label: "startpage web", file: "startpage_web.html", probe: true, probeOnly: true,
		build: func(q, _ string) (*netx.Request, error) { return startpage.SearchRequest(query(q, engine.Web, 1), "") },
		do:    probeStartpage, markers: startpageWeb},
}

// The files of Mojeek's handshake.
const (
	mojeekChallengeFile = "mojeek_challenge.json"
	mojeekVerifyFile    = "mojeek_verify.txt"
)

var engineNames = []string{bing.Name, brave.Name, duckduckgo.Name, mojeek.Name, startpage.Name}

type config struct {
	engines []string
	out     string
	probe   bool
	query   string
	none    string
	proxy   string
	ipv4    bool
	timeout time.Duration
	delay   time.Duration
	// mojeekDelay is the least time between two of Mojeek's searches.
	mojeekDelay time.Duration
	hide        []string
	hostIPs     []netip.Addr
	noLookup    bool
	stdout      io.Writer
	stderr      io.Writer
	lookupURL   [2]string
}

func main() {
	cfg, err := parseFlags(os.Args[1:], os.Stdout, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "fetchfixtures:", err)
		os.Exit(2)
	}
	if cfg == nil {
		return // -version
	}
	if err := runMain(context.Background(), cfg); err != nil {
		fmt.Fprintln(os.Stderr, "fetchfixtures:", err)
		os.Exit(1)
	}
}

func parseFlags(args []string, stdout, stderr io.Writer) (*config, error) {
	fs := flag.NewFlagSet("fetchfixtures", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfg := &config{stdout: stdout, stderr: stderr,
		lookupURL: [2]string{"https://api.ipify.org", "https://api6.ipify.org"}}
	enginesFlag := fs.String("engine", "all", "engines to fetch, comma-separated: "+strings.Join(engineNames, ", ")+", or all")
	fs.StringVar(&cfg.out, "out", "fixtures", "folder for raw/ and scrubbed/")
	fs.BoolVar(&cfg.probe, "probe", false, "send each engine's requests, print a table and save nothing")
	fs.StringVar(&cfg.query, "q", defaultQuery, "query that should have results")
	fs.StringVar(&cfg.none, "none", defaultNoResults, "query that should have none")
	fs.StringVar(&cfg.proxy, "proxy", "", "proxy URL for every request: http://, https://, socks5:// or socks5h://")
	fs.BoolVar(&cfg.ipv4, "ipv4", false, "use IPv4 only")
	fs.DurationVar(&cfg.timeout, "timeout", 20*time.Second, "time limit per request")
	fs.DurationVar(&cfg.delay, "delay", 3*time.Second, "pause between requests")
	fs.DurationVar(&cfg.mojeekDelay, "mojeek-delay", 30*time.Second, "least time between two Mojeek searches (Mojeek blocked a second search within seconds)")
	hide := fs.String("hide", "", "extra words to blank in scrubbed bodies, comma-separated (a city, a provider)")
	hostIP := fs.String("host-ip", "", "the host's public addresses, comma-separated, instead of looking them up")
	fs.BoolVar(&cfg.noLookup, "no-ip-lookup", false, "do not look up the host's public addresses (every public address is still scrubbed)")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *showVersion {
		fmt.Fprintln(stdout, "fetchfixtures", version)
		return nil, nil
	}
	engines, err := parseEngines(*enginesFlag)
	if err != nil {
		return nil, err
	}
	cfg.engines = engines
	for _, w := range strings.Split(*hide, ",") {
		if w = strings.TrimSpace(w); w != "" {
			cfg.hide = append(cfg.hide, w)
		}
	}
	for _, s := range strings.Split(*hostIP, ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		a, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("-host-ip: %w", err)
		}
		cfg.hostIPs = append(cfg.hostIPs, a)
	}
	if _, err := netx.ParseProxy(cfg.proxy); err != nil {
		return nil, err
	}
	return cfg, nil
}

func parseEngines(s string) ([]string, error) {
	if strings.TrimSpace(s) == "all" {
		return engineNames, nil
	}
	var out []string
	for _, e := range strings.Split(s, ",") {
		e = strings.TrimSpace(e)
		if !slices.Contains(engineNames, e) {
			return nil, fmt.Errorf("-engine: unknown engine %q (want %s or all)", e, strings.Join(engineNames, ", "))
		}
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out, nil
}

// clients makes the client once, when first needed.
type clients struct {
	opts   netx.Options
	client netx.Client
	err    error
}

func (c *clients) get() (netx.Client, error) {
	if c.client == nil && c.err == nil {
		var p *netx.Plain
		if p, c.err = netx.NewPlain(c.opts); c.err == nil {
			c.client = p
		}
	}
	return c.client, c.err
}

func runMain(ctx context.Context, cfg *config) error {
	if fallback, err := cacerts.Install(); err != nil {
		return err
	} else if fallback {
		fmt.Fprintln(cfg.stderr, "fetchfixtures: the host has no CA roots; using the embedded bundle")
	}
	cl := &clients{opts: netx.Options{Proxy: cfg.proxy, ForceIPv4: cfg.ipv4}}
	if cfg.probe {
		return probe(ctx, cfg, cl)
	}
	return capture(ctx, cfg, cl)
}

// selected returns the targets of the chosen engines: the probe's, or
// those that a capture sends.
func selected(cfg *config, probe bool) []target {
	var out []target
	for _, t := range targets {
		if slices.Contains(cfg.engines, t.engine) && (probe && t.probe || !probe && !t.probeOnly) {
			out = append(out, t)
		}
	}
	return out
}

// send sends the target with c, with cookies added to its request.
func send(ctx context.Context, cfg *config, c netx.Client, t target, cookies map[string]string) (*netx.Response, *netx.Request, error) {
	ctx, cancel := context.WithTimeout(ctx, cfg.timeout)
	defer cancel()
	if t.do != nil {
		return t.do(ctx, c, cfg.query, cfg.none)
	}
	req, err := t.build(cfg.query, cfg.none)
	if err != nil {
		return nil, nil, err
	}
	if len(cookies) > 0 && req.Cookies == nil {
		req.Cookies = map[string]string{}
	}
	for k, v := range cookies {
		req.Cookies[k] = v
	}
	resp, err := c.Do(ctx, req)
	return resp, req, err
}

// call is one request that a recorder passed on, and its answer.
type call struct {
	req  *netx.Request
	resp *netx.Response
}

// recorder is a client that keeps the requests it passes on and their
// answers, so that the calls of Mojeek's handshake can be saved.
type recorder struct {
	netx.Client
	calls []call
}

func (r *recorder) Do(ctx context.Context, req *netx.Request) (*netx.Response, error) {
	resp, err := r.Client.Do(ctx, req)
	if err == nil {
		r.calls = append(r.calls, call{req, resp})
	}
	return resp, err
}

// handshake runs Mojeek's handshake once through c, with the server's
// solver. It returns the token's cookies and the calls it made: the
// challenge and, once solved, the verify call.
func handshake(ctx context.Context, cfg *config, c netx.Client) (map[string]string, []call, error) {
	ctx, cancel := context.WithTimeout(ctx, max(cfg.timeout, netx.DefaultHandshakeTimeout))
	defer cancel()
	rec := &recorder{Client: c}
	tok, err := mojeek.Solver{}.Solve(ctx, rec)
	return tok.Cookies, rec.calls, err
}

// probeVerify is the verify row of the probe: a whole handshake, judged
// by its verify call.
func probeVerify(ctx context.Context, c netx.Client, _, _ string) (*netx.Response, *netx.Request, error) {
	rec := &recorder{Client: c}
	_, err := mojeek.Solver{}.Solve(ctx, rec)
	for _, cl := range rec.calls {
		if cl.req.Method == http.MethodPost {
			return cl.resp, cl.req, nil
		}
	}
	if err == nil {
		err = errors.New("no verify call")
	}
	return nil, nil, err
}

// probeStartpage is Startpage's row of the probe: a new engine, so a new
// handshake, and the search for q.
func probeStartpage(ctx context.Context, c netx.Client, q, _ string) (*netx.Response, *netx.Request, error) {
	return startpage.New().Fetch(ctx, c, query(q, engine.Web, 1))
}

// verifyVerdict is the first look at the answer to Mojeek's verify call:
// "token" when it verified the solution and set the token cookie. It
// never shows the token.
func verifyVerdict(resp *netx.Response) string {
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return "rate-limited"
	case resp.StatusCode == http.StatusForbidden:
		return "blocked"
	case mojeek.ParseVerify(resp.Body) != nil:
		return "rejected"
	}
	for _, ck := range resp.SetCookies {
		if ck.Name == mojeek.TokenCookie && ck.Value != "" {
			return "token"
		}
	}
	return "verified, no token"
}

// look is the first look at a target's answer.
func look(t target, resp *netx.Response) string {
	if t.judge != nil {
		return t.judge(resp)
	}
	return verdict(resp, t.markers)
}

// verdict says what a response looks like, from its status and markers.
func verdict(resp *netx.Response, m markers) string {
	body := string(resp.Body)
	has := func(subs []string) bool {
		for _, s := range subs {
			if strings.Contains(body, s) {
				return true
			}
		}
		return false
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return "rate-limited"
	case resp.StatusCode == http.StatusForbidden:
		return "blocked"
	case resp.StatusCode == http.StatusSeeOther:
		return "no results (303)"
	case has(m.results):
		return "results"
	case has(m.empty):
		return "no results"
	case has(m.block):
		return "challenge"
	}
	return "no marker"
}

func shortProto(p string) string {
	switch p {
	case "HTTP/1.1":
		return "h1"
	case "HTTP/2.0":
		return "h2"
	}
	return p
}

func size(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%d KB", (n+512)/1024)
}

func shortErr(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "error: timeout"
	case errors.Is(err, netx.ErrBodyTooLarge):
		return "error: body over 2 MB"
	case errors.Is(err, netx.ErrTooManyRedirects):
		return "error: too many redirects"
	case errors.Is(err, engine.ErrCaptcha):
		// Startpage's row says why, such as a redirect to /sp/captcha.
		return "captcha: " + strings.TrimSuffix(strings.TrimPrefix(err.Error(), "startpage: "), ": "+engine.ErrCaptcha.Error())
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	s := err.Error()
	for _, c := range []struct{ sub, short string }{
		{"no such host", "DNS: no such host"},
		{"lookup ", "DNS lookup failed"},
		{"connection refused", "connection refused"},
		{"network is unreachable", "network unreachable"},
		{"timeout", "timeout"},
		{"certificate", "certificate refused"},
		{"connection reset", "connection reset"},
	} {
		if strings.Contains(s, c.sub) {
			return "error: " + c.short
		}
	}
	if len(s) > 32 {
		s = s[:29] + "..."
	}
	return "error: " + s
}

func probe(ctx context.Context, cfg *config, cl *clients) error {
	ts := selected(cfg, true)
	fmt.Fprintf(cfg.stdout, "fetchfixtures %s -probe at %s, query %q\n", version, time.Now().UTC().Format(time.RFC3339), cfg.query)
	fmt.Fprintln(cfg.stdout, "An answer is status, protocol, size and a first look by markers.")
	fmt.Fprintln(cfg.stdout)
	tw := tabwriter.NewWriter(cfg.stdout, 2, 8, 3, ' ', 0)
	fmt.Fprintln(cfg.stderr, "probing; the table follows when every request is done")
	fmt.Fprintln(tw, "target\tanswer")
	for i, t := range ts {
		if i > 0 {
			sleep(ctx, cfg.delay)
		}
		cell := ""
		c, err := cl.get()
		if err == nil {
			var resp *netx.Response
			resp, _, err = send(ctx, cfg, c, t, nil)
			if err == nil {
				cell = fmt.Sprintf("%d %s %s %s", resp.StatusCode, shortProto(resp.Proto), size(len(resp.Body)), look(t, resp))
			}
		}
		if err != nil {
			cell = shortErr(err)
		}
		fmt.Fprintf(cfg.stderr, "  %s: %s\n", t.label, cell)
		fmt.Fprintln(tw, t.label+"\t"+cell)
	}
	fmt.Fprintln(cfg.stderr)
	return tw.Flush()
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func capture(ctx context.Context, cfg *config, cl *clients) error {
	rawDir := filepath.Join(cfg.out, "raw")
	scrubbedDir := filepath.Join(cfg.out, "scrubbed")
	if err := os.MkdirAll(rawDir, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(scrubbedDir, 0o755); err != nil {
		return err
	}

	var failed []string
	var pages []scrub.Page
	var cookieValues []string
	// keep writes an answer to raw/ and queues it for the scrub.
	keep := func(t target, req *netx.Request, resp *netx.Response) error {
		fmt.Fprintf(cfg.stderr, "%-26s %d %s %s %s\n", t.file, resp.StatusCode, shortProto(resp.Proto), size(len(resp.Body)), look(t, resp))
		if err := os.WriteFile(filepath.Join(rawDir, t.file), resp.Body, 0o600); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(rawDir, t.file+".headers"), headersFile(t, req, resp), 0o600); err != nil {
			return err
		}
		for _, ck := range resp.SetCookies {
			cookieValues = append(cookieValues, ck.Value)
		}
		pages = append(pages, scrub.Page{Name: t.file, Body: resp.Body})
		return nil
	}
	start := time.Now()
	// Mojeek's handshake runs once, before its first token target.
	var token map[string]string
	var tokenErr error
	shaken := false
	var lastMojeek time.Time
	captured := selected(cfg, false)
	for i, t := range captured {
		if i > 0 {
			sleep(ctx, cfg.delay)
		}
		c, err := cl.get()
		if err == nil && t.token && !shaken {
			shaken = true
			var calls []call
			token, calls, tokenErr = handshake(ctx, cfg, c)
			for _, hc := range calls {
				ht := target{engine: mojeek.Name, file: mojeekChallengeFile, markers: mojeekChallenge}
				if hc.req.Method == http.MethodPost {
					ht.file, ht.judge = mojeekVerifyFile, verifyVerdict
				}
				if err := keep(ht, hc.req, hc.resp); err != nil {
					return err
				}
			}
			if tokenErr != nil {
				fmt.Fprintf(cfg.stderr, "%-26s %s\n", "mojeek handshake", shortErr(tokenErr))
			}
			for _, v := range token {
				cookieValues = append(cookieValues, v)
			}
			sleep(ctx, cfg.delay)
		}
		if err == nil && t.token {
			if tokenErr != nil {
				fmt.Fprintf(cfg.stderr, "%-26s not sent: no token\n", t.file)
				failed = append(failed, t.file)
				continue
			}
			if !lastMojeek.IsZero() {
				sleep(ctx, time.Until(lastMojeek.Add(cfg.mojeekDelay)))
			}
		}
		var resp *netx.Response
		var req *netx.Request
		if err == nil {
			var cookies map[string]string
			if t.token {
				cookies = token
			}
			resp, req, err = send(ctx, cfg, c, t, cookies)
			if t.token {
				lastMojeek = time.Now()
			}
		}
		if err != nil {
			fmt.Fprintf(cfg.stderr, "%-26s %s\n", t.file, shortErr(err))
			failed = append(failed, t.file)
			continue
		}
		if err := keep(t, req, resp); err != nil {
			return err
		}
	}

	hostIPs := cfg.hostIPs
	if len(hostIPs) == 0 && !cfg.noLookup {
		hostIPs = lookupHost(ctx, cfg, cl)
	}
	s := scrub.New(scrub.Options{HostIPs: hostIPs, Hide: cfg.hide})
	s.AddCookieValues(cookieValues...)
	var withAds []string // pages with an ad, which are not shared
	for _, p := range pages {
		s.Learn(p)
	}
	for _, p := range pages {
		out, err := s.Scrub(p)
		if err == nil && hasToken(out, token) {
			err = fmt.Errorf("scrub: %s still holds Mojeek's token", p.Name)
		}
		if err != nil {
			fmt.Fprintln(cfg.stderr, err, "(not written)")
			failed = append(failed, p.Name)
			continue
		}
		if err := os.WriteFile(filepath.Join(scrubbedDir, p.Name), out, 0o644); err != nil {
			return err
		}
		blocks, changed := s.EncodedBlocks(p.Name)
		line := fmt.Sprintf("%s; %s; %s", blockReport(blocks, changed), opaqueReport(scrub.OpaqueKinds(out, start)), coordReport(scrub.CoordPairs(out)))
		if n := scrub.Ads(out); n > 0 {
			line += fmt.Sprintf("; ads: %d, chosen by place: do not share this page", n)
			withAds = append(withAds, p.Name)
		}
		fmt.Fprintf(cfg.stderr, "%-26s %s\n", p.Name, line)
	}
	// No folder is called safe: twice a scrubbed page held something the
	// scrub did not know, so a person reads each page's line.
	fmt.Fprintf(cfg.stderr, "raw responses (keep on this host): %s\n", rawDir)
	closing := fmt.Sprintf("scrubbed bodies: %s; read each page's line above before sharing", scrubbedDir)
	if len(withAds) > 0 {
		closing += fmt.Sprintf("; do not share %s: they hold ads chosen by place", strings.Join(withAds, ", "))
	}
	fmt.Fprintln(cfg.stderr, closing)
	if len(failed) > 0 {
		return fmt.Errorf("%d of %d failed: %s", len(failed), len(captured), strings.Join(failed, ", "))
	}
	return nil
}

// hasToken reports whether body holds a value of the token, at any
// length: the scrub replaces cookie values from 12 characters only.
func hasToken(body []byte, token map[string]string) bool {
	for _, v := range token {
		if v != "" && bytes.Contains(body, []byte(v)) {
			return true
		}
	}
	return false
}

// blockReport says how many base64 blocks that hold JSON a body had, and
// how many of them the scrub changed.
func blockReport(blocks, changed int) string {
	return fmt.Sprintf("base64 JSON blocks: %d, %d changed", blocks, changed)
}

// maxOpaqueKinds is how many kinds opaqueReport names.
const maxOpaqueKinds = 12

// opaqueReport says how many random-looking values a scrubbed body
// still holds, and the name that stands before each kind. Nothing is
// refused for them.
func opaqueReport(kinds []scrub.OpaqueKind) string {
	if len(kinds) == 0 {
		return "random values left: none"
	}
	n := 0
	var names []string
	for i, k := range kinds {
		n += k.Count
		if i < maxOpaqueKinds {
			names = append(names, k.String())
		}
	}
	if len(kinds) > maxOpaqueKinds {
		names = append(names, fmt.Sprintf("and %d more kinds", len(kinds)-maxOpaqueKinds))
	}
	return fmt.Sprintf("random values left: %d (%s); look at each kind before sharing", n, strings.Join(names, ", "))
}

// coordReport says how many quoted values in a scrubbed body look like a
// place written as one string, by the name before each. The scrub leaves
// them, because sizes and ratios look the same: a person decides.
func coordReport(kinds []scrub.OpaqueKind) string {
	if len(kinds) == 0 {
		return "coordinate pairs left: none"
	}
	n := 0
	var names []string
	for _, k := range kinds {
		n += k.Count
		names = append(names, k.String())
	}
	return fmt.Sprintf("coordinate pairs left: %d (%s); look at each before sharing", n, strings.Join(names, ", "))
}

// headersFile describes a request and its response, for raw/.
func headersFile(t target, req *netx.Request, resp *netx.Response) []byte {
	var b strings.Builder
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	fmt.Fprintf(&b, "# %s, client plain, %s\n", t.engine, time.Now().UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "> %s %s\n", method, req.URL)
	for _, k := range sortedKeys(req.Header) {
		for _, v := range req.Header[k] {
			fmt.Fprintf(&b, "> %s: %s\n", k, v)
		}
	}
	if c := netx.CookieHeader(req.Cookies); c != "" {
		fmt.Fprintf(&b, "> Cookie: %s\n", c)
	}
	if len(req.Body) > 0 {
		fmt.Fprintf(&b, "> (body) %s\n", req.Body)
	}
	fmt.Fprintf(&b, "< %s %d\n< (final URL) %s\n", resp.Proto, resp.StatusCode, resp.URL)
	for _, k := range sortedKeys(resp.Header) {
		for _, v := range resp.Header[k] {
			fmt.Fprintf(&b, "< %s: %s\n", k, v)
		}
	}
	for _, ck := range resp.SetCookies {
		fmt.Fprintf(&b, "< (set along the way) %s\n", ck.String())
	}
	return []byte(b.String())
}

func sortedKeys(h http.Header) []string {
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// lookupHost asks a public service for the host's own addresses, IPv4 and
// IPv6 (IPv4 only when -ipv4 is set). Either may fail; that is not an
// error.
func lookupHost(ctx context.Context, cfg *config, cl *clients) []netip.Addr {
	var out []netip.Addr
	for i, u := range cfg.lookupURL {
		if i > 0 && cfg.ipv4 {
			continue
		}
		opts := cl.opts
		opts.ForceIPv4 = i == 0
		c, err := netx.NewPlain(opts)
		if err != nil {
			continue
		}
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		resp, err := c.Do(lctx, &netx.Request{URL: u})
		cancel()
		if err != nil || resp.StatusCode != http.StatusOK {
			continue
		}
		if a, err := netip.ParseAddr(strings.TrimSpace(string(resp.Body))); err == nil {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		fmt.Fprintln(cfg.stderr, "fetchfixtures: could not look up the host's addresses; every public address is still scrubbed")
	}
	return out
}
