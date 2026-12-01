// SPDX-License-Identifier: AGPL-3.0-or-later

package infobox

import (
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Limits on a calculation, from the plan's Feature design section.
const (
	// MaxCalcLen is the longest query, in characters, that is evaluated.
	MaxCalcLen = 200
	// MaxCalcDepth is how deep brackets, function calls and chains of ^
	// may nest.
	MaxCalcDepth = 50
)

// The calculator knows these functions and constants. Angles are in
// radians and log is the base 10 logarithm.
var (
	calcFuncs = map[string]func(float64) float64{
		"sqrt": math.Sqrt,
		"abs":  math.Abs,
		"sin":  math.Sin,
		"cos":  math.Cos,
		"tan":  math.Tan,
		"ln":   math.Log,
		"log":  math.Log10,
	}
	calcConsts = map[string]float64{
		"pi": math.Pi,
		"e":  math.E,
	}
)

var (
	errSyntax    = errors.New("infobox: not an expression")
	errTooDeep   = errors.New("infobox: nested too deeply")
	errNotFinite = errors.New("infobox: no finite result")
)

// Calculate answers a query that is an arithmetic expression: numbers,
// + - * / ^ %, brackets, sqrt, abs, sin, cos, tan, ln, log and the
// constants pi and e. ok is false for any other query, and for an
// expression that is too long, nests too deeply, divides by zero, leaves
// a function's domain or overflows: such input gets no box.
//
// It is a recursive-descent parser over a short token list, so a query
// cannot run code, and its work is bounded by MaxCalcLen and MaxCalcDepth.
func Calculate(query string) (b *Box, ok bool) {
	// The parser has no known way to panic; this is the guard that keeps
	// a hostile query from ever taking a search down if it has one.
	defer func() {
		if recover() != nil {
			b, ok = nil, false
		}
	}()
	query = strings.TrimSpace(query)
	if query == "" || utf8.RuneCountInString(query) > MaxCalcLen || numberRun(query) {
		return nil, false
	}
	toks, err := lex(query)
	if err != nil || !arithmetic(toks) {
		return nil, false
	}
	p := &parser{toks: toks}
	v, err := p.parseExpr()
	if err != nil || p.pos != len(toks) {
		return nil, false
	}
	return &Box{
		Kind:    Calculator,
		Summary: render(toks) + " = " + formatNumber(v),
	}, true
}

// LooksLikeArithmetic reports whether query is made of what the calculator
// reads (numbers, operators, brackets and its function and constant names)
// with at least one operand and one operator or function. It does not say
// that the expression is valid or that it fits the limits, so it also
// holds for input that Calculate rejects. The server keeps such a query
// away from Wikipedia: a calculation is never sent there.
//
// A date or a phone number is not arithmetic (see numberRun): it gets no
// box, and it is treated like any other text.
func LooksLikeArithmetic(query string) bool {
	query = strings.TrimSpace(query)
	if numberRun(query) {
		return false
	}
	toks, err := lex(query)
	return err == nil && arithmetic(toks)
}

// numberRun reports a query that is, as a whole, three or more whole
// numbers joined by the same sign, - or /, with no spaces: a date such as
// 2024-11-30 or 30/11/2024, or a phone number such as 555-123-4567. Its
// signs make it an expression, but nobody who types it wants -17 or
// 0.00134 for an answer. Two numbers (24/7, 10-3) are a calculation, and
// so is anything with a space, a bracket, a decimal point or two
// different signs.
func numberRun(query string) bool {
	return numberRunRE.MatchString(query)
}

var numberRunRE = regexp.MustCompile(`^(?:[0-9]+(?:-[0-9]+){2,}|[0-9]+(?:/[0-9]+){2,})$`)

// arithmetic is the "looks like arithmetic" rule on lexed input: an
// operand (a number or a constant) and an operator, or a function.
func arithmetic(toks []token) bool {
	operand, op := false, false
	afterOperand := false // the previous token ends an operand
	for _, t := range toks {
		switch t.kind {
		case tokNum:
			operand, afterOperand = true, true
		case tokIdent:
			if _, isConst := calcConsts[t.text]; isConst {
				operand, afterOperand = true, true
			} else {
				op, afterOperand = true, false // a function
			}
		case tokOp:
			// + and - in front of an operand are signs, not operations.
			if afterOperand || (t.text != "-" && t.text != "+") {
				op = true
			}
			afterOperand = false
		case tokLParen:
			afterOperand = false
		case tokRParen:
			afterOperand = true
		}
	}
	return operand && op
}

type tokKind int

const (
	tokNum tokKind = iota
	tokIdent
	tokOp
	tokLParen
	tokRParen
)

type token struct {
	kind tokKind
	text string  // as typed, in lower case; the operator for tokOp
	num  float64 // tokNum
}

// lex splits s into tokens. It accepts ASCII only, after turning the
// typographic × ÷ and − into * / and -. Anything else is an error, as is a
// name that is neither a function nor a constant.
func lex(s string) ([]token, error) {
	s = strings.NewReplacer("×", "*", "÷", "/", "−", "-").Replace(s)
	var toks []token
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t':
			i++
		case c >= '0' && c <= '9' || c == '.':
			j := i
			digits := 0
			dots := 0
			for j < len(s) && (s[j] >= '0' && s[j] <= '9' || s[j] == '.') {
				if s[j] == '.' {
					dots++
				} else {
					digits++
				}
				j++
			}
			if digits == 0 || dots > 1 {
				return nil, errSyntax
			}
			v, err := strconv.ParseFloat(s[i:j], 64)
			if err != nil || math.IsInf(v, 0) {
				return nil, errSyntax
			}
			toks = append(toks, token{kind: tokNum, text: s[i:j], num: v})
			i = j
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			j := i
			for j < len(s) && (s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z') {
				j++
			}
			name := strings.ToLower(s[i:j])
			_, isFunc := calcFuncs[name]
			_, isConst := calcConsts[name]
			if !isFunc && !isConst {
				return nil, errSyntax
			}
			toks = append(toks, token{kind: tokIdent, text: name})
			i = j
		case strings.IndexByte("+-*/^%", c) >= 0:
			toks = append(toks, token{kind: tokOp, text: string(c)})
			i++
		case c == '(':
			toks = append(toks, token{kind: tokLParen, text: "("})
			i++
		case c == ')':
			toks = append(toks, token{kind: tokRParen, text: ")"})
			i++
		default:
			return nil, errSyntax
		}
	}
	return toks, nil
}

