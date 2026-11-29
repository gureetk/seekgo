// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gureetk/seekgo/web"
)

func TestLoadAndT(t *testing.T) {
	fsys := fstest.MapFS{"locales/xx.toml": {Data: []byte(`
top = "Top"
[home]
placeholder = "Search the web..."
[results]
title = "%s · Seekgo"
`)}}
	c, err := Load(fsys, "xx")
	if err != nil {
		t.Fatal(err)
	}
	if c.Lang() != "xx" {
		t.Errorf("Lang = %q", c.Lang())
	}
	for key, want := range map[string]string{
		"top":              "Top",
		"home.placeholder": "Search the web...",
	} {
		if got, err := c.T(key); err != nil || got != want {
			t.Errorf("T(%q) = %q, %v; want %q", key, got, err, want)
		}
	}
	if got, _ := c.T("results.title", "go embed"); got != "go embed · Seekgo" {
		t.Errorf("T with args = %q", got)
	}
	if _, err := c.T("missing"); err == nil {
		t.Error("missing key: no error")
	}
	if got := strings.Join(c.Keys(), ","); got != "home.placeholder,results.title,top" {
		t.Errorf("Keys = %s", got)
	}
}

func TestLoadRejectsNonStrings(t *testing.T) {
	fsys := fstest.MapFS{"locales/xx.toml": {Data: []byte("[home]\ncount = 3\n")}}
	if _, err := Load(fsys, "xx"); err == nil || !strings.Contains(err.Error(), "home.count") {
		t.Errorf("err = %v, want one naming home.count", err)
	}
}

func TestLoadMissingLanguage(t *testing.T) {
	if _, err := Load(fstest.MapFS{}, "xx"); err == nil {
		t.Error("no error for a missing file")
	}
}

func TestEmbeddedEnglish(t *testing.T) {
	c, err := Load(web.FS, "en")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Keys()) == 0 {
		t.Fatal("English catalog is empty")
	}
}
