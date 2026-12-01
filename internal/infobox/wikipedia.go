// SPDX-License-Identifier: AGPL-3.0-or-later

package infobox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gureetk/seekgo/internal/netx"
	"github.com/gureetk/seekgo/internal/search"
)

// Wikipedia's limits and defaults, from the plan's Feature design section.
const (
	// WikipediaTimeout bounds one lookup, both requests together.
	WikipediaTimeout = 1500 * time.Millisecond
	// WikipediaCacheTTL is how long an answer is kept, a missing article
	// included.
	WikipediaCacheTTL = 24 * time.Hour
	// WikipediaCacheEntries bounds the cache.
	WikipediaCacheEntries = 1000
	// wikipediaBackoff is how long Wikipedia is left alone after a request
	// failed, so that a slow or down service costs no search any time.
	wikipediaBackoff = time.Minute

	maxTitleLen   = 255 // bytes: MediaWiki's limit for a page title
	maxSummaryLen = 600 // characters shown from a summary
	maxImageLen   = 2048
	maxContactLen = 200
)

// A query is sent to Wikipedia only if it is a short, topic-like phrase.
const (
	MaxTopicWords   = 5
	MaxTopicLen     = 80 // characters
	maxTopicWordLen = 30 // characters, so that a token or a hash is not a topic
)

// thumbnailHosts are the only hosts a thumbnail may come from:
// Wikimedia's image host, and the host that Wikipedia's page summaries
// now name their thumbnails on.
var thumbnailHosts = map[string]bool{"upload.wikimedia.org": true, "thumb.wikimedia.org": true}

// ErrWikipediaSuspended means a request failed a moment ago and Wikipedia
// is not asked again yet.
var ErrWikipediaSuspended = errors.New("infobox: wikipedia: not asked again yet after a failure")

// ErrWikipediaLimited means the caller's rate limit holds the lookup back.
// It is not a failure of Wikipedia: nothing was sent and nothing is
// suspended.
var ErrWikipediaLimited = errors.New("infobox: wikipedia: held back by the rate limit")

var langRE = regexp.MustCompile(`^[a-z]{2,3}$`)

// TopicLike reports whether query may be sent to Wikipedia: one to five
// short words, at most 80 characters, with at least one letter and none of
// the characters of a URL, an address or a search operator, and no word
// that is a domain name or an IP address. A query that
// looks like arithmetic or a conversion never is, even if the calculator
// and the converter have no answer for it.
func TopicLike(query string) bool {
	q := strings.TrimSpace(query)
	if q == "" || !utf8.ValidString(q) || utf8.RuneCountInString(q) > MaxTopicLen {
		return false
	}
	words := strings.Fields(q)
	if len(words) == 0 || len(words) > MaxTopicWords {
		return false
	}
	for _, w := range words {
		if utf8.RuneCountInString(w) > maxTopicWordLen || !dotsOK(w) {
			return false
		}
	}
	letter := false
	for _, r := range q {
		switch {
		case unicode.IsLetter(r):
			letter = true
		case unicode.IsDigit(r), unicode.IsSpace(r), unicode.IsMark(r):
		case strings.ContainsRune("'’-.,&()+#!?", r):
		default:
			return false
		}
	}
	return letter && !LooksLikeArithmetic(q) && !LooksLikeConversion(q)
}

// dotsOK reports whether a word's full stops are those of an
// abbreviation: a word with a full stop between two characters, such as
// example.com, 10.0.0.1 or Node.js, is a name or an address and not a topic,
// unless it is a run of single letters, as in U.S.A or H.P.
func dotsOK(w string) bool {
	parts := strings.Split(strings.TrimRight(w, "."), ".")
	if len(parts) == 1 {
		return true
	}
	for _, p := range parts {
		r, n := utf8.DecodeRuneInString(p)
		if n != len(p) || !unicode.IsLetter(r) {
			return false
		}
	}
	return true
}

