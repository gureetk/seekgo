// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"net/url"
	"slices"
	"strings"
)

// DedupeKey returns the key two results share when they are the same
// page: the URL with a lower-case host without www., http and https
// treated as the same, no default port, no fragment, no trailing slash,
// and no tracking parameters (utm_*, fbclid, gclid). The other query
// parameters are sorted. The key is not a URL to show; see StripTracking.
//
// ok is false for anything but an absolute http or https URL with a host.
func DedupeKey(raw string) (key string, ok bool) {
	page, query, ok := dedupeParts(raw)
	return page + query, ok
}

// foldedKey is DedupeKey with the path in lower case. The query keeps its
// case: watch?v=AbC and watch?v=aBc are two videos.
func foldedKey(raw string) (key string, ok bool) {
	page, query, ok := dedupeParts(raw)
	return strings.ToLower(page) + query, ok
}

// dedupeParts is DedupeKey in two parts: the host and path, and the query
// with its "?", or "".
func dedupeParts(raw string) (page, query string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", false
	}
	if s := strings.ToLower(u.Scheme); s != "http" && s != "https" {
		return "", "", false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return "", "", false
	}
	host = strings.TrimPrefix(host, "www.")
	if strings.Contains(host, ":") {
		host = "[" + host + "]" // IPv6
	}
	if p := u.Port(); p != "" && p != "80" && p != "443" {
		host += ":" + p
	}
	path := strings.TrimRight(u.Path, "/")
	params, _ := filterParams(u.RawQuery, false)
	slices.Sort(params)
	if len(params) > 0 {
		query = "?" + strings.Join(params, "&")
	}
	return host + path, query, true
}

// StripTracking returns raw without its tracking parameters (utm_*,
// fbclid, gclid). Everything else stays as it was, the order of the
// other parameters and the fragment included. A URL that does not parse
// is returned unchanged.
func StripTracking(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.RawQuery == "" {
		return raw
	}
	kept, removed := filterParams(u.RawQuery, true)
	if !removed {
		return raw
	}
	// Rebuild from the original text, so nothing else is re-escaped. The
	// query starts at the first "?" and ends at the first "#" after it.
	before, after, _ := strings.Cut(raw, "?")
	_, frag, hasFrag := strings.Cut(after, "#")
	out := before
	if len(kept) > 0 {
		out += "?" + strings.Join(kept, "&")
	}
	if hasFrag {
		out += "#" + frag
	}
	return out
}

// filterParams splits a raw query into its name=value parts, in order,
// without the tracking ones, and reports whether it removed any. Empty
// parts are kept only when keepEmpty is set.
func filterParams(rawQuery string, keepEmpty bool) (kept []string, removed bool) {
	if rawQuery == "" {
		return nil, false
	}
	for _, p := range strings.Split(rawQuery, "&") {
		if p == "" {
			if keepEmpty {
				kept = append(kept, p)
			}
			continue
		}
		name, _, _ := strings.Cut(p, "=")
		if n, err := url.QueryUnescape(name); err == nil {
			name = n
		}
		if isTracking(name) {
			removed = true
			continue
		}
		kept = append(kept, p)
	}
	return kept, removed
}

// isTracking reports a tracking parameter name.
func isTracking(name string) bool {
	n := strings.ToLower(name)
	return strings.HasPrefix(n, "utm_") || n == "fbclid" || n == "gclid"
}
