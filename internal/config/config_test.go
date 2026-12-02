// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
)

// sample is the plan's sample config, without its [outbound] client line:
// that key was removed in M19.
const sample = `[server]
listen = "127.0.0.1:8087"   # the container image sets SEEKGO_LISTEN=0.0.0.0:8087
trusted_proxies = []        # only these peers may set X-Forwarded-For
secret = ""                 # HMAC key for the image proxy; random per start if empty

[search]
timeout = "4s"
ranking = "score"           # score | interleave | sequential
order = ["brave", "bing", "duckduckgo", "mojeek"]
cache_ttl = "10m"
cache_entries = 500

[outbound]
rate = "20/m"               # per engine, burst 5

[engines.brave]
enabled = true
weight = 1.0                # images only

[engines.duckduckgo]
weight = 0.5                # largely Bing-sourced, so it counts for half

[imgproxy]
cache_dir = "/var/cache/seekgo"   # runs without a disk cache if this is not writable
`

func noEnv(string) string { return "" }

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// withDefaultPath points DefaultPath at p for the test.
func withDefaultPath(t *testing.T, p string) {
	t.Helper()
	old := DefaultPath
	DefaultPath = p
	t.Cleanup(func() { DefaultPath = old })
}

func TestDefaultsAreValid(t *testing.T) {
	if err := Defaults().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSampleEqualsDefaults(t *testing.T) {
	cfg, err := parse([]byte(sample), Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, Defaults()) {
		t.Errorf("sample config differs from defaults:\n got %+v\nwant %+v", cfg, Defaults())
	}
}

func TestNoFileUsesDefaults(t *testing.T) {
	withDefaultPath(t, filepath.Join(t.TempDir(), "missing.toml"))
	cfg, path, err := Load("", noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if path != "" {
		t.Errorf("path = %q, want none", path)
	}
	if !reflect.DeepEqual(cfg, Defaults()) {
		t.Error("config without a file differs from defaults")
	}
}

func TestLookupOrder(t *testing.T) {
	dir := t.TempDir()
	flagFile := writeFile(t, dir, "flag.toml", "[server]\nlisten = \"127.0.0.1:1001\"\n")
	envFile := writeFile(t, dir, "env.toml", "[server]\nlisten = \"127.0.0.1:1002\"\n")
	defFile := writeFile(t, dir, "default.toml", "[server]\nlisten = \"127.0.0.1:1003\"\n")
	withDefaultPath(t, defFile)

	tests := []struct {
		name, flag, env, wantPath, wantListen string
	}{
		{"flag wins", flagFile, envFile, flagFile, "127.0.0.1:1001"},
		{"env next", "", envFile, envFile, "127.0.0.1:1002"},
		{"default last", "", "", defFile, "127.0.0.1:1003"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, path, err := Load(tt.flag, envMap(map[string]string{EnvConfig: tt.env}))
			if err != nil {
				t.Fatal(err)
			}
			if path != tt.wantPath || cfg.Server.Listen != tt.wantListen {
				t.Errorf("got %s from %s, want %s from %s", cfg.Server.Listen, path, tt.wantListen, tt.wantPath)
			}
		})
	}
}

func TestMissingExplicitFileIsAnError(t *testing.T) {
	withDefaultPath(t, filepath.Join(t.TempDir(), "missing.toml"))
	missing := filepath.Join(t.TempDir(), "nope.toml")
	if _, _, err := Load(missing, noEnv); err == nil || !strings.Contains(err.Error(), "-config") {
		t.Errorf("flag: err = %v, want a -config error", err)
	}
	if _, _, err := Load("", envMap(map[string]string{EnvConfig: missing})); err == nil || !strings.Contains(err.Error(), EnvConfig) {
		t.Errorf("env: err = %v, want a %s error", err, EnvConfig)
	}
}

func TestPartialFileKeepsDefaults(t *testing.T) {
	p := writeFile(t, t.TempDir(), "c.toml", `
[search]
timeout = "2500ms"

[engines.brave]
weight = 2.0
`)
	cfg, _, err := Load(p, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Search.Timeout.Std() != 2500*time.Millisecond {
		t.Errorf("timeout = %s", cfg.Search.Timeout)
	}
	if cfg.Search.Ranking != "score" || cfg.Search.CacheEntries != 500 {
		t.Errorf("other [search] keys lost their defaults: %+v", cfg.Search)
	}
	b := cfg.Engines["brave"]
	if b.Weight != 2.0 || !b.Enabled {
		t.Errorf("brave = %+v, want weight 2 and the other defaults", b)
	}
	if cfg.Engines["duckduckgo"].Weight != 0.5 {
		t.Errorf("duckduckgo lost its default weight")
	}
}

func TestUnknownKeysAreErrors(t *testing.T) {
	for _, body := range []string{
		"[server]\nlisen = \"127.0.0.1:8087\"\n",
		"[serve]\nlisten = \"127.0.0.1:8087\"\n",
		"[engines.brave]\nhttp2 = true\n",
		"top = 1\n",
	} {
		p := writeFile(t, t.TempDir(), "c.toml", body)
		_, _, err := Load(p, noEnv)
		if err == nil || !strings.Contains(err.Error(), "unknown key") {
			t.Errorf("%q: err = %v, want an unknown key error", body, err)
		}
	}
}

func TestUnknownEngineIsAnError(t *testing.T) {
	p := writeFile(t, t.TempDir(), "c.toml", "[engines.google]\nenabled = true\n")
	if _, _, err := Load(p, noEnv); err == nil || !strings.Contains(err.Error(), "unknown engine") {
		t.Errorf("err = %v, want an unknown engine error", err)
	}
}

func TestEnvOverrides(t *testing.T) {
	p := writeFile(t, t.TempDir(), "c.toml", "[server]\nlisten = \"127.0.0.1:1001\"\n")
	cfg, _, err := Load(p, envMap(map[string]string{
		"SEEKGO_LISTEN":             "0.0.0.0:8087",
		"SEEKGO_TRUSTED_PROXIES":    "10.0.0.1, 192.168.0.0/16",
		"SEEKGO_SECRET":             "s3cret-s3cret-s3cret",
		"SEEKGO_LOG_LEVEL":          "debug",
		"SEEKGO_LOG_QUERIES":        "true",
		"SEEKGO_SEARCH_TIMEOUT":     "3s",
		"SEEKGO_IMGPROXY_CACHE_DIR": "/tmp/x",
	}))
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Server
	if s.Listen != "0.0.0.0:8087" || s.Secret != "s3cret-s3cret-s3cret" || s.LogLevel != "debug" || !s.LogQueries {
		t.Errorf("server = %+v", s)
	}
	if !reflect.DeepEqual(s.TrustedProxies, []string{"10.0.0.1", "192.168.0.0/16"}) {
		t.Errorf("trusted_proxies = %q", s.TrustedProxies)
	}
	if cfg.Search.Timeout.Std() != 3*time.Second || cfg.Imgproxy.CacheDir != "/tmp/x" {
		t.Errorf("search/outbound/imgproxy overrides not applied: %+v %+v %+v", cfg.Search, cfg.Outbound, cfg.Imgproxy)
	}
}

func TestEnvOverrideErrors(t *testing.T) {
	withDefaultPath(t, filepath.Join(t.TempDir(), "missing.toml"))
	for k, v := range map[string]string{
		"SEEKGO_LOG_QUERIES":    "maybe",
		"SEEKGO_SEARCH_TIMEOUT": "soon",
		"SEEKGO_LISTEN":         "nope",
	} {
		if _, _, err := Load("", envMap(map[string]string{k: v})); err == nil {
			t.Errorf("%s=%s: no error", k, v)
		}
	}
}

func TestValidateReportsEveryProblem(t *testing.T) {
	c := Defaults()
	c.Server.Listen = "localhost"
	c.Server.TrustedProxies = []string{"not-an-ip"}
	c.Server.LogLevel = "loud"
	c.Search.Timeout = 0
	c.Search.Ranking = "random"
	c.Search.Order = []string{"bing", "bing", "altavista"}
	c.Outbound.Rate = "fast"
	c.Engines["bing"] = EngineConfig{Weight: -1}
	err := c.Validate()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{
		"server.listen", "trusted_proxies", "log_level", "search.timeout", "search.ranking",
		"listed twice", `unknown engine "altavista"`, "outbound.rate", "engines.bing.weight",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %q:\n%v", want, err)
		}
	}
}

// config-1: a weight that is not a finite number is refused. nan and inf
// are numbers a TOML file can hold, and neither is below 0, so both used
// to pass and spoil the ranking.
func TestValidateRefusesAWeightThatIsNotFinite(t *testing.T) {
	for _, w := range []string{"nan", "+nan", "inf", "+inf", "-inf", "-nan"} {
		p := writeFile(t, t.TempDir(), "c.toml", "[engines.mojeek]\nweight = "+w+"\n")
		_, _, err := Load(p, noEnv)
		if err == nil || !strings.Contains(err.Error(), "engines.mojeek.weight") {
			t.Errorf("weight = %s: err = %v, want an engines.mojeek.weight error", w, err)
		}
	}
	for _, w := range []float64{math.NaN(), math.Inf(1)} {
		c := Defaults()
		c.Engines["bing"] = EngineConfig{Enabled: true, Weight: w}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "engines.bing.weight") || !strings.Contains(err.Error(), "finite") {
			t.Errorf("weight %v: err = %v", w, err)
		}
	}
	// Every finite weight from 0 up still passes.
	for _, w := range []float64{0, 1e-300, 0.5, 1, 1e300, math.MaxFloat64} {
		c := Defaults()
		c.Engines["bing"] = EngineConfig{Enabled: true, Weight: w}
		if err := c.Validate(); err != nil {
			t.Errorf("weight %v: %v", w, err)
		}
	}
}

