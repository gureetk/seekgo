// SPDX-License-Identifier: AGPL-3.0-or-later

package brave

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/gureetk/seekgo/internal/engine/internal/browser"
)

// Brave's result page is HTML, but the results sit in the SvelteKit payload
// that a script passes to kit.start: `data: [ … ]`. The payload is
// JavaScript object-literal syntax, not JSON: keys are unquoted, undefined
// is written `void 0`, and each element is wrapped in a function that is
// called at once, so that repeated strings are written once as arguments:
//
//	data: [(function(a,b){return {type:"data",data:{title:a,q:b}}}("Brave","x")),…]
//
// The parser below reads that subset into Go values and is strict about
// everything else, so a change of format gives an error, not wrong results.
// Its input comes from the network, so it caps the size it reads, the depth
// of nesting and the number of values, counting a substituted argument again
// at each use. Nothing it returns is bigger than those caps, however the
// result is walked.

const (
	// MaxPayloadSize is how much of the page, from the payload's opening
	// bracket, is read as the payload.
	MaxPayloadSize = 2 << 20
	// MaxPayloadDepth is the deepest nesting of arrays and objects, with
	// arguments substituted.
	MaxPayloadDepth = 64
	// MaxPayloadValues is the most values in the payload, with each
	// argument counted again at each place it is used.
	MaxPayloadValues = 1 << 19
	// maxFuncDepth is how deeply functions may nest. Each level reads its
	// body twice, so this bounds the work as well. The pages have one.
	maxFuncDepth = 4
)

// payloadMarker starts the payload. Its last byte is the array's bracket.
var payloadMarker = []byte("data: [")

// ErrNoPayload means no script of the page has a `data: [` payload.
var ErrNoPayload = errors.New("brave: no data payload in the page")

// PayloadError is a payload that could not be read.
type PayloadError struct {
	// Offset is the byte offset, from the payload's start, where reading
	// stopped.
	Offset int
	Reason string
}

func (e *PayloadError) Error() string {
	return fmt.Sprintf("brave: payload: offset %d: %s", e.Offset, e.Reason)
}

// Payload finds the SvelteKit data array in page and returns its elements.
// Values are map[string]any, []any, string, float64, bool and nil, which
// stands for both null and undefined.
//
// The array is looked for in the page's script elements only, and in the
// script that holds it at the marker's first place: the page repeats the
// search text in its title, in the search box and in the data itself, so
// the marker's text can stand in all of those (see browser.ScriptFrom).
func Payload(page []byte) ([]any, error) {
	src, ok := browser.ScriptFrom(page, payloadMarker)
	if !ok {
		return nil, ErrNoPayload
	}
	src = src[len(payloadMarker)-1:]
	if len(src) > MaxPayloadSize {
		src = src[:MaxPayloadSize]
	}
	v, _, err := ParseLiteral(src)
	if err != nil {
		return nil, err
	}
	return v.([]any), nil
}

// ParseLiteral reads the JavaScript literal at the start of src, after any
// white space, and returns its value and the number of bytes it took. It
// reads objects, arrays, strings in any of the three quote styles (a
// template with ${} in it is refused), numbers, true, false, !0, !1, null,
// undefined, void 0, NaN, Infinity, and calls of a function whose body is
// `return <literal>`, in either of the forms
//
//	(function(a,b){return …}(x,y))
//	(function(a,b){return …})(x,y)
//
// with the parameters substituted by the arguments. A parameter with no
// argument is undefined.
func ParseLiteral(src []byte) (any, int, error) {
	p := &parser{src: src}
	v, err := p.value(0)
	if err != nil {
		return nil, 0, err
	}
	return v.v, p.pos, nil
}

// Path follows keys (strings) and indexes (ints) from v and returns what it
// finds there. It reports false when a step is missing or is the wrong kind.
func Path(v any, steps ...any) (any, bool) {
	for _, s := range steps {
		switch k := s.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				return nil, false
			}
			if v, ok = m[k]; !ok {
				return nil, false
			}
		case int:
			a, ok := v.([]any)
			if !ok || k < 0 || k >= len(a) {
				return nil, false
			}
			v = a[k]
		default:
			return nil, false
		}
	}
	return v, true
}

