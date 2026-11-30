// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"strings"
	"testing"
)

// The rules added by the M4 brief. Every page here is made up.

func TestMaskedValuesAreNotSecrets(t *testing.T) {
	// An all-zero id and values that a first scrub left behind.
	body := `<script>_G={IG:"00000000000000000000",EventID:"aaa0000000aaaa"};</script>
<input type="hidden" name="vqd" value="0-000000000000000000000000000000">
<input type="hidden" name="state" value="Xx0xX0xX0xX0"><p>cookie 0A0A0A0A0A0A0A0A0A0A0A0A</p>`
	s := New(Options{})
	s.AddCookieValues("0A0A0A0A0A0A0A0A0A0A0A0A")
	p := Page{Name: "zeros", Body: []byte(body)}
	s.Learn(p)
	if len(s.tokens) != 0 || len(s.cookies) != 0 {
		t.Errorf("learned masked values: tokens %v, cookies %v", s.tokens, s.cookies)
	}
	out, err := s.Scrub(p)
	if err != nil {
		t.Fatalf("Scrub: %v", err)
	}
	if string(out) != body {
		t.Errorf("a page of masked values changed:\n%s", out)
	}
	// Check skips such values even when they were recorded some other way.
	s.tokens["00000000000000000000"] = true
	s.cookies["0A0A0A0A0A0A0A0A0A0A0A0A"] = true
	if err := s.Check(p, out); err != nil {
		t.Errorf("Check: %v", err)
	}
}

// TestScrubTwice scrubs a page that every rule touches, then scrubs the
// result again with a new Scrubber: the second pass is allowed and
// changes nothing.
func TestScrubTwice(t *testing.T) {
	page := `<script>_G={Region:"GB",IG:"7A3F0E9B1C2D4E5F8A9B"};var loc={"lat":51.5};</script>
<a href="/search?q=x&amp;mkt=en-GB&amp;cc=GB&amp;IG=7A3F0E9B1C2D4E5F8A9B">x</a><html lang="en-GB">
<input type="hidden" name="state" value="Zx9kQ2mN8pL4"><input type="hidden" name="vqd" value="4-1234567890">
<span id="langChange"><a href="?setlang=cy">Cymraeg</a></span>
<span class="js-loc-chooser">Sometown, GB - detected automatically</span> <a class="js-loc-chooser-link" data-cc="gb">change</a>
<p>Sometown news</p><form action="/anomaly.js?sv=html&cc=sre&gk=d4cd0dabcf4caa22ad92fab40844c786&p=4f1a9c2e7b">
<div class="anomaly-modal"><img src="/images/challenge/0123456789abcdef0123456789abcdef.jpg"></div>
<script>challengeSet:{set_token:"0123456789abcdef0123456789abcdef",tokens:["fedcba9876543210"]}</script>
<p>Your IP is 81.2.69.160.</p>`
	once := run(t, Options{}, nil, Page{Name: "page", Body: []byte(page)})[0]
	twice := run(t, Options{}, nil, Page{Name: "page", Body: []byte(once)})[0]
	if twice != once {
		t.Errorf("a second scrub changed the page.\nonce:\n%s\ntwice:\n%s", once, twice)
	}
}

func TestDuckDuckGoAnomalyURL(t *testing.T) {
	gk := "d4cd0dabcf4caa22ad92fab40844c786"
	body := `<form id="challenge-form" action="//duckduckgo.com/anomaly.js?sv=html&cc=sre&ti=1764400000&gk=` + gk +
		`&p=4f1a9c2e7b-Zx9&o=Qm9vbGVhbg%3D%3D&ct=US&s=1" method="POST">
<a href="/anomaly.js?gk=` + gk + `&amp;p=aB3&amp;o=json">again</a>
<script>var key="` + gk + `";</script><a href="/lite/?q=x&p=1&o=json">not a challenge</a>`
	out := run(t, Options{}, nil, Page{Name: "ddg", Body: []byte(body)})[0]
	mustNotContain(t, out, gk, "4f1a9c2e7b-Zx9", "Qm9vbGVhbg", "aB3")
	mustContain(t, out,
		"anomaly.js?sv=html&cc=sre&ti=0000000000&gk=a0aa0aaaaa0aaa00aa00aaa00000a000&p=0a0a0a0a0a-Xx0&o=Xx0xaXXxax%0A%0A&ct=XX&s=1", // ti: rule 13 of M8b
		"anomaly.js?gk=a0aa0aaaaa0aaa00aa00aaa00000a000&amp;p=aA0&amp;o=xxxx",
		`var key="a0aa0aaaaa0aaa00aa00aaa00000a000"`, // the same value elsewhere
		"/lite/?q=x&p=1&o=json")
}

func TestMarketAndCountryCode(t *testing.T) {
	bing := `<script>_G={Region:"GB"};</script>
<a href="/search?q=x&mkt=en-GB&cc=GB">1</a><a href="/search?q=x&amp;setmkt=de-de&amp;cc=gb">2</a>
<a href="/search?q=x&mkt=en-US&cc=FR">3</a>`
	ddg := `<a href="https://duckduckgo.com/anomaly.js?sv=html&cc=sre&ti=1">x</a><a href="/x?cc=GBR">y</a>`
	out := run(t, Options{}, nil, Page{Name: "bing", Body: []byte(bing)}, Page{Name: "ddg", Body: []byte(ddg)})
	mustContain(t, out[0], "mkt=en-US&cc=US", "setmkt=en-us&amp;cc=us", "mkt=en-US&cc=FR")
	mustNotContain(t, out[0], "en-GB", "de-de", "cc=GB", "cc=gb")
	mustContain(t, out[1], "cc=sre&ti=0", "cc=GBR") // ti is a clock (M8b rule 13)
}

