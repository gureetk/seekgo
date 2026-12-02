// SPDX-License-Identifier: AGPL-3.0-or-later

// Package config loads Seekgo's TOML config: lookup order, built-in
// defaults, unknown-key errors, environment overrides and validation.
//
// Each section of the file has its own struct, so a later milestone adds a
// section by adding a struct and a field to Config without touching the rest.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/gureetk/seekgo/internal/netx"
)

// DefaultPath is the last place Load looks for a config file. It is a
// variable so tests can point it elsewhere.
var DefaultPath = "/etc/seekgo/config.toml"

// EnvConfig names the environment variable that holds a config file path.
const EnvConfig = "SEEKGO_CONFIG"

// KnownEngines lists the engine names a config may refer to. Engine
// milestones add theirs here.
var KnownEngines = []string{"bing", "brave", "duckduckgo", "mojeek", "startpage"}

// Config is the effective configuration.
type Config struct {
	Server   ServerConfig            `toml:"server"`
	Search   SearchConfig            `toml:"search"`
	Outbound OutboundConfig          `toml:"outbound"`
	Engines  map[string]EngineConfig `toml:"engines"`
	Imgproxy ImgproxyConfig          `toml:"imgproxy"`
	API      APIConfig               `toml:"api"`
	Health   HealthConfig            `toml:"health"`
	Infobox  InfoboxConfig           `toml:"infobox"`
	Limits   LimitsConfig            `toml:"limits"`
}

// ServerConfig is the [server] section.
type ServerConfig struct {
	Listen         string   `toml:"listen"`
	TrustedProxies []string `toml:"trusted_proxies"`
	Secret         string   `toml:"secret"`
	LogLevel       string   `toml:"log_level"`
	LogQueries     bool     `toml:"log_queries"`
}

// MaxCacheMB is the largest search.cache_mb: 64 GB, far above any use and
// below where the count of bytes would overflow.
const MaxCacheMB = 1 << 16

// SearchConfig is the [search] section.
type SearchConfig struct {
	Timeout      Duration `toml:"timeout"`
	Ranking      string   `toml:"ranking"`
	Order        []string `toml:"order"`
	CacheTTL     Duration `toml:"cache_ttl"`
	CacheEntries int      `toml:"cache_entries"`
	// CacheMB bounds the memory of the kept searches, in megabytes, on
	// top of CacheEntries: a page of image results is some 15 times a
	// page of web results. 0 means no bound by size.
	CacheMB int `toml:"cache_mb"`
	// ImagesMax is the most pictures one images page shows. 0 means no
	// limit.
	ImagesMax int `toml:"images_max"`
	// SaveFailedPages keeps a copy of each page an engine's parser did
	// not understand in <imgproxy.cache_dir>/debug, newest 5 for each
	// engine. The pages hold search text.
	SaveFailedPages bool `toml:"save_failed_pages"`
}

// OutboundConfig is the [outbound] section: how Seekgo reaches the
// engines.
type OutboundConfig struct {
	Rate string `toml:"rate"`
	// UserAgent is the User-Agent of the requests to the engines, also
	// sent by the image proxy. Empty means the built-in current Firefox on
	// Linux.
	UserAgent string `toml:"user_agent"`
	// Proxy is an optional http://, https://, socks5:// or socks5h://
	// URL for every engine request. Empty means a direct connection.
	Proxy string `toml:"proxy"`
	// ForceIPv4 makes engine requests use IPv4 only.
	ForceIPv4 bool `toml:"force_ipv4"`
}

// MaxContactLen is the longest [infobox] wikipedia_contact, in characters.
const MaxContactLen = 200

// InfoboxConfig is the [infobox] section. The calculator and the unit
// converter need no setting.
type InfoboxConfig struct {
	// WikipediaContact is how Wikimedia can reach the owner of this
	// server, such as an e-mail address or a URL. Wikimedia asks every API
	// client for it, and it goes into the User-Agent of the requests to
	// Wikipedia: Seekgo/<version> (<contact>). While it is empty the
	// Wikipedia box is off and nothing is sent to Wikipedia.
	WikipediaContact string `toml:"wikipedia_contact"`
}

// EngineConfig is one [engines.<name>] section, with defaults applied.
type EngineConfig struct {
	Enabled bool    `toml:"enabled"`
	Weight  float64 `toml:"weight"`
}

