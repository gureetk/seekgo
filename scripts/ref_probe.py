#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-or-later
"""Send one engine request with curl_cffi, the client SearXNG uses.

Step 2 of the plan's ladder: when an engine fails in every Go client mode
but works in a normal browser on the same IP, this shows whether a
browser-impersonating client gets through, and with which profile and
protocol. It prints the status, the protocol, the size and whether a
results or block marker was found. It saves nothing.

Needs Python 3.10 or newer and curl_cffi 0.17.0:

    python3 -m venv ~/ref-probe && ~/ref-probe/bin/pip install curl_cffi==0.17.0
    ~/ref-probe/bin/python scripts/ref_probe.py brave --http 3

The requests mirror the Go request builders in internal/engine/<name>;
keep them in step when those change.
"""

import argparse
import sys
from urllib.parse import urlencode

FIREFOX_UA = "Mozilla/5.0 (X11; Linux x86_64; rv:159.0) Gecko/20100101 Firefox/159.0"
FIREFOX_NAV = {
    "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
    "Accept-Language": "en-US,en;q=0.5",
    "Upgrade-Insecure-Requests": "1",
    "Sec-Fetch-Dest": "document",
    "Sec-Fetch-Mode": "navigate",
    "Sec-Fetch-Site": "none",
    "Sec-Fetch-User": "?1",
}
BRAVE_COOKIES = {
    "safesearch": "moderate",
    "useLocation": "0",
    "summarizer": "0",
    "country": "all",
    "ui_lang": "en-us",
}


def targets(q):
    """Each target: method, URL, headers, cookies, form data and markers."""
    return {
        "bing": dict(
            url="https://www.bing.com/search?" + urlencode({"q": q, "adlt": "moderate"}),
            headers=FIREFOX_NAV,
            results=['class="b_algo"'],
            block=["captcha"],
        ),
        "bing-images": dict(
            url="https://www.bing.com/images/async?"
            + urlencode({"q": q, "mmasync": "1", "first": "1", "count": "35", "adlt": "moderate"}),
            headers=FIREFOX_NAV,
            results=['class="iusc"'],
            block=["captcha"],
        ),
        "duckduckgo": dict(
            method="POST",
            url="https://html.duckduckgo.com/html/",
            headers={
                "Accept": FIREFOX_NAV["Accept"],
                "Accept-Language": "en-US,en;q=0.5",
                "Content-Type": "application/x-www-form-urlencoded",
                "Referer": "https://html.duckduckgo.com/",
                "Sec-Fetch-Dest": "document",
                "Sec-Fetch-Mode": "navigate",
                "Sec-Fetch-Site": "same-origin",
                "Sec-Fetch-User": "?1",
            },
            data=urlencode({"q": q, "b": "", "kl": "wt-wt"}),
            redirects=False,
            results=["web-result"],
            block=["challenge-form", "anomaly-modal"],
        ),
        "brave": dict(
            url="https://search.brave.com/search?" + urlencode({"q": q, "source": "web"}),
            headers={"Accept-Language": "en-US,en;q=0.9"},
            cookies=BRAVE_COOKIES,
            results=["results:[{"],
            empty=["noResults:!0", "noResults:true"],
            block=["captcha"],
        ),
        "brave-images": dict(
            url="https://search.brave.com/images?" + urlencode({"q": q, "source": "web"}),
            headers={"Accept-Language": "en-US,en;q=0.9"},
            cookies=BRAVE_COOKIES,
            results=["results:[{"],
            block=["captcha"],
        ),
        "mojeek": dict(
            url="https://www.mojeek.com/search?" + urlencode({"q": q, "safe": "1"}),
            headers=FIREFOX_NAV,
            cookies={"lb": "en"},
            results=["results-standard"],
            block=["altcha", "captcha"],
        ),
        "mojeek-challenge": dict(
            url="https://www.mojeek.com/captcha/challenge",
            headers={"Accept": "application/json, */*;q=0.8", "Referer": "https://www.mojeek.com/"},
            results=['"algorithm"'],
            block=["captcha"],
        ),
    }


HTTP_NAMES = {0: "?", 1: "HTTP/1.0", 2: "HTTP/1.1", 3: "HTTP/2", 30: "HTTP/3"}


def main():
    names = list(targets("x"))
    p = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    p.add_argument("engine", choices=names)
    p.add_argument("-q", default="rust programming", help="query (default: %(default)s)")
    p.add_argument(
        "--impersonate",
        default="chrome",
        help="curl_cffi browser profile, such as chrome, firefox or safari (default: %(default)s)",
    )
    p.add_argument("--http", choices=["1.1", "2", "3"], default="2", help="protocol (default: %(default)s)")
    p.add_argument("--proxy", help="proxy URL, such as socks5h://host:1080")
    p.add_argument("--timeout", type=float, default=20, help="seconds (default: %(default)s)")
    args = p.parse_args()

    try:
        from curl_cffi import requests
        from curl_cffi.const import CurlHttpVersion
    except ImportError:
        sys.exit("curl_cffi is not installed: pip install curl_cffi==0.17.0")

    t = targets(args.q)[args.engine]
    version = {"1.1": CurlHttpVersion.V1_1, "2": CurlHttpVersion.V2TLS, "3": CurlHttpVersion.V3ONLY}[args.http]
    headers = dict(t.get("headers", {}))
    if args.impersonate.startswith("firefox") and "User-Agent" not in headers:
        headers["User-Agent"] = FIREFOX_UA
    try:
        r = requests.request(
            t.get("method", "GET"),
            t["url"],
            headers=headers,
            cookies=t.get("cookies"),
            data=t.get("data"),
            allow_redirects=t.get("redirects", True),
            impersonate=args.impersonate,
            http_version=version,
            proxy=args.proxy,
            timeout=args.timeout,
        )
    except Exception as e:  # curl errors carry the useful text
        print(f"{args.engine}: {args.impersonate} HTTP/{args.http}: error: {e}")
        return 1

    body = r.text
    found = lambda subs: [s for s in subs if s in body]
    results, empty, block = found(t.get("results", [])), found(t.get("empty", [])), found(t.get("block", []))
    proto = HTTP_NAMES.get(getattr(r, "http_version", 0), str(getattr(r, "http_version", "?")))
    print(f"{args.engine}: {args.impersonate}, asked HTTP/{args.http}, got {proto}")
    print(f"  status {r.status_code}, {len(r.content)} bytes")
    print(f"  results marker: {'yes ' + repr(results[0]) if results else 'no'}")
    if t.get("empty"):
        print(f"  no-results marker: {'yes' if empty else 'no'}")
    print(f"  block marker: {'yes ' + repr(block[0]) if block else 'no'}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
