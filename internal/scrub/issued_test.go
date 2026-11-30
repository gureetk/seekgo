// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The rules added by the M8b brief (step 1, rules 11 to 18). Every page and
// every value here is made up.

// Rule 11: a URL parameter named nonce or imgbf is a token from 8
// characters, after a plain &, &amp; or a JSON escape. imgbf runs on through
// % escapes to the next &.
func TestNonceAndImgbfParams(t *testing.T) {
	n1 := "0f1e2d3c4b5a69788796a5b4c3d2e1f0"
	n2 := "a1b2c3d4e5f60718a1b2c3d4e5f60718"
	n3 := "deadbeefcafe0123"
	bf := "AbCdEfGhIjKl%2BMn0pQ%3D%3D9Zz"
	page := `<script>const data={api_url:"/api/images?q=x&nonce=` + n1 + `&sig=0"};x="/api?a=1&amp;nonce=` + n2 + `";
y="/api?a=1&nonce=` + n3 + `&b=2";</script>
<a href="/images/async?q=red&amp;first=36&amp;imgbf=` + bf + `&amp;count=35">next</a><a href="/x?q=1&nonce=Ab12">short</a>`
	other := `<p>seen again: ` + n1 + `</p>`
	out := run(t, Options{}, nil, Page{Name: "page", Body: []byte(page)}, Page{Name: "other", Body: []byte(other)})
	mustNotContain(t, out[0], n1, n2, n3, bf)
	mustContain(t, out[0], `&nonce=`+Mask(n1)+`&sig=0"`, `&amp;nonce=`+Mask(n2)+`"`, `&nonce=`+Mask(n3)+`&b=2`,
		`&amp;imgbf=`+Mask(bf)+`&amp;count=35`, `&nonce=Ab12"`)
	mustContain(t, out[1], "seen again: "+Mask(n1))
}

// Rule 12: Bing's QueryID, with : or = and any spaces, from 16 hex digits.
func TestQueryID(t *testing.T) {
	q := "0123456789abcdef0123456789ABCDEF"
	body := `<!-- QueryID : ` + q + ` --><script>var a={QueryID="FEDCBA9876543210"};b="QueryID:0123abc";
c="QueryID = 0123456789abcdefXYZ";</script>`
	out := run(t, Options{}, nil, Page{Name: "bing", Body: []byte(body)})[0]
	mustNotContain(t, out, q, "FEDCBA9876543210")
	mustContain(t, out, `QueryID : 0000000000aaaaaa0000000000AAAAAA -->`, `{QueryID="AAAAAA0000000000"}`,
		`"QueryID:0123abc"`, `"QueryID = 0123456789abcdefXYZ"`)
}

// Rule 13: server clocks become zeros of the same length: Brave's
// serverTime and 13-digit key, Bing's wlc_t, and the ti and st parameters of
// DuckDuckGo's anomaly.js links.
func TestServerClocks(t *testing.T) {
	brave := `const data={serverTime:1764400000123,key:1764400000456,other:{key:12345,id:1764400000789,monkey:1764400000111}};`
	bing := `<script>var wlc_t = 17644000001;_w.wlc_t=1764400000;</script>`
	ddg := `<form action="/anomaly.js?sv=html&cc=sre&ti=1764400000&gk=0" method="POST"></form>
<img src="//duckduckgo.com/anomaly.js?sv=html&amp;cc=sre&amp;st=1764400000&amp;gk=0">`
	out := run(t, Options{}, nil,
		Page{Name: "brave", Body: []byte(brave)}, Page{Name: "bing", Body: []byte(bing)}, Page{Name: "ddg", Body: []byte(ddg)})
	mustContain(t, out[0], `{serverTime:0000000000000,key:0000000000000,other:{key:12345,id:1764400000789,monkey:1764400000111}}`)
	mustContain(t, out[1], `var wlc_t = 00000000000;_w.wlc_t=0000000000;`)
	mustContain(t, out[2], `cc=sre&ti=0000000000&gk=0"`, `cc=sre&amp;st=0000000000&amp;gk=0"`)
}