// ImgproxyConfig is the [imgproxy] section.
type ImgproxyConfig struct {
	CacheDir string `toml:"cache_dir"`
}

// APIConfig is the [api] section.
type APIConfig struct {
	// Enabled turns on format=json on /search. Off, it answers 403, as
	// SearXNG does until its JSON format is enabled.
	Enabled bool `toml:"enabled"`
	// Key, when set, must come with every format=json request: as
	// Authorization: Bearer <key>, as X-API-Key: <key>, or as an api_key
	// field in a POST body, never in the URL. Empty means no key.
	Key string `toml:"key"`
}

// MinSecretLen is the shortest server.secret and api.key, in characters.
const MinSecretLen = 16

// LimitsConfig is the [limits] section: how much one visitor may ask. A
// visitor is an address: the TCP peer, or the client a trusted proxy
// names. "off" switches a rate off, and 0 the concurrency cap.
type LimitsConfig struct {
	// Search is the token bucket for /search of each address, such as
	// "30/m", and SearchBurst how many it holds.
	Search      string `toml:"search"`
	SearchBurst int    `toml:"search_burst"`
	// Images is the bucket for /img of each address. One first page of
	// pictures can hold about 230.
	Images      string `toml:"images"`
	ImagesBurst int    `toml:"images_burst"`
	// Concurrent is how many searches may ask engines at the same time.
	// A search answered from the cache does not count.
	Concurrent int `toml:"concurrent"`
}

// RateOff reports whether a [limits] rate switches its limit off.
func RateOff(s string) bool { return s == "off" || s == "0" }

// HealthConfig is the [health] section: when each kind of failure
// suspends an engine, and for how long. Each is a table such as
// [health.captcha] with after, first and cap.
type HealthConfig struct {
	Captcha     HealthRule `toml:"captcha"`
	Blocked     HealthRule `toml:"blocked"`
	RateLimited HealthRule `toml:"rate_limited"`
	// Timeout covers timeouts, 5xx and other non-4xx HTTP statuses, and
	// connection errors.
	Timeout HealthRule `toml:"timeout"`
	// Parse covers pages not understood, and 4xx statuses other than
	// 403 and 429.
	Parse HealthRule `toml:"parse"`
}

// HealthRule is one row of the plan's health table.
type HealthRule struct {
	// After is how many failures of this kind in a row suspend the
	// engine.
	After int `toml:"after"`
	// First is the first suspension; each further one with no success
	// between doubles, up to Cap.
	First Duration `toml:"first"`
	Cap   Duration `toml:"cap"`
}

// rules lists the [health] tables by name, for validation.
func (h *HealthConfig) rules() []struct {
	name string
	rule HealthRule
} {
	return []struct {
		name string
		rule HealthRule
	}{
		{"captcha", h.Captcha}, {"blocked", h.Blocked}, {"rate_limited", h.RateLimited},
		{"timeout", h.Timeout}, {"parse", h.Parse},
	}
}

// MaxSuspension bounds a [health] cap.
const MaxSuspension = 30 * 24 * time.Hour

// engineFile is an [engines.<name>] section as written in the file. Nil
// fields were not set and keep the engine's default.
type engineFile struct {
	Enabled *bool    `toml:"enabled"`
	Weight  *float64 `toml:"weight"`
}

// fileConfig mirrors Config for decoding. Sections other than engines are
// decoded over the defaults directly.
type fileConfig struct {
	Server   ServerConfig          `toml:"server"`
	Search   SearchConfig          `toml:"search"`
	Outbound OutboundConfig        `toml:"outbound"`
	Engines  map[string]engineFile `toml:"engines"`
	Imgproxy ImgproxyConfig        `toml:"imgproxy"`
	API      APIConfig             `toml:"api"`
	Health   HealthConfig          `toml:"health"`
	Infobox  InfoboxConfig         `toml:"infobox"`
	Limits   LimitsConfig          `toml:"limits"`
}

