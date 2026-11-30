// SPDX-License-Identifier: AGPL-3.0-or-later

package brave

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gureetk/seekgo/internal/engine/enginetest"
)

func TestParseLiteral(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string // as JSON
	}{
		{`{a:1,"b":"x",'c':true,d:!0,e:!1,f:null,g:void 0,h:undefined}`,
			`{"a":1,"b":"x","c":true,"d":true,"e":false,"f":null,"g":null,"h":null}`},
		{`[1, -2.5, .5, 1e3, 2E-2, 0,]`, `[1,-2.5,0.5,1000,0.02,0]`},
		{`{12:"n", $x:1, _y:2,}`, `{"12":"n","$x":1,"_y":2}`},
		{`["a\"b", 'it\'s', "\u00e9\x41\n\\/\/", "\u{1F600}", "\ud83d\ude00", "\ud83d", ` + "`tick$`" + `]`,
			`["a\"b","it's","éA\n\\//","😀","😀","\ufffd","tick$"]`},
		{`[]`, `[]`},
		{`{}`, `{}`},
		{`(function(a,b){return {x:a,y:[b,a],z:c}}("A",2))`, ``}, // c is unknown
		{`(function(a,b){return {x:a,y:[b,a]}}("A",2))`, `{"x":"A","y":[2,"A"]}`},
		{`(function(a,b){return {x:a,y:b}})("A")`, `{"x":"A","y":null}`},
		{`(function(){return [1];}())`, `[1]`},
		{`(function(a){return (function(b){return [a,b]}(2))}(1))`, `[1,2]`},
		{`(function(a){return (function(a){return a}(2))}(1))`, `2`},
		{`(function(a){return a}((function(b){return [b,b]}("x"))))`, `["x","x"]`},
		{`(function(a){return [a,"a,}]"]}("q"))`, `["q","a,}]"]`},
		{`  "s"  `, `"s"`},
	} {
		v, _, err := ParseLiteral([]byte(tc.in))
		if tc.want == "" {
			if err == nil {
				t.Errorf("%s: no error", tc.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.in, err)
			continue
		}
		got, err := json.Marshal(v)
		if err != nil {
			t.Errorf("%s: %v", tc.in, err)
			continue
		}
		var a, b any
		_ = json.Unmarshal(got, &a)
		_ = json.Unmarshal([]byte(tc.want), &b)
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%s:\n got %s\nwant %s", tc.in, got, tc.want)
		}
	}
}

func TestParseLiteralSpecialNumbers(t *testing.T) {
	v, _, err := ParseLiteral([]byte(`[NaN, Infinity, -Infinity, 1e999]`))
	if err != nil {
		t.Fatal(err)
	}
	a := v.([]any)
	if !math.IsNaN(a[0].(float64)) || !math.IsInf(a[1].(float64), 1) || !math.IsInf(a[2].(float64), -1) || !math.IsInf(a[3].(float64), 1) {
		t.Errorf("got %v", a)
	}
}

func TestParseLiteralLength(t *testing.T) {
	src := `[1,{a:2}],"rest"`
	_, n, err := ParseLiteral([]byte(src))
	if err != nil || src[n:] != `,"rest"` {
		t.Errorf("n = %d (%q), %v", n, src[n:], err)
	}
}

func TestParseLiteralRefuses(t *testing.T) {
	for _, in := range []string{
		``, `[`, `[1`, `[1,,2]`, `[,]`, `{a}`, `{a:}`, `{a:1 b:2}`, `{[k]:1}`, `{get x(){}}`,
		`"unterminated`, "'line\nbreak'", "`a${b}`", `"\x4"`, `"\u12"`, `"\u{110000}"`, `"\u{}"`,
		`0x10`, `10n`, `1e`, `-`, `.`, `- 1`, `+1`, `!2`, `!true`, `void x`, `foo`, `new Date(1)`,
		`(function(a){return a}`, `(function(a){return a}(1)`, `(function(a){return a})`,
		`(function(a){a}(1))`, `(function(a){return a,1}(1))`, `(function(a){return [a)}(1))`,
		`(function(1){return 1}())`, `(function(a,){return a}(1))`, `(a=>a)(1)`, `(1)`,
		`(function(a){return a}(1,))`, `(function(a){return x}(1))`,
	} {
		if v, _, err := ParseLiteral([]byte(in)); err == nil {
			t.Errorf("%q: no error, got %v", in, v)
		} else {
			var pe *PayloadError
			if !errors.As(err, &pe) {
				t.Errorf("%q: %T is not a *PayloadError", in, err)
			}
		}
	}
}

