// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The rules added by the M8 brief (step 0). Every page here is made up.

// Rule 1: place fields get fixed values, not masks.
func TestPlaceFixedValues(t *testing.T) {
	body := `<script>var loc={postal_code:"SW1A 1AA",postalCode:"75008",city:"Westminster",state:"NSW",province:"ONT",region_code:"BY",
header_country:"GB",countryCode:"fr",Region:"DE",RevIpCC:"de",user_location_label:"Westminster, GB",location_label:"Paris, FR"};
var pos={"lat":-33.8688,"long":151.2093,latitude:"48.8566"};</script>
<div id="g_EfLoc" data-lat="-33.8688" data-lon="151.2093" data-disp="Sydney, New South Wales"></div>`
	out := run(t, Options{}, nil, Page{Name: "places", Body: []byte(body)})[0]
	mustContain(t, out,
		`postal_code:"00000",postalCode:"00000",city:"Anytown",state:"XX",province:"XX",region_code:"XX"`,
		`header_country:"US",countryCode:"us",Region:"US",RevIpCC:"us",user_location_label:"Anytown, US",location_label:"Anytown, US"`,
		`{"lat":0,"long":0,latitude:"0"}`,
		`data-lat="0" data-lon="0" data-disp="Anytown, US"`)
	mustNotContain(t, out, "Westminster", "SW1A", "75008", "Sydney", "Paris", "33.8", "151.")

	// A country field that holds no two-letter code is not a country.
	out = run(t, Options{}, nil, Page{Name: "other", Body: []byte(`{header_country:"all",Region:"USA"}`)})[0]
	mustContain(t, out, `{header_country:"all",Region:"USA"}`)
}

func TestPlaceFieldsCaseInsensitive(t *testing.T) {
	body := `<script>var loc={City:"Westminster",PostalCode:"75008",CountryCode:"GB",COUNTRY_CODE:"fr",region:"de",REGION:"DE",State:"NSW",PROVINCE:"ONT",User_Location_Label:"Paris, FR"};</script>`
	other := `<p>News from Westminster and Paris.</p><html lang="en-GB">`
	out := run(t, Options{}, nil, Page{Name: "places", Body: []byte(body)}, Page{Name: "other", Body: []byte(other)})
	mustContain(t, out[0],
		`City:"Anytown",PostalCode:"00000",CountryCode:"US",COUNTRY_CODE:"us",region:"us",REGION:"US",State:"XX",PROVINCE:"XX",User_Location_Label:"Anytown, US"`)
	mustNotContain(t, out[0], "Westminster", "75008", "Paris")
	mustContain(t, out[1], `lang="en-US"`)
	mustNotContain(t, out[1], "Westminster", "Paris")

	// Today's value checks still hold regardless of name case.
	for _, in := range []string{
		`{State:"success",State:"ca",CountryCode:"USA",region:"all"}`,
	} {
		if got := run(t, Options{}, nil, Page{Name: "p", Body: []byte(in)})[0]; got != in {
			t.Errorf("%s became %s", in, got)
		}
	}
}

func TestTimeZoneFields(t *testing.T) {
	body := `<script>var cfg={timezone:"Europe/Berlin",TimeZone:"America/Argentina/Buenos_Aires",time_zone:"America/New_York",` +
		`TIME_ZONE:"America/Port-au-Prince",tz:"Asia/Ho_Chi_Minh",TZ:"Africa/Dar_es_Salaam",tzid:"Pacific/Honolulu",TZID:"Etc/GMT+5"};</script>`
	out := run(t, Options{}, nil, Page{Name: "tz", Body: []byte(body)})[0]
	want := `<script>var cfg={timezone:"Etc/UTC",TimeZone:"Etc/UTC",time_zone:"Etc/UTC",` +
		`TIME_ZONE:"Etc/UTC",tz:"Etc/UTC",TZ:"Etc/UTC",tzid:"Etc/UTC",TZID:"Etc/UTC"};</script>`
	if out != want {
		t.Errorf("got  %s\nwant %s", out, want)
	}
	// A second scrub changes nothing and learns nothing.
	s := New(Options{})
	s.Learn(Page{Name: "tz", Body: []byte(body)})
	if len(s.places) != 0 || len(s.countries) != 0 {
		t.Errorf("learned from time zone fields: places %v, countries %v", s.places, s.countries)
	}
	if again := run(t, Options{}, nil, Page{Name: "tz", Body: []byte(out)})[0]; again != out {
		t.Errorf("second scrub changed: %s", again)
	}
	// Look-alikes stay: Europe alone, short/invalid names, too many parts, other field names.
	for _, in := range []string{
		`{timezone:"Europe"}`,
		`{tz:"UTC",tzid:"local"}`,
		`{timezone:"text/html"}`,
		`{tzid:"America/Indiana/Indianapolis/Extra"}`,
		`{tz:"12/34"}`,
		`{other:"Europe/Berlin"}`,
	} {
		if got := run(t, Options{}, nil, Page{Name: "p", Body: []byte(in)})[0]; got != in {
			t.Errorf("%s became %s", in, got)
		}
	}
}

