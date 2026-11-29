// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import (
	"strings"
	"testing"
	"time"
)

func TestHealthKeys(t *testing.T) {
	cfg, err := parse([]byte(`[health.captcha]
first = "1h"

[health]
timeout = { after = 5, first = "10s", cap = "2m" }
`), Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	want := Defaults().Health
	want.Captcha.First = Duration(time.Hour)
	want.Timeout = HealthRule{After: 5, First: Duration(10 * time.Second), Cap: Duration(2 * time.Minute)}
	if cfg.Health != want {
		t.Errorf("got %+v\nwant %+v", cfg.Health, want)
	}
}

func TestHealthUnknownKey(t *testing.T) {
	_, err := parse([]byte("[health.captcha]\nwait = \"1h\"\n"), Defaults())
	if err == nil || !strings.Contains(err.Error(), "health.captcha.wait") {
		t.Errorf("err %v", err)
	}
}

func TestHealthValidation(t *testing.T) {
	cfg := Defaults()
	cfg.Health.Blocked.After = 0
	cfg.Health.Parse.First = 0
	cfg.Health.RateLimited.Cap = Duration(time.Minute) // below first
	cfg.Health.Captcha.Cap = Duration(MaxSuspension + time.Hour)
	err := cfg.Validate()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"health.blocked.after", "health.parse.first", "health.rate_limited.cap", "health.captcha.cap"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
}

func TestSaveFailedPagesKey(t *testing.T) {
	if Defaults().Search.SaveFailedPages {
		t.Error("save_failed_pages is on by default")
	}
	cfg, err := parse([]byte("[search]\nsave_failed_pages = true\n"), Defaults())
	if err != nil || !cfg.Search.SaveFailedPages {
		t.Errorf("%v %+v", err, cfg.Search)
	}
}