func TestParseLiteralCaps(t *testing.T) {
	deep := func(n int) string { return strings.Repeat("[", n) + strings.Repeat("]", n) }
	if _, _, err := ParseLiteral([]byte(deep(MaxPayloadDepth))); err != nil {
		t.Errorf("depth %d: %v", MaxPayloadDepth, err)
	}
	if _, _, err := ParseLiteral([]byte(deep(MaxPayloadDepth + 1))); err == nil {
		t.Errorf("depth %d: no error", MaxPayloadDepth+1)
	}
	// Depth that comes from substitution counts too.
	half := MaxPayloadDepth/2 + 1
	sub := "(function(a){return " + strings.Repeat("[", half) + "a" + strings.Repeat("]", half) + "}(" + deep(half) + "))"
	if _, _, err := ParseLiteral([]byte(sub)); err == nil {
		t.Error("substituted depth: no error")
	}

	// Each use of an argument counts its values again: 4 levels of 64
	// uses of a 64-element array are 64^4 values, though the text is
	// small.
	uses := func(name string) string { return "[" + strings.TrimSuffix(strings.Repeat(name+",", 64), ",") + "]" }
	bomb := "(function(a){return (function(b){return (function(c){return " + uses("c") +
		"}(" + uses("b") + "))}(" + uses("a") + "))}(" + uses("0") + "))"
	if len(bomb) > 2000 {
		t.Fatalf("bomb is %d bytes", len(bomb))
	}
	if _, _, err := ParseLiteral([]byte(bomb)); err == nil || !strings.Contains(err.Error(), "values") {
		t.Errorf("expansion: %v", err)
	}

	nest := "1"
	for range maxFuncDepth + 1 {
		nest = "(function(a){return " + nest + "}(0))"
	}
	if _, _, err := ParseLiteral([]byte(nest)); err == nil {
		t.Error("function nesting: no error")
	}
}

func TestPayloadSizeCap(t *testing.T) {
	big := []byte(`<script>data: ["` + strings.Repeat("x", MaxPayloadSize) + `"]</script>`)
	if _, err := Payload(big); err == nil {
		t.Error("a payload over MaxPayloadSize was read")
	}
	if _, err := Payload([]byte(`<html>no payload</html>`)); !errors.Is(err, ErrNoPayload) {
		t.Errorf("no payload: %v", err)
	}
}

func TestPayloadFixtures(t *testing.T) {
	for name, want := range map[string]int{
		"images_results.full-h3.html": 200,
		"images_none.full-h3.html":    0,
	} {
		_, page := enginetest.Fixture(t, Name, name)
		data, err := Payload(page)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if len(data) != 2 {
			t.Errorf("%s: %d elements, want 2", name, len(data))
		}
		if q, _ := Path(data, 0, "data", "query"); q == nil {
			t.Errorf("%s: element 0 has no query", name)
		}
		r, ok := Path(data, 1, "data", "body", "response", "results")
		if a, _ := r.([]any); !ok || len(a) != want {
			t.Errorf("%s: %d image results, want %d", name, len(a), want)
		}
		if d := height(data); d > 16 {
			t.Errorf("%s: nested %d deep", name, d)
		}
	}
	// The image results are one function with over a hundred parameters.
	_, page := enginetest.Fixture(t, Name, "images_results.full-h3.html")
	data, _ := Payload(page)
	first, _ := Path(data, 1, "data", "body", "response", "results", 0)
	for _, k := range []string{"url", "title"} {
		if s, _ := Path(first, k); s == nil {
			t.Errorf("first image result has no %s", k)
		}
	}
	// Brave's block page has a payload too, with a challenge set.
	_, page = enginetest.Fixture(t, Name, "web.plain.html")
	data, err := Payload(page)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := Path(data, 2, "data", "challengeSet", "tokens"); !ok {
		t.Error("block page: no challengeSet")
	}
}

// A page written here, in the shape of Brave's: a script that passes the
// payload to kit.start, its elements wrapped in functions or not.
func TestPayloadInPage(t *testing.T) {
	page := []byte(`<html><body><script>
		kit.start(app, element, {
			node_ids: [0, 40],
			data: [(function(a,b){return {type:"data",data:{query:a,lang:b,flags:[]}}}("rust","en")),null,` +
		`(function(a,b,c){return {type:"data",data:{body:{response:{results:[{title:a,url:b,age:void 0},{title:c,url:b}]}},noResults:!1}}})` +
		`("A <b>x</b>","https://a.example/","B")],
			form: null,
			error: null
		});
	</script></body></html>`)
	data, err := Payload(page)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 3 || data[1] != nil {
		t.Fatalf("got %#v", data)
	}
	if q, _ := Path(data, 0, "data", "query"); q != "rust" {
		t.Errorf("query %v", q)
	}
	if u, _ := Path(data, 2, "data", "body", "response", "results", 1, "url"); u != "https://a.example/" {
		t.Errorf("second url %v", u)
	}
	if n, ok := Path(data, 2, "data", "noResults"); !ok || n != false {
		t.Errorf("noResults %v, %v", n, ok)
	}
	if age, ok := Path(data, 2, "data", "body", "response", "results", 0, "age"); !ok || age != nil {
		t.Errorf("age %v, %v", age, ok)
	}
}