// Defaults returns the built-in configuration, which matches the plan's
// sample config.
func Defaults() *Config {
	return &Config{
		Server: ServerConfig{
			Listen:         "127.0.0.1:8087",
			TrustedProxies: []string{},
			LogLevel:       "info",
		},
		Search: SearchConfig{
			Timeout:      Duration(4 * time.Second),
			Ranking:      "score",
			Order:        []string{"brave", "bing", "duckduckgo", "mojeek"},
			CacheTTL:     Duration(10 * time.Minute),
			CacheEntries: 500,
			CacheMB:      32,
		},
		Outbound: OutboundConfig{
			Rate: "20/m",
		},
		Engines: map[string]EngineConfig{
			"bing": {Enabled: true, Weight: 1.0},
			// Brave is for image search only (M10).
			// Brave web is not in this version: its result links are
			// encrypted per request.
			"brave":      {Enabled: true, Weight: 1.0},
			"duckduckgo": {Enabled: true, Weight: 0.5},
			"mojeek":     {Enabled: true, Weight: 1.0},
			// Startpage (M15) is off by default: it challenges automated
			// clients, and its terms may not allow them.
			"startpage": {Enabled: false, Weight: 1.0},
		},
		Imgproxy: ImgproxyConfig{
			CacheDir: "/var/cache/seekgo",
		},
		Limits: LimitsConfig{
			Search:      "30/m",
			SearchBurst: 10,
			Images:      "600/m",
			ImagesBurst: 300,
			Concurrent:  8,
		},
		Health: HealthConfig{
			Captcha:     HealthRule{After: 1, First: Duration(30 * time.Minute), Cap: Duration(24 * time.Hour)},
			Blocked:     HealthRule{After: 1, First: Duration(5 * time.Minute), Cap: Duration(6 * time.Hour)},
			RateLimited: HealthRule{After: 1, First: Duration(5 * time.Minute), Cap: Duration(time.Hour)},
			Timeout:     HealthRule{After: 3, First: Duration(30 * time.Second), Cap: Duration(5 * time.Minute)},
			Parse:       HealthRule{After: 3, First: Duration(10 * time.Minute), Cap: Duration(time.Hour)},
		},
	}
}

// Load finds, reads and validates the config. The file is looked for in
// this order: flagPath, then $SEEKGO_CONFIG, then DefaultPath. A path given
// by the flag or the variable must exist; a missing DefaultPath means the
// built-in defaults are used. Environment overrides are applied last.
//
// It returns the config and the path of the file used, or "" when no file
// was read. getenv is os.Getenv outside tests.
func Load(flagPath string, getenv func(string) string) (*Config, string, error) {
	path, err := findFile(flagPath, getenv)
	if err != nil {
		return nil, "", err
	}
	cfg := Defaults()
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, "", fmt.Errorf("config: %w", err)
		}
		if cfg, err = parse(data, cfg); err != nil {
			return nil, "", fmt.Errorf("config %s: %w", path, err)
		}
	}
	if err := applyEnv(cfg, getenv); err != nil {
		return nil, "", err
	}
	if err := cfg.Validate(); err != nil {
		if path != "" {
			return nil, "", fmt.Errorf("config %s: %w", path, err)
		}
		return nil, "", fmt.Errorf("config: %w", err)
	}
	return cfg, path, nil
}

func findFile(flagPath string, getenv func(string) string) (string, error) {
	for _, c := range []struct{ path, from string }{
		{flagPath, "-config"},
		{getenv(EnvConfig), EnvConfig},
	} {
		if c.path == "" {
			continue
		}
		if _, err := os.Stat(c.path); err != nil {
			return "", fmt.Errorf("config file from %s: %w", c.from, err)
		}
		return c.path, nil
	}
	_, err := os.Stat(DefaultPath)
	switch {
	case err == nil:
		return DefaultPath, nil
	case errors.Is(err, fs.ErrNotExist):
		return "", nil
	default:
		return "", fmt.Errorf("config: %w", err)
	}
}

