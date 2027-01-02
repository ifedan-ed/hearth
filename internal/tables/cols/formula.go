package cols

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Calculated columns: a small formula language as SharePoint's (Excel's):
//
//	[Price] * [Quantity]
//	IF([Due] < TODAY(), "Late", "On time")
//	[First name] & " " & [Last name]
//
// Columns are named in brackets by title or key; numbers, "strings", TRUE
// and FALSE; operators + - * / & = <> < > <= >= with Excel's precedence;
// functions IF, AND, OR, NOT, ROUND, ABS, MIN, MAX, LEN, UPPER, LOWER,
// TODAY, ISBLANK and CONCAT. A formula is parsed when its column is saved
// (so a mistake is refused there) and evaluated when items are read; its
// value is never stored, so it is never stale. Evaluation cannot fail: a
// division by zero or a type mismatch gives an empty value.

// value is a formula's value: a number, text, a yes/no, or empty.
type value struct {
	kind byte // 'n' number, 's' text, 'b' boolean, 0 empty
	n    float64
	s    string
	b    bool
}

// num is a number, or empty for what is none (a division of two values
// past the largest): an answer with it could not be written as JSON.
func num(f float64) value {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return value{}
	}
	return value{kind: 'n', n: f}
}
func text(s string) value  { return value{kind: 's', s: s} }
func boolean(b bool) value { return value{kind: 'b', b: b} }

func (v value) number() float64 {
	switch v.kind {
	case 'n':
		return v.n
	case 'b':
		if v.b {
			return 1
		}
	case 's':
		// "nan" and "infinity" are words here, not numbers.
		f, _ := strconv.ParseFloat(strings.TrimSpace(v.s), 64)
		return num(f).n
	}
	return 0
}

// worded is text that is no number: arithmetic with it has no answer (an
// empty text counts as 0, as an empty cell does).
func (v value) worded() bool {
	if v.kind != 's' || strings.TrimSpace(v.s) == "" {
		return false
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v.s), 64)
	return err != nil || num(f).kind == 0
}

func (v value) str() string {
	switch v.kind {
	case 'n':
		return strconv.FormatFloat(v.n, 'f', -1, 64)
	case 's':
		return v.s
	case 'b':
		if v.b {
			return "Yes"
		}
		return "No"
	}
	return ""
}

func (v value) truth() bool {
	switch v.kind {
	case 'b':
		return v.b
	case 'n':
		return v.n != 0
	case 's':
		return v.s != ""
	}
	return false
}

// joined is a with b after it, no longer than a note may be: a formula
// that names a long text many times is worked out for every row shown.
func joined(a, b string) string {
	room := maxNote - utf8.RuneCountInString(a)
	if room <= 0 {
		return a
	}
	n := 0
	for i := range b {
		if n == room {
			return a + b[:i]
		}
		n++
	}
	return a + b
}

// node is one part of a parsed formula.
type node interface {
	eval(env func(string) value) value
}

type lit struct{ v value }
type ref struct{ name string }
type unaryMinus struct{ x node }
type binary struct {
	op   string
	l, r node
}
type call struct {
	fn   string
	args []node
}

func (l lit) eval(func(string) value) value     { return l.v }
func (r ref) eval(env func(string) value) value { return env(r.name) }
func (u unaryMinus) eval(env func(string) value) value {
	x := u.x.eval(env)
	if x.worded() {
		return value{}
	}
	return num(-x.number())
}

func (b binary) eval(env func(string) value) value {
	l, r := b.l.eval(env), b.r.eval(env)
	if strings.Contains("+-*/", b.op) && (l.worded() || r.worded()) {
		return value{}
	}
	switch b.op {
	case "+":
		return num(l.number() + r.number())
	case "-":
		return num(l.number() - r.number())
	case "*":
		return num(l.number() * r.number())
	case "/":
		if r.number() == 0 {
			return value{}
		}
		return num(l.number() / r.number())
	case "&":
		return text(joined(l.str(), r.str()))
	}
	// Comparisons: numbers as numbers, anything else as text (ISO dates
	// compare correctly as text).
	var c int
	if l.kind == 'n' && (r.kind == 'n' || r.kind == 0) || r.kind == 'n' && l.kind == 0 {
		c = cmpFloat(l.number(), r.number())
	} else {
		c = strings.Compare(strings.ToLower(l.str()), strings.ToLower(r.str()))
	}
	switch b.op {
	case "=":
		return boolean(c == 0)
	case "<>":
		return boolean(c != 0)
	case "<":
		return boolean(c < 0)
	case ">":
		return boolean(c > 0)
	case "<=":
		return boolean(c <= 0)
	case ">=":
		return boolean(c >= 0)
	}
	return value{}
}

func cmpFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// functions: name -> (min args, max args; -1 any).
var functions = map[string][2]int{
	"IF": {2, 3}, "AND": {1, -1}, "OR": {1, -1}, "NOT": {1, 1}, "ROUND": {1, 2}, "ABS": {1, 1},
	"MIN": {1, -1}, "MAX": {1, -1}, "LEN": {1, 1}, "UPPER": {1, 1}, "LOWER": {1, 1}, "TODAY": {0, 0},
	"ISBLANK": {1, 1}, "CONCAT": {1, -1},
}

func (c call) eval(env func(string) value) value {
	arg := func(i int) value { return c.args[i].eval(env) }
	switch c.fn {
	case "ROUND", "ABS", "MIN", "MAX":
		// Each worked out once: these nest.
		vals := make([]value, len(c.args))
		for i := range vals {
			if vals[i] = arg(i); vals[i].worded() {
				return value{}
			}
		}
		arg = func(i int) value { return vals[i] }
	}
	switch c.fn {
	case "IF":
		if arg(0).truth() {
			return arg(1)
		}
		if len(c.args) == 3 {
			return arg(2)
		}
		return boolean(false)
	case "AND", "OR":
		all := c.fn == "AND"
		for i := range c.args {
			t := arg(i).truth()
			if all && !t {
				return boolean(false)
			}
			if !all && t {
				return boolean(true)
			}
		}
		return boolean(all)
	case "NOT":
		return boolean(!arg(0).truth())
	case "ROUND":
		places := 0.0
		if len(c.args) == 2 {
			places = math.Round(arg(1).number())
		}
		p := math.Pow(10, places)
		return num(math.Round(arg(0).number()*p) / p)
	case "ABS":
		return num(math.Abs(arg(0).number()))
	case "MIN", "MAX":
		best := arg(0).number()
		for i := 1; i < len(c.args); i++ {
			x := arg(i).number()
			if (c.fn == "MIN" && x < best) || (c.fn == "MAX" && x > best) {
				best = x
			}
		}
		return num(best)
	case "LEN":
		return num(float64(len([]rune(arg(0).str()))))
	case "UPPER":
		return text(strings.ToUpper(arg(0).str()))
	case "LOWER":
		return text(strings.ToLower(arg(0).str()))
	case "TODAY":
		return text(time.Now().Format("2006-01-02"))
	case "ISBLANK":
		v := arg(0)
		return boolean(v.kind == 0 || (v.kind == 's' && v.s == ""))
	case "CONCAT":
		s := ""
		for i := range c.args {
			s = joined(s, arg(i).str())
		}
		return text(s)
	}
	return value{}
}

// parser reads a formula by recursive descent.
type parser struct {
	src   []rune
	pos   int
	depth int
	// refs are the column names the formula uses, for checking them.
	refs []string
}

func parseFormula(src string) (node, []string, error) {
	if len(src) > 1000 {
		return nil, nil, fmt.Errorf("the formula is too long")
	}
	p := &parser{src: []rune(strings.TrimPrefix(strings.TrimSpace(src), "="))}
	n, err := p.compare()
	if err != nil {
		return nil, nil, err
	}
	p.space()
	if p.pos < len(p.src) {
		return nil, nil, fmt.Errorf("unexpected %q", string(p.src[p.pos]))
	}
	return n, p.refs, nil
}

func (p *parser) space() {
	for p.pos < len(p.src) && unicode.IsSpace(p.src[p.pos]) {
		p.pos++
	}
}

// eat takes the operator op if it is next.
func (p *parser) eat(op string) bool {
	p.space()
	r := []rune(op)
	if p.pos+len(r) > len(p.src) || string(p.src[p.pos:p.pos+len(r)]) != op {
		return false
	}
	p.pos += len(r)
	return true
}

func (p *parser) compare() (node, error) {
	p.depth++
	if p.depth > 50 {
		return nil, fmt.Errorf("the formula is too deep")
	}
	defer func() { p.depth-- }()
	l, err := p.concat()
	if err != nil {
		return nil, err
	}
	for _, op := range []string{"<>", "<=", ">=", "=", "<", ">"} {
		if p.eat(op) {
			r, err := p.concat()
			if err != nil {
				return nil, err
			}
			return binary{op, l, r}, nil
		}
	}
	return l, nil
}

func (p *parser) concat() (node, error) {
	l, err := p.additive()
	for err == nil && p.eat("&") {
		var r node
		if r, err = p.additive(); err == nil {
			l = binary{"&", l, r}
		}
	}
	return l, err
}

