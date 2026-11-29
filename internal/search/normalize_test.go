// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"strings"
	"testing"
)

func TestDedupeKey(t *testing.T) {
	same := [][]string{
		{
			"https://www.Example.org/Rust/",
			"http://example.org/Rust",
			"HTTPS://EXAMPLE.ORG:443/Rust#intro",
			"http://www.example.org:80/Rust/?utm_source=x&utm_Medium=y",
			"https://example.org./Rust?fbclid=abc",
			"https://example.org/Rust?gclid=1&",
		},
		{"https://example.org/?b=2&a=1", "https://example.org?a=1&b=2&utm_campaign=z"},
		{"https://example.org/caf%C3%A9", "https://example.org/café"},
		{"https://[2001:DB8::1]:443/x", "http://[2001:db8::1]/x/"},
	}
	for _, group := range same {
		want, ok := DedupeKey(group[0])
		if !ok {
			t.Fatalf("DedupeKey(%q) not ok", group[0])
		}
		for _, u := range group[1:] {
			if got, ok := DedupeKey(u); !ok || got != want {
				t.Errorf("DedupeKey(%q) = %q, want %q (as %q)", u, got, want, group[0])
			}
		}
	}
	if k, _ := DedupeKey("https://www.example.org/a/?q=1#x"); k != "example.org/a?q=1" {
		t.Errorf("key %q", k)
	}
	different := [][2]string{
		{"https://example.org/Rust", "https://example.org/rust"},
		{"https://example.org/a", "https://example.org/a?page=2"},
		{"https://example.org:8443/a", "https://example.org/a"},
		{"https://sub.example.org/a", "https://example.org/a"},
		{"https://example.org/a?q=1", "https://example.org/a?q=2"},
	}
	for _, d := range different {
		a, _ := DedupeKey(d[0])
		b, _ := DedupeKey(d[1])
		if a == b {
			t.Errorf("%q and %q share the key %q", d[0], d[1], a)
		}
	}
	for _, bad := range []string{"", "javascript:alert(1)", "ftp://example.org/", "/relative/path", "https://", "mailto:a@example.org", "http://%zz"} {
		if k, ok := DedupeKey(bad); ok {
			t.Errorf("DedupeKey(%q) = %q, ok", bad, k)
		}
	}
}

func TestStripTracking(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.org/a?utm_source=x&q=rust%20lang&fbclid=1#top": "https://example.org/a?q=rust%20lang#top",
		"https://example.org/a?b=2&gclid=x&a=1":                         "https://example.org/a?b=2&a=1",
		"https://example.org/a?utm_source=x":                            "https://example.org/a",
		"https://example.org/a?utm_source=x#f":                          "https://example.org/a#f",
		"https://Example.org/A/?q=1&&x=%41":                             "https://Example.org/A/?q=1&&x=%41",
		"https://example.org/a#utm_source=x":                            "https://example.org/a#utm_source=x",
		"not a url %zz":                                                 "not a url %zz",
	} {
		if got := StripTracking(in); got != want {
			t.Errorf("StripTracking(%q)\n got  %q\n want %q", in, got, want)
		}
	}
}

func FuzzDedupeKey(f *testing.F) {
	for _, s := range []string{
		"https://www.example.org/a/?utm_source=x&b=2&a=1#f",
		"http://[2001:db8::1]:80/x",
		"https://example.org:8443",
		"https://user:pw@example.org/%2F?%75tm_x=1",
		"javascript:alert(1)",
		"https://example.org/a?&&&",
		"http://ex ample.org/",
		"",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		key, ok := DedupeKey(raw)
		if !ok {
			return
		}
		if key == "" || strings.Contains(key, "#") && !strings.Contains(raw, "%23") {
			t.Errorf("DedupeKey(%q) = %q", raw, key)
		}
		// The link shown keeps the same key, and stripping is done once.
		s := StripTracking(raw)
		if k2, ok2 := DedupeKey(s); !ok2 || k2 != key {
			t.Errorf("DedupeKey(StripTracking(%q)) = %q, %v; want %q", raw, k2, ok2, key)
		}
		if s2 := StripTracking(s); s2 != s {
			t.Errorf("StripTracking is not stable: %q then %q", s, s2)
		}
	})
}