// parser evaluates a token list as it parses it:
//
//	expr    = term { ("+" | "-") term }
//	term    = unary { ("*" | "/" | "%") unary }
//	unary   = { "+" | "-" } power
//	power   = primary [ "^" unary ]
//	primary = number | constant | function "(" expr ")" | "(" expr ")"
//
// ^ binds tighter than a sign on its left and is right-associative, so
// -2^2 is -4 and 2^3^2 is 2^9.
type parser struct {
	toks  []token
	pos   int
	depth int
}

func (p *parser) peek() (token, bool) {
	if p.pos >= len(p.toks) {
		return token{}, false
	}
	return p.toks[p.pos], true
}

func (p *parser) accept(kind tokKind, text string) bool {
	if t, ok := p.peek(); ok && t.kind == kind && (text == "" || t.text == text) {
		p.pos++
		return true
	}
	return false
}

func (p *parser) enter() error {
	if p.depth++; p.depth > MaxCalcDepth {
		return errTooDeep
	}
	return nil
}

func (p *parser) leave() { p.depth-- }

// finite returns v, or an error if v is NaN or infinite. Every operation
// is checked, so an overflow is never hidden by a later step such as 1/x.
func finite(v float64) (float64, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, errNotFinite
	}
	return v, nil
}

func (p *parser) parseExpr() (float64, error) {
	v, err := p.parseTerm()
	if err != nil {
		return 0, err
	}
	for {
		t, ok := p.peek()
		if !ok || t.kind != tokOp || (t.text != "+" && t.text != "-") {
			return v, nil
		}
		p.pos++
		r, err := p.parseTerm()
		if err != nil {
			return 0, err
		}
		if t.text == "+" {
			v, err = finite(v + r)
		} else {
			v, err = finite(v - r)
		}
		if err != nil {
			return 0, err
		}
	}
}