func (p *parser) additive() (node, error) {
	l, err := p.term()
	for err == nil {
		op := ""
		if p.eat("+") {
			op = "+"
		} else if p.eat("-") {
			op = "-"
		} else {
			break
		}
		var r node
		if r, err = p.term(); err == nil {
			l = binary{op, l, r}
		}
	}
	return l, err
}

func (p *parser) term() (node, error) {
	l, err := p.unary()
	for err == nil {
		op := ""
		if p.eat("*") {
			op = "*"
		} else if p.eat("/") {
			op = "/"
		} else {
			break
		}
		var r node
		if r, err = p.unary(); err == nil {
			l = binary{op, l, r}
		}
	}
	return l, err
}

func (p *parser) unary() (node, error) {
	if p.eat("-") {
		x, err := p.unary()
		return unaryMinus{x}, err
	}
	return p.primary()
}

func (p *parser) primary() (node, error) {
	p.space()
	if p.pos >= len(p.src) {
		return nil, fmt.Errorf("the formula ends too soon")
	}
	c := p.src[p.pos]
	switch {
	case c == '(':
		p.pos++
		n, err := p.compare()
		if err != nil {
			return nil, err
		}
		if !p.eat(")") {
			return nil, fmt.Errorf("a ( is not closed")
		}
		return n, nil
	case c == '"':
		p.pos++
		var b strings.Builder
		for p.pos < len(p.src) {
			if p.src[p.pos] == '"' {
				if p.pos+1 < len(p.src) && p.src[p.pos+1] == '"' {
					b.WriteRune('"')
					p.pos += 2
					continue
				}
				p.pos++
				return lit{text(b.String())}, nil
			}
			b.WriteRune(p.src[p.pos])
			p.pos++
		}
		return nil, fmt.Errorf("a text is not closed")
	case c == '[':
		end := p.pos + 1
		for end < len(p.src) && p.src[end] != ']' {
			end++
		}
		if end >= len(p.src) {
			return nil, fmt.Errorf("a [ is not closed")
		}
		name := strings.TrimSpace(string(p.src[p.pos+1 : end]))
		p.pos = end + 1
		p.refs = append(p.refs, name)
		return ref{strings.ToLower(name)}, nil
	case unicode.IsDigit(c) || c == '.':
		start := p.pos
		for p.pos < len(p.src) && (unicode.IsDigit(p.src[p.pos]) || p.src[p.pos] == '.') {
			p.pos++
		}
		f, err := strconv.ParseFloat(string(p.src[start:p.pos]), 64)
		if err != nil {
			return nil, fmt.Errorf("not a number: %s", string(p.src[start:p.pos]))
		}
		return lit{num(f)}, nil
	case unicode.IsLetter(c):
		start := p.pos
		for p.pos < len(p.src) && (unicode.IsLetter(p.src[p.pos]) || unicode.IsDigit(p.src[p.pos])) {
			p.pos++
		}
		name := strings.ToUpper(string(p.src[start:p.pos]))
		switch name {
		case "TRUE":
			return lit{boolean(true)}, nil
		case "FALSE":
			return lit{boolean(false)}, nil
		}
		arity, ok := functions[name]
		if !ok {
			return nil, fmt.Errorf("unknown function %s", name)
		}
		if !p.eat("(") {
			return nil, fmt.Errorf("%s needs (", name)
		}
		var args []node
		if !p.eat(")") {
			for {
				a, err := p.compare()
				if err != nil {
					return nil, err
				}
				args = append(args, a)
				if p.eat(")") {
					break
				}
				if !p.eat(",") {
					return nil, fmt.Errorf("expected , or ) in %s", name)
				}
			}
		}
		if len(args) < arity[0] || (arity[1] >= 0 && len(args) > arity[1]) {
			return nil, fmt.Errorf("%s takes %d to %d values", name, arity[0], arity[1])
		}
		return call{name, args}, nil
	}
	return nil, fmt.Errorf("unexpected %q", string(c))
}

// jsonValue turns a stored item value into a formula value.
func jsonValue(v any) value {
	switch x := v.(type) {
	case nil:
		return value{}
	case float64:
		return num(x)
	case bool:
		return boolean(x)
	case string:
		return text(x)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = jsonValue(e).str()
		}
		return text(strings.Join(parts, ", "))
	}
	return value{}
}

// Text, Number and Truth are a stored value as a formula reads it: a
// list joined with commas, a number in its shortest form, text as a
// number when it is one, "Yes" and "No". Spaces' library views filter and
// sort files' values with them, in Go.
func Text(v any) string { return jsonValue(v).str() }

// Number is v as a formula's number (0 when it is none).
func Number(v any) float64 { return jsonValue(v).number() }

// Truth is v as a formula's yes or no.
func Truth(v any) bool { return jsonValue(v).truth() }