func TestTrustedProxyPrefixes(t *testing.T) {
	c := Defaults()
	c.Server.TrustedProxies = []string{"10.1.2.3", "192.168.1.7/16", "::1", "::ffff:10.0.0.9"}
	got, err := c.TrustedProxyPrefixes()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"10.1.2.3/32", "192.168.0.0/16", "::1/128", "10.0.0.9/32"}
	for i, p := range got {
		if p.String() != want[i] {
			t.Errorf("prefix %d = %s, want %s", i, p, want[i])
		}
	}

	// A prefix written as IPv4 inside IPv6 is the IPv4 prefix: kept as
	// written it would hold none of the addresses the server compares.
	// FuzzTrustedProxies found this.
	for in, want := range map[string]string{
		"::ffff:10.0.0.0/104": "10.0.0.0/8", "::ffff:10.1.2.3/128": "10.1.2.3/32",
		"::ffff:192.168.1.7/112": "192.168.0.0/16", "::ffff:0:0/96": "0.0.0.0/0",
		"fd00::/8": "fd00::/8", "fe80::1%eth0": "fe80::1/128",
	} {
		c.Server.TrustedProxies = []string{in}
		got, err := c.TrustedProxyPrefixes()
		if err != nil || len(got) != 1 || got[0].String() != want {
			t.Errorf("%s: %v, %v; want %s", in, got, err, want)
		}
		if err := c.Validate(); err != nil {
			t.Errorf("%s: %v", in, err)
		}
	}
	for _, in := range []string{"::ffff:0.0.0.0/95", "::ffff:10.0.0.0/8", "::ffff:10.0.0.0/0", "fe80::1%eth0/64", "10.0.0.1/33", "[::1]", "127.0.0.1:80"} {
		c.Server.TrustedProxies = []string{in}
		if got, err := c.TrustedProxyPrefixes(); err == nil {
			t.Errorf("%s: no error, %v", in, got)
		}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "trusted_proxies") {
			t.Errorf("%s: Validate says %v", in, err)
		}
	}
}

