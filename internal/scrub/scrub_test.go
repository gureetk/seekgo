// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"net/netip"
	"strings"
	"testing"
)

// run learns and scrubs pages in two passes, as fetchfixtures does.
func run(t *testing.T, opts Options, cookies []string, pages ...Page) []string {
	t.Helper()
	s := New(opts)
	s.AddCookieValues(cookies...)
	for _, p := range pages {
		s.Learn(p)
	}
	out := make([]string, len(pages))
	for i, p := range pages {
		b, err := s.Scrub(p)
		if err != nil {
			t.Fatalf("%s: %v", p.Name, err)
		}
		out[i] = string(b)
	}
	return out
}

func mustContain(t *testing.T, body string, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if !strings.Contains(body, s) {
			t.Errorf("missing %q in:\n%s", s, body)
		}
	}
}

func mustNotContain(t *testing.T, body string, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if strings.Contains(body, s) {
			t.Errorf("still has %q in:\n%s", s, body)
		}
	}
}

// ordinary is text that looks a little like secrets but is not.
const ordinary = `<style>.r::before{content:"";color:#a0b1c2}a::after{margin:1.5em}</style>
<svg><path d="M1.5.2.3.4.5l2.25.75.5.25z"/></svg>
<p>Opens at 09:30:00, closes 17:45. Version 1.2.3 and v2.10.4, build 2024.11.29.</p>
<pre>use std::fmt; let x = a::b::c; fn main() {}</pre>
<p>Mozilla/5.0 (X11; Linux x86_64) Chrome/135.0.0.0 Safari/537.36 Firefox/159.0.1.2</p>
<p>Local: 10.1.2.3, 192.168.0.9, 127.0.0.1, 172.16.5.4, 100.64.1.1, fe80::1, ::1</p>
<p>Docs: 192.0.2.10, 198.51.100.7, 203.0.113.99, 2001:db8:abcd::5</p>
<p>The session ends when you close the page. {"lang":"en","results":[{"title":"Rust"}]}</p>
<input type="hidden" name="kl" value="wt-wt"><input type="hidden" name="b" value="">
<p>plateau:12.5, lateral=3.25</p>`

func TestOrdinaryTextSurvives(t *testing.T) {
	out := run(t, Options{}, nil, Page{Name: "ordinary", Body: []byte(ordinary)})
	if out[0] != ordinary {
		t.Errorf("ordinary text changed:\n%s", out[0])
	}
}

func TestPublicAddresses(t *testing.T) {
	body := `<p>Your IP is 81.2.69.160.</p><a href="http://8.8.4.4/x">dns</a>
<script>var ip="2a02:1234:5678:9abc:1:2:3:4",ip2='2606:4700:4700::1111';</script>
<a href="/q?ip=2a02%3A1234%3A5678%3A9abc%3A%3A7&amp;x=1">v6</a>
<a href="/q?ip=81.2.69.161&x=1">v4</a>` + ordinary
	out := run(t, Options{}, nil, Page{Name: "ips", Body: []byte(body)})[0]
	mustNotContain(t, out, "81.2.69.160", "8.8.4.4", "2a02:1234", "2606:4700", "2a02%3A1234", "81.2.69.161")
	mustContain(t, out, "Your IP is 203.0.113.1.", "http://203.0.113.1/x", `"2001:db8::1"`,
		"ip=2001%3Adb8%3A%3A1&amp;", "ip=203.0.113.1&x=1")
	// Everything that is not an address is still there.
	mustContain(t, out, "Chrome/135.0.0.0", "M1.5.2.3.4.5", "09:30:00", "std::fmt", "r::before",
		"10.1.2.3", "192.0.2.10", "2001:db8:abcd::5", "fe80::1", "build 2024.11.29")
}

func TestHostForms(t *testing.T) {
	opts := Options{HostIPs: []netip.Addr{
		netip.MustParseAddr("81.2.69.160"),
		netip.MustParseAddr("2a02:1234:5678:9abc::42"),
	}}
	body := `rdns host-81-2-69-160.isp.example and 81-2-69-7.pool.example, not 181-2-69-1.
prefix 2A02:1234:5678:9ABC:/64 noted; neighbour 81.2.69.1`
	out := run(t, opts, nil, Page{Name: "host", Body: []byte(body)})[0]
	mustNotContain(t, out, "host-81-2-69", "and 81-2-69-7", "2A02:1234", "81.2.69.1")
	mustContain(t, out, "host-203-0-113-1.isp.example", "203-0-113-1.pool.example", "181-2-69-1.",
		"prefix 2001:db8::1/64", "neighbour 203.0.113.1")
}