// val is a parsed value with its size: n values in all, and height levels
// of arrays and objects (0 for a scalar), arguments substituted.
type val struct {
	v any
	n int
	h int
}

// scope binds a function's parameters to its arguments.
type scope map[string]val

type parser struct {
	src    []byte
	pos    int
	scopes []scope
}

func (p *parser) fail(format string, args ...any) error {
	return &PayloadError{Offset: p.pos, Reason: fmt.Sprintf(format, args...)}
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func isIdentStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '$'
}

func isIdentPart(c byte) bool { return isIdentStart(c) || c >= '0' && c <= '9' }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func (p *parser) skipSpace() {
	for p.pos < len(p.src) && isSpace(p.src[p.pos]) {
		p.pos++
	}
}

// peek returns the next byte after white space, or 0 at the end.
func (p *parser) peek() byte {
	p.skipSpace()
	if p.pos >= len(p.src) {
		return 0
	}
	return p.src[p.pos]
}

func (p *parser) expect(c byte) error {
	if p.peek() != c {
		if p.pos >= len(p.src) {
			return p.fail("want %q, got the end", c)
		}
		return p.fail("want %q, got %q", c, p.src[p.pos])
	}
	p.pos++
	return nil
}

// ident reads an identifier, or returns "" when there is none.
func (p *parser) ident() string {
	p.skipSpace()
	start := p.pos
	if p.pos < len(p.src) && isIdentStart(p.src[p.pos]) {
		p.pos++
		for p.pos < len(p.src) && isIdentPart(p.src[p.pos]) {
			p.pos++
		}
	}
	return string(p.src[start:p.pos])
}

// keyword reads the identifier word, or fails.
func (p *parser) keyword(word string) error {
	at := p.pos
	if w := p.ident(); w != word {
		p.pos = at
		return p.fail("want %s", word)
	}
	return nil
}

// value reads one value at nesting depth depth.
func (p *parser) value(depth int) (val, error) {
	if depth > MaxPayloadDepth {
		return val{}, p.fail("nested deeper than %d", MaxPayloadDepth)
	}
	switch c := p.peek(); {
	case c == '{':
		return p.object(depth)
	case c == '[':
		return p.array(depth)
	case c == '"' || c == '\'' || c == '`':
		s, err := p.str()
		return val{v: s, n: 1}, err
	case c == '(':
		return p.call(depth)
	case c == '!':
		p.pos++
		if p.pos < len(p.src) && (p.src[p.pos] == '0' || p.src[p.pos] == '1') &&
			(p.pos+1 >= len(p.src) || !isIdentPart(p.src[p.pos+1])) {
			b := p.src[p.pos] == '0'
			p.pos++
			return val{v: b, n: 1}, nil
		}
		return val{}, p.fail("only !0 and !1 are read")
	case c == '-' || c == '.' || isDigit(c):
		return p.number()
	case isIdentStart(c):
		return p.word()
	case c == 0:
		return val{}, p.fail("want a value, got the end")
	default:
		return val{}, p.fail("want a value, got %q", c)
	}
}

func (p *parser) word() (val, error) {
	at := p.pos
	switch w := p.ident(); w {
	case "true":
		return val{v: true, n: 1}, nil
	case "false":
		return val{v: false, n: 1}, nil
	case "null":
		return val{n: 1}, nil
	case "void":
		// void <number> is undefined.
		if c := p.peek(); !isDigit(c) {
			return val{}, p.fail("only void with a number is read")
		}
		if _, err := p.number(); err != nil {
			return val{}, err
		}
		return val{n: 1}, nil
	default:
		for i := len(p.scopes) - 1; i >= 0; i-- {
			if v, ok := p.scopes[i][w]; ok {
				return v, nil
			}
		}
		switch w {
		case "undefined":
			return val{n: 1}, nil
		case "NaN":
			return val{v: math.NaN(), n: 1}, nil
		case "Infinity":
			return val{v: math.Inf(1), n: 1}, nil
		}
		p.pos = at
		return val{}, p.fail("unknown name %q", w)
	}
}

