<h1>
<picture>
<source media="(prefers-color-scheme: dark)" srcset="docs/logo-dark.svg">
<img src="docs/logo-light.svg" alt="Seekgo" height="64">
</picture>
</h1>

A small, private metasearch engine written in Go. It sends your query to
several search engines, merges the results and shows them without
JavaScript, trackers or third-party requests. It is one static binary with
its templates embedded.

The first release searches the web with Bing, DuckDuckGo and Mojeek (and
Startpage, if you turn it on) and searches images with Bing and Brave,
with the thumbnails loaded through Seekgo's own image proxy. It also has
infoboxes for sums, unit conversions and, once you set a contact,
Wikipedia, a JSON API, preferences and a rate limit for each visitor.

Engines change their pages; when one does, that engine fails until Seekgo
is updated, and `/engines` shows which.

## Install

Pick one. Each has its own upgrade and remove steps below. A release (made
by a version tag such as `v1.2.3`) holds the binaries for linux/amd64 and
linux/arm64, a `.apk` for each, `install.sh`, `compose.yaml` and one
`SHA256SUMS`; the container image is `ghcr.io/gureetk/seekgo`, tagged with
the version and `latest`.

### Alpine LXC or host: the .apk

As root. The package is not signed and does not come from Alpine's
repositories, so check its SHA-256 first and give `apk` the
`--allow-untrusted` flag:

```sh
BASE=https://github.com/gureetk/seekgo/releases/latest/download
A=$(uname -m)                   # x86_64 or aarch64
wget $BASE/seekgo-$A.apk $BASE/seekgo-$A.apk.sha256
sha256sum -c seekgo-$A.apk.sha256
apk add --allow-untrusted ./seekgo-$A.apk
rc-update add seekgo default
rc-service seekgo start
wget -qO- http://127.0.0.1:8087/healthz
```

The package installs `/usr/bin/seekgo`, `/etc/init.d/seekgo` (under
`supervise-daemon`, which restarts Seekgo if it dies and runs
`seekgo -healthcheck` every minute), `/etc/seekgo/config.toml`,
`/etc/logrotate.d/seekgo` and the licence, and creates the `seekgo` system
user, `/var/cache/seekgo` and `/var/log/seekgo`. It does not enable or start
the service: you do, with the two `rc-` commands above. The new config has
a random `server.secret` (which signs the image proxy URLs) and is readable
by root and the `seekgo` group only. It listens on loopback; to open Seekgo
to other machines, set the listen address and restart:

```sh
sed -i 's/^listen = .*/listen = "0.0.0.0:8087"/' /etc/seekgo/config.toml
rc-service seekgo restart
```

Logs go to `/var/log/seekgo/seekgo.log`; `apk add logrotate` rotates them
weekly.

**Upgrade:** fetch the newer `.apk`, check it and run `apk add
--allow-untrusted ./seekgo-$A.apk` again, then `rc-service seekgo restart`.
Your config stays as it is. When the package's own config differs from
yours, the new one is saved beside it as `/etc/seekgo/config.toml.apk-new`.

**Remove:** `apk del seekgo` stops the service and takes it out of the
runlevel. It keeps the config, the cache, the logs and the user. To delete
those too: `rm -rf /etc/seekgo /var/cache/seekgo /var/log/seekgo; deluser
seekgo`.

### Alpine or Debian: install.sh

As root, with the binary for this machine:

```sh
BASE=https://github.com/gureetk/seekgo/releases/latest/download
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
wget $BASE/seekgo-linux-$ARCH $BASE/seekgo-linux-$ARCH.sha256 $BASE/install.sh
sha256sum -c seekgo-linux-$ARCH.sha256
sh install.sh seekgo-linux-$ARCH
```

`install.sh` creates the `seekgo` system user, installs
`/usr/local/bin/seekgo`, writes `/etc/seekgo/config.toml` if there is none
(with a random `server.secret`), creates `/var/cache/seekgo` and
`/var/log/seekgo`, and installs the service. On Alpine that is
`/etc/init.d/seekgo` and `/etc/logrotate.d/seekgo`, added to the default
runlevel; where systemd is running it is `/etc/systemd/system/seekgo.service`,
enabled. It does not start the service: `rc-service seekgo start` or
`systemctl start seekgo`. Do not use it on a host where you installed the
`.apk`; the two put the binary in different places.