// parse decodes a TOML document over base. Keys Seekgo does not know are
// an error, and so are the removed ones, with a hint that their lines can
// go.
func parse(data []byte, base *Config) (*Config, error) {
	fc := fileConfig{
		Server:   base.Server,
		Search:   base.Search,
		Outbound: base.Outbound,
		Imgproxy: base.Imgproxy,
		API:      base.API,
		Health:   base.Health,
		Infobox:  base.Infobox,
		Limits:   base.Limits,
	}
	md, err := toml.Decode(string(data), &fc)
	if err != nil {
		return nil, err
	}
	if undec := md.Undecoded(); len(undec) > 0 {
		keys := make([]string, len(undec))
		removed := false
		for i, k := range undec {
			keys[i] = k.String()
			removed = removed || removedKey(k)
		}
		err := fmt.Errorf("unknown key(s): %s", strings.Join(keys, ", "))
		if removed {
			err = fmt.Errorf("%w (%s)", err, removedHint)
		}
		return nil, err
	}

	cfg := &Config{
		Server:   fc.Server,
		Search:   fc.Search,
		Outbound: fc.Outbound,
		Imgproxy: fc.Imgproxy,
		API:      fc.API,
		Health:   fc.Health,
		Infobox:  fc.Infobox,
		Limits:   fc.Limits,
		Engines:  make(map[string]EngineConfig, len(base.Engines)),
	}
	for name, e := range base.Engines {
		cfg.Engines[name] = e
	}
	for name, f := range fc.Engines {
		if !slices.Contains(KnownEngines, name) {
			return nil, fmt.Errorf("unknown engine %q in [engines.%s] (known: %s)",
				name, name, strings.Join(KnownEngines, ", "))
		}
		e := cfg.Engines[name]
		if f.Enabled != nil {
			e.Enabled = *f.Enabled
		}
		if f.Weight != nil {
			e.Weight = *f.Weight
		}
		cfg.Engines[name] = e
	}
	return cfg, nil
}

// removedHint follows the unknown keys when one of them is a removed key.
const removedHint = "the client and http3 settings were removed: every engine uses the one built-in client now, so their lines can be deleted"

// removedKey reports whether k is a key that earlier versions took and
// this one does not: [outbound] client and [engines.<name>] client and
// http3. They chose the Chrome-imitating client and HTTP/3 for it, which
// no engine used, so the client left the repo with them (M19). A config
// that still holds one is refused like any unknown key.
func removedKey(k toml.Key) bool {
	switch {
	case len(k) == 2 && k[0] == "outbound":
		return k[1] == "client"
	case len(k) == 3 && k[0] == "engines":
		return k[2] == "client" || k[2] == "http3"
	}
	return false
}

// EnvOverride is one environment variable that overrides a config key.
type EnvOverride struct {
	Name  string // e.g. SEEKGO_LISTEN
	Key   string // e.g. server.listen
	apply func(*Config, string) error
}

// EnvOverrides lists every supported environment override, in the order
// they are applied.
var EnvOverrides = []EnvOverride{
	{"SEEKGO_LISTEN", "server.listen", func(c *Config, v string) error {
		c.Server.Listen = v
		return nil
	}},
	{"SEEKGO_TRUSTED_PROXIES", "server.trusted_proxies (comma-separated)", func(c *Config, v string) error {
		c.Server.TrustedProxies = splitList(v)
		return nil
	}},
	{"SEEKGO_SECRET", "server.secret", func(c *Config, v string) error {
		c.Server.Secret = v
		return nil
	}},
	{"SEEKGO_LOG_LEVEL", "server.log_level", func(c *Config, v string) error {
		c.Server.LogLevel = v
		return nil
	}},
	{"SEEKGO_LOG_QUERIES", "server.log_queries", func(c *Config, v string) error {
		b, err := strconv.ParseBool(v)
		c.Server.LogQueries = b
		return err
	}},
	{"SEEKGO_SEARCH_TIMEOUT", "search.timeout", func(c *Config, v string) error {
		return c.Search.Timeout.UnmarshalText([]byte(v))
	}},
	{"SEEKGO_OUTBOUND_PROXY", "outbound.proxy", func(c *Config, v string) error {
		c.Outbound.Proxy = v
		return nil
	}},
	{"SEEKGO_API_ENABLED", "api.enabled", func(c *Config, v string) error {
		b, err := strconv.ParseBool(v)
		c.API.Enabled = b
		return err
	}},
	{"SEEKGO_API_KEY", "api.key", func(c *Config, v string) error {
		c.API.Key = v
		return nil
	}},
	{"SEEKGO_INFOBOX_WIKIPEDIA_CONTACT", "infobox.wikipedia_contact", func(c *Config, v string) error {
		c.Infobox.WikipediaContact = v
		return nil
	}},
	{"SEEKGO_IMGPROXY_CACHE_DIR", "imgproxy.cache_dir", func(c *Config, v string) error {
		c.Imgproxy.CacheDir = v
		return nil
	}},
}

func applyEnv(cfg *Config, getenv func(string) string) error {
	for _, o := range EnvOverrides {
		v, ok := lookup(getenv, o.Name)
		if !ok {
			continue
		}
		if err := o.apply(cfg, v); err != nil {
			return fmt.Errorf("config: %s=%q: %w", o.Name, v, err)
		}
	}
	return nil
}