func (p *parser) number() (val, error) {
	p.skipSpace()
	start := p.pos
	if p.pos < len(p.src) && p.src[p.pos] == '-' {
		p.pos++
		if p.pos < len(p.src) && isIdentStart(p.src[p.pos]) {
			if p.ident() == "Infinity" {
				return val{v: math.Inf(-1), n: 1}, nil
			}
			p.pos = start
			return val{}, p.fail("bad number")
		}
	}
	digits := 0
	for p.pos < len(p.src) && isDigit(p.src[p.pos]) {
		p.pos++
		digits++
	}
	if p.pos < len(p.src) && p.src[p.pos] == '.' {
		p.pos++
		for p.pos < len(p.src) && isDigit(p.src[p.pos]) {
			p.pos++
			digits++
		}
	}
	if digits == 0 {
		p.pos = start
		return val{}, p.fail("bad number")
	}
	if p.pos < len(p.src) && (p.src[p.pos] == 'e' || p.src[p.pos] == 'E') {
		p.pos++
		if p.pos < len(p.src) && (p.src[p.pos] == '+' || p.src[p.pos] == '-') {
			p.pos++
		}
		exp := 0
		for p.pos < len(p.src) && isDigit(p.src[p.pos]) {
			p.pos++
			exp++
		}
		if exp == 0 {
			p.pos = start
			return val{}, p.fail("bad number")
		}
	}
	if p.pos < len(p.src) && isIdentPart(p.src[p.pos]) {
		// 0x1F, 10n and the like.
		return val{}, p.fail("unsupported number")
	}
	f, err := strconv.ParseFloat(string(p.src[start:p.pos]), 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		p.pos = start
		return val{}, p.fail("bad number")
	}
	return val{v: f, n: 1}, nil
}

// grow adds child to a container's size and checks the caps.
func (p *parser) grow(size *val, child val) error {
	size.n += child.n
	if child.h+1 > size.h {
		size.h = child.h + 1
	}
	if size.n > MaxPayloadValues {
		return p.fail("more than %d values", MaxPayloadValues)
	}
	if size.h > MaxPayloadDepth {
		return p.fail("nested deeper than %d", MaxPayloadDepth)
	}
	return nil
}

func (p *parser) array(depth int) (val, error) {
	p.pos++ // [
	out := val{n: 1, h: 1}
	a := []any{}
	for {
		if p.peek() == ']' {
			p.pos++
			out.v = a
			return out, nil
		}
		v, err := p.value(depth + 1)
		if err != nil {
			return val{}, err
		}
		if err := p.grow(&out, v); err != nil {
			return val{}, err
		}
		a = append(a, v.v)
		switch p.peek() {
		case ',':
			p.pos++
		case ']':
		default:
			return val{}, p.fail("want , or ] in an array")
		}
	}
}

func (p *parser) object(depth int) (val, error) {
	p.pos++ // {
	out := val{n: 1, h: 1}
	m := map[string]any{}
	for {
		var key string
		switch c := p.peek(); {
		case c == '}':
			p.pos++
			out.v = m
			return out, nil
		case c == '"' || c == '\'':
			s, err := p.str()
			if err != nil {
				return val{}, err
			}
			key = s
		case isIdentStart(c):
			key = p.ident()
		case isDigit(c):
			// A numeric key names the number's own spelling, for the
			// simple integers that appear here.
			start := p.pos
			for p.pos < len(p.src) && isDigit(p.src[p.pos]) {
				p.pos++
			}
			key = string(p.src[start:p.pos])
		default:
			return val{}, p.fail("want a key or } in an object")
		}
		if err := p.expect(':'); err != nil {
			return val{}, err
		}
		v, err := p.value(depth + 1)
		if err != nil {
			return val{}, err
		}
		if err := p.grow(&out, v); err != nil {
			return val{}, err
		}
		m[key] = v.v
		switch p.peek() {
		case ',':
			p.pos++
		case '}':
		default:
			return val{}, p.fail("want , or } in an object")
		}
	}
}

