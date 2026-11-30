// SPDX-License-Identifier: AGPL-3.0-or-later
package scrub

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Engines sometimes put settings in a base64 block, which the plain-text
// rules never see: the Bing web pages held one whose market named the
// capture's country. These tests decode every such block under testdata/,
// as the scrub does (rule 17, encoded.go). Their messages never print what
// a block holds, because CI logs are as public as the repo.

// encodedPlaceFields are JSON field names that name a market or a place.
// In a committed page they may only hold one of placeOK.
var (
	encodedPlaceFields = map[string]bool{"market": true, "mkt": true, "country": true, "region": true, "locale": true}
	placeOK            = map[string]bool{"en-us": true, "en-US": true, "US": true, "us": true}
)

// placeProblems walks a decoded value and describes each place field that
// holds anything but placeOK, without its value.
func placeProblems(v any, path string, seen *int, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			p := path + "." + k
			if encodedPlaceFields[strings.ToLower(k)] {
				*seen++
				if s, ok := e.(string); !ok {
					*out = append(*out, fmt.Sprintf("%s is a %T, not one of the allowed values", p, e))
				} else if !placeOK[s] {
					*out = append(*out, fmt.Sprintf("%s holds a %d-character value that is not allowed", p, len(s)))
				}
				continue
			}
			placeProblems(e, p, seen, out)
		}
	case []any:
		for i, e := range x {
			placeProblems(e, fmt.Sprintf("%s[%d]", path, i), seen, out)
		}
	}
}

// encodedProblems checks the JSON base64 blocks of one page. It returns
// the problems found, the number of blocks and the number of place fields.
func encodedProblems(name string, b []byte) (problems []string, blocks, fields int) {
	for _, blk := range findBlocks(string(b)) {
		blocks++
		var v any
		if err := json.Unmarshal([]byte(blk.json()), &v); err != nil {
			problems = append(problems, fmt.Sprintf("%s: base64 block at byte %d: not JSON", name, blk.start))
			continue
		}
		var out []string
		placeProblems(v, "", &fields, &out)
		ips := 0
		eachIP(blk.json(), func(int, int, netip.Addr) { ips++ })
		if ips > 0 {
			out = append(out, fmt.Sprintf("%d public IP address(es)", ips))
		}
		for _, p := range out {
			problems = append(problems, fmt.Sprintf("%s: base64 block at byte %d: %s", name, blk.start, p))
		}
	}
	return problems, blocks, fields
}

// TestRepoTestdataEncodedBlocks walks the repo's testdata/ and decodes every
// base64 block that holds JSON. A market, mkt, country, region or locale
// field may only say en-us, en-US, US or us, and no block may hold a
// public IP address.
func TestRepoTestdataEncodedBlocks(t *testing.T) {
	root := filepath.Join("..", "..", "testdata")
	blocks, fields := 0, 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		problems, nb, nf := encodedProblems(rel, b)
		blocks += nb
		fields += nf
		for _, p := range problems {
			t.Error(p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The four Bing web pages each hold a settings block with a market, so
	// a walk that finds none is broken.
	if fields < 4 {
		t.Errorf("found %d place fields in %d JSON blocks; want at least 4", fields, blocks)
	}
	t.Logf("%d JSON base64 blocks, %d place fields", blocks, fields)
}

// The walk above relies on these cases being caught. The values are made
// up.
func TestEncodedProblems(t *testing.T) {
	enc := func(e *base64.Encoding, s string) string { return e.EncodeToString([]byte(s)) }
	for _, tc := range []struct {
		name, page string
		want       int // problems
	}{
		{"allowed", `data-settings="` + enc(base64.StdEncoding, `{"vertical":"web","market":"en-us"}`) + `"`, 0},
		{"allowed upper", `x=` + enc(base64.RawURLEncoding, `{"mkt":"en-US","country":"US","locale":"us"}`) + `&y`, 0},
		{"market", `data-settings="` + enc(base64.StdEncoding, `{"vertical":"web","market":"xx-zz"}`) + `"`, 1},
		{"nested, url alphabet", `?s=` + enc(base64.RawURLEncoding, `{"a":[{"b":{"Region":"zz"}}],"pad":"`+strings.Repeat("?", 9)+`"}`), 1},
		{"not a string", `"` + enc(base64.StdEncoding, `{"country":null,"locale":7}`) + `"`, 2},
		{"public address", `"` + enc(base64.StdEncoding, `{"ip":"8.8.4.4"}`) + `"`, 1},
		{"array", `"` + enc(base64.StdEncoding, `[{"mkt":"zz-zz"}]`) + `"`, 1},
		{"inside a longer run", `/rp/AbCd` + enc(base64.RawStdEncoding, `{"market":"xx-xx"}`) + `x`, 1},
		{"not JSON", `"` + enc(base64.StdEncoding, `market=xx-zz; country=zz, more text`) + `"`, 0},
	} {
		problems, _, _ := encodedProblems(tc.name, []byte(tc.page))
		if len(problems) != tc.want {
			t.Errorf("%s: %d problems, want %d: %q", tc.name, len(problems), tc.want, problems)
		}
		for _, p := range problems {
			if strings.Contains(p, "zz") || strings.Contains(p, "xx") || strings.Contains(p, "8.8.4.4") {
				t.Errorf("%s: a message prints the value: %s", tc.name, p)
			}
		}
	}
}