func TestMarketTeachesCountry(t *testing.T) {
	// No Region field: the market alone gives the country away.
	body := `<a href="/search?q=x&mkt=en-IE">1</a><a href="/x?cc=IE">2</a><html lang="en-IE">`
	out := run(t, Options{}, nil, Page{Name: "bing", Body: []byte(body)})[0]
	mustContain(t, out, "mkt=en-US", "cc=US", `lang="en-US"`)
	mustNotContain(t, out, "IE")
}

func TestMojeekFooterPlace(t *testing.T) {
	results := `<footer><p>Location: <span class="js-loc-chooser">Sometown, GB - detected automatically</span>
<a href="/preferences#region" class="js-loc-chooser-link" data-cc="gb">change</a></p></footer>`
	other := `<p>Sometown weather</p><a href="/search?q=x&cc=gb">x</a><html lang="en-GB">`
	out := run(t, Options{}, nil, Page{Name: "mojeek", Body: []byte(results)}, Page{Name: "other", Body: []byte(other)})
	mustContain(t, out[0], `<span class="js-loc-chooser">Anytown, US - detected automatically</span>`, `data-cc="us"`)
	mustNotContain(t, out[0], "Sometown", `data-cc="gb"`)
	mustContain(t, out[1], "<p>Xxxaxxxx weather</p>", "cc=us", `lang="en-US"`)

	// A label with no " - " part, and one already replaced.
	out = run(t, Options{}, nil, Page{Name: "plain", Body: []byte(
		`<span class="x js-loc-chooser">Othertown</span><span class="js-loc-chooser">Anytown, US - detected automatically</span>`)})
	mustContain(t, out[0], `<span class="x js-loc-chooser">Anytown, US</span><span class="js-loc-chooser">Anytown, US - detected automatically</span>`)
}

func TestBingLangChange(t *testing.T) {
	body := `<div><span id="langChange" class="b_lang"><a href="/?setlang=cy">Cymraeg</a> <span>nested</span> Gaeilge</span><span id="other">keep</span></div>`
	out := run(t, Options{}, nil, Page{Name: "bing", Body: []byte(body)})[0]
	if want := `<div><span id="langChange" class="b_lang"></span><span id="other">keep</span></div>`; out != want {
		t.Errorf("got  %s\nwant %s", out, want)
	}
}

func TestBraveChallengeSet(t *testing.T) {
	set := "0123456789abcdef0123456789abcdef"
	body := `<script>const data={challengeSet:{set_token:"` + set + `",tokens:["fedcba9876543210fedc","A1B2C3D4E5F60718"]},difficulty:4,label:"deadbeef cafe"};
var echo="` + set + `";</script><p>deadbeefdeadbeef outside the set</p>`
	out := run(t, Options{}, nil, Page{Name: "brave", Body: []byte(body)})[0]
	mustNotContain(t, out, set, "fedcba9876543210fedc", "A1B2C3D4E5F60718")
	mustContain(t, out,
		`challengeSet:{set_token:"0000000000aaaaaa0000000000aaaaaa",tokens:["aaaaaa0000000000aaaa","A0A0A0A0A0A00000"]}`,
		`difficulty:4,label:"deadbeef cafe"`, `var echo="0000000000aaaaaa0000000000aaaaaa"`,
		"<p>deadbeefdeadbeef outside the set</p>")
}

func TestDuckDuckGoPuzzleIDs(t *testing.T) {
	ids := []string{
		"0123456789abcdef0123456789abcdef",
		"fedcba9876543210fedcba9876543210",
		"00112233445566778899aabbccddeeff",
		"aabbccddeeff00112233445566778899",
	}
	challenge := `<div class="anomaly-modal__modal"><img src="/assets/anomaly/images/challenge/` + ids[0] + `.jpg">
<div class="anomaly-modal__image image-check_` + ids[1] + `" data-id="` + ids[2] + `"></div><input id="image-` + ids[3] + `"></div>`
	out := run(t, Options{}, nil, Page{Name: "ddg", Body: []byte(challenge)})[0]
	mustNotContain(t, out, ids...)
	mustContain(t, out, "images/challenge/0000000000aaaaaa0000000000aaaaaa.jpg",
		"image-check_aaaaaa0000000000aaaaaa0000000000", `data-id="00000000000000000000aaaaaaaaaaaa"`,
		`id="image-aaaaaaaaaaaa00000000000000000000"`)

	// Without anomaly-modal the rule does not apply.
	plain := `<div class="image-` + ids[3] + `"></div>`
	if out := run(t, Options{}, nil, Page{Name: "plain", Body: []byte(plain)})[0]; out != plain {
		t.Errorf("a page without anomaly-modal changed:\n%s", out)
	}
}

func TestLongHiddenInput(t *testing.T) {
	// A hidden input with an opaque value of 796 characters.
	v := strings.Repeat("Qx7_", 199)
	body := `<form><input type="hidden" name="blob" value="` + v + `"></form><script>var b="` + v + `";</script>`
	out := run(t, Options{}, nil, Page{Name: "long", Body: []byte(body)})[0]
	m := strings.Repeat("Xx0_", 199)
	mustNotContain(t, out, "Qx7_")
	mustContain(t, out, `value="`+m+`"`, `var b="`+m+`"`)
}