// str reads a string in any of the three quote styles.
func (p *parser) str() (string, error) {
	q := p.src[p.pos]
	p.pos++
	start := p.pos
	// Fast path: no escapes.
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == q {
			s := string(p.src[start:p.pos])
			p.pos++
			return s, nil
		}
		if c == '\\' || c == '\n' || c == '\r' || q == '`' && c == '$' {
			break
		}
		p.pos++
	}
	buf := append([]byte(nil), p.src[start:p.pos]...)
	for {
		if p.pos >= len(p.src) {
			return "", p.fail("unterminated string")
		}
		c := p.src[p.pos]
		switch {
		case c == q:
			p.pos++
			return string(buf), nil
		case c == '\\':
			var err error
			if buf, err = p.escape(buf); err != nil {
				return "", err
			}
		case q == '`' && c == '$' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '{':
			return "", p.fail("template with ${} is not read")
		case (c == '\n' || c == '\r') && q != '`':
			return "", p.fail("line break in a string")
		default:
			buf = append(buf, c)
			p.pos++
		}
	}
}

// escape reads the escape at p.pos, which is a backslash, onto buf.
func (p *parser) escape(buf []byte) ([]byte, error) {
	p.pos++
	if p.pos >= len(p.src) {
		return nil, p.fail("unterminated string")
	}
	c := p.src[p.pos]
	p.pos++
	switch c {
	case 'n':
		return append(buf, '\n'), nil
	case 't':
		return append(buf, '\t'), nil
	case 'r':
		return append(buf, '\r'), nil
	case 'b':
		return append(buf, '\b'), nil
	case 'f':
		return append(buf, '\f'), nil
	case 'v':
		return append(buf, '\v'), nil
	case '0':
		return append(buf, 0), nil
	case '\r':
		// A line continuation adds nothing.
		if p.pos < len(p.src) && p.src[p.pos] == '\n' {
			p.pos++
		}
		return buf, nil
	case '\n':
		return buf, nil
	case 'x':
		n, ok := p.hex(2)
		if !ok {
			return nil, p.fail("bad \\x escape")
		}
		return utf8.AppendRune(buf, rune(n)), nil
	case 'u':
		r, ok := p.unicode()
		if !ok {
			return nil, p.fail("bad \\u escape")
		}
		if utf16.IsSurrogate(r) {
			// A high surrogate followed by \u and a low one is one
			// character; any other surrogate is not.
			if r < 0xdc00 && p.pos+1 < len(p.src) && p.src[p.pos] == '\\' && p.src[p.pos+1] == 'u' {
				at := p.pos
				p.pos += 2
				if r2, ok := p.unicode(); ok {
					if d := utf16.DecodeRune(r, r2); d != utf8.RuneError {
						return utf8.AppendRune(buf, d), nil
					}
				}
				p.pos = at
			}
			r = utf8.RuneError
		}
		return utf8.AppendRune(buf, r), nil
	default:
		// Any other escaped character stands for itself.
		return append(buf, c), nil
	}
}

// unicode reads the part of a \u escape after the u: four hex digits, or
// {hex} up to U+10FFFF.
func (p *parser) unicode() (rune, bool) {
	if p.pos < len(p.src) && p.src[p.pos] == '{' {
		p.pos++
		var r rune
		digits := 0
		for p.pos < len(p.src) && p.src[p.pos] != '}' {
			d, ok := hexDigit(p.src[p.pos])
			if !ok {
				return 0, false
			}
			r = r<<4 | rune(d)
			if r > utf8.MaxRune {
				return 0, false
			}
			p.pos++
			digits++
		}
		if p.pos >= len(p.src) || digits == 0 {
			return 0, false
		}
		p.pos++
		return r, true
	}
	n, ok := p.hex(4)
	return rune(n), ok
}

func (p *parser) hex(digits int) (int, bool) {
	if p.pos+digits > len(p.src) {
		return 0, false
	}
	n := 0
	for i := 0; i < digits; i++ {
		d, ok := hexDigit(p.src[p.pos+i])
		if !ok {
			return 0, false
		}
		n = n<<4 | d
	}
	p.pos += digits
	return n, true
}