// WikipediaOptions configure a WikipediaClient. Client and Contact are required.
type WikipediaOptions struct {
	// Client sends the requests. Wikipedia uses the plain client, with
	// the proxy and IPv4 options of [outbound].
	Client netx.Client
	// Contact is how Wikimedia can reach this server's owner, such as an
	// e-mail address or a URL. Wikimedia asks every API client for a
	// descriptive User-Agent with contact details.
	Contact string
	// Version is Seekgo's version, for the User-Agent.
	Version string
	// Lang is the language of the Wikipedia that is asked, a two or three
	// letter code. Empty means en.
	Lang string

	// Allow, if set, is asked before each pair of requests that is really
	// sent, never for an answer from the cache. When it says no, the
	// lookup gives ErrWikipediaLimited.
	Allow func() bool

	// The rest default to the constants above. Tests set them.
	Timeout    time.Duration
	TTL        time.Duration
	MaxEntries int
	Backoff    time.Duration
	Now        func() time.Time
}

// WikipediaClient looks up the summary of the article that a topic names. It is
// safe for concurrent use.
type WikipediaClient struct {
	client  netx.Client
	ua      string
	lang    string
	host    string
	timeout time.Duration
	backoff time.Duration
	now     func() time.Time
	allow   func() bool
	cache   *search.Cache[wikiResult]

	mu    sync.Mutex
	until time.Time // no request before this time
}

// wikiResult is what the cache keeps: the box, or nil when the article
// does not exist or is a disambiguation page.
type wikiResult struct {
	box *Box
	err error
}

// NewWikipediaClient returns a lookup, or an error if the options are unusable.
func NewWikipediaClient(opts WikipediaOptions) (*WikipediaClient, error) {
	if opts.Client == nil {
		return nil, errors.New("infobox: wikipedia: no client")
	}
	contact := strings.TrimSpace(opts.Contact)
	switch {
	case contact == "":
		return nil, errors.New("infobox: wikipedia: no contact")
	case strings.IndexFunc(contact, unicode.IsControl) >= 0:
		return nil, errors.New("infobox: wikipedia: the contact must not hold control characters")
	case utf8.RuneCountInString(contact) > maxContactLen:
		return nil, fmt.Errorf("infobox: wikipedia: the contact is longer than %d characters", maxContactLen)
	}
	lang := opts.Lang
	if lang == "" {
		lang = "en"
	}
	if !langRE.MatchString(lang) {
		return nil, fmt.Errorf("infobox: wikipedia: language %q: want a two or three letter code", lang)
	}
	w := &WikipediaClient{
		client:  opts.Client,
		ua:      "Seekgo/" + cleanVersion(opts.Version) + " (" + contact + ")",
		lang:    lang,
		host:    lang + ".wikipedia.org",
		timeout: opts.Timeout,
		backoff: opts.Backoff,
		now:     opts.Now,
		allow:   opts.Allow,
	}
	if w.timeout <= 0 {
		w.timeout = WikipediaTimeout
	}
	if w.backoff <= 0 {
		w.backoff = wikipediaBackoff
	}
	if w.now == nil {
		w.now = time.Now
	}
	ttl, entries := opts.TTL, opts.MaxEntries
	if ttl <= 0 {
		ttl = WikipediaCacheTTL
	}
	if entries <= 0 {
		entries = WikipediaCacheEntries
	}
	w.cache = search.NewCache[wikiResult](ttl, entries)
	return w, nil
}

// cleanVersion drops anything from a version that a header could not hold.
func cleanVersion(v string) string {
	v = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '(' || r == ')' {
			return -1
		}
		return r
	}, v)
	if v == "" {
		return "dev"
	}
	return v
}

// UserAgent is the User-Agent that requests carry: Seekgo/<version>
// (<contact>).
func (w *WikipediaClient) UserAgent() string { return w.ua }

// Timeout is how long one lookup may take.
func (w *WikipediaClient) Timeout() time.Duration { return w.timeout }

