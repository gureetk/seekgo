// SPDX-License-Identifier: AGPL-3.0-or-later

// Package browser has what the engines share: the browser-like headers of
// their requests and the tidying of a result's text (this file), and
// finding the script that holds a page's data (script.go).
package browser

import (
	"net/http"
	"net/url"
	"strings"
)

// FirefoxAccept is Firefox's Accept header for a page navigation.
const FirefoxAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

// FirefoxNavigation returns the headers Firefox sends when the user opens a
// page by typing its address, for the plain client mode. The client adds
// the User-Agent, and Go adds Accept-Encoding.
func FirefoxNavigation(acceptLanguage string) http.Header {
	return http.Header{
		"Accept":                    {FirefoxAccept},
		"Accept-Language":           {acceptLanguage},
		"Upgrade-Insecure-Requests": {"1"},
		"Sec-Fetch-Dest":            {"document"},
		"Sec-Fetch-Mode":            {"navigate"},
		"Sec-Fetch-Site":            {"none"},
		"Sec-Fetch-User":            {"?1"},
	}
}

// Lang returns the language, lowercased, or "en" when empty.
func Lang(lang string) string {
	if lang == "" {
		return "en"
	}
	return strings.ToLower(lang)
}

// AcceptLanguage builds an Accept-Language value in Firefox's style:
// "en-US,en;q=0.5" for English with no region, "de-DE,de;q=0.5" for
// German in Germany, "de,en;q=0.5" for German with no region.
func AcceptLanguage(lang, region string) string {
	lang = Lang(lang)
	region = strings.ToUpper(region)
	if region == "" && lang == "en" {
		region = "US"
	}
	if region == "" {
		return lang + ",en;q=0.5"
	}
	return lang + "-" + region + "," + lang + ";q=0.5"
}

// Query builds a query string with its parameters in the given order, as
// browsers send them (url.Values would sort them). Pairs are key, value.
func Query(pairs ...string) string {
	var b strings.Builder
	for i := 0; i+1 < len(pairs); i += 2 {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(url.QueryEscape(pairs[i]))
		b.WriteByte('=')
		b.WriteString(url.QueryEscape(pairs[i+1]))
	}
	return b.String()
}

// Clean collapses runs of white space, non-breaking spaces included, into
// single spaces, and drops them at both ends: a result's title or snippet
// as one line.
func Clean(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// AbsURL returns s, trimmed, if it is an absolute http or https address,
// else "".
func AbsURL(s string) string {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return s
}