func TestURLDateClock(t *testing.T) {
	cases := []struct{ in, want string }{
		{`<a href="/search?q=x&amp;StartDate=11%2F29%2F2026+14%3A35%3A12&amp;EndDate=11%2F29%2F2026+15%3A00%3A00&amp;IsApplied=False">x</a>`,
			`<a href="/search?q=x&amp;StartDate=01%2F01%2F2026+00%3A00%3A00&amp;EndDate=01%2F01%2F2026+00%3A00%3A00&amp;IsApplied=False">x</a>`},
		{`<a href="/search?StartDate=11%2f29%2f2026+14%3a35%3a12&amp;EndDate=11%2f29%2f2026+15%3a00%3a00">x</a>`,
			`<a href="/search?StartDate=01%2f01%2f2026+00%3a00%3a00&amp;EndDate=01%2f01%2f2026+00%3a00%3a00">x</a>`},
		{`<a href="/x?t=07%2F04%2F2025%2009%3A10%3A11&a=1">x</a>`,
			`<a href="/x?t=01%2F01%2F2026%2000%3A00%3A00&a=1">x</a>`},
		{`<a href="/x?d=07/04/2025+09:10:11&a=1">x</a>`,
			`<a href="/x?d=01/01/2026+00:00:00&a=1">x</a>`},
		{`<a href="/x?d=07/04/2025%2009:10:11">x</a>`,
			`<a href="/x?d=01/01/2026%2000:00:00">x</a>`},
	}
	for _, c := range cases {
		got := run(t, Options{}, nil, Page{Name: "p", Body: []byte(c.in)})[0]
		if got != c.want {
			t.Errorf("%s\n got  %s\n want %s", c.in, got, c.want)
		}
		if again := run(t, Options{}, nil, Page{Name: "p", Body: []byte(got)})[0]; again != got {
			t.Errorf("second scrub changed %s to %s", got, again)
		}
	}
	// Look-alikes stay: parameter that only starts like a date, date without time, prefixed value.
	for _, in := range []string{
		`<a href="/x?d=11%2F29%2F2026+14%3A35%3A12extra&a=1">x</a>`,
		`<a href="/x?d=07/04/2025+09:10:11.123">x</a>`,
		`<a href="/x?d=11%2F29%2F2026">x</a>`,
		`<a href="/x?d=prefix11%2F29%2F2026+14%3A35%3A12">x</a>`,
	} {
		if got := run(t, Options{}, nil, Page{Name: "p", Body: []byte(in)})[0]; got != in {
			t.Errorf("%s became %s", in, got)
		}
	}
}

// Rule 2: a field's value counts only when it is a quoted string or a bare
// number. A bare word is code.
func TestBareWordIsCode(t *testing.T) {
	body := `<script>f={ma:!!(t.bv&2),cc:t.cc,cid:t.cid,ct:t.ct,mid:t.mid};g={impressionGuid:e,traceId:u,city:i.city,state:r?"a":"b"};
h={IG:123456789012,cid:-0.5,EventID:"Aa1Bb2Cc3Dd4"};</script>`
	out := run(t, Options{}, nil, Page{Name: "code", Body: []byte(body)})[0]
	mustContain(t, out, `cc:t.cc,cid:t.cid,ct:t.ct`, `impressionGuid:e,traceId:u,city:i.city,state:r?`,
		`IG:000000000000`, `EventID:"Aa0Aa0Aa0Aa0"`)
}

// Rule 3: token values under 8 characters stay, in fields and in URL
// parameters. Hidden form inputs keep their any-length rule.
func TestShortTokensStay(t *testing.T) {
	body := `<script>var ig='';if(x!=="IG="){ig='IG='+_G.IG};c={cid:"ab12",sid:"Abc1234",IG:"Abc12345"};</script>
<a href="/search?q=x&amp;cvid=1A2b&amp;sid=Zz9Yy8Xx&IG=Qq7">x</a>
<form><input type="hidden" name="vqd" value="4-12"><input type="hidden" name="sid" value="a1"></form>`
	out := run(t, Options{}, nil, Page{Name: "short", Body: []byte(body)})[0]
	mustContain(t, out, `ig='IG='+_G.IG`, `cid:"ab12",sid:"Abc1234",IG:"Aaa00000"`,
		`cvid=1A2b&amp;sid=Xx0Xx0Xx&IG=Qq7`,
		`name="vqd" value="0-00"`, `name="sid" value="a0"`)
}

