# Fixtures

Pages saved from the engines, for the parsers' golden tests. They were
captured on 2026-11-29 by the director's probe tool (seekgo-probe 0.6) from
the user's network, scrubbed by it, checked by the director and committed
unchanged. Do not change them by hand: `TestRepoTestdataRescrub` in
internal/scrub scrubs the captured pages again in memory and fails if that
would change anything.

One change since: on 2026-11-30 two values that Bing issues for a single
request were masked by hand in every Bing page with `scrub.Mask`, which
keeps their length and shape. They are the `p` value of each `/ck/a?`
result link and the script `nonce`, everywhere it stands. Nothing else in
the pages changed. Later that day the four Bing web pages had the
`market` of their base64 settings block (`data-settings`) set to `en-us`
and encoded again, at the same length. Brave's web pages were removed the same day: their
result links are encrypted per request, and Brave web is not in this
version.

Later on 2026-11-30 (M8b) the captured pages were scrubbed again, as one
run, by rules 11 to 18 of internal/scrub, which mask values that an engine
makes for one answer or the time of that answer: Brave's `nonce` link
parameter and its `serverTime` and `key` clocks; Bing's `QueryID`, its
`wlc_t` clock, the `imgbf` parameter of its image pages and the ids it
makes for page elements; Mojeek's feedback `data-id`; DuckDuckGo's `ti` and
`st` clocks; and the values of Mojeek's saved challenge. A masked value
keeps its length and shape, and a masked clock is zeros of the same length.
Thirteen pages changed; no golden file did.

On 2026-12-01 (M17) the captured pages were scrubbed again by the rules of
internal/scrub/shapes.go: the place field of Brave's page data
(`geoLocation`) in three pages, which became `0x0`, and Bing's
serving-site code (`DA`) in the four Bing web pages, which became
`XXXX00`; one value each. No golden file changed.

On 2026-12-01 (M20) the captured pages were scrubbed again as one run by
the new rules of internal/scrub: Bing's `Predicted.RGuid` event argument
in two Bing web pages (`bing/web.full.html` and `bing/web_none.plain.html`),
which was masked to keep its length and shape, and the `StartDate` and
`EndDate` parameters of the date-filter link in all four Bing web pages,
which became `01%2f01%2f2026+00%3a00%3a00`. No golden file changed.

The Startpage pages (M15) were captured on 2026-11-30 by seekgo-probe 0.8,
scrubbed by it and checked by the director, who then masked the `ep`, `ek`
and `ekdata` values of every Anonymous View link, which Startpage issues
per request, and wrote `us-browse.startpage.com` for their host, whose
first label names a server site. Since M15 internal/scrub has all of these
rules (startpage.go), and scrubbing the pages again changes nothing.

The no-results query was `"qzvxkjwpyfhgbnmtrewq" "lkjhgfdsapoiuytrewqz"`.
Web searches asked for `rust programming`, image searches for `red panda`.

Client modes, from the file names: plain is Go's net/http with a Firefox
User-Agent; full is the Chrome-like client, and full-h3 the same over
HTTP/3. (The probe also had a utls mode, which Seekgo does not have; none of
its pages is committed.)

A `<name>.golden.json` file beside a page is its parser's expected output.
Rewrite one with `go test ./internal/engine/<engine> -update` and review
the diff by hand.

## Pages

From seekgo-fixtures-checked.tar.gz:

- `bing/images_none.plain.html`: images, the no-results query, page 1. HTTP 200, plain. Bing still returned 35 images.
- `bing/images_page2.plain.html`: images, red panda, page 2. HTTP 200, plain.
- `bing/images_results.plain.html`: images, red panda, page 1. HTTP 200, plain.
- `bing/web_none.plain.html`: web, the no-results query. HTTP 200, plain.
- `bing/web_page2.plain.html`: web, rust programming, first=11. HTTP 200, plain. It repeats page 1.
- `bing/web_results.plain.html`: web, rust programming, page 1. HTTP 200, plain.
- `brave/images_none.full-h3.html`: images, the no-results query. HTTP 200, full-h3.
- `brave/images_results.full-h3.html`: images, red panda. HTTP 200, full-h3.
- `duckduckgo/web_none-failed.plain.html`: web, the no-results query. HTTP 202, plain. A challenge page, not a no-results page.
- `duckduckgo/web_results.plain.html`: web, rust programming. HTTP 200, plain.
- `mojeek/challenge.plain.json`: the proof-of-work challenge. HTTP 200, plain. Scrubbed since M8b: it shows the real shape only, with its hex values masked and `expiresAt` set to 0, so no counter solves it.
- `mojeek/preferences.plain.html`: the preferences page. HTTP 200, plain.
- `mojeek/verify.plain.txt`: the answer to a solved challenge. HTTP 200, plain.
- `mojeek/web_none-failed.plain.html`: web, the no-results query. HTTP 403, plain. Blocked.
- `mojeek/web_page2-failed.plain.html`: web, rust programming, page 2. HTTP 403, plain. Blocked.
- `mojeek/web_results.plain.html`: web, rust programming, page 1. HTTP 200, plain. Its page links ask for `s=11`, `s=21` and so on.

