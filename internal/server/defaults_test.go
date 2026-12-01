// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"testing"

	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/health"
	"github.com/gureetk/seekgo/internal/imgproxy"
	"github.com/gureetk/seekgo/internal/netx"
)

// Two values are written out in two packages that do not import each
// other. This package imports both sides, so these tests are what ties
// each pair together.

// health-1: the health rules of a config without a [health] table are the
// health layer's own defaults.
func TestHealthDefaultsAreWrittenTheSameTwice(t *testing.T) {
	if got, want := healthRules(config.Defaults().Health), health.DefaultRules(); got != want {
		t.Errorf("the config's default [health] rules are\n%+v\nand health.DefaultRules is\n%+v", got, want)
	}
}

// imgproxy-3: the image proxy fetches with the User-Agent of the engines'
// plain client. A comment in each package says to bump both.
func TestUserAgentIsWrittenTheSameTwice(t *testing.T) {
	if netx.DefaultUserAgent != imgproxy.DefaultUserAgent {
		t.Errorf("netx.DefaultUserAgent is %q and imgproxy.DefaultUserAgent is %q", netx.DefaultUserAgent, imgproxy.DefaultUserAgent)
	}
}