// Rule 14: Bing's element ids are masked, and each one of 8 or more
// characters is hunted in the rest of its page, as is the hex suffix of a
// data-bubbleid value after a _. Other pages keep them.
func TestBingElementIDs(t *testing.T) {
	page := `<div data-anchor-id="a1B2c3D4e5F6g" class="x"><a data-bubbleid="inlinefacet_1_23F45A">x</a><i data-anchor-id='Zz9'></i>
<script>var ids=["a1B2c3D4e5F6g","inlinefacet_more_1_23F45A","other_23F45A","a_23F45"],h="<b data-bubbleid=\"facet_2_0B1C2D\">";
var t="inlinefacet_1_23F45A";</script>`
	other := `<p>a1B2c3D4e5F6g inlinefacet_1_23F45A other_23F45A</p>`
	out := run(t, Options{}, nil, Page{Name: "page", Body: []byte(page)}, Page{Name: "other", Body: []byte(other)})
	mustNotContain(t, out[0], "a1B2c3D4e5F6g", "23F45A", "0B1C2D")
	anchor, bubble := Mask("a1B2c3D4e5F6g"), Mask("inlinefacet_1_23F45A")
	mustContain(t, out[0], `data-anchor-id="`+anchor+`"`, `data-bubbleid="`+bubble+`"`, `data-anchor-id='Xx0'`,
		`["`+anchor+`","inlinefacet_more_1_00A00A","other_00A00A","a_23F45"]`, `data-bubbleid=\"`+Mask("facet_2_0B1C2D")+`\"`,
		`var t="`+bubble+`"`)
	if out[1] != other {
		t.Errorf("another page lost an element id: %s", out[1])
	}
}

// Rule 15: a data-id of 16 or more hex digits is masked, as on Mojeek's
// feedback links, and hunted in every page.
func TestHexDataID(t *testing.T) {
	id := "0123456789abcdef0123456789abcdef"
	page := `<a class="feedback" data-id="` + id + `">!</a><a data-id="0123abcd">x</a><a data-id="result-12">y</a>`
	other := `<p>` + id + `</p>`
	out := run(t, Options{}, nil, Page{Name: "mojeek", Body: []byte(page)}, Page{Name: "other", Body: []byte(other)})
	mustContain(t, out[0], `data-id="0000000000aaaaaa0000000000aaaaaa"`, `data-id="0123abcd"`, `data-id="result-12"`)
	mustContain(t, out[1], `<p>0000000000aaaaaa0000000000aaaaaa</p>`)
}

// Rule 16: an ALTCHA challenge is no longer exempt. Its salt, nonce,
// keyPrefix, keySignature and signature are masked and expiresAt becomes 0,
// so the challenge keeps its shape and stays valid JSON.
func TestAltchaChallenge(t *testing.T) {
	sig := strings.Repeat("9f8e7d6c", 8)
	ksig := strings.Repeat("1a2b3c4d", 8)
	c := `{"parameters":{"algorithm":"PBKDF2/SHA-256","cost":8000,"keyLength":32,"keyPrefix":"0f1e2d3c4b5a69788796a5b4c3d2e1f0",` +
		`"nonce":"a1b2c3d4e5f60718a1b2c3d4e5f60718","salt":"ffeeddccbbaa99887766554433221100","keySignature":"` + ksig + `","expiresAt":1764400000},` +
		`"signature":"` + sig + `"}`
	out := run(t, Options{}, nil, Page{Name: "challenge.json", Body: []byte(c)})[0]
	want := `{"parameters":{"algorithm":"PBKDF2/SHA-256","cost":8000,"keyLength":32,"keyPrefix":"` + Mask("0f1e2d3c4b5a69788796a5b4c3d2e1f0") + `",` +
		`"nonce":"` + Mask("a1b2c3d4e5f60718a1b2c3d4e5f60718") + `","salt":"` + Mask("ffeeddccbbaa99887766554433221100") + `","keySignature":"` + Mask(ksig) + `","expiresAt":0},` +
		`"signature":"` + Mask(sig) + `"}`
	if out != want {
		t.Errorf("challenge:\n%s\nwant:\n%s", out, want)
	}
	if !json.Valid([]byte(out)) {
		t.Error("the scrubbed challenge is not JSON")
	}
	// Without a key prefix, the same field names are not a challenge.
	plain := `{"signature":"` + sig[:20] + `","expiresAt":1764400000,"nonce":"abc"}`
	if out := run(t, Options{}, nil, Page{Name: "plain", Body: []byte(plain)})[0]; out != plain {
		t.Errorf("a page without a challenge changed:\n%s", out)
	}
}