// lookup treats an empty value as unset, so `SEEKGO_LISTEN=` in a compose
// file does not blank the listen address.
func lookup(getenv func(string) string, name string) (string, bool) {
	v := getenv(name)
	return v, v != ""
}

func splitList(v string) []string {
	out := []string{}
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Validate checks every value and returns all problems at once.
func (c *Config) Validate() error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if err := checkListen(c.Server.Listen); err != nil {
		add("server.listen %q: %v", c.Server.Listen, err)
	}
	if _, err := c.TrustedProxyPrefixes(); err != nil {
		add("server.trusted_proxies: %v", err)
	}
	// Neither message holds the value: it is a secret.
	if c.Server.Secret != "" && utf8.RuneCountInString(c.Server.Secret) < MinSecretLen {
		add("server.secret: shorter than %d characters; leave it empty for a random key at each start", MinSecretLen)
	}
	if k := c.API.Key; k != "" {
		if utf8.RuneCountInString(k) < MinSecretLen {
			add("api.key: shorter than %d characters", MinSecretLen)
		}
		if !printableASCII(k) {
			add("api.key: use printable ASCII without spaces, so that it fits in a header")
		}
	}
	if !slices.Contains([]string{"debug", "info", "warn", "error"}, c.Server.LogLevel) {
		add("server.log_level %q: want debug, info, warn or error", c.Server.LogLevel)
	}

	if t := c.Search.Timeout.Std(); t <= 0 || t > time.Minute {
		add("search.timeout %s: want more than 0 and at most 1m", t)
	}
	if !slices.Contains([]string{"score", "interleave", "sequential"}, c.Search.Ranking) {
		add("search.ranking %q: want score, interleave or sequential", c.Search.Ranking)
	}
	seen := map[string]bool{}
	for _, name := range c.Search.Order {
		if !slices.Contains(KnownEngines, name) {
			add("search.order: unknown engine %q", name)
		} else if seen[name] {
			add("search.order: %q is listed twice", name)
		}
		seen[name] = true
	}
	if c.Search.CacheTTL < 0 {
		add("search.cache_ttl %s: must not be negative", c.Search.CacheTTL)
	}
	if c.Search.CacheEntries < 0 {
		add("search.cache_entries %d: must not be negative", c.Search.CacheEntries)
	}
	if c.Search.CacheMB < 0 || c.Search.CacheMB > MaxCacheMB {
		add("search.cache_mb %d: want 0 (no bound by size) to %d", c.Search.CacheMB, MaxCacheMB)
	}
	if c.Search.ImagesMax < 0 {
		add("search.images_max %d: must not be negative; 0 means no limit", c.Search.ImagesMax)
	}

	if _, _, err := ParseRate(c.Outbound.Rate); err != nil {
		add("outbound.rate %q: %v", c.Outbound.Rate, err)
	}
	if strings.IndexFunc(c.Outbound.UserAgent, unicode.IsControl) >= 0 {
		add("outbound.user_agent: must not hold control characters")
	}
	if _, err := netx.ParseProxy(c.Outbound.Proxy); err != nil {
		add("outbound.proxy: %v", err)
	}

	if strings.IndexFunc(c.Infobox.WikipediaContact, unicode.IsControl) >= 0 {
		add("infobox.wikipedia_contact: must not hold control characters")
	}
	if utf8.RuneCountInString(c.Infobox.WikipediaContact) > MaxContactLen {
		add("infobox.wikipedia_contact: longer than %d characters", MaxContactLen)
	}

	for _, l := range []struct {
		name, rate string
		burst      int
	}{
		{"search", c.Limits.Search, c.Limits.SearchBurst},
		{"images", c.Limits.Images, c.Limits.ImagesBurst},
	} {
		if RateOff(l.rate) {
			continue
		}
		if _, _, err := ParseRate(l.rate); err != nil {
			add("limits.%s %q: %v, or \"off\"", l.name, l.rate, err)
		}
		if l.burst < 1 {
			add("limits.%s_burst %d: want at least 1", l.name, l.burst)
		}
	}
	if c.Limits.Concurrent < 0 {
		add("limits.concurrent %d: want 0 (off) or more", c.Limits.Concurrent)
	}

	for _, r := range c.Health.rules() {
		if r.rule.After < 1 {
			add("health.%s.after %d: want at least 1", r.name, r.rule.After)
		}
		if r.rule.First <= 0 {
			add("health.%s.first %s: want more than 0", r.name, r.rule.First)
		}
		if r.rule.Cap < r.rule.First || r.rule.Cap.Std() > MaxSuspension {
			add("health.%s.cap %s: want at least first (%s) and at most %s", r.name, r.rule.Cap, r.rule.First, MaxSuspension)
		}
	}

	names := make([]string, 0, len(c.Engines))
	for name := range c.Engines {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		e := c.Engines[name]
		if !slices.Contains(KnownEngines, name) {
			add("engines.%s: unknown engine", name)
		}
		// A file can say nan or inf: neither is below 0, and either
		// would spoil every score the engine's results get.
		switch {
		case e.Weight < 0:
			add("engines.%s.weight %v: must not be negative", name, e.Weight)
		case math.IsNaN(e.Weight) || math.IsInf(e.Weight, 0):
			add("engines.%s.weight %v: must be a finite number", name, e.Weight)
		}
	}
	return errors.Join(errs...)
}