// The text of the host's /64 goes wherever it stands: after "ip:", glued
// to a letter or to a digit on either side, in either case, and with or
// without the rest of an address. What stands before it stays.
func TestHostPrefixWhereverItStands(t *testing.T) {
	opts := Options{HostIPs: []netip.Addr{netip.MustParseAddr("2a02:1234:5678:9abc::42")}}
	for in, want := range map[string]string{
		// after a colon
		`ip:2a02:1234:5678:9abc::42 end`:   `ip:2001:db8::1 end`,
		`{ip:2A02:1234:5678:9ABC:1:2:3:4}`: `{ip:2001:db8::1}`,
		`"addr":"::2a02:1234:5678:9abc:7"`: `"addr":"::2001:db8::1"`,
		// glued to a letter
		`f2a02:1234:5678:9abc::1`:           `f2001:db8::1`,
		`x2a02:1234:5678:9abc:1 and more`:   `x2001:db8::1 and more`,
		`node-2a02:1234:5678:9abcd.example`: `node-2001:db8::1.example`,
		`2a02:1234:5678:9abcx`:              `2001:db8::1x`,
		// glued to a digit
		`00002a02:1234:5678:9abc`:  `00002001:db8::1`,
		`72a02:1234:5678:9abc::42`: `72001:db8::1`,
		`2a02:1234:5678:9abc7`:     `2001:db8::1`,
		// the prefix alone, and as a whole token as before
		`"prefix":"2a02:1234:5678:9abc"`:                    `"prefix":"2001:db8::1"`,
		`route 2a02:1234:5678:9abc/64 via x`:                `route 2001:db8::1/64 via x`,
		`[2a02:1234:5678:9abc::]:443`:                       `[2001:db8::1]:443`,
		`two: 2a02:1234:5678:9abc:: 02a02:1234:5678:9abc:1`: `two: 2001:db8::1 02001:db8::1`,
		// not the host's /64: one hex digit short of its fourth group
		`2a02:1234:5678:9ab and 2a02:1234:5678:9ab/64`: `2a02:1234:5678:9ab and 2a02:1234:5678:9ab/64`,
	} {
		out := run(t, opts, nil, Page{Name: "prefix", Body: []byte(in)})[0]
		if out != want {
			t.Errorf("%s\n got %s\nwant %s", in, out, want)
		}
		if strings.Contains(strings.ToLower(out), "2a02:1234:5678:9abc") {
			t.Errorf("%s: the scrubbed text still holds the prefix: %s", in, out)
		}
	}

	// Inside a longer run of groups the result is whatever the address
	// rule makes of it, but never the prefix.
	for _, in := range []string{
		`1:2:3:2a02:1234:5678:9abc`, `2a02:1234:5678:9abc:2a02:1234:5678:9abc`,
		`2A02:1234:5678:9aBc2a02:1234:5678:9abc`, `2a02:1234:5678:2a02:1234:5678:9abc:1`,
	} {
		out := run(t, opts, nil, Page{Name: "prefix", Body: []byte(in)})[0]
		if strings.Contains(strings.ToLower(out), "2a02:1234:5678:9abc") {
			t.Errorf("%s: the scrubbed text still holds the prefix: %s", in, out)
		}
	}

	// Check refuses the prefix wherever it stands, too.
	s := New(opts)
	for _, left := range []string{`ip:2a02:1234:5678:9abc::42`, `00002a02:1234:5678:9abc`, `f2A02:1234:5678:9ABC`, `"p":"2a02:1234:5678:9abc"`} {
		if err := s.Check(Page{Name: "x"}, []byte(left)); err == nil || !strings.Contains(err.Error(), "host address form") {
			t.Errorf("Check(%s) = %v, want a host address form", left, err)
		}
	}
	if err := s.Check(Page{Name: "x"}, []byte(`2a02:1234:5678:9ab and 2001:db8::1`)); err != nil {
		t.Errorf("Check refuses text without the prefix: %v", err)
	}
}

