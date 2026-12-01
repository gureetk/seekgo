// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"encoding/base64"
	"strings"
	"testing"
)

// b64 is s in base64, without its padding.
func b64(s string) string {
	return strings.TrimRight(base64.StdEncoding.EncodeToString([]byte(s)), "=")
}

// The shapes of the M17 brief (step 6). Every number and value here is
// made up.

func TestGeoPairField(t *testing.T) {
	cases := []struct{ in, want string }{
		// Brave's shape: a bare name, x between the numbers.
		{`{units:"metric",useLocation:false,geoLocation:"12.345x-67.890",geoLocationSource:"ip"}`,
			`{units:"metric",useLocation:false,geoLocation:"0x0",geoLocationSource:"ip"}`},
		{`{"geoLocation":"12.345,-67.890"}`, `{"geoLocation":"0,0"}`},
		{`{"geoLocation": "12.345, -67.890"}`, `{"geoLocation": "0, 0"}`},
		{`{'GEO_point':'+12.3;45.6'}`, `{'GEO_point':'0;0'}`},
		{`{\"userLatLng\":\"12.345|67.8\"}`, `{\"userLatLng\":\"0|0\"}`},
		{`{latlon:"-12.34 -56.78"}`, `{latlon:"0 0"}`},
		{`x={coordinates:"12.34X56.78"}`, `x={coordinates:"0X0"}`},
		{`v.geo = "12.345x67.890";`, `v.geo = "12.345x67.890";`}, // not a field: after a dot
		{`;geo = "12.345x67.890";`, `;geo = "0x0";`},
	}
	for _, c := range cases {
		got := run(t, Options{}, nil, Page{Name: "p", Body: []byte(c.in)})[0]
		if got != c.want {
			t.Errorf("%s\n got  %s\n want %s", c.in, got, c.want)
		}
	}
}

func TestGeoPairLeavesOthers(t *testing.T) {
	for _, in := range []string{
		`{geoLocationSource:"ip"}`,                               // not numbers
		`{geoZoom:"12.5"}`,                                       // one number
		`{geoLabel:"12.3x45.6 Town"}`,                            // more than the pair
		`{geoBox:"12.3x45.6x7.8"}`,                               // three numbers
		`{geoPair:"12x45"}`,                                      // no decimals
		`{geoRatio:"12.3:45.6"}`,                                 // another separator
		`{size:"12.345x67.890"}`,                                 // another name: reported, not masked
		`{"location_geolocation_help":"Enable <b>Location</b>"}`, // Brave's help text
	} {
		if got := run(t, Options{}, nil, Page{Name: "p", Body: []byte(in)})[0]; got != in {
			t.Errorf("%s became %s", in, got)
		}
	}
}

func TestGeoPairInEncodedBlock(t *testing.T) {
	blk := b64(`{"vertical":"web","geoLocation":"12.345x-67.890"}`)
	got := run(t, Options{}, nil, Page{Name: "p", Body: []byte(`<div data-x="` + blk + `"></div>`)})[0]
	if want := b64(`{"vertical":"web","geoLocation":"0x0"}`); !strings.Contains(got, want) {
		t.Errorf("got %s, want the block %s", got, want)
	}
}

func TestCoordPairs(t *testing.T) {
	body := `{size:"12.34x56.78",ratio:'1.50:2.00',center:"45.12,-120.55",far:"95.12,10.00",` +
		`wide:"12.34x190.00",short:"12.3x45.6",a:"-12.34 | 56.78",b:"12.34x56.78',c:12.34x56.78,` +
		`geoLocation:"0x0",d:\"12.34;56.78\",e:"12.34x56.78x1.00"}`
	got := CoordPairs([]byte(body))
	want := []OpaqueKind{{"a", 1}, {"center", 1}, {"d", 1}, {"size", 1}}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got %v, want %v", got, want)
			break
		}
	}
	if got := CoordPairs([]byte(`{geoLocation:"0x0",w:"1920x1080"}`)); len(got) != 0 {
		t.Errorf("got %v for a page without pairs", got)
	}
}

// Bing's request identifiers in the five shapes of the brief, and the
// same values elsewhere in another page.
func TestBingDottedAndDataTokens(t *testing.T) {
	const (
		rguid   = "0f1e2d3c4b5a69788796a5b4c3d2e1f0"
		convID  = "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"
		convSig = "Qm9ndXNWYWx1ZUZvclRoZVRlc3QxMjM0NTY3OA=="
	)
	page := `<script>_G.RGUID="` + rguid + `";CopilotSearchInitParams.convId = "` + convID +
		`";CopilotSearchInitParams.convSig = '` + convSig + `';</script>` +
		`<data id="convId" value="` + convID + `"></data><data id="convSig" value="` + convSig + `"></data>`
	other := `<a href="/search?q=x&amp;rg=` + rguid + `&amp;c=` + convID + `">x</a><p>` + convSig + `</p>`
	out := run(t, Options{}, nil, Page{Name: "a", Body: []byte(page)}, Page{Name: "b", Body: []byte(other)})
	for i, o := range out {
		for _, v := range []string{rguid, convID, convSig} {
			if strings.Contains(o, v) {
				t.Errorf("page %d still holds %s:\n%s", i, v, o)
			}
		}
	}
	mustContain(t, out[0], `_G.RGUID="`+Mask(rguid)+`"`, `.convId = "`+Mask(convID)+`"`,
		`.convSig = '`+Mask(convSig)+`'`, `<data id="convId" value="`+Mask(convID)+`">`,
		`<data id="convSig" value="`+Mask(convSig)+`">`)

	// Check sees a learned value that was left.
	s := New(Options{})
	p := Page{Name: "a", Body: []byte(page)}
	s.Learn(p)
	if err := s.Check(Page{Name: "b"}, []byte(other)); err == nil {
		t.Error("Check missed a learned identifier")
	}
}

func TestBingDottedAndDataTokensLeaveOthers(t *testing.T) {
	for _, in := range []string{
		`<script>a.title = "Some long words here";b.rguid == "0f1e2d3c4b5a6978";c.convId = 12345678901;</script>`,
		`<data id="other" value="0f1e2d3c4b5a69788796"></data><div id="convId">0f1e2d3c4b5a6978</div>`,
		`<script>_G.RGUID="short";n.Conversation="conversation";</script>`,
		`<data id="sid" value="a sentence of words"></data>`,
	} {
		if got := run(t, Options{}, nil, Page{Name: "p", Body: []byte(in)})[0]; got != in {
			t.Errorf("%s became %s", in, got)
		}
	}
}

func TestAds(t *testing.T) {
	page := `<ol id="b_results"><li class="b_ad b_adTop"><ul><li class="b_adLastChild">` +
		`<a href="https://www.bing.com/aclk?ld=e8abc&u=aHR0cHM6Ly9leGFtcGxlLmNvbQ">Shop</a></li></ul></li>` +
		`<li class="b_algo"><a href="https://example.org/">x</a></li>` +
		`<li class="b_ad b_adBottom"><a href="/aclk?ld=e8def">Buy</a></li></ol>` +
		`<div><a href="https://www.bing.com/aclk?ld=e8ghi">Stray</a></div>`
	if got := Ads([]byte(page)); got != 3 {
		t.Errorf("Ads = %d, want 3", got)
	}
	for _, in := range []string{
		`<li class="b_algo"><a href="https://example.org/aclk">x</a></li>`,
		`<li class="b_adSlug">x</li><p>b_ad</p>`,
	} {
		if got := Ads([]byte(in)); got != 0 {
			t.Errorf("Ads(%s) = %d, want 0", in, got)
		}
	}
}