From seekgo-blockpages-checked.tar.gz:

- `bing/web.full.html`: web, rust programming. HTTP 200, full. Bing's no-results page, given to a Chrome-like client for an ordinary query.
- `brave/web.plain.html`: web, rust programming. HTTP 429, plain. Brave's block page.

From seekgo-startpage-checked-2.tar.gz:

- `startpage/home.plain.html`: the home page, with the search form and its `sc` code. HTTP 200, plain.
- `startpage/pass.plain.txt`: the answer to the `pass-challenge` request of a solved Anubis challenge: a 302 to `/sp/search`. HTTP 302, plain.
- `startpage/web_none.plain.html`: web, the no-results query. HTTP 200, plain.
- `startpage/web_page2.plain.html`: web, rust programming, page 2. HTTP 200, plain.
- `startpage/web_results.plain.html`: web, rust programming, page 1. HTTP 200, plain.
- `startpage/web_results_anubis.plain.html`: the Anubis proof-of-work page that a search was answered with first. HTTP 200, plain. Its challenge's id, random data and hash are masked and its time is fixed, so no number solves it.

From seekgo-mojeek-checked.tar.gz, captured on 2026-12-01 by fetchfixtures
from the user's network, scrubbed by it and checked by the director (M17):

- `mojeek/web_none.plain.html`: web, `qxzvbnmlkjh wpqrtyzxv fjdkslaqp`, the tool's no-results query. HTTP 200, plain. Mojeek's real no-results page: no `ul.results-standard`, an empty `div.results` in `div.serp-results div.result-col`.
- `mojeek/web_page2.plain.html`: web, `rust programming`, page 2. HTTP 200, plain.

## Hand-made fixtures

Not captured from anything. The final test pass checks them against live
answers and replaces or corrects them where they differ.

- `mojeek/challenge_synthetic.json`: a stand-in for Mojeek's challenge (M8b), for the solver and handshake tests. It has the saved challenge's algorithm (PBKDF2/SHA-256), cost (8000) and key length (32), a made-up nonce and salt, made-up signatures and `expiresAt` 0. Its `keyPrefix` is the start of the key that counter 517 derives, so the solver needs 518 tries. `TestRepoTestdataRescrub` leaves it out, as it does every hand-made file, because the scrub would mask its values.
- `mojeek/web_none_synthetic.html`: a stand-in for Mojeek's no-results page (M8), made before a capture had one. It is the frame of `mojeek/web_results.plain.html`, cut down, with an empty `ul.results-standard`, the list that SearXNG's Mojeek engine reads results from. The real page, `mojeek/web_none.plain.html`, has no list at all; this one still tests a list without result links.

The Wikipedia ones are written from the formats that Wikimedia documents,
for the Wikipedia infobox (M11). The article is invented, so that no real
page text is copied.

- `wikipedia/opensearch_synthetic.json`: the opensearch action (`/w/api.php?action=opensearch&search=<topic>&limit=1&namespace=0&format=json`): `[query, [titles], [descriptions], [urls]]`, here with one match.
- `wikipedia/summary_synthetic.json`: the REST page summary (`/api/rest_v1/page/summary/<title>`) of a standard article, with a thumbnail.
- `wikipedia/summary_disambiguation_synthetic.json`: the same for a disambiguation page (`"type": "disambiguation"`), which gets no box.
- `wikipedia/summary_thumb_host_synthetic.json`: the same shape for `Red_panda` (M17). Its `thumbnail` and `originalimage` are Wikipedia's own answer of 2026-11-30, on `thumb.wikimedia.org` and with a query; the rest is invented, the extract included.
- `wikipedia/summary_synthetic.golden.json`: the box that the lookup makes from the first two. Rewrite it with `go test ./internal/infobox -run TestLookupGolden -update` and review the diff by hand.