func TestParseRate(t *testing.T) {
	n, per, err := ParseRate("20/m")
	if err != nil || n != 20 || per != time.Minute {
		t.Errorf("20/m = %d per %s, %v", n, per, err)
	}
	for _, bad := range []string{"", "0/m", "20", "20/d", "-1/s", "x/m"} {
		if _, _, err := ParseRate(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestEffectiveRoundTripsAndRedacts(t *testing.T) {
	c := Defaults()
	c.Server.Secret = "hunter2"
	out, err := c.Effective()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "hunter2") {
		t.Error("secret printed")
	}
	back, err := parse(out, Defaults())
	if err != nil {
		t.Fatalf("effective config does not parse back: %v\n%s", err, out)
	}
	back.Server.Secret = c.Server.Secret
	if !reflect.DeepEqual(back, c) {
		t.Errorf("round trip differs:\n%s", out)
	}
}

// TestDeployConfigIsValid checks the config that install.sh writes.
func TestDeployConfigIsValid(t *testing.T) {
	cfg, _, err := Load("../../deploy/config.toml", noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, Defaults()) {
		t.Error("deploy/config.toml should only restate defaults")
	}
}

func TestOutboundKeys(t *testing.T) {
	cfg, err := parse([]byte(`[outbound]
user_agent = "Seekgo-test/1"
proxy = "socks5h://user:pw@127.0.0.1:1080"
force_ipv4 = true
`), Defaults())
	if err != nil {
		t.Fatal(err)
	}
	o := cfg.Outbound
	if o.UserAgent != "Seekgo-test/1" || o.Proxy != "socks5h://user:pw@127.0.0.1:1080" || !o.ForceIPv4 || o.Rate != "20/m" {
		t.Errorf("got %+v", o)
	}
	if err := cfg.Validate(); err != nil {
		t.Error(err)
	}
	out, err := cfg.Effective()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), ":pw@") {
		t.Errorf("proxy password printed:\n%s", out)
	}

	cfg, _, err = Load("", func(k string) string {
		return map[string]string{"SEEKGO_OUTBOUND_PROXY": "http://proxy.example:3128"}[k]
	})
	if err != nil || cfg.Outbound.Proxy != "http://proxy.example:3128" {
		t.Errorf("SEEKGO_OUTBOUND_PROXY: %q, %v", cfg.Outbound.Proxy, err)
	}
}