func hexDigit(c byte) (int, bool) {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0'), true
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10, true
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10, true
	}
	return 0, false
}

// call reads a function called at once. The body comes before the
// arguments, so it is skipped, the arguments are read, and then the body is
// read with the parameters bound.
func (p *parser) call(depth int) (val, error) {
	if len(p.scopes) >= maxFuncDepth {
		return val{}, p.fail("functions nested deeper than %d", maxFuncDepth)
	}
	p.pos++ // (
	if err := p.keyword("function"); err != nil {
		return val{}, err
	}
	if err := p.expect('('); err != nil {
		return val{}, err
	}
	var params []string
	if p.peek() == ')' {
		p.pos++
	} else {
		for {
			name := p.ident()
			if name == "" {
				return val{}, p.fail("want a parameter name")
			}
			params = append(params, name)
			if p.peek() == ',' {
				p.pos++
				continue
			}
			if err := p.expect(')'); err != nil {
				return val{}, err
			}
			break
		}
	}
	if err := p.expect('{'); err != nil {
		return val{}, err
	}
	if err := p.keyword("return"); err != nil {
		return val{}, err
	}
	body := p.pos
	if err := p.skipValue(); err != nil {
		return val{}, err
	}
	if err := p.endBody(); err != nil {
		return val{}, err
	}
	// Either }(args)) or })(args).
	inner := p.peek() == '('
	if !inner {
		if err := p.expect(')'); err != nil {
			return val{}, err
		}
	}
	if err := p.expect('('); err != nil {
		return val{}, err
	}
	var args []val
	if p.peek() == ')' {
		p.pos++
	} else {
		for {
			v, err := p.value(depth + 1)
			if err != nil {
				return val{}, err
			}
			args = append(args, v)
			if p.peek() == ',' {
				p.pos++
				continue
			}
			if err := p.expect(')'); err != nil {
				return val{}, err
			}
			break
		}
	}
	if inner {
		if err := p.expect(')'); err != nil {
			return val{}, err
		}
	}
	end := p.pos

	sc := make(scope, len(params))
	for i, name := range params {
		if i < len(args) {
			sc[name] = args[i]
		} else {
			sc[name] = val{n: 1}
		}
	}
	p.pos = body
	p.scopes = append(p.scopes, sc)
	v, err := p.value(depth)
	p.scopes = p.scopes[:len(p.scopes)-1]
	if err != nil {
		return val{}, err
	}
	if err := p.endBody(); err != nil {
		return val{}, err
	}
	p.pos = end
	return v, nil
}

// endBody reads the end of a function body after its value: an optional
// semicolon and the closing brace.
func (p *parser) endBody() error {
	if p.peek() == ';' {
		p.pos++
	}
	return p.expect('}')
}

// skipValue moves past one value without reading it: to the first , ; or
// closing bracket outside any brackets and strings. The value is read
// properly later, so this only has to find where it ends.
func (p *parser) skipValue() error {
	var open []byte
	start := p.pos
	for p.pos < len(p.src) {
		switch c := p.src[p.pos]; c {
		case '"', '\'', '`':
			if _, err := p.str(); err != nil {
				return err
			}
			continue
		case '{', '[', '(':
			if len(open) >= MaxPayloadDepth {
				return p.fail("nested deeper than %d", MaxPayloadDepth)
			}
			open = append(open, closer(c))
		case '}', ']', ')':
			if len(open) == 0 {
				if p.pos == start {
					return p.fail("want a value")
				}
				return nil
			}
			if open[len(open)-1] != c {
				return p.fail("unbalanced %q", c)
			}
			open = open[:len(open)-1]
		case ',', ';':
			if len(open) == 0 {
				return nil
			}
		}
		p.pos++
	}
	return p.fail("unterminated function body")
}

func closer(c byte) byte {
	switch c {
	case '{':
		return '}'
	case '[':
		return ']'
	}
	return ')'
}