// Rule 17: the JSON of every base64 block is scrubbed with the page's rules,
// with market and mkt as places that become en-us, and encoded again in the
// same alphabet. A shorter JSON gets spaces after it, so the block keeps
// its length; a longer one is encoded again whole.
func TestEncodedBlocks(t *testing.T) {
	std := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	raw := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	rawStd := func(s string) string { return base64.RawStdEncoding.EncodeToString([]byte(s)) }
	ig := "7A3F0E9B1C2D4E5F8A9B"
	settings := `{"vertical":"web","market":"de-at","IG":"` + ig + `"}`
	place := `{"city":"Westminster","lat":51.5012,"ip":"81.2.69.160"}`
	longer := `{"city":"Rome","n":1}`
	inRun := `{"mkt":"fr-fr","v":"web"}`
	notJSON := std("market=fr-fr; country=fr, and more text")
	page := `<div data-settings="` + std(settings) + `"></div><a href="/p?s=` + raw(place) + `&x=1">p</a>
<i data-l="` + std(longer) + `"></i><img src="/rp/AbCd` + rawStd(inRun) + `/Qq.png"><b data-x="` + notJSON + `"></b>
<html lang="en-AT"><p>News from Westminster.</p>`
	s := New(Options{})
	p := Page{Name: "blocks", Body: []byte(page)}
	s.Learn(p)
	b, err := s.Scrub(p)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	mustContain(t, out,
		`data-settings="`+std(`{"vertical":"web","market":"en-us","IG":"`+Mask(ig)+`"}`)+`"`,
		`/p?s=`+raw(`{"city":"Anytown","lat":0,"ip":"203.0.113.1"}`+strings.Repeat(" ", 10))+`&x=1"`,
		`data-l="`+std(`{"city":"Anytown","n":1}`)+`"`,
		`/rp/AbCd`+rawStd(`{"mkt":"en-us","v":"web"}`)+`/Qq.png"`,
		`data-x="`+notJSON+`"`,
		`lang="en-US"`, "News from "+Mask("Westminster")+".")
	if f, c := s.EncodedBlocks("blocks"); f != 4 || c != 4 {
		t.Errorf("EncodedBlocks = %d found, %d changed; want 4 and 4", f, c)
	}
	// A second scrub changes nothing.
	if again := run(t, Options{}, nil, Page{Name: "again", Body: b})[0]; again != out {
		t.Errorf("a second scrub changed the page:\n%s\n%s", out, again)
	}
	if n := EncodedBlocks(b); n != 4 {
		t.Errorf("EncodedBlocks(page) = %d, want 4", n)
	}
}