func TestOutboundValidation(t *testing.T) {
	for _, tc := range []struct{ ua, proxy, want string }{
		{"Bad\r\nX-Injected: 1", "", "outbound.user_agent"},
		{"", "ftp://proxy.example", "outbound.proxy"},
		{"", "socks5://", "outbound.proxy"},
	} {
		c := Defaults()
		c.Outbound.UserAgent, c.Outbound.Proxy = tc.ua, tc.proxy
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q %q: %v, want an error naming %s", tc.ua, tc.proxy, err, tc.want)
		}
	}
}

func TestEffectiveRedactsInvalidProxy(t *testing.T) {
	const pw = "Zq7Pass99Xy"
	for _, bad := range []string{
		"http://user:" + pw,
		"user:" + pw + "@host:80",
	} {
		c := Defaults()
		c.Outbound.Proxy = bad
		out, err := c.Effective()
		if err != nil {
			t.Fatalf("%q: Effective: %v", bad, err)
		}
		s := string(out)
		if !strings.Contains(s, `proxy = "<redacted>"`) {
			t.Errorf("%q: Effective output did not redact invalid proxy:\n%s", bad, s)
		}
		for i := 0; i+4 <= len(pw); i++ {
			if sub := pw[i : i+4]; strings.Contains(s, sub) {
				t.Errorf("%q: Effective output holds password fragment %q:\n%s", bad, sub, s)
			}
		}
	}
}

func TestAPISection(t *testing.T) {
	if Defaults().API.Enabled {
		t.Error("the JSON API is on by default")
	}
	cfg, err := parse([]byte("[api]\nenabled = true\n"), Defaults())
	if err != nil || !cfg.API.Enabled {
		t.Errorf("[api] enabled = true: %+v, %v", cfg.API, err)
	}
	cfg, _, err = Load("", func(k string) string { return map[string]string{"SEEKGO_API_ENABLED": "true"}[k] })
	if err != nil || !cfg.API.Enabled {
		t.Errorf("SEEKGO_API_ENABLED: %+v, %v", cfg.API, err)
	}
	if _, _, err := Load("", func(k string) string { return map[string]string{"SEEKGO_API_ENABLED": "maybe"}[k] }); err == nil {
		t.Error("SEEKGO_API_ENABLED=maybe accepted")
	}
}

func TestInfoboxSection(t *testing.T) {
	if got := Defaults().Infobox.WikipediaContact; got != "" {
		t.Errorf("wikipedia_contact is %q by default: the Wikipedia box must be off until it is set", got)
	}
	cfg, err := parse([]byte("[infobox]\nwikipedia_contact = \"admin@example.org\"\n"), Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Infobox.WikipediaContact != "admin@example.org" {
		t.Errorf("got %+v", cfg.Infobox)
	}
	if err := cfg.Validate(); err != nil {
		t.Error(err)
	}
	out, err := cfg.Effective()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "wikipedia_contact = \"admin@example.org\"") {
		t.Errorf("-check-config output lacks the key:\n%s", out)
	}
	// The rest of the file keeps its defaults.
	if !reflect.DeepEqual(cfg.Search, Defaults().Search) {
		t.Errorf("[infobox] changed [search]: %+v", cfg.Search)
	}
	if _, err := parse([]byte("[infobox]\nwikipedia = true\n"), Defaults()); err == nil {
		t.Error("an unknown [infobox] key was accepted")
	}
}