func TestCookieValues(t *testing.T) {
	cookies := []string{
		"8F3E2A1B0C9D4E5F6A7B8C9D0E1F2A3B",   // whole value, 32 chars
		"SID=AbCdEfGhIjKlMnOpQr12&mkt=en-GB", // a part of 20 chars
		"short1",                             // under 12: left alone
		"v%3DQWERTYUIOPASDFGH12",             // URL-encoded
		"AbCdEf+GhIj/Kl98==",                 // plain cookie whose escaped form appears in a URL
		"000000000000==",                     // already masked: must not be treated as a secret
	}
	body := `<script>var m="8F3E2A1B0C9D4E5F6A7B8C9D0E1F2A3B";s='AbCdEfGhIjKlMnOpQr12';</script>
<p>short1</p><a href="/x?t=v=QWERTYUIOPASDFGH12&amp;c=AbCdEf%2BGhIj%2FKl98%3D%3D&amp;z=000000000000%3D%3D">t</a>`
	out := run(t, Options{}, cookies, Page{Name: "cookies", Body: []byte(body)})[0]
	mustNotContain(t, out, "8F3E2A1B0C9D", "AbCdEfGhIjKl", "QWERTYUIOPASDFGH", "AbCdEf%2BGhIj%2FKl98%3D%3D")
	mustContain(t, out, `"0A0A0A0A0A0A0A0A0A0A0A0A0A0A0A0A"`, `'AaAaAaXxXxXxXxXxXx00'`, "<p>short1</p>",
		"c="+Mask("AbCdEf%2BGhIj%2FKl98%3D%3D"), "z=000000000000%3D%3D")
}

func TestSessionTokens(t *testing.T) {
	results := `<script>_G={Region:"GB",Lang:"en",IG:"7A3F0E9B1C2D4E5F8A9B",EventID:"aaa1234567bbbb"};
var c={"cvid":"0123456789abcdef0123456789abcdef","csrfToken":"tok-9f8e7d6c5b4a"};
x={\"sig\":\"ABCDEF0123456789XYZ\"};(urlCloakNonce:"n0nceN0nce123")</script>
<a href="/search?q=rust&amp;cvid=0123456789abcdef0123456789abcdef&FORM=QBLH&IG=7A3F0E9B1C2D4E5F8A9B">2</a>
<form><input type="hidden" name="vqd" value="4-123456789012345678901234567890"><input name="q" value="rust programming"></form>
<input type="hidden" name="state" value="Zx9kQ2mN8pL4"><p>"Please confirm your session: ok"</p>`
	other := `<p>Echo 7A3F0E9B1C2D4E5F8A9B and 4-123456789012345678901234567890 here.</p>`
	challenge := `{"parameters":{"algorithm":"PBKDF2/SHA-256","salt":"0f1e2d3c4b5a69788796a5b4c3d2e1f0","nonce":"a1b2c3d4e5f60718","keyPrefix":"00ff","cost":5000}}`
	out := run(t, Options{}, nil,
		Page{Name: "results", Body: []byte(results)},
		Page{Name: "other", Body: []byte(other)},
		Page{Name: "challenge", Body: []byte(challenge)},
	)
	mustNotContain(t, out[0], "7A3F0E9B1C2D4E5F8A9B", "0123456789abcdef0123456789abcdef", "tok-9f8e7d6c5b4a",
		"ABCDEF0123456789XYZ", "123456789012345678901234567890", "n0nceN0nce123", "aaa1234567bbbb", "Zx9kQ2mN8pL4")
	mustContain(t, out[0], `IG:"0A0A0A0A0A0A0A0A0A0A"`, `"cvid":"0000000000aaaaaa0000000000aaaaaa"`,
		`\"sig\":\"AAAAAA0000000000XXX\"`, `name="vqd" value="0-000000000000000000000000000000"`,
		`value="rust programming"`, `"Please confirm your session: ok"`, "FORM=QBLH")
	mustContain(t, out[1], "Echo 0A0A0A0A0A0A0A0A0A0A and 0-000000000000000000000000000000 here.")
	// The challenge is no longer exempt (rule 16): its values are masked.
	mustContain(t, out[2], `{"parameters":{"algorithm":"PBKDF2/SHA-256","salt":"0a0a0a0a0a0a00000000a0a0a0a0a0a0","nonce":"a0a0a0a0a0a00000","keyPrefix":"00aa","cost":5000}}`)
}