// Rule 4: state, province and region_code count only for 2 or 3
// upper-case letters, and are never learned as place names.
func TestStateFields(t *testing.T) {
	bing := `<script>t.fire(f,{image:r,state:"success"});t.fire(o,{state:"failed",x:1});s={state:"ca",province:"Ontario",region_code:"Bayern"};
p={state:"NSW"};</script><p>Failed to load. Success! NSW news, Ontario and Bayern.</p>`
	out := run(t, Options{}, nil, Page{Name: "bing", Body: []byte(bing)})[0]
	mustContain(t, out, `state:"success"`, `state:"failed"`, `state:"ca",province:"Ontario",region_code:"Bayern"`,
		`p={state:"XX"}`, `<p>Failed to load. Success! NSW news, Ontario and Bayern.</p>`)

	s := New(Options{})
	s.Learn(Page{Name: "bing", Body: []byte(bing)})
	if len(s.places) != 0 || len(s.countries) != 0 {
		t.Errorf("learned from state fields: places %v, countries %v", s.places, s.countries)
	}
}

// Rule 5: the scrubber's own fixed values are never learned as places or
// countries.
func TestFixedValuesNotLearned(t *testing.T) {
	scrubbed := `<script>loc={postal_code:"00000",city:"Anytown",state:"XX",header_country:"US",user_location_label:"Anytown, US"};
_G={Region:"us",RevIpCC:"US"};</script><div id="g_EfLoc" data-lat="0" data-lon="0" data-disp="Anytown, US"></div>
<span class="js-loc-chooser">Anytown, US - detected automatically</span><a data-cc="us">x</a>`
	other := `<p>Anytown Hardware, 00000 and XX-large; cc=XX and en-XX.</p>`
	s := New(Options{})
	for _, b := range []string{scrubbed, other} {
		s.Learn(Page{Name: "p", Body: []byte(b)})
	}
	if len(s.places) != 0 || len(s.countries) != 0 {
		t.Errorf("learned fixed values: places %v, countries %v", s.places, s.countries)
	}
	out := run(t, Options{}, nil, Page{Name: "scrubbed", Body: []byte(scrubbed)}, Page{Name: "other", Body: []byte(other)})
	if out[0] != scrubbed || out[1] != other {
		t.Errorf("a scrubbed page changed:\n%s\n%s", out[0], out[1])
	}
}

// Rule 7: in every URL that contains /ck/a?, the value of p is masked, and
// the same value in every other page too.
func TestBingClickP(t *testing.T) {
	p := "1b2c3d4e5f6a7b8cJmltdHM9MTc2NDM3NDQwMA"
	results := `<a href="https://www.bing.com/ck/a?!&amp;&amp;p=` + p + `&amp;ptn=3&amp;ver=2&amp;u=a1aHR0cHM6Ly93d3c&amp;ntb=1">r</a>
<a href="/ck/a?!&&p=Ab12&u=x">short</a><a href="/search?q=x&p=9f8e7d6c5b4a3210&first=11">page</a>`
	other := `<script>var last="` + p + `";</script>`
	out := run(t, Options{}, nil, Page{Name: "results", Body: []byte(results)}, Page{Name: "other", Body: []byte(other)})
	mustNotContain(t, out[0], p)
	mustContain(t, out[0], `/ck/a?!&amp;&amp;p=`+Mask(p)+`&amp;ptn=3&amp;ver=2&amp;u=a1aHR0cHM6Ly93d3c&amp;ntb=1"`,
		`/ck/a?!&&p=Ab12&u=x`, `/search?q=x&p=9f8e7d6c5b4a3210&first=11`)
	mustContain(t, out[1], `var last="`+Mask(p)+`"`)
}

// Rule 8: every nonce attribute is masked, and every other place the same
// value stands in that page. Other pages keep it.
func TestNonceAttr(t *testing.T) {
	n := "Zm9vYmFyYmF6cXV4MTIz"
	page := `<script nonce="` + n + `">var a=1;</script><style nonce='n0nce-2-Abc'></style>
<script>_w.nonce="` + n + `";t.setAttribute("nonce",o);x="<script nonce=\"` + n + `\">";</script><meta name="url-cloak-nonce" content="">`
	other := `<p>` + n + `</p>`
	out := run(t, Options{}, nil, Page{Name: "page", Body: []byte(page)}, Page{Name: "other", Body: []byte(other)})
	m := Mask(n)
	mustNotContain(t, out[0], n, "n0nce-2-Abc")
	mustContain(t, out[0], `<script nonce="`+m+`">`, `<style nonce='x0xaa-0-Aaa'>`, `_w.nonce="`+m+`"`,
		`t.setAttribute("nonce",o)`, `x="<script nonce=\"`+m+`\">"`, `<meta name="url-cloak-nonce" content="">`)
	if out[1] != other {
		t.Errorf("another page lost the nonce value: %s", out[1])
	}
}