The config listens on loopback; set the listen address as shown for the
`.apk` to open it to other machines. Logs go to `/var/log/seekgo/seekgo.log`
on Alpine and to the journal under systemd.

**Upgrade:** fetch the new binary and run `install.sh` again. It keeps the
config and restarts the service if it was running.

**Remove:** on Alpine, `rc-service seekgo stop; rc-update del seekgo
default; rm /etc/init.d/seekgo /etc/logrotate.d/seekgo
/usr/local/bin/seekgo`. Under systemd, `systemctl disable --now seekgo; rm
/etc/systemd/system/seekgo.service /usr/local/bin/seekgo; systemctl
daemon-reload`. The config, cache, logs and user stay; delete them as for
the `.apk`.

### Container: compose.yaml

With Podman or Docker and the compose plugin:

```sh
wget https://github.com/gureetk/seekgo/releases/latest/download/compose.yaml
podman compose up -d            # or: docker compose up -d
wget -qO- http://127.0.0.1:8087/healthz
```

The image is a static binary and nothing else, and runs as user 65532 with
a read-only root, no capabilities and `no-new-privileges`. It listens on
`0.0.0.0:8087` inside the container, and `compose.yaml` publishes that on
`127.0.0.1:8087` of the host, for a reverse proxy there. Publish it on
every interface instead with the `"8087:8087"` line in the file. The image
cache is a named volume.

The service has a health check: every 30 seconds `seekgo -healthcheck` asks
`/healthz`, and exits 0 when it answers. The image has this check, and
`compose.yaml` repeats it, because Podman does not always read a health
check from an image. To see the state:

```sh
docker compose ps                  # STATUS ends in (healthy)
docker inspect --format '{{.State.Health.Status}}' "$(docker compose ps -q seekgo)"

podman ps                          # STATUS ends in (healthy)
podman inspect --format '{{.State.Health.Status}}' NAME    # NAME is in podman ps
podman healthcheck run NAME        # one check now: exit status 0 means healthy
```

The state is `starting` until the first check passes, and `unhealthy` after
three failed checks in a row. A failed check restarts nothing; it only sets
the state. Podman runs its checks from systemd timers, so on a host without
systemd (an Alpine LXC, for example) the state can stay `starting`, and
`podman healthcheck run` is the way to ask.

- The `ghcr.io/gureetk/seekgo` package may be private until its owner makes
  it public once, in the package's settings on GitHub. Until then a pull
  fails with "unauthorized". Pull after a login with a token that has the
  `read:packages` scope:
  `echo $TOKEN | podman login ghcr.io -u <github user> --password-stdin`.
- `SEEKGO_IMAGE` picks another tag: `SEEKGO_IMAGE=ghcr.io/gureetk/seekgo:1.2.3
  podman compose up -d` pins a version, `:dev` is the rolling build of
  `main`.
- Set `SEEKGO_SECRET` (16 characters or more) in the `environment:` block.
  Without it, the key is random at each start and proxied image URLs stop
  working after a restart. Eleven more settings have a `SEEKGO_` variable;
  the [Config](#config) section lists them. Any other setting needs a
  config file: turning Startpage on or Mojeek off, or changing `[limits]`.
- To use a config file, uncomment the `config.toml` line under `volumes:`.
  The file must be readable by everyone (`chmod 0644`), because the image
  runs as user 65532.
- Behind a reverse proxy in a container network, the peer is the proxy's
  address on that network, not `127.0.0.1`. Set `SEEKGO_TRUSTED_PROXIES` to
  the address or range that holds it. If you do not, Seekgo logs a warning
  once for each start, naming the peer when it is a loopback or private
  address.

**Upgrade:** `podman compose pull && podman compose up -d`.

**Remove:** `podman compose down`. Add `-v` to delete the image cache too.

### Behind a reverse proxy

Seekgo speaks plain HTTP. Put a proxy in front of it for HTTPS, and tell
Seekgo which peers are proxies, because it reads the visitor's address,
scheme and host from the proxy's headers only when the peer is one of them:

```toml
[server]
trusted_proxies = ["127.0.0.1"]   # SEEKGO_TRUSTED_PROXIES in a container
```

With that, the visitor's address is read from `X-Forwarded-For` (each
visitor has their own rate limit, not one shared by the proxy), the
`Secure` flag is set on the preferences cookie when `X-Forwarded-Proto` is
`https`, and the URLs in `/opensearch.xml` use the scheme and host in
`X-Forwarded-Proto` and `X-Forwarded-Host`. The proxy must send those
three headers. It must set the last two itself and not pass on what the
client sent; for `X-Forwarded-For` it may add the client's address to the
end, because Seekgo reads that header from the right.