// A name with a quote before it and none after stands inside a string: the
// = is text there, and what follows is code, not the field's value (the
// false match after "IG="+u). The names whose quotes pair are fields as
// before.
func TestFieldNameQuotesPair(t *testing.T) {
	code := `<script>var u=_G.IG;a.src=("IG="+u.substring(0,31)+"&CID=1");` +
		`b.src=('sid='+t.sessionToken()+'&v=2');c=u.substring(0,31)+1;</script>`
	fields := `<script>a={"IG":"7A3F0E9B1C2D4E5F8A9B"};b={IG:"1B3F0E9B1C2D4E5F8A9C"};` +
		`c={\"IG\":\"2C3F0E9B1C2D4E5F8A9D\"};IG="3D3F0E9B1C2D4E5F8A9E";d={'IG':'4E3F0E9B1C2D4E5F8A9F'}</script>`
	out := run(t, Options{}, nil,
		Page{Name: "code", Body: []byte(code)},
		Page{Name: "fields", Body: []byte(fields)},
	)
	if out[0] != code {
		t.Errorf("script code changed:\n got %s\nwant %s", out[0], code)
	}
	mustContain(t, out[1], `{"IG":"0A0A0A0A0A0A0A0A0A0A"}`, `{IG:"0A0A0A0A0A0A0A0A0A0A"}`,
		`{\"IG\":\"0A0A0A0A0A0A0A0A0A0A\"}`, `IG="0A0A0A0A0A0A0A0A0A0A"`, `{'IG':'0A0A0A0A0A0A0A0A0A0A'}`)
	// A name with a quote on one side only is no field, whichever side.
	for _, in := range []string{
		`x=("IG=7A3F0E9B1C2D4E5F8A9B");`, `x={IG":"7A3F0E9B1C2D4E5F8A9B"};`, `x={"IG':"7A3F0E9B1C2D4E5F8A9B"};`,
	} {
		n := 0
		eachField(in, isTokenName, func(string, span) { n++ })
		if n != 0 {
			t.Errorf("eachField(%s) found %d fields, want none", in, n)
		}
	}
}

func TestPlaces(t *testing.T) {
	brave := `const data = [null,{type:"data",data:{body:{response:{location:{postal_code:"SW1A 1AA",city:"Westminster",state:"England",header_country:"GB",user_location_label:"Westminster, England"}}}}}];`
	bing := `<div id="g_EfLoc" data-lat="51.4995" data-lon="-0.1248" data-disp="München, Bayern" class="x"></div>
<script>var _G={Region:"GB",RevIpCC:"gb"};var loc={"lat":51.5,"long":-0.12};</script>
<a href="/search?q=x&mkt=en-GB&cc=GB&setlang=en">x</a><html lang="en-GB"><span lang="de-GB">x</span>
<p>Weather in Westminster today, and in Munchen and MÜNCHEN.</p>`
	out := run(t, Options{}, nil, Page{Name: "brave", Body: []byte(brave)}, Page{Name: "bing", Body: []byte(bing)})
	mustNotContain(t, out[0], "SW1A", "Westminster", "England", `"GB"`)
	mustContain(t, out[0], `postal_code:"00000"`, `city:"Anytown"`, `header_country:"US"`, `user_location_label:"Anytown, US"`)
	mustNotContain(t, strings.ToLower(out[1]), "51.4995", "0.1248", "münchen", "munchen", "bayern", "westminster", "en-gb", "51.5")
	mustContain(t, out[1], `data-lat="0" data-lon="0" data-disp="Anytown, US"`, `"lat":0,"long":0`, `Region:"US"`, `RevIpCC:"us"`,
		"mkt=en-US&cc=US&setlang=en", `lang="en-US"`, `lang="de-GB"`, "Weather in")
}

func TestHide(t *testing.T) {
	out := run(t, Options{Hide: []string{"Acme Fibre", "Zürich"}}, nil,
		Page{Name: "hide", Body: []byte(`<p>Served by ACME FIBRE near Zurich and Zürich; acmefibre stays.</p>`)})[0]
	mustNotContain(t, strings.ToLower(out), "acme fibre", "zurich", "zürich")
	mustContain(t, out, "AAXA AXAXA", "acmefibre stays")
}

func TestCheckRefusesLeftovers(t *testing.T) {
	s := New(Options{})
	s.AddCookieValues("ABCDEFGHIJKLMNOP")
	p := Page{Name: "raw", Body: []byte(`ip 81.2.69.160 cookie ABCDEFGHIJKLMNOP`)}
	err := s.Check(p, p.Body)
	if err == nil || !strings.Contains(err.Error(), "1 address (at byte 3)") || !strings.Contains(err.Error(), "cookie value") {
		t.Errorf("Check: %v", err)
	}
	if err := s.Check(Page{Name: "clean"}, []byte(ordinary)); err != nil {
		t.Errorf("clean page: %v", err)
	}
}

func TestMask(t *testing.T) {
	for in, want := range map[string]string{
		"Ab9-zé":         "Aa0-xx",
		"4-1234abcDEFgh": "0-0000aaaAAAxx",
		"":               "",
	} {
		if got := Mask(in); got != want {
			t.Errorf("Mask(%q) = %q, want %q", in, got, want)
		}
	}
	if Fold("München Łódź") != "Munchen Lodz" {
		t.Errorf("Fold: %q", Fold("München Łódź"))
	}
}