// Rule 9: the token after /go/v1/ is masked up to the next quote, ? or #.
func TestGoToken(t *testing.T) {
	tok := "AbCdEf0123456789-_QrStUv/WxYz9876"
	body := `<a href="/go/v1/` + tok + `?r=1">a</a><a href='https://search.brave.com/go/v1/` + tok + `#top'>b</a>
<script>u:"https:\/\/search.brave.com\/go\/v1\/Zz9Yy8Xx7Ww6Vv5Uu4",m=(t,e,r)=>"/go/v1/".concat(t,"?"),p==="/go/v1"</script>
<p>see ` + tok + `</p>`
	out := run(t, Options{}, nil, Page{Name: "brave", Body: []byte(body)})[0]
	m := Mask(tok)
	mustNotContain(t, out, tok, "Zz9Yy8Xx7Ww6Vv5Uu4")
	mustContain(t, out, `href="/go/v1/`+m+`?r=1"`, `href='https://search.brave.com/go/v1/`+m+`#top'`,
		`\/go\/v1\/Xx0Xx0Xx0Xx0Xx0Xx0"`, `"/go/v1/".concat(t,"?"),p==="/go/v1"`, `<p>see `+m+`</p>`)
}

// Rule 10: OpaqueKinds lists the long random-looking values left in a page,
// by the name before them. Masks, words and patterns are not listed.
func TestOpaqueKinds(t *testing.T) {
	r1 := "q8ZtR2vLm5XwB7nKp3YcH9sJd4FgT6aE1uQoW0iV"  // 40 characters
	r2 := "Ux3Pk9Lm2Nq7Rs5Tv8Wy1Za4Bc6De0Fg+Hj/Kl=Mn" // 41
	body := `<img data-src="` + r1 + `"><script>token:"` + r2 + `",token: '` + r1 + `';</script>
<p>` + r2 + `</p><p>` + Mask(r1) + `</p><p>` + strings.Repeat("ab12", 12) + `</p>
<p>abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ</p><p>q8ZtR2vLm5XwB7nKp3YcH9sJd4FgT6aE1uQoW0i</p>`
	got := OpaqueKinds([]byte(body), time.Time{})
	var s []string
	for _, k := range got {
		s = append(s, k.String())
	}
	if want := "2x token, 1x ?, 1x data-src"; strings.Join(s, ", ") != want {
		t.Errorf("OpaqueKinds = %q, want %q", strings.Join(s, ", "), want)
	}
	if got := OpaqueKinds([]byte(ordinary), time.Time{}); len(got) != 0 {
		t.Errorf("ordinary text: %v", got)
	}
}

// Rule 6: scrubbing the committed fixtures again changes nothing. This is
// the test that shows the rules hold on real pages. All the pages are
// learned first, as one run, as in fetchfixtures. Hand-made files (with
// _synthetic in the name) were never captured, so they are left out: the
// made-up challenge needs its hex values as written. A failure names the
// file and the byte offset only, because CI logs are as public as the repo.
//
// It is skipped under the race detector, where it takes about two minutes:
// the scrubber runs nothing at the same time, so -race finds nothing here.
// CI's base-set job ("base set (go.mod, Go 1.24), vet and test") runs it
// with go test ./..., without -race.
func TestRepoTestdataRescrub(t *testing.T) {
	if raceEnabled {
		t.Skip("skipped under -race; CI's base-set job runs it without -race")
	}
	root := filepath.Join("..", "..", "testdata")
	var pages []Page
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == "README.md" || strings.Contains(d.Name(), "_synthetic") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		pages = append(pages, Page{Name: rel, Body: b})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) < 20 {
		t.Fatalf("found %d files under %s", len(pages), root)
	}
	s := New(Options{})
	for _, p := range pages {
		s.Learn(p)
	}
	if len(s.tokens) != 0 || len(s.places) != 0 || len(s.countries) != 0 {
		t.Errorf("learned from committed pages: %d token values, %d places, %d countries", len(s.tokens), len(s.places), len(s.countries))
	}
	for _, p := range pages {
		out, err := s.Scrub(p)
		if err != nil {
			t.Errorf("%s: %v", p.Name, err)
			continue
		}
		if string(out) != string(p.Body) {
			i := 0
			for i < len(out) && i < len(p.Body) && out[i] == p.Body[i] {
				i++
			}
			t.Errorf("%s: a second scrub changes it, first at byte %d (%d bytes before, %d after)", p.Name, i, len(p.Body), len(out))
		}
	}
}