// printableASCII reports whether s holds only the characters ! to ~.
func printableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '!' || s[i] > '~' {
			return false
		}
	}
	return true
}

func checkListen(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("bad port %q", port)
	}
	if strings.ContainsAny(host, " /") {
		return fmt.Errorf("bad host %q", host)
	}
	return nil
}

// TrustedProxyPrefixes parses server.trusted_proxies. Each entry is an IP
// address or a CIDR prefix. An IPv4 address or prefix written inside IPv6
// (::ffff:10.0.0.0/104) becomes the IPv4 one, which is the form the
// server compares a peer's address in.
func (c *Config) TrustedProxyPrefixes() ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(c.Server.TrustedProxies))
	for _, s := range c.Server.TrustedProxies {
		if p, err := netip.ParsePrefix(s); err == nil {
			if p.Addr().Is4In6() {
				// The server compares an IPv4 address as IPv4, also one
				// that came inside IPv6, so a prefix kept in the mapped
				// form would hold no address at all.
				if p.Bits() < 96 {
					return nil, fmt.Errorf("%q is an IPv4-mapped prefix shorter than /96; write the IPv4 prefix", s)
				}
				p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
			}
			out = append(out, p.Masked())
			continue
		}
		// An address may carry a zone, which is dropped, but not one
		// that swallowed a prefix length, as in fe80::1%eth0/64: a
		// prefix takes no zone.
		a, err := netip.ParseAddr(s)
		if err != nil || strings.Contains(s, "/") {
			return nil, fmt.Errorf("%q is not an IP address or CIDR prefix", s)
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

var rateRE = regexp.MustCompile(`^([0-9]+)/(s|m|h)$`)

// ParseRate parses a rate such as "20/m" into a count and its period.
func ParseRate(s string) (int, time.Duration, error) {
	m := rateRE.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, errors.New(`want a count per s, m or h, such as "20/m"`)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n <= 0 {
		return 0, 0, errors.New("count must be at least 1")
	}
	per := map[string]time.Duration{"s": time.Second, "m": time.Minute, "h": time.Hour}[m[2]]
	return n, per, nil
}

// Effective renders the config as TOML for -check-config, with the secret
// and the API key redacted.
func (c *Config) Effective() ([]byte, error) {
	cp := *c
	if cp.Server.Secret != "" {
		cp.Server.Secret = "<redacted>"
	}
	if cp.API.Key != "" {
		cp.API.Key = "<redacted>"
	}
	if cp.Outbound.Proxy != "" {
		if u, err := netx.ParseProxy(cp.Outbound.Proxy); err == nil {
			cp.Outbound.Proxy = u.Redacted()
		} else {
			cp.Outbound.Proxy = "<redacted>"
		}
	}
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(cp); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Duration is a time.Duration written in TOML as a string such as "4s".
type Duration time.Duration

// Std returns d as a time.Duration.
func (d Duration) Std() time.Duration { return time.Duration(d) }

func (d Duration) String() string { return time.Duration(d).String() }

// UnmarshalText parses a Go duration string.
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// MarshalText writes d as a Go duration string.
func (d Duration) MarshalText() ([]byte, error) {
	return []byte(time.Duration(d).String()), nil
}
