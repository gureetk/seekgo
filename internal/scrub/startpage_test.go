// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Startpage rules of the M15 brief (step 0). Every page here is made up,
// except in TestStartpageRulesSeeCommittedPages.

// spMarker makes a page a Startpage page.
const spMarker = `<script src="https://cdn.startpage.com/sp/cdn/main.js"></script>`

// madeFrom returns n made-up characters from abc that look random, from a
// fixed seed. abc has 64 characters.
func madeFrom(abc string, seed uint32, n int) string {
	b := make([]byte, n)
	x := seed*2654435761 + 1
	for i := range b {
		x = x*1664525 + 1013904223
		b[i] = abc[x>>26]
	}
	return string(b)
}

// made is madeFrom with letters, digits, _ and -.
func made(seed uint32, n int) string {
	return madeFrom("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-", seed, n)
}

// madeHex is madeFrom with lower-case hex digits.
func madeHex(seed uint32, n int) string {
	return madeFrom(strings.Repeat("0123456789abcdef", 4), seed, n)
}

// mustMask checks that each value is gone from body and its mask is there.
func mustMask(t *testing.T, body string, values ...string) {
	t.Helper()
	for _, v := range values {
		if strings.Contains(body, v) {
			t.Errorf("still has a %d-character value %.12q…", len(v), v)
		}
		if !strings.Contains(body, Mask(v)) {
			t.Errorf("missing the mask of a %d-character value %.12q…", len(v), v)
		}
	}
}

// Long per-request values by name, at any length from 8, in fields and
// attributes, on any page; and hunted in every other page.
func TestStartpageKeys(t *testing.T) {
	vals := []string{made(1, 300), made(2, 64), made(3, 120), made(4, 90), made(5, 48), made(6, 115), made(7, 115), made(8, 40)}
	page := `<script>var c={"thash":"` + vals[0] + `","imp_thash":"` + vals[1] + `",impressionToken:'` + vals[2] +
		`',"airfind":"` + vals[3] + `","ee_token":"` + vals[4] + `","callback_sc":"` + vals[5] + `","search_sc":"` + vals[6] + `"};
x.thash = "Ab1Cd2E";var d={\"thash\":\"` + vals[1] + `\"};</script><div data-thash="` + vals[7] + `"></div>`
	other := `<p>` + vals[2] + `</p>`
	out := run(t, Options{}, nil, Page{Name: "sp", Body: []byte(page)}, Page{Name: "other", Body: []byte(other)})
	mustMask(t, out[0], vals...)
	mustContain(t, out[0], `x.thash = "Ab1Cd2E"`) // under 8 characters
	mustMask(t, out[1], vals[2])
}

// The spch, payload and sc parameters, at any length from 8, with every
// separator. Other engines' pages keep theirs: Mojeek names engines in sc.
func TestStartpageParams(t *testing.T) {
	sc, spch, payload := made(10, 30), made(11, 200), made(12, 300)
	page := spMarker + `<a href="/sp/search?query=rust&amp;sc=` + sc + `&amp;spch=` + spch + `">2</a>
<script>u="/sp/search?page=2&sc=` + sc + `&payload=` + payload + `";</script><a href="/sp/search?sc=Abc1234&page=3">short</a>`
	mojeek := `<a href="/search?q=rust+programming&amp;sc=Startpage">Startpage</a>`
	out := run(t, Options{}, nil, Page{Name: "sp", Body: []byte(page)}, Page{Name: "mojeek", Body: []byte(mojeek)})
	mustMask(t, out[0], sc, spch, payload)
	mustContain(t, out[0], `/sp/search?sc=Abc1234&page=3`)
	if out[1] != mojeek {
		t.Errorf("Mojeek's page changed:\n%s", out[1])
	}
}