Caddy sends them by default:

```caddyfile
search.example.org {
	reverse_proxy 127.0.0.1:8087
}
```

nginx needs them set:

```nginx
location / {
	proxy_pass http://127.0.0.1:8087;
	proxy_set_header Host $host;
	proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
	proxy_set_header X-Forwarded-Proto $scheme;
	proxy_set_header X-Forwarded-Host $host;
}
```

The proxy's access log can hold what people search for: the query string
of a GET request is in the log line (nginx logs it by default, and Caddy
does once its `log` directive is on). In **Preferences**, **Search method
POST** keeps the search text out of the URL, and so out of that log. It is
a choice each visitor makes (it is kept in their cookie), so if you want
no search text in the proxy's log at all, turn the access log off for this
site.

## Run it

```sh
seekgo                          # listens on 127.0.0.1:8087 with built-in defaults
seekgo -listen 0.0.0.0:8087     # reachable from other machines
seekgo -check-config            # print the effective config and exit
seekgo -healthcheck             # exit 0 if the running server answers /healthz
seekgo -version
```

Pages: `/` (home), `/search?q=…` (web results from the enabled engines;
add `&categories=images` for images), `/healthz` (returns `ok`), `/opensearch.xml` (lets a
browser add Seekgo as a search engine), `/img` (the image proxy: it serves
only thumbnail URLs that Seekgo signed with `server.secret`, and refuses
private, loopback and link-local addresses and ports other than 80 and 443),
`/engines` (each engine's health, see [Config](#config)) and `/preferences`
(see [Preferences](#preferences)).

With Mojeek enabled, Seekgo contacts Mojeek when it starts and about once
an hour for a new token, also when nobody searches; `[engines.mojeek]
enabled = false` stops that. Until the first token arrives, Mojeek is
listed as "warming up" and does not count against its health. After three
failed handshakes in a row it counts as a captcha. A failed handshake is
logged at warn level and tried again after a pause that doubles each time,
from 1 minute up to 1 hour.

Startpage (web results from Google's index, pages 1 to 10) is off by
default, because it challenges automated clients and its terms may not
allow them. Turning it on with `[engines.startpage] enabled = true` is
your decision. Seekgo then reads a code from Startpage's home page before
the first search and keeps it, with any cookies, in memory for an hour.
When Startpage answers with its proof-of-work page (Anubis), Seekgo
solves it, up to difficulty 5; a harder one, a redirect to its captcha
page or a challenge that comes back counts as a captcha and suspends
Startpage.

## Config

The config is optional: the defaults work with no file. Seekgo looks for a
TOML file in this order and uses the first it finds:

1. the `-config` flag
2. `$SEEKGO_CONFIG`
3. `/etc/seekgo/config.toml`

A file named by the flag or the variable must exist. Unknown keys are an
error, so a typo is caught at startup. Startup logs the file in use and the
listen address.

Environment variables override the file, and `-listen` overrides both:

| Variable | Key |
| --- | --- |
| `SEEKGO_LISTEN` | `server.listen` |
| `SEEKGO_TRUSTED_PROXIES` | `server.trusted_proxies` (comma-separated) |
| `SEEKGO_SECRET` | `server.secret` |
| `SEEKGO_LOG_LEVEL` | `server.log_level` |
| `SEEKGO_LOG_QUERIES` | `server.log_queries` |
| `SEEKGO_SEARCH_TIMEOUT` | `search.timeout` |
| `SEEKGO_OUTBOUND_PROXY` | `outbound.proxy` |
| `SEEKGO_IMGPROXY_CACHE_DIR` | `imgproxy.cache_dir` |
| `SEEKGO_API_ENABLED` | `api.enabled` |
| `SEEKGO_API_KEY` | `api.key` |
| `SEEKGO_INFOBOX_WIKIPEDIA_CONTACT` | `infobox.wikipedia_contact` |

An empty environment variable counts as unset, so `SEEKGO_IMGPROXY_CACHE_DIR=`
does not switch the disk cache off; set `cache_dir = ""` in the config file
instead.

Proxied thumbnails are cached on disk in the `img` subdirectory of
`imgproxy.cache_dir` (default `/var/cache/seekgo`) for 7 days, up to 200 MB,
oldest first out. If that directory cannot be written, Seekgo logs a warning
and serves images without a disk cache. An empty `cache_dir` turns the cache
off. Set `server.secret` to keep proxied image URLs valid across restarts;
when it is empty, each start signs with a new random key. A secret that is
set must have 16 characters or more, and `-check-config` shows it as
`<redacted>`.

`deploy/config.toml`, which `install.sh` writes to
`/etc/seekgo/config.toml`, lists every key there is with its default and a
comment.

The default listen address is loopback, which suits a reverse proxy on the
same host. In a container, or for a bare binary opened from another
machine, listen on `0.0.0.0:8087` or the host's LAN address.

`[outbound]` also takes `user_agent` (the User-Agent of the requests to
the engines, also sent by the image proxy; empty means a current Firefox
on Linux), `proxy` (an `http://`, `https://`, `socks5://` or `socks5h://`
URL; empty means a direct connection) and `force_ipv4` (`true` makes
engine requests use IPv4 only). Both are for the requests to the engines only. **The image proxy
fetches thumbnails directly**, from the engines' image hosts and
Wikimedia's: not through `outbound.proxy`, and `force_ipv4` does not apply
to them. A proxy set to hide this server's address from the engines does
not hide it from those image hosts.

`outbound.rate` (default `"20/m"`; also `/s` and `/h`) caps the searches
sent to each engine, with a burst of 5. An engine that has used its share
is left out of a search and listed as `rate capped` until a token comes
back. That is not an error and does not count against its health.
Searches answered from the cache take no token.

A finished search in which every engine answered is kept in memory for
`search.cache_ttl` (default `"10m"`), and an identical search in that
time is answered from it. The cache holds at most `search.cache_entries`
searches (500) and at most `search.cache_mb` megabytes (32), and drops
the least recently used first. The second bound is there for image
searches: a page of image results takes about 150 KB, a page of web
results about 11 KB. `cache_mb = 0` switches the bound by size off.

Engines can go through a proxy (HTTP or SOCKS5).

Brave web search is not in this version, because since 2026-11-11 Brave
encrypts every web result link and a page fetched by a program holds no
real addresses; Brave is kept for image search.

An engine that answers with a captcha, a block (403) or a rate limit (429)
is suspended at once; timeouts, 5xx answers, connection errors, other 4xx
answers and pages Seekgo cannot read suspend it after three in a row. A suspended engine is
left out of searches and listed as `suspended`. Each further suspension
with no success between lasts twice as long, up to a cap, and one success
resets that. A search that finds nothing counts as a success. The state is
kept in memory, so a restart clears it. Each kind has a table under
`[health]` with `after` (failures in a row), `first` (the first
suspension) and `cap`:

| Table | `after` | `first` | `cap` |
| --- | --- | --- | --- |
| `[health.captcha]` | 1 | 30m | 24h |
| `[health.blocked]` | 1 | 5m | 6h |
| `[health.rate_limited]` | 1 | 5m | 1h |
| `[health.timeout]` (also 5xx and connection errors) | 3 | 30s | 5m |
| `[health.parse]` (also 4xx other than 403 and 429) | 3 | 10m | 1h |

`/engines` shows each engine's state, when a suspension ends, the last
error, the success rate and median latency of its latest searches, and a
warning when it keeps finding nothing while another engine has results,
which can be a soft block. Of the last error it shows the outcome (such as
`timeout` or `parse error`), the HTTP status when there was one, and the
time, and nothing else: the error's full text can hold this server's
addresses, so it is only in the log, at warn level, with the search text
cut out unless `server.log_queries` is on. A suspended engine has a Retry
now button, which clears the suspension. `/engines` is open to every
visitor, so anyone who can reach the server can press it. The button
works only from Seekgo's own pages: behind a reverse proxy, pass the
original `Host` header on, or list the proxy in `trusted_proxies` and send
`X-Forwarded-Host`.

To debug a parser, set `search.save_failed_pages = true` (default
`false`). Each page an engine's parser does not understand is then saved
as `<imgproxy.cache_dir>/debug/<engine>-<UTC time>.html`, readable by the
service user only (mode 0600), and the newest 5 are kept for each engine.
`/engines` shows the file name beside the last error. **A saved page
holds the search text, and can hold this server's IP address and the
place an engine thinks it is in**, so treat these files as private and
scrub them before you share one. With an empty `cache_dir`, no page is
saved.

Search text is not logged unless `server.log_queries = true`; engine
errors are logged with it cut out. Note that a reverse proxy in front of Seekgo
logs GET query strings by default.

## Image search

The Images tab, or `/search?q=…&categories=images`, shows a grid of
thumbnails from Bing (35 a page, up to page 10) and Brave (one page, up
to 200 images). Results are merged as web results are, but deduped on the
image's own address, so several pictures from one page stay apart and a
picture both engines found shows once. A click on a picture opens the
page it came from.

Every thumbnail loads through `/img`, from an address Seekgo signed: the
page names no image host, so your browser never contacts one. The proxy
fetches at most 8 images at a time and 6 from one host, which is what a
browser allows itself; Brave's thumbnails all come from one host. It
takes no picture over 2 MB. Bing gets the safe-search level as `adlt`,
as its web search does, and Brave gets it in its `safesearch` cookie.
The level is `moderate` unless the visitor's preferences or the
`safesearch` parameter say otherwise.

A first page can hold about 230 pictures. `search.images_max` (default
`0`, no limit) is the most one images page shows: above 0, the page
keeps its first pictures in ranking order and leaves the rest out. The
JSON answer is not cut.

## Infoboxes

A search for the first page of web results can show one box beside the
list. At most one is shown, and they are tried in this order: the
calculator, the unit converter, then Wikipedia. Later pages and image
searches have none.

**Calculator.** A query that is an arithmetic expression, such as `2+2` or
`sqrt(16) * 2^3`, gets its answer. It reads numbers, `+ - * / ^ %`,
brackets, `sqrt`, `abs`, `sin`, `cos`, `tan`, `ln`, `log` (base 10) and the
constants `pi` and `e`. Angles are in radians, `^` groups from the right
(`2^3^2` is 512) and `-2^2` is -4. The expression is parsed, never run as
code. A date or a phone number is not calculated: three or more whole
numbers joined by the same sign, `-` or `/`, with no spaces, such as
`2024-11-30`, `30/11/2024` or `555-123-4567`, get no box, while `24/7` and
`10 - 4 - 3` do. A query of more than 200 characters, brackets or powers nested more
than 50 deep, a division by zero, a result outside a function's domain
and a result too large to hold all get no box, and so does anything that
is not an expression. A query that looks like arithmetic or a conversion
is never sent to Wikipedia, even when it gets no box.

**Units.** A query such as `12 km to miles`, `20 c in f` or `5 ft as cm`: a
number and a unit, then `to`, `in`, `into` or `as`, then another unit of
the same kind. The number can be left out for 1 (`km to miles`). It knows
length (mm, cm, m, km, in, ft, yd, mi, nmi), mass (mg, g, kg, t, oz, lb,
st), volume (ml, l, tsp, tbsp, fl oz, cup, pt, qt, gal), time (ms, s, min,
h, d, wk), data size (bit, B, kB to PB in powers of 1000, KiB to PiB in
powers of 1024, kbit, Mbit, Gbit) and temperature (°C, °F, K), under their
usual long and short names. Names are matched in lower case, so `mb` is
megabytes. Volumes are US customary. Months, years and tons are left out:
their size is not one number. Temperatures go through kelvin, and one
below absolute zero gets no box. The answer shows 10 significant digits,
with the rate for one unit beneath it.

**Wikipedia.** A short query about a topic, such as `eiffel tower`, that the
calculator and the converter did not answer gets the summary of the article
with that name, its thumbnail and a link to the article. The summary is
Wikipedia's text, shortened to 600 characters, under its own licence
(CC BY-SA). This box is off, and nothing is ever sent to Wikipedia, until
you set a contact:

```toml
[infobox]
wikipedia_contact = "admin@example.org"   # an e-mail address or a URL
```

Wikimedia asks every API client for contact details, and Seekgo sends them
as `User-Agent: Seekgo/<version> (<contact>)`. This sends part of what your
visitors search for to Wikimedia, so know what goes: only a query of one to
five short words (at most 80 characters, no link, address, e-mail or search
operator, and never a calculation or a conversion), as two requests to
`en.wikipedia.org`, one to find the article and one for its summary. They
carry no cookies and no visitor address, but they come from this server's
address, through `[outbound] proxy` if you set one. The lookup runs beside
the engines with a limit of 1.5 s. If Wikipedia is slow or fails, the page
has no box and nothing else changes: Wikipedia is no engine, so it is not on
`/engines` and not in the notice, and after a failure it is left alone for a
minute. Answers, a missing article too, are kept for 24 hours (1000 at
most), and `[outbound] rate` also limits how many lookups are sent. The
thumbnail goes through the image proxy; the page never links Wikimedia's
image host. It is English Wikipedia only for now.

In the JSON API, `infoboxes` holds the box in SearXNG's shape: `infobox`
(the title), `id` (the source page), `content`, `img_src`, `urls`,
`attributes`, `relatedTopics` (always empty), and `engine` and `engines`,
which name the box's kind: `calculator`, `units` or `wikipedia`.

## JSON API

With `[api] enabled = true` in the config (or `SEEKGO_API_ENABLED=true`),
`/search?q=…&format=json` answers in JSON shaped like SearXNG's:
`query`, `number_of_results`, `results` (each with `url`, `title`,
`content`, `engine`, `engines`, `positions`, `score` and `category`, and
for images `img_src` and `thumbnail_src` at their original addresses),
`infoboxes`, `suggestions`, and `unresponsive_engines` as
`[engine, reason]` pairs. With the API off,
`format=json` answers 403, as SearXNG does. A search in which every
engine failed is still a 200, with the engines in `unresponsive_engines`.

`/search` takes SearXNG's parameter names, by GET and by POST, for the
page and for JSON. Every other parameter is ignored, and so is a value
that is not on the list below: the search goes on with the default.

| Parameter | Values |
| --- | --- |
| `q` | the search text, 500 characters at most |
| `format` | `json`, or the page |
| `categories` | a comma-separated list; the first of `general` and `images` counts |
| `pageno` | 1 to 10 |
| `language` | `all`, `auto` or empty for each engine's default, else a language such as `de` or `en-GB` |
| `safesearch` | `0` off, `1` moderate (the default), `2` strict |
| `engines` | a comma-separated list of engine names; only engines enabled on this server count, and if none is left for the category the parameter is ignored |

With `[api] key` set (or `SEEKGO_API_KEY`), of 16 characters or more,
every `format=json` request must carry the key in one of three places:

```sh
curl -H 'Authorization: Bearer <key>' 'http://127.0.0.1:8087/search?q=test&format=json'
curl -H 'X-API-Key: <key>' 'http://127.0.0.1:8087/search?q=test&format=json'
curl --data-urlencode 'q=test' -d format=json --data-urlencode 'api_key=<key>' http://127.0.0.1:8087/search
```

A missing or wrong key gets 401 with `WWW-Authenticate: Bearer`. A key in
the URL's query string (`?api_key=…`) is refused with 400, whether or not
a key is set: a URL ends up in the access logs of every proxy on the way,
in shell history and in browser history, where a header or a POST body
does not. The page needs no key.

To check a running server, `scripts/smoke.sh` asks for one search and
prints the result count and any unresponsive engines. It needs `curl`
and `jq` or `python3`, and exits 0 when there are results:

```sh
scripts/smoke.sh http://127.0.0.1:8087 "rust programming"
```

## Limits

Each visitor has a token bucket on `/search` and another on `/img`, kept
in memory only. A visitor is an address; an IPv6 address counts as its
/64. `[limits]` sets them:

```toml
[limits]
search = "30/m"      # searches, with a burst of search_burst
search_burst = 10
images = "600/m"     # proxied images: one first page of pictures can hold about 230
images_burst = 300
concurrent = 8       # searches that ask engines at the same time
```

`"off"` switches a rate off, and `0` the concurrency cap. Over a rate,
`/search` answers 429 with `Retry-After` (the error page, or the JSON
error for `format=json`), and `/img` a bare 429. The limit is checked
before the API key and before any engine is asked. A search answered
from the cache takes no place under `concurrent`; one that finds no free
place waits up to 2 seconds, then gets 503 with `Retry-After`. A search
whose visitor has left runs on to fill the cache, and no longer holds a
place under `concurrent`. An address
is forgotten after 10 minutes without a request, and the table holds
20,000 addresses at most.

The visitor's address is the TCP peer. Behind a reverse proxy every
visitor would then be the proxy and share one allowance, so put the
proxy in `server.trusted_proxies` (`["127.0.0.1"]` for one on the same
host). For a trusted peer, Seekgo reads `X-Forwarded-For` from right to
left, skips the trusted proxies, and takes the first other address:
entries further left are the client's to write, and are not believed.
An entry may carry a port, as some proxies write it (`203.0.113.7:4711`,
`[2001:db8::1]:4711`); the port is dropped.
`X-Forwarded-For` from a peer that is not trusted is ignored, with one
warning in the log for each start; when that peer's address is loopback or
private, that warning names the peer (on a home network, that can be a
visitor). No other visitor's address is ever logged.

## Preferences

`/preferences` sets the theme (system, dark or light), safe search, which
of the server's enabled engines to use, the search method, the image
proxy and the infoboxes. Each engine's order and weight are shown there,
from the server's config. Save keeps the choices in one cookie,
`seekgo_prefs`, which holds only the values that differ from the
defaults (`Path=/`, one year, `HttpOnly`, `SameSite=Lax`, and `Secure`
over HTTPS); Reset deletes it. Nothing is kept on the server. The form
only works from this server's own pages, so the forms need the browser to
send `Sec-Fetch-Site`, `Origin` or `Referer`: a browser or an extension
that strips all three cannot save preferences. For that, the two pages
with a checked form, `/preferences` and `/engines`, send
`Referrer-Policy: same-origin`; every other page sends `no-referrer`. The
`safesearch` and `engines` parameters win over the cookie, and
`format=json` never reads it.

- **Search method POST** makes every search form post, and turns the
  page numbers and the All and Images tabs into small forms, so the
  search text is in no URL: not in the address bar, the browser history
  or a reverse proxy's access log. A reverse proxy such as nginx or Caddy
  logs the query string of every GET request by default, search text
  included. `/opensearch.xml` stays GET, so a browser's search box still
  uses GET.
- **Image proxy off** loads the images page and the infobox picture
  straight from the engines' image hosts, with `referrerpolicy="no-referrer"`,
  and only those pages allow `img-src https:`. The image hosts then see
  the visitor's address.
- **Infoboxes off** draws no box and sends nothing to Wikipedia for that
  visitor's searches.

## Memory and speed

These figures are from the measuring run, on 2026-11-30: the whole server
with all five engines on, answering from the saved pages in `testdata/`
through a local stand-in for each engine's host, on Go 1.24, amd64 and
two cores. No real engine and no real picture host was asked, so read
them as the server's own cost. `scripts/measure.sh` gets the figures for
your host.

| What | Figure |
| --- | --- |
| Binary (the `dev` build) | 11.3 MB for amd64, 10.5 MB for arm64 |
| Start, up to the first answer on `/healthz` | 12 ms |
| Memory after the start (`VmRSS`) | 15 MB |
| After 100 searches, web and images in turn | 44 MB, with a peak (`VmHWM`) of 45 MB |
| With 5 image searches at once | a peak of 54 to 58 MB |
| After a garbage collection | 34 MB, of which 15 MB is heap in use |
| One search, start to finish | 12 ms |
| One cached page of web results (23 results) | 11 KB |
| One cached page of image results (234 pictures) | 153 KB |
| After 500 more image searches | 63 MB, with a peak of 101 MB: the cache stops at 32 MB, 214 pages |
| The image proxy with 8 pictures of 2 MB in flight, its limits | 35 to 45 MB more while they last |

The search cache is what grows with use, and `search.cache_mb` bounds
it. With `cache_mb = 0`, 500 cached pages of image results took 78 MB of
heap: 115 MB resident, with a peak of 193 MB.

With `GOGC=50` and `GOMEMLIMIT=40MiB` in the service's environment, the
same run stays at 40 MB after 100 searches and peaks at 48 MB. On those
two cores each search then took about a third longer; on CI's four-core
runners the difference was within the noise. Neither is set by default.

To repeat the run (it needs Go and asks no engine; a plain `go test`
skips it):

```sh
sh .github/scripts/measure-run.sh
```

On the host where the service runs, as root, `scripts/measure.sh` prints
the binary's size, the service's `VmRSS` and `VmHWM` before and after 10
real searches (web and images in turn, 5 seconds apart), and then loads
every picture of one image page through `/img`, 6 at a time, and prints
how long that took and how many failed. It needs `curl`. It is gentle on
purpose: the searches go to real engines from your address.

```sh
wget https://raw.githubusercontent.com/gureetk/seekgo/main/scripts/measure.sh
sh measure.sh                       # the service at http://127.0.0.1:8087
sh measure.sh http://127.0.0.1:8087 "your own" "search texts"
```

A second run with the same texts is answered from the caches, so give
other texts to measure again.

## Development

### Test builds

Every push to `main` publishes static binaries for linux/amd64 and
linux/arm64, with SHA-256 files, to the rolling
[`dev` pre-release](https://github.com/gureetk/seekgo/releases/tag/dev).
It is replaced on each push and is not a release. It also holds the `.apk`
files, `install.sh` and `compose.yaml`, and the image `ghcr.io/gureetk/seekgo:dev`
is built from the same binaries. A tag of the form `vX.Y.Z` publishes a
release the same way, with the version in the binary, the `.apk` and the
image labels; see [Install](#install).

The binaries are built from the release dependency set: `go.mod` with the
upgrades in [`deploy/release-upgrades.txt`](deploy/release-upgrades.txt)
applied, using the current stable Go. `go.mod` itself stays buildable with
Go 1.24. CI tests both sets and scans the release set with `govulncheck`.

```sh
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
wget https://github.com/gureetk/seekgo/releases/download/dev/seekgo-linux-$ARCH \
     https://github.com/gureetk/seekgo/releases/download/dev/seekgo-linux-$ARCH.sha256
sha256sum -c seekgo-linux-$ARCH.sha256 && chmod +x seekgo-linux-$ARCH
```

### Engine probe and fixtures

`fetchfixtures` is published next to `seekgo` in the `dev` pre-release. It
sends each engine's real requests with the same client as `seekgo`.

```sh
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
wget https://github.com/gureetk/seekgo/releases/download/dev/fetchfixtures-linux-$ARCH \
     https://github.com/gureetk/seekgo/releases/download/dev/fetchfixtures-linux-$ARCH.sha256
sha256sum -c fetchfixtures-linux-$ARCH.sha256 && chmod +x fetchfixtures-linux-$ARCH

# One request per engine and category, and its answer, as a table.
./fetchfixtures-linux-$ARCH -probe

# Save fixtures: raw/ keeps the responses and headers on this host,
# scrubbed/ holds the scrubbed bodies; read the report before sharing any.
./fetchfixtures-linux-$ARCH -out fixtures -hide "YourTown,YourISP"
```

The scrub replaces every public IP address, every cookie value a server
set, session tokens and the places engines guess for the host, and fails
the run if one it knows of is left. It cannot know every shape an engine
uses, so the tool calls no page safe: read each page's report line before
sharing it. The line lists the random-looking values left (`random values
left`); the pairs of numbers that look like a place under a name the scrub
does not know (`coordinate pairs left`), in a quoted value, a URL
parameter or an array, which a size or a ratio can resemble, so look at
each; and the ads on a Bing page (`ads`), which are chosen by where the
request came from: such a page is named in the closing line and is not
shared. For Mojeek, a capture runs the handshake
once, with the server's solver, and sends Mojeek's three searches with its
token, at least `-mojeek-delay` (30s) apart. The token is never printed and
never written to scrubbed/. The probe's `mojeek verify` row runs a whole
handshake, and the `startpage web` row runs Startpage's own handshake
before its search. Brave is captured for image search only. A capture
writes only the pages of the tool's own targets. The other pages in
`testdata` stay as committed: the block pages, the hand-made ones, Bing
web's `web.full.html`, Bing web's page asked with `first=11`, and
Startpage's pages. `-engine brave,bing` limits the run, and `-help` lists
the other flags. If an engine fails here but works in a browser on the
same IP, `scripts/ref_probe.py <engine>` sends the same request with
curl_cffi, which imitates a browser (see its header for setup).

## Licence

AGPL-3.0-or-later. See [LICENSE](LICENSE).