func TestPath(t *testing.T) {
	v := map[string]any{"a": []any{1.0, map[string]any{"b": "x"}}}
	if got, ok := Path(v, "a", 1, "b"); !ok || got != "x" {
		t.Errorf("got %v, %v", got, ok)
	}
	for _, steps := range [][]any{{"z"}, {"a", 2}, {"a", -1}, {"a", "b"}, {"a", 0, "b"}, {1.5}} {
		if got, ok := Path(v, steps...); ok {
			t.Errorf("%v: got %v", steps, got)
		}
	}
}

// count and height walk a parsed value, stopping once past the caps.
func count(v any, budget *int) {
	*budget--
	if *budget < 0 {
		return
	}
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			count(e, budget)
		}
	case map[string]any:
		for _, e := range x {
			count(e, budget)
		}
	}
}

func height(v any) int {
	h := 0
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			h = max(h, height(e))
		}
		return h + 1
	case map[string]any:
		for _, e := range x {
			h = max(h, height(e))
		}
		return h + 1
	}
	return 0
}

func FuzzParseLiteral(f *testing.F) {
	for _, s := range []string{
		`{a:1,"b":[!0,!1,void 0,null],'c':"\u00e9\x41"}`,
		`(function(a,b){return {x:a,y:[b,a]}}("A",2))`,
		`(function(a,b){return {x:a}})("A")`,
		`(function(a){return (function(b){return [a,b]}(2))}(1))`,
		"[`t$`, '\\'', \"\\ud83d\\ude00\", -1.5e3, .5]",
		`{"json":[1,2,{"x":null}],"s":"\"\\\/\b\f\n\r\t"}`,
		`[[[[[[[[]]]]]]]]`,
		`(function(a){return [a,a,a,a]}([1,2,3,4]))`,
	} {
		f.Add([]byte(s))
	}
	for _, name := range []string{"images_none.full-h3.html", "web.plain.html"} {
		_, page := enginetest.Fixture(f, Name, name)
		if i := bytes.Index(page, payloadMarker); i >= 0 {
			// The first element, which is all of the payload's syntax
			// in under 60 kB.
			src := page[i+len(payloadMarker):]
			_, n, err := ParseLiteral(src)
			if err != nil {
				f.Fatal(err)
			}
			f.Add(src[:n])
		}
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		v, n, err := ParseLiteral(src)
		if _, perr := Payload(src); perr != nil {
			var pe *PayloadError
			if !errors.Is(perr, ErrNoPayload) && !errors.As(perr, &pe) {
				t.Fatalf("Payload: %T %v", perr, perr)
			}
		}
		if err != nil {
			var pe *PayloadError
			if !errors.As(err, &pe) {
				t.Fatalf("%T is not a *PayloadError", err)
			}
		} else {
			if n <= 0 || n > len(src) {
				t.Fatalf("took %d of %d bytes", n, len(src))
			}
			budget := MaxPayloadValues
			count(v, &budget)
			if budget < 0 {
				t.Fatalf("more than %d values", MaxPayloadValues)
			}
			if h := height(v); h > MaxPayloadDepth {
				t.Fatalf("nested %d deep", h)
			}
		}
		// JSON is a subset of what is read, so valid JSON must read the
		// same as encoding/json reads it.
		var want any
		if !utf8.Valid(src) || json.Unmarshal(src, &want) != nil {
			return
		}
		if err != nil {
			if strings.Contains(err.Error(), "deeper") || strings.Contains(err.Error(), "values") {
				return
			}
			t.Fatalf("valid JSON refused: %v", err)
		}
		if rest := bytes.TrimLeft(src[n:], " \t\r\n"); len(rest) != 0 {
			t.Fatalf("valid JSON read only in part: %q left", rest)
		}
		if !reflect.DeepEqual(v, want) {
			t.Fatalf("got %#v\nwant %#v", v, want)
		}
	})
}