// Rule 17 for a block that goes on inside a longer run, from the M15 brief
// (step 0): more data follows its JSON within the run, and the JSON gets
// longer when it is scrubbed. "Paris" becomes "Anytown", two characters
// more, so everything after the JSON moves within the base64 groups. The
// block is encoded again whole: it decodes to the scrubbed JSON followed by
// the same bytes as before, and the text around the run stays.
func TestEncodedBlockInLongerRun(t *testing.T) {
	tail := []byte("\x00\x01 more data after the JSON \xfe\xff")
	before := append([]byte(`{"city":"Paris","mkt":"fr-fr","n":1}`), tail...)
	after := append([]byte(`{"city":"Anytown","mkt":"en-us","n":1}`), tail...)
	page := `<img src="/rp/AbCd` + base64.RawStdEncoding.EncodeToString(before) + `.png" alt="x"><p>News from Paris.</p>`
	s := New(Options{})
	p := Page{Name: "run", Body: []byte(page)}
	s.Learn(p)
	b, err := s.Scrub(p)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	mustContain(t, out, `<img src="/rp/AbCd`, `.png" alt="x"><p>News from `+Mask("Paris")+`.</p>`)
	start := strings.Index(out, "/rp/AbCd") + len("/rp/AbCd")
	end := strings.Index(out, ".png")
	got, err := base64.RawStdEncoding.DecodeString(out[start:end])
	if err != nil {
		t.Fatalf("the block does not decode any more: %v", err)
	}
	if !bytes.Equal(got, after) {
		t.Errorf("the block decodes to\n%q\nwant\n%q", got, after)
	}
	if f, c := s.EncodedBlocks("run"); f != 1 || c != 1 {
		t.Errorf("EncodedBlocks = %d found, %d changed; want 1 and 1", f, c)
	}
	if again := run(t, Options{}, nil, Page{Name: "again", Body: b})[0]; again != out {
		t.Errorf("a second scrub changed the page:\n%s\n%s", out, again)
	}
}

// The check after a scrub looks inside encoded blocks too.
func TestCheckLooksInBlocks(t *testing.T) {
	s := New(Options{})
	s.AddCookieValues("ABCDEFGHIJKLMNOP")
	body := `<div data-x="` + base64.StdEncoding.EncodeToString([]byte(`{"v":"ABCDEFGHIJKLMNOP","ip":"8.8.4.4"}`)) + `"></div>`
	err := s.Check(Page{Name: "p"}, []byte(body))
	if err == nil || !strings.Contains(err.Error(), "cookie value (16 chars) in the base64 block at byte 13") ||
		!strings.Contains(err.Error(), "1 address in the base64 block at byte 13") {
		t.Errorf("Check: %v", err)
	}
	if err != nil && strings.Contains(err.Error(), "8.8.4.4") {
		t.Errorf("Check names the address it found: %v", err)
	}
}

// Rule 18: the list of leftovers sees hex, values in one case and clocks
// near the capture, by the name before each. Masks and values outside the
// rules are not listed, and a value in a long run counts once.
func TestOpaqueKindsShortValues(t *testing.T) {
	capture := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	ts := strconv.FormatInt(capture.Add(-3*time.Hour).Unix(), 10)
	body := `<p>id:0123456789abcdef</p><a href="?qid=FEDCBA9876543210FFFF">x</a><script>low:"a1b2c3d4e5f6g7h8i9j0k";
t=` + ts + `;ms:` + ts + `123;us:` + ts + `123456;old=1000000000;n=` + ts + `1;
m="0000000000aaaaaa";few="abababab12121212";mixed="Mixed1Case2Value3Here4";w="abcdefghijklmnopqrstuvwxyz";
r="q8ZtR2vLm5XwB7nKp3YcH9sJd4FgT6aE1uQoW0iV";up="A1B2C3D4E5F6G7H8J9K0";</script>`
	got := OpaqueKinds([]byte(body), capture)
	var s []string
	for _, k := range got {
		s = append(s, k.String())
	}
	if want := "1x id, 1x low, 1x ms, 1x qid, 1x r, 1x t, 1x up, 1x us"; strings.Join(s, ", ") != want {
		t.Errorf("OpaqueKinds = %q, want %q", strings.Join(s, ", "), want)
	}
	// With no capture time, clocks are not listed.
	if got := OpaqueKinds([]byte(`t=`+ts+`;`), time.Time{}); len(got) != 0 {
		t.Errorf("no capture time: %v", got)
	}
}