func TestInfoboxValidation(t *testing.T) {
	for _, tc := range []struct{ contact, want string }{
		{"admin@example.org\r\nX-Injected: 1", "control characters"},
		{"a\x00b", "control characters"},
		{strings.Repeat("a", MaxContactLen+1), "longer than"},
	} {
		c := Defaults()
		c.Infobox.WikipediaContact = tc.contact
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "infobox.wikipedia_contact") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: %v, want an error naming infobox.wikipedia_contact and %q", tc.contact, err, tc.want)
		}
	}
	c := Defaults()
	c.Infobox.WikipediaContact = strings.Repeat("é", MaxContactLen)
	if err := c.Validate(); err != nil {
		t.Errorf("a contact of %d characters is refused: %v", MaxContactLen, err)
	}
}

func TestSecretAndKeyLength(t *testing.T) {
	long := "0123456789abcdef"
	for _, tc := range []struct {
		name    string
		mutate  func(*Config)
		wantErr string
	}{
		{"defaults", func(*Config) {}, ""},
		{"secret of 16", func(c *Config) { c.Server.Secret = long }, ""},
		{"secret of 15", func(c *Config) { c.Server.Secret = long[:15] }, "server.secret: shorter than 16"},
		{"key of 16", func(c *Config) { c.API.Key = long }, ""},
		{"key of 15", func(c *Config) { c.API.Key = long[:15] }, "api.key: shorter than 16"},
		{"key with a space", func(c *Config) { c.API.Key = long + " x" }, "api.key: use printable ASCII"},
		{"key with a newline", func(c *Config) { c.API.Key = long + "\n" }, "api.key: use printable ASCII"},
		{"key not ASCII", func(c *Config) { c.API.Key = long + "é" }, "api.key: use printable ASCII"},
	} {
		c := Defaults()
		tc.mutate(c)
		err := c.Validate()
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: error %v, want %q", tc.name, err, tc.wantErr)
		case err != nil && (strings.Contains(err.Error(), long[:15])):
			t.Errorf("%s: the error shows the value: %v", tc.name, err)
		}
	}
}

