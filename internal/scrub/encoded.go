// SPDX-License-Identifier: AGPL-3.0-or-later

package scrub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// Encoded blocks, from the M8b brief (step 1, rule 17; moved there from
// M15). Engines sometimes put settings in a base64 block, which the
// plain-text rules never see: the Bing web pages held one whose market named
// the capture's country. Every base64 block of minBlock or more characters
// that decodes to a JSON object or array is decoded, scrubbed with the same
// rules as the page, with market and mkt counted as place fields that become
// en-us, and encoded again when anything changed.

// reB64Run is a run of base64 characters, in either alphabet, with its
// padding.
var reB64Run = regexp.MustCompile(`[A-Za-z0-9+/_-]{20,}={0,2}`)

// minBlock is the shortest block that counts, its padding included.
const minBlock = 24

// MarketValue replaces a market in an encoded block.
const MarketValue = "en-us"

// marketFields are the place fields that only count in an encoded block.
var marketFields = map[string]bool{"market": true, "mkt": true}

// marketRe is a market such as en-gb: a language and a country.
var marketRe = regexp.MustCompile(`^[A-Za-z]{2}-([A-Za-z]{2})$`)

// block is a base64 block of a page that decodes to JSON.
type block struct {
	start, end int              // its base64 characters in the page, without padding
	pad        int              // the = signs after end
	enc        *base64.Encoding // its alphabet, without padding
	data       []byte           // what the characters decode to
	n          int              // the JSON value is data[:n]
}

func (b block) json() string { return string(b.data[:b.n]) }

// decodeB64 decodes s in whichever alphabet it uses, without its padding.
// It returns how many characters it used: a last character that cannot
// stand alone in base64 is left out. A block that ends inside a longer run
// keeps its value as a prefix of the result.
func decodeB64(s string) (data []byte, enc *base64.Encoding, used int, ok bool) {
	std := strings.ContainsAny(s, "+/")
	url := strings.ContainsAny(s, "-_")
	if std && url {
		return nil, nil, 0, false
	}
	used = len(s)
	if used%4 == 1 {
		used--
	}
	enc = base64.RawStdEncoding
	if url {
		enc = base64.RawURLEncoding
	}
	data = make([]byte, enc.DecodedLen(used))
	n, err := enc.Decode(data, []byte(s[:used]))
	return data[:n], enc, used, err == nil
}

// findBlocks returns the base64 blocks of s that decode to a JSON object or
// array. A block can start inside a longer run, so each place where an
// encoded object ("ey", "ew") or array ("W") can begin is tried too; a run
// holds one block at most.
func findBlocks(s string) []block {
	var out []block
	for _, loc := range reB64Run.FindAllStringIndex(s, -1) {
		run := s[loc[0]:loc[1]]
		chars := strings.TrimRight(run, "=")
		pad := len(run) - len(chars)
		for i := 0; len(run)-i >= minBlock && i < len(chars); i++ {
			if i > 0 && !(chars[i] == 'W' || chars[i] == 'e' && i+1 < len(chars) && (chars[i+1] == 'y' || chars[i+1] == 'w')) {
				continue
			}
			data, enc, used, ok := decodeB64(chars[i:])
			if !ok {
				continue
			}
			dec := json.NewDecoder(bytes.NewReader(data))
			var v any
			if dec.Decode(&v) != nil {
				continue
			}
			switch v.(type) {
			case map[string]any, []any:
			default:
				continue
			}
			b := block{start: loc[0] + i, end: loc[0] + i + used, enc: enc, data: data, n: int(dec.InputOffset())}
			if i+used == len(chars) {
				b.pad = pad
			}
			out = append(out, b)
			break
		}
	}
	return out
}

// encode returns the characters that replace the block, its padding
// included, when its JSON becomes j. A shorter JSON gets spaces after it, so
// the block keeps its length and only the characters that held JSON change.
// A longer one is encoded again with the rest of the block.
func (b block) encode(s string, j string) string {
	if len(j) < b.n {
		j += strings.Repeat(" ", b.n-len(j))
	}
	if len(j) == b.n {
		k := min(len(b.data), (b.n+2)/3*3)
		enc := b.enc.EncodeToString(append([]byte(j), b.data[b.n:k]...))
		return enc + s[b.start+len(enc):b.end+b.pad]
	}
	data := append([]byte(j), b.data[b.n:]...)
	if b.pad > 0 {
		return b.enc.WithPadding(base64.StdPadding).EncodeToString(data)
	}
	return b.enc.EncodeToString(data)
}

// eachMarketFix calls fn with the value of every market and mkt field that
// is not already en-us. It is for the JSON of an encoded block.
func eachMarketFix(s string, fn func(fix)) {
	eachField(s, func(name string) bool { return marketFields[name] }, func(_ string, v span) {
		if !strings.EqualFold(v.text(s), MarketValue) {
			fn(fix{v, MarketValue})
		}
	})
}

// learnMarkets records the country of every market field of an encoded
// block, such as GB in en-gb.
func (s *Scrubber) learnMarkets(body string) {
	eachField(body, func(name string) bool { return marketFields[name] }, func(_ string, v span) {
		if m := marketRe.FindStringSubmatch(v.text(body)); m != nil {
			s.addCountry(m[1])
		}
	})
}

// scrubBlocks scrubs every encoded block of body with scrub and encodes the
// changed ones again. It returns the new body, the number of blocks and the
// number changed.
func scrubBlocks(body string, blocks []block, scrub func(string) string) (string, int, int) {
	type repl struct {
		start, end int
		text       string
	}
	var rs []repl
	for _, b := range blocks {
		j := b.json()
		if out := scrub(j); out != j {
			rs = append(rs, repl{b.start, b.end + b.pad, b.encode(body, out)})
		}
	}
	if len(rs) == 0 {
		return body, len(blocks), 0
	}
	slices.SortFunc(rs, func(a, b repl) int { return a.start - b.start })
	var sb strings.Builder
	last := 0
	for _, r := range rs {
		sb.WriteString(body[last:r.start])
		sb.WriteString(r.text)
		last = r.end
	}
	sb.WriteString(body[last:])
	return sb.String(), len(blocks), len(rs)
}

// EncodedBlocks returns the number of base64 blocks in body that decode to
// JSON.
func EncodedBlocks(body []byte) int { return len(findBlocks(string(body))) }