// Ids and tokens in the page data of a Startpage page, at any length from
// 6. A plain word stays, and so does every value on another engine's page.
func TestStartpageIDs(t *testing.T) {
	ids := []string{made(20, 36), made(21, 12), "Ab12Cd", made(22, 20), "0f9e8d7c6b5a", "zz9yy8"}
	data := `{"render":{"request_id":"` + ids[0] + `","feedback_token":"` + ids[1] + `","impressionId":"` + ids[2] +
		`","page_sc":"` + ids[3] + `","result_hash":"` + ids[4] + `","click_nonce":"` + ids[5] +
		`","kind_id":"organic","layoutId":"web-google","sessionToken":"Short","mainId":"abc12"}}`
	page := spMarker + `<script>React.createElement(UIStartpage.AppSerpWeb, ` + data + `)</script>`
	other := `<script>var s={"result_hash":"0f9e8d7c6b5a","layout_hash":"Ab12Cd34Ef"};</script>`
	out := run(t, Options{}, nil, Page{Name: "sp", Body: []byte(page)}, Page{Name: "other", Body: []byte(other)})
	mustMask(t, out[0], ids...)
	mustContain(t, out[0], `"kind_id":"organic","layoutId":"web-google","sessionToken":"Short","mainId":"abc12"`)
	// The other page has the same hex value, which was hunted there too.
	mustContain(t, out[1], `"result_hash":"`+Mask(ids[4])+`","layout_hash":"Ab12Cd34Ef"`)
}

// The request time becomes 0, quoted or bare, and every two-letter country
// in the page data becomes US in its own case. A country found this way is
// rewritten in market tags and cc parameters of every page.
func TestStartpageTimeAndCountry(t *testing.T) {
	page := spMarker + `<script>{"request_time":1764400000.123,"meta":{"request_time":"1764400000.98"},"country_code":"GB",` +
		`"userCountry":"de","countryName":"Germany","country_hint":"USA"}</script>`
	other := `<html lang="en-GB"><a href="/x?q=1&cc=DE">x</a><p>{"request_time":1764400000}</p>`
	out := run(t, Options{}, nil, Page{Name: "sp", Body: []byte(page)}, Page{Name: "other", Body: []byte(other)})
	mustContain(t, out[0], `{"request_time":0,"meta":{"request_time":"0"},"country_code":"US","userCountry":"us",`+
		`"countryName":"Germany","country_hint":"USA"}`)
	mustContain(t, out[1], `lang="en-US"`, `cc=US`, `{"request_time":1764400000}`)
}

// Any other long random value on a Startpage page is masked, apart from an
// inline picture, a slug of words and a static file name. Values with low
// entropy or without a digit stay, and so does every value on another
// engine's page.
func TestStartpageLongValues(t *testing.T) {
	r := made(30, 64)
	// Base64 without + or /, so the picture holds one long run.
	pic := "data:image/png;base64," + madeFrom("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789xy", 31, 80) + "=="
	slug := "a1b2-c3d4-e5f6-g7h8-i9j0-k1l2-m3n4-o5p6-q7r8"
	asset := made(32, 48)
	low := strings.Repeat("ab12", 12)
	noDigit := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOP"
	for _, v := range []string{r, slug, asset} {
		if entropy(v) < minSPEntropy {
			t.Fatalf("made-up value %.12q… has entropy %.2f", v, entropy(v))
		}
	}
	page := spMarker + `<div data-x="` + r + `"></div><img src="` + pic + `"><a href="/blog/` + slug +
		`">b</a><script src="/sp/cdn/` + asset + `.js"></script><p>` + low + ` ` + noDigit + `</p>`
	other := `<div data-x="` + made(33, 64) + `"></div>`
	out := run(t, Options{}, nil, Page{Name: "sp", Body: []byte(page)}, Page{Name: "other", Body: []byte(other)})
	mustMask(t, out[0], r)
	mustContain(t, out[0], pic, "/blog/"+slug+`"`, "/sp/cdn/"+asset+".js", low+" "+noDigit)
	if out[1] != other {
		t.Errorf("another engine's page changed:\n%s", out[1])
	}
}

// An Anubis challenge: its time becomes a fixed one, and its id, data and
// hashes are masked and hunted. Its rules, method and the User-Agent stay.
func TestAnubisChallenge(t *testing.T) {
	id := "3f2a9c1e-5b7d-4e8a-9c21-7d4e5f6a8b90"
	data, hash := madeHex(40, 128), "9f8e7d6c5b4a3210"
	ua := "Mozilla/5.0 (X11; Linux x86_64; rv:159.0) Gecko/20100101 Firefox/159.0"
	page := `<script id="anubis_version" type="application/json">"v1.26.4"</script>` +
		`<script id="anubis_challenge" type="application/json">{"rules":{"algorithm":"fast","difficulty":4},` +
		`"challenge":{"issuedAt":"2026-11-30T05:12:34.567890123Z","metadata":{"User-Agent":"` + ua + `"},"id":"` + id +
		`","method":"fast","randomData":"` + data + `","policyRuleHash":"` + hash + `","difficulty":4,"spent":false}}
</script><p>` + id + `</p>`
	out := run(t, Options{}, nil, Page{Name: "anubis", Body: []byte(page)})[0]
	mustMask(t, out, id, data, hash)
	mustContain(t, out, `"issuedAt":"`+ChallengeTime+`"`, `{"rules":{"algorithm":"fast","difficulty":4}`,
		`"User-Agent":"`+ua+`"`, `"method":"fast"`, `"difficulty":4,"spent":false`, `"v1.26.4"`, `<p>`+Mask(id)+`</p>`)
	mustNotContain(t, out, "05:12:34")
}

