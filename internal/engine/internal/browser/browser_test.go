// SPDX-License-Identifier: AGPL-3.0-or-later

package browser

import "testing"

func TestAcceptLanguage(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"", ""}:     "en-US,en;q=0.5",
		{"en", "GB"}: "en-GB,en;q=0.5",
		{"DE", "de"}: "de-DE,de;q=0.5",
		{"fr", ""}:   "fr,en;q=0.5",
	} {
		if got := AcceptLanguage(in[0], in[1]); got != want {
			t.Errorf("%v: %q, want %q", in, got, want)
		}
	}
	if got := Query("q", "a b&c", "b", "", "kl", "wt-wt"); got != "q=a+b%26c&b=&kl=wt-wt" {
		t.Errorf("query: %q", got)
	}
}

// Clean gives a text as one line: every run of white space is one space,
// the non-breaking space, the tab and the line break included, and none is
// left at either end.
func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"":                                 "",
		"  ":                               "",
		"one":                              "one",
		"  two   words ":                   "two words",
		"a\u00a0b":                         "a b",
		"\u00a0 a \t\n b\r\n\u00a0c\u2003": "a b c",
		"line\nbreak":                      "line break",
		"no-break\u2011hyphen stays":       "no-break\u2011hyphen stays",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAbsURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"/relative/path", ""},
		{"//example.com/a.jpg", ""},
		{"ftp://example.com/a.jpg", ""},
		{"javascript:alert(1)", ""},
		{"data:image/png;base64,AAAA", ""},
		{"http://", ""},
		{"https://", ""},
		{"https://example.com/%zz", ""},
		{"http://example.com/a.jpg", "http://example.com/a.jpg"},
		{"  https://example.com/p?q=1#frag  ", "https://example.com/p?q=1#frag"},
		{"HTTP://Example.COM/a.jpg", "HTTP://Example.COM/a.jpg"},
		{"https://example.com/a b.jpg", "https://example.com/a b.jpg"},
		{"http://[::1]:80/a.png", "http://[::1]:80/a.png"},
	}
	for _, tc := range cases {
		if got := AbsURL(tc.in); got != tc.want {
			t.Errorf("AbsURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