// Lookup finds the summary of the article that query names, or returns a
// nil box for a query that is not topic-like, an article that does not
// exist and a disambiguation page, none of which is an error. An error
// means Wikipedia could not be asked or did not answer well: a timeout, a
// refusal, a page that is not understood, or a recent failure. The box is
// shared with other callers and with the cache: do not change it.
//
// Answers are cached for 24 hours, a missing article too; errors are not
// cached. After an error from Wikipedia, no request is made for a minute.
func (w *WikipediaClient) Lookup(ctx context.Context, query string) (*Box, error) {
	if !TopicLike(query) {
		return nil, nil
	}
	key := search.Key(w.lang + "\x00" + strings.ToLower(strings.Join(strings.Fields(query), " ")))
	if r, ok := w.cache.Get(key); ok {
		return r.box, nil
	}
	if w.suspended() {
		return nil, ErrWikipediaSuspended
	}
	r, _, err := w.cache.Do(ctx, key, func(ctx context.Context) (wikiResult, bool) {
		if w.allow != nil && !w.allow() {
			return wikiResult{err: ErrWikipediaLimited}, false
		}
		ctx, cancel := context.WithTimeout(ctx, w.timeout)
		defer cancel()
		box, err := w.safeFetch(ctx, strings.Join(strings.Fields(query), " "))
		if err != nil {
			w.fail()
			return wikiResult{err: err}, false
		}
		return wikiResult{box: box}, true
	})
	if err != nil {
		return nil, err
	}
	return r.box, r.err
}

func (w *WikipediaClient) suspended() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now().Before(w.until)
}

func (w *WikipediaClient) fail() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.until = w.now().Add(w.backoff)
}

// safeFetch is fetch with a guard: the cache runs it on a goroutine of its
// own, where a panic would stop the whole server. The panic's value is
// not kept, as it could hold the search text.
func (w *WikipediaClient) safeFetch(ctx context.Context, query string) (box *Box, err error) {
	defer func() {
		if recover() != nil {
			box, err = nil, errors.New("infobox: wikipedia: lookup panicked")
		}
	}()
	return w.fetch(ctx, query)
}

// fetch asks for the title, then for the summary.
func (w *WikipediaClient) fetch(ctx context.Context, query string) (*Box, error) {
	title, err := w.title(ctx, query)
	if err != nil || title == "" {
		return nil, err
	}
	return w.summary(ctx, title)
}

// title asks the opensearch action for the article that best matches query.
// The answer is [query, [titles], [descriptions], [urls]]. An empty string
// means that no article matches.
func (w *WikipediaClient) title(ctx context.Context, query string) (string, error) {
	u := url.URL{Scheme: "https", Host: w.host, Path: "/w/api.php", RawQuery: url.Values{
		"action": {"opensearch"}, "search": {query}, "limit": {"1"}, "namespace": {"0"}, "format": {"json"},
	}.Encode()}
	body, status, err := w.get(ctx, u.String())
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("infobox: wikipedia: opensearch answered %d", status)
	}
	var parts []json.RawMessage
	if err := json.Unmarshal(body, &parts); err != nil || len(parts) < 2 {
		return "", errors.New("infobox: wikipedia: opensearch answer not understood")
	}
	var titles []string
	if err := json.Unmarshal(parts[1], &titles); err != nil {
		return "", errors.New("infobox: wikipedia: opensearch titles not understood")
	}
	if len(titles) == 0 {
		return "", nil
	}
	t := strings.TrimSpace(titles[0])
	if t == "" || len(t) > maxTitleLen || strings.IndexFunc(t, unicode.IsControl) >= 0 {
		return "", nil
	}
	return t, nil
}

// wikiSummary is the part of the REST API's page summary that is used.
type wikiSummary struct {
	Type      string `json:"type"`
	Title     string `json:"title"`
	Extract   string `json:"extract"`
	Thumbnail *struct {
		Source string `json:"source"`
	} `json:"thumbnail"`
	ContentURLs struct {
		Desktop struct {
			Page string `json:"page"`
		} `json:"desktop"`
	} `json:"content_urls"`
}