func TestKeyAndContactOverrides(t *testing.T) {
	cfg, _, err := Load("", envMap(map[string]string{
		"SEEKGO_API_KEY":                   "0123456789abcdef-env",
		"SEEKGO_INFOBOX_WIKIPEDIA_CONTACT": "admin@example.org",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.API.Key != "0123456789abcdef-env" || cfg.Infobox.WikipediaContact != "admin@example.org" {
		t.Errorf("api %+v, infobox %+v", cfg.API, cfg.Infobox)
	}
	p := writeFile(t, t.TempDir(), "c.toml", "[api]\nkey = \"from-the-file-0123456789\"\n[infobox]\nwikipedia_contact = \"file@example.org\"\n")
	cfg, _, err = Load(p, envMap(map[string]string{"SEEKGO_API_KEY": "0123456789abcdef-env"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.API.Key != "0123456789abcdef-env" || cfg.Infobox.WikipediaContact != "file@example.org" {
		t.Errorf("the variable does not win: api %+v, infobox %+v", cfg.API, cfg.Infobox)
	}
	if _, _, err := Load("", envMap(map[string]string{"SEEKGO_API_KEY": "zq9x"})); err == nil || strings.Contains(err.Error(), "zq9x") {
		t.Errorf("a short SEEKGO_API_KEY: %v", err)
	}
	if _, _, err := Load("", envMap(map[string]string{"SEEKGO_SECRET": "zq9y"})); err == nil || strings.Contains(err.Error(), "zq9y") {
		t.Errorf("a short SEEKGO_SECRET: %v", err)
	}
}

func TestEffectiveRedactsKey(t *testing.T) {
	c := Defaults()
	c.API.Key = "the-api-key-0123456789"
	out, err := c.Effective()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "the-api-key") || !strings.Contains(string(out), `key = "<redacted>"`) {
		t.Errorf("key not redacted:\n%s", out)
	}
}

func TestLimits(t *testing.T) {
	d := Defaults().Limits
	if d != (LimitsConfig{Search: "30/m", SearchBurst: 10, Images: "600/m", ImagesBurst: 300, Concurrent: 8}) {
		t.Errorf("defaults %+v", d)
	}
	p := writeFile(t, t.TempDir(), "c.toml", "[limits]\nsearch = \"off\"\nimages = \"0\"\nconcurrent = 0\n")
	cfg, _, err := Load(p, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if !RateOff(cfg.Limits.Search) || !RateOff(cfg.Limits.Images) || cfg.Limits.Concurrent != 0 || cfg.Limits.SearchBurst != 10 {
		t.Errorf("off: %+v", cfg.Limits)
	}
	for _, tc := range []struct {
		mutate func(*LimitsConfig)
		want   string
	}{
		{func(l *LimitsConfig) { l.Search = "30" }, "limits.search"},
		{func(l *LimitsConfig) { l.Images = "fast" }, "limits.images"},
		{func(l *LimitsConfig) { l.SearchBurst = 0 }, "limits.search_burst"},
		{func(l *LimitsConfig) { l.ImagesBurst = -1 }, "limits.images_burst"},
		{func(l *LimitsConfig) { l.Concurrent = -1 }, "limits.concurrent"},
	} {
		c := Defaults()
		tc.mutate(&c.Limits)
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %v, want %q", c.Limits, err, tc.want)
		}
	}
	// A burst does not matter while its rate is off.
	c := Defaults()
	c.Limits.Search, c.Limits.SearchBurst = "off", 0
	if err := c.Validate(); err != nil {
		t.Errorf("burst 0 with the rate off: %v", err)
	}
}

// configKeys lists every key of a config struct as a dotted path, from
// its toml tags. A map of engines has a table for each known engine.
func configKeys(t reflect.Type, prefix string) []string {
	var out []string
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("toml"), ",")
		if name == "" || name == "-" {
			continue
		}
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		switch ft := f.Type; {
		case ft.Kind() == reflect.Struct && ft != reflect.TypeOf(Duration(0)):
			out = append(out, configKeys(ft, path)...)
		case ft.Kind() == reflect.Map:
			for _, e := range KnownEngines {
				out = append(out, configKeys(ft.Elem(), path+"."+e)...)
			}
		default:
			out = append(out, path)
		}
	}
	return out
}

// TestDeployConfigListsEveryKey walks the config struct and fails when a
// key is missing from deploy/config.toml, so the sample shows every
// setting there is.
func TestDeployConfigListsEveryKey(t *testing.T) {
	var v map[string]any
	md, err := toml.DecodeFile("../../deploy/config.toml", &v)
	if err != nil {
		t.Fatal(err)
	}
	keys := configKeys(reflect.TypeOf(Config{}), "")
	if len(keys) < 40 {
		t.Fatalf("only %d keys found: %v", len(keys), keys)
	}
	for _, k := range keys {
		if !md.IsDefined(strings.Split(k, ".")...) {
			t.Errorf("deploy/config.toml lacks %s", k)
		}
	}
	// A key in the file that the struct lacks fails Load, and a value
	// other than the default fails TestDeployConfigIsValid.
}

// search.cache_mb and search.images_max: their defaults, a file's values
// and the values that are refused.
func TestCacheMBAndImagesMax(t *testing.T) {
	d := Defaults()
	if d.Search.CacheMB != 32 || d.Search.ImagesMax != 0 {
		t.Errorf("defaults: cache_mb %d, images_max %d, want 32 and 0", d.Search.CacheMB, d.Search.ImagesMax)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[search]\ncache_mb = 0\nimages_max = 100\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(path, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Search.CacheMB != 0 || cfg.Search.ImagesMax != 100 || cfg.Search.CacheEntries != 500 {
		t.Errorf("from the file: %+v", cfg.Search)
	}
	out, err := cfg.Effective()
	if err != nil || !strings.Contains(string(out), "cache_mb = 0") || !strings.Contains(string(out), "images_max = 100") {
		t.Errorf("the effective config lacks the keys: %v\n%s", err, out)
	}

	for _, tc := range []struct {
		mb, max int
		want    string
	}{
		{-1, 0, "search.cache_mb -1"},
		{MaxCacheMB + 1, 0, "search.cache_mb"},
		{32, -1, "search.images_max -1"},
	} {
		c := Defaults()
		c.Search.CacheMB, c.Search.ImagesMax = tc.mb, tc.max
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("cache_mb %d, images_max %d: error %v, want one about %s", tc.mb, tc.max, err, tc.want)
		}
	}
	c := Defaults()
	c.Search.CacheMB, c.Search.ImagesMax = MaxCacheMB, 1
	if err := c.Validate(); err != nil {
		t.Errorf("the largest cache_mb: %v", err)
	}
}

// M19: [outbound] client and [engines.<name>] client and http3 are gone.
// testdata/config-c9fa4f0.toml is deploy/config.toml as it stood at
// c9fa4f0, before the removal, with eleven such lines. It is refused like
// any unknown key, with a hint that the lines can be deleted, and loads
// once they are.
func TestRemovedClientKeys(t *testing.T) {
	old, err := os.ReadFile("testdata/config-c9fa4f0.toml")
	if err != nil {
		t.Fatal(err)
	}
	removed := []string{"outbound.client"}
	for _, e := range KnownEngines {
		removed = append(removed, "engines."+e+".client", "engines."+e+".http3")
	}
	_, _, err = Load(writeFile(t, t.TempDir(), "c.toml", string(old)), noEnv)
	if err == nil {
		t.Fatal("the old default config loads")
	}
	for _, want := range append([]string{"unknown key(s): ", removedHint}, removed...) {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}

	// Deleting the lines, as the hint says, is all it takes.
	var kept []string
	n := 0
	for _, line := range strings.SplitAfter(string(old), "\n") {
		if strings.HasPrefix(line, "client = ") || strings.HasPrefix(line, "http3 = ") {
			n++
			continue
		}
		kept = append(kept, line)
	}
	if n != len(removed) {
		t.Fatalf("deleted %d lines, want %d", n, len(removed))
	}
	cfg, _, err := Load(writeFile(t, t.TempDir(), "c.toml", strings.Join(kept, "")), noEnv)
	if err != nil {
		t.Fatalf("without the lines: %v", err)
	}
	if !reflect.DeepEqual(cfg, Defaults()) {
		t.Error("without the lines, the old default config differs from the defaults")
	}

	// Each key alone gets the hint; another unknown key does not.
	for _, body := range []string{
		"[outbound]\nclient = \"plain\"\n",
		"[outbound]\nclient = \"full\"\n",
		"[engines.brave]\nclient = \"full\"\n",
		"[engines.brave]\nhttp3 = true\n",
		"[engines.mojeek]\nhttp3 = false\n",
	} {
		_, _, err := Load(writeFile(t, t.TempDir(), "c.toml", body), noEnv)
		if err == nil || !strings.Contains(err.Error(), "unknown key(s)") || !strings.Contains(err.Error(), removedHint) {
			t.Errorf("%q: err = %v, want an unknown key error with the hint", body, err)
		}
	}
	for _, body := range []string{
		"[outbound]\nclients = \"plain\"\n",
		"[server]\nclient = \"plain\"\n",
		"[engines.brave]\nhttp2 = true\n",
	} {
		_, _, err := Load(writeFile(t, t.TempDir(), "c.toml", body), noEnv)
		if err == nil || !strings.Contains(err.Error(), "unknown key(s)") || strings.Contains(err.Error(), removedHint) {
			t.Errorf("%q: err = %v, want an unknown key error without the hint", body, err)
		}
	}
}

// The new default config loads, and SEEKGO_OUTBOUND_CLIENT, which set
// [outbound] client, now changes nothing.
func TestOutboundClientVariableIsIgnored(t *testing.T) {
	withDefaultPath(t, filepath.Join(t.TempDir(), "missing.toml"))
	for _, v := range []string{"plain", "full", "curl"} {
		cfg, _, err := Load("", envMap(map[string]string{"SEEKGO_OUTBOUND_CLIENT": v}))
		if err != nil || !reflect.DeepEqual(cfg, Defaults()) {
			t.Errorf("SEEKGO_OUTBOUND_CLIENT=%s: %v, config differs from defaults: %v", v, cfg, err)
		}
		cfg, _, err = Load("../../deploy/config.toml", envMap(map[string]string{"SEEKGO_OUTBOUND_CLIENT": v}))
		if err != nil || !reflect.DeepEqual(cfg, Defaults()) {
			t.Errorf("deploy/config.toml with SEEKGO_OUTBOUND_CLIENT=%s: %v", v, err)
		}
	}
	for _, o := range EnvOverrides {
		if o.Name == "SEEKGO_OUTBOUND_CLIENT" || strings.Contains(o.Key, "client") {
			t.Errorf("override %s for %s is still listed", o.Name, o.Key)
		}
	}
}
