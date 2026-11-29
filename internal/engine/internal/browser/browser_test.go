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
	if got := ChromeAcceptLanguage("en", "GB"); got != "en-GB,en;q=0.9" {
		t.Errorf("chrome: %q", got)
	}
	if got := Query("q", "a b&c", "b", "", "kl", "wt-wt"); got != "q=a+b%26c&b=&kl=wt-wt" {
		t.Errorf("query: %q", got)
	}
}