// Anonymous View links: ep, ek and ekdata are masked at any length, in the
// markup and in the page data, and hunted in every page. The first label of
// the host becomes us-browse, whatever site it named.
func TestAnonymousViewLinks(t *testing.T) {
	ep, ek, ekdata := madeHex(50, 300), made(51, 20), madeHex(52, 200)
	ep2, ekdata2 := madeHex(53, 280), madeHex(54, 180)
	page := spMarker + `<a href="https://eu2-browse.startpage.com/av/proxy?ep=` + ep + `&amp;ek=` + ek + `&amp;ekdata=` + ekdata +
		`&amp;sc=` + made(55, 115) + `">Anonymous View</a><script>{"anonViewUrl":"https:\/\/eu2-browse.startpage.com\/av\/proxy?ep=` +
		ep2 + `&ek=Ab1&ekdata=` + ekdata2 + `","other":"https://www.startpage.com/sp/search"}</script>`
	relative := `<a href="/av/proxy?ek=Zz9&ekdata=` + ekdata + `">x</a><p>` + ep + `</p>`
	out := run(t, Options{}, nil, Page{Name: "sp", Body: []byte(page)}, Page{Name: "relative", Body: []byte(relative)})
	mustMask(t, out[0], ep, ek, ekdata, ep2, ekdata2, "Ab1")
	mustContain(t, out[0], `href="https://us-browse.startpage.com/av/proxy?ep=`, `"https:\/\/us-browse.startpage.com\/av\/proxy?ep=`,
		`"https://www.startpage.com/sp/search"`)
	mustNotContain(t, out[0], "eu2-browse")
	mustContain(t, out[1], `/av/proxy?ek=Xx0&ekdata=`+Mask(ekdata), `<p>`+Mask(ep)+`</p>`)
}

// Startpage's hsrc input names the search box that sent a search; it is
// not a token. Its sc input is.
func TestStartpageHiddenInputs(t *testing.T) {
	sc := made(60, 115)
	page := `<form><input type="hidden" name="hsrc" value="v2-header"/><input type="hidden" name="sc" value="` + sc +
		`"/><input type="hidden" name="lui" value="english"/></form>`
	out := run(t, Options{}, nil, Page{Name: "sp", Body: []byte(page)})[0]
	mustMask(t, out, sc)
	mustContain(t, out, `name="hsrc" value="v2-header"`, `name="lui" value="english"`)
}

// The rules see the committed Startpage pages: each one finds values there,
// and all of them are masks already. TestRepoTestdataRescrub shows that
// scrubbing those pages again changes nothing; this test shows that the
// rules are not idle on them.
func TestStartpageRulesSeeCommittedPages(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "startpage")
	for _, c := range []struct {
		file          string
		values, fixes int // at least
	}{
		{"home.plain.html", 4, 2},
		{"web_results.plain.html", 60, 2},
		{"web_page2.plain.html", 60, 2},
		{"web_none.plain.html", 3, 2},
		{"web_results_anubis.plain.html", 3, 1},
	} {
		b, err := os.ReadFile(filepath.Join(dir, c.file))
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		values, fixes := 0, 0
		startpageValues(s, func(v span) {
			values++
			if isSecret(v.text(s)) {
				t.Errorf("%s: a value at byte %d is not masked", c.file, v.start)
			}
		})
		eachStartpageFix(s, func(f fix) {
			fixes++
			if f.text(s) != f.repl {
				t.Errorf("%s: a value at byte %d is not its fixed value", c.file, f.start)
			}
		})
		if values < c.values || fixes < c.fixes {
			t.Errorf("%s: the rules found %d values and %d fixed values, want at least %d and %d", c.file, values, fixes, c.values, c.fixes)
		}
	}
}