// summary fetches the page summary of an article. Only a standard
// article has a box: a disambiguation page, a main page and an article
// with no extract do not, and neither does a missing one.
func (w *WikipediaClient) summary(ctx context.Context, title string) (*Box, error) {
	path := "/api/rest_v1/page/summary/" + url.PathEscape(strings.ReplaceAll(title, " ", "_"))
	body, status, err := w.get(ctx, "https://"+w.host+path)
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, nil
	default:
		return nil, fmt.Errorf("infobox: wikipedia: summary answered %d", status)
	}
	var s wikiSummary
	if err := json.Unmarshal(body, &s); err != nil {
		return nil, errors.New("infobox: wikipedia: summary not understood")
	}
	name := strings.Join(strings.Fields(strings.Map(cleanText, s.Title)), " ")
	extract := tidySummary(s.Extract)
	if s.Type != "standard" || name == "" || extract == "" {
		return nil, nil
	}
	box := &Box{
		Kind:    Wikipedia,
		Title:   name,
		Summary: extract,
		URL:     w.articleURL(s.ContentURLs.Desktop.Page, name),
		Source:  "wikipedia",
	}
	if s.Thumbnail != nil {
		box.Image, box.RefusedImageHost = thumbnailURL(s.Thumbnail.Source)
	}
	return box, nil
}

// articleURL is the article's own page: the one the summary names if it is
// on this Wikipedia, else one built from the title.
func (w *WikipediaClient) articleURL(page, title string) string {
	if u, err := url.Parse(page); err == nil && u.Scheme == "https" && u.Host == w.host && u.User == nil {
		return u.String()
	}
	return "https://" + w.host + "/wiki/" + url.PathEscape(strings.ReplaceAll(title, " ", "_"))
}

// thumbnailURL returns src, query included, if it is an https address on
// one of thumbnailHosts, with no port and no user part. The server passes
// it to the image proxy. Otherwise it returns "" and the host of src, or
// "" for an address without one, for the server's log.
func thumbnailURL(src string) (image, refusedHost string) {
	u, err := url.Parse(strings.TrimSpace(src))
	if err != nil {
		return "", ""
	}
	if len(src) > maxImageLen || u.Scheme != "https" || !thumbnailHosts[u.Host] || u.User != nil {
		return "", u.Host
	}
	return u.String(), ""
}

// get sends one GET request and returns the whole body and the status.
func (w *WikipediaClient) get(ctx context.Context, rawURL string) ([]byte, int, error) {
	resp, err := w.client.Do(ctx, &netx.Request{
		URL:    rawURL,
		Header: http.Header{"User-Agent": {w.ua}, "Accept": {"application/json"}},
	})
	if err != nil {
		return nil, 0, err
	}
	// A redirect inside Wikipedia is followed; one that leaves it is not
	// believed.
	if resp.URL != "" {
		if u, err := url.Parse(resp.URL); err != nil || u.Host != w.host {
			return nil, 0, errors.New("infobox: wikipedia: redirected away from " + w.host)
		}
	}
	return resp.Body, resp.StatusCode, nil
}

// cleanText is for strings.Map: a space of any kind becomes a plain space
// and any other control character goes.
func cleanText(r rune) rune {
	switch {
	case unicode.IsSpace(r):
		return ' '
	case unicode.IsControl(r):
		return -1
	}
	return r
}

// tidySummary makes a summary one paragraph of at most 600 characters: it
// drops control characters, collapses white space and, if the text is
// longer, cuts it after the last full sentence that fits and keeps at
// least a third of the room, else after the last word, with an ellipsis.
func tidySummary(s string) string {
	r := []rune(strings.Join(strings.Fields(strings.Map(cleanText, s)), " "))
	if len(r) <= maxSummaryLen {
		return string(r)
	}
	for i := maxSummaryLen - 1; i >= maxSummaryLen/3; i-- {
		if sentenceEnd(r, i) {
			return string(r[:i+1])
		}
	}
	cut := string(r[:maxSummaryLen])
	if i := strings.LastIndexByte(cut, ' '); i > 0 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:-–—") + "…"
}

// sentenceEnd reports whether r[i] ends a sentence: a full stop, an
// exclamation mark or a question mark that is followed by a space, and
// that does not close a short token such as "Dr." or "U.S.".
func sentenceEnd(r []rune, i int) bool {
	if i+1 >= len(r) || r[i+1] != ' ' || !strings.ContainsRune(".!?", r[i]) {
		return false
	}
	if r[i] != '.' {
		return true
	}
	start := i
	for start > 0 && r[start-1] != ' ' {
		start--
	}
	return i-start >= 3
}