func (p *parser) parseTerm() (float64, error) {
	v, err := p.parseUnary()
	if err != nil {
		return 0, err
	}
	for {
		t, ok := p.peek()
		if !ok || t.kind != tokOp || (t.text != "*" && t.text != "/" && t.text != "%") {
			return v, nil
		}
		p.pos++
		r, err := p.parseUnary()
		if err != nil {
			return 0, err
		}
		switch t.text {
		case "*":
			v, err = finite(v * r)
		case "/":
			v, err = finite(v / r)
		default:
			v, err = finite(math.Mod(v, r))
		}
		if err != nil {
			return 0, err
		}
	}
}

func (p *parser) parseUnary() (float64, error) {
	neg := false
	for {
		if p.accept(tokOp, "-") {
			neg = !neg
		} else if !p.accept(tokOp, "+") {
			break
		}
	}
	v, err := p.parsePower()
	if err != nil {
		return 0, err
	}
	if neg {
		v = -v
	}
	return v, nil
}

func (p *parser) parsePower() (float64, error) {
	base, err := p.parsePrimary()
	if err != nil {
		return 0, err
	}
	if !p.accept(tokOp, "^") {
		return base, nil
	}
	if err := p.enter(); err != nil {
		return 0, err
	}
	defer p.leave()
	exp, err := p.parseUnary()
	if err != nil {
		return 0, err
	}
	return finite(math.Pow(base, exp))
}

func (p *parser) parsePrimary() (float64, error) {
	t, ok := p.peek()
	if !ok {
		return 0, errSyntax
	}
	switch t.kind {
	case tokNum:
		p.pos++
		return t.num, nil
	case tokLParen:
		p.pos++
		return p.parseGroup()
	case tokIdent:
		p.pos++
		if v, isConst := calcConsts[t.text]; isConst {
			return v, nil
		}
		if !p.accept(tokLParen, "") {
			return 0, errSyntax // a function needs its brackets
		}
		arg, err := p.parseGroup()
		if err != nil {
			return 0, err
		}
		return finite(calcFuncs[t.text](arg))
	}
	return 0, errSyntax
}

// parseGroup reads an expression and the closing bracket, after the
// opening one has been taken.
func (p *parser) parseGroup() (float64, error) {
	if err := p.enter(); err != nil {
		return 0, err
	}
	defer p.leave()
	v, err := p.parseExpr()
	if err != nil {
		return 0, err
	}
	if !p.accept(tokRParen, "") {
		return 0, errSyntax
	}
	return v, nil
}

// render writes the expression back with one space around each binary
// operator except ^, such as "2 + 2" or "sqrt(16) * 2^3".
func render(toks []token) string {
	var b strings.Builder
	afterOperand := false
	for _, t := range toks {
		switch t.kind {
		case tokNum:
			b.WriteString(t.text)
			afterOperand = true
		case tokIdent:
			b.WriteString(t.text)
			_, isConst := calcConsts[t.text]
			afterOperand = isConst
		case tokOp:
			switch {
			case afterOperand && t.text != "^":
				b.WriteString(" " + t.text + " ")
			default:
				b.WriteString(t.text)
			}
			afterOperand = false
		case tokLParen:
			b.WriteByte('(')
			afterOperand = false
		case tokRParen:
			b.WriteByte(')')
			afterOperand = true
		}
	}
	return b.String()
}

// formatNumber shows a calculation's result: see formatSig.
func formatNumber(v float64) string { return formatSig(v, 12) }

// formatSig shows v with at most digits significant digits and no trailing
// zeros, so that 0.1+0.2 reads 0.3. Whole numbers below 1e15 and numbers
// down to 1e-9 are written out; the rest use an exponent.
func formatSig(v float64, digits int) string {
	if v == 0 {
		return "0"
	}
	av := math.Abs(v)
	if v == math.Trunc(v) && av < 1e15 {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	s := strconv.FormatFloat(v, 'g', digits, 64)
	if strings.ContainsRune(s, 'e') && av >= 1e-9 && av < 1e15 {
		if rounded, err := strconv.ParseFloat(s, 64); err == nil {
			s = strconv.FormatFloat(rounded, 'f', -1, 64)
		}
	}
	return s
}
