# Seekgo

A small, private metasearch engine written in Go. It sends your query to
several search engines, merges the results and shows them without
JavaScript, trackers or third-party requests. It is one static binary with
its templates embedded.

Status: early development. The server, config and service files are in
place; search arrives in later milestones.

## Test builds

Every push to `main` publishes static binaries for linux/amd64 and
linux/arm64, with SHA-256 files, to the rolling
[`dev` pre-release](https://github.com/gureetk/seekgo/releases/tag/dev).
It is replaced on each push and is not a release.

```sh
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
wget https://github.com/gureetk/seekgo/releases/download/dev/seekgo-linux-$ARCH \
     https://github.com/gureetk/seekgo/releases/download/dev/seekgo-linux-$ARCH.sha256
sha256sum -c seekgo-linux-$ARCH.sha256 && chmod +x seekgo-linux-$ARCH
```

## Run it

```sh
seekgo                          # listens on 127.0.0.1:8087 with built-in defaults
seekgo -listen 0.0.0.0:8087     # reachable from other machines
seekgo -check-config            # print the effective config and exit
seekgo -healthcheck             # exit 0 if the running server answers /healthz
seekgo -version
```

Pages: `/` (home), `/healthz` (returns `ok`), `/opensearch.xml` (lets a
browser add Seekgo as a search engine).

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
| `SEEKGO_OUTBOUND_CLIENT` | `outbound.client` |
| `SEEKGO_IMGPROXY_CACHE_DIR` | `imgproxy.cache_dir` |

The default listen address is loopback, which suits a reverse proxy on the
same host. In a container, or for a bare binary opened from another
machine, listen on `0.0.0.0:8087` or the host's LAN address.

Search text is not logged. Note that a reverse proxy in front of Seekgo
logs GET query strings by default.

## Licence

AGPL-3.0-or-later. See [LICENSE](LICENSE).
