package bibfmt

import (
	"bufio"
	"errors"
	"io"
	"strings"
)

// The BibTeX reader is a streaming parser of BibTeX's syntax:
// @type{key, field = value, ...} or with parentheses, values in braces,
// in quotes, as numbers or as @string macros joined with #. Text outside
// entries is a comment, as BibTeX treats it. Hostile files are bounded:
// braces nest at most maxBraceDepth deep, a value keeps at most the field
// limit, and macro expansion (where a small file could otherwise grow
// without end, @string{b = a # a # a}) at most twice the input limit in
// all. A record broken by a missing brace ends at the next line that
// starts with "@", so one fault costs one record, not the rest of the
// file.

// maxBraceDepth bounds brace nesting in a value; real fields nest a few
// levels.
const maxBraceDepth = 256

// bibRaw is one entry as written: type, key and fields in order, values
// still LaTeX with macros expanded.
type bibRaw struct {
	typ, key string
	fields   []tagVal
	rec      int
}

// errBroken abandons the current record; the parser resumes at the next
// "@" that starts a line.
var errBroken = errors.New("broken record")

type bibParser struct {
	r         *bufio.Reader
	b         *builder
	macros    map[string]string
	expanded  int64
	maxExpand int64
	err       error // the input's own failure (io.EOF, the size limit)
	why       string
}

// monthMacros are BibTeX's predefined month macros.
var monthMacros = map[string]string{
	"jan": "January", "feb": "February", "mar": "March", "apr": "April", "may": "May", "jun": "June",
	"jul": "July", "aug": "August", "sep": "September", "oct": "October", "nov": "November", "dec": "December",
}

// parseBibTeX calls emit for each entry in the input, in order.
func parseBibTeX(in *input, b *builder, emit func(bibRaw) error) error {
	p := &bibParser{r: bufio.NewReaderSize(in, 64<<10), b: b, macros: map[string]string{}, maxExpand: 2 * b.lim.MaxBytes}
	for {
		if !p.skipTo('@') {
			if p.err == io.EOF {
				return nil
			}
			return p.err
		}
		raw, ok, err := p.entry()
		switch {
		case err == errBroken:
			p.b.problem(raw.rec, "%s, skipped", p.why)
			if p.err != nil && p.err != io.EOF {
				return p.err
			}
		case err != nil:
			return err
		case ok:
			if err := emit(raw); err != nil {
				return err
			}
		}
	}
}

func (p *bibParser) read() (byte, bool) {
	if p.err != nil {
		return 0, false
	}
	c, err := p.r.ReadByte()
	if err != nil {
		p.err = err
		return 0, false
	}
	return c, true
}

func (p *bibParser) peek() (byte, bool) {
	if p.err != nil {
		return 0, false
	}
	bs, err := p.r.Peek(1)
	if err != nil {
		if err != io.EOF {
			p.err = err
		}
		return 0, false
	}
	return bs[0], true
}

// skipTo reads up to and including the next c.
func (p *bibParser) skipTo(c byte) bool {
	for {
		x, ok := p.read()
		if !ok {
			return false
		}
		if x == c {
			return true
		}
	}
}

func (p *bibParser) skipSpace() {
	for {
		c, ok := p.peek()
		if !ok || !(isSpace(c) || c == '\f' || c == '\v') {
			return
		}
		p.read()
	}
}

func isIdent(c byte) bool {
	return isASCIILetter(c) || isDigit(c) || strings.IndexByte("_-:.+/'!?*&$;<>|", c) >= 0 || c >= 0x80
}

// ident reads a name (entry type, field, macro), at most 256 bytes.
func (p *bibParser) ident() string {
	var b strings.Builder
	for {
		c, ok := p.peek()
		if !ok || !isIdent(c) {
			return b.String()
		}
		p.read()
		if b.Len() < 256 {
			b.WriteByte(c)
		}
	}
}

// entry reads what follows an "@". ok is false for @comment, @preamble,
// @string and stray "@"s, which give no record.
func (p *bibParser) entry() (raw bibRaw, ok bool, err error) {
	p.skipSpace()
	typ := strings.ToLower(p.ident())
	p.skipSpace()
	open, okOpen := p.peek()
	if typ == "" || !okOpen || open != '{' && open != '(' {
		return raw, false, p.err0()
	}
	p.read()
	closer := byte('}')
	if open == '(' {
		closer = ')'
	}
	switch typ {
	case "comment":
		// @comment{...} holds anything, braces balanced.
		_, err := p.balanced(closer, 0)
		return raw, false, p.fatal(err)
	case "preamble":
		p.skipSpace()
		_, err := p.value(raw.rec)
		if err == nil {
			p.skipSpace()
			p.skipTo(closer)
		}
		return raw, false, p.fatal(err)
	case "string":
		p.skipSpace()
		name := strings.ToLower(p.ident())
		p.skipSpace()
		if c, ok := p.read(); !ok || c != '=' {
			return raw, false, p.err0()
		}
		p.skipSpace()
		v, err := p.value(0)
		if err != nil {
			return raw, false, p.fatal(err)
		}
		if name != "" && len(p.macros) < p.b.lim.MaxEntries {
			p.macros[name] = v
		}
		p.skipSpace()
		if c, ok := p.peek(); ok && c == closer {
			p.read()
		}
		return raw, false, p.err0()
	}
	raw.typ, raw.rec = typ, p.b.next()
	raw.key = strings.TrimSpace(p.key(closer))
	for {
		p.skipSpace()
		c, ok := p.peek()
		if !ok {
			p.why = "not closed (the file ends inside it)"
			return raw, false, errBroken
		}
		if c == ',' {
			p.read()
			continue
		}
		if c == closer {
			p.read()
			return raw, true, nil
		}
		name := strings.ToLower(p.ident())
		if name == "" {
			p.why = "a field without a name"
			return raw, false, p.recover()
		}
		p.skipSpace()
		if c, ok := p.read(); !ok || c != '=' {
			p.why = "field " + name + " has no value"
			return raw, false, p.recover()
		}
		p.skipSpace()
		v, err := p.value(raw.rec)
		if err != nil {
			if err != errBroken {
				return raw, false, err
			}
			return raw, false, p.recover()
		}
		raw.fields = append(raw.fields, tagVal{name, v})
	}
}

// key reads the citation key, up to the first comma (or the end of an
// entry without fields).
func (p *bibParser) key(closer byte) string {
	var b strings.Builder
	for {
		c, ok := p.peek()
		if !ok || c == ',' || c == closer || c == '\n' && b.Len() > 0 {
			return b.String()
		}
		p.read()
		if b.Len() < 1024 {
			b.WriteByte(c)
		}
	}
}

// value reads a value: parts joined by #, each braced, quoted, a number
// or a macro.
func (p *bibParser) value(rec int) (string, error) {
	var out strings.Builder
	for {
		c, ok := p.peek()
		if !ok {
			p.why = "not closed (the file ends inside it)"
			return out.String(), errBroken
		}
		var part string
		var err error
		switch {
		case c == '{':
			p.read()
			part, err = p.balanced('}', rec)
		case c == '"':
			p.read()
			part, err = p.quoted(rec)
		case isDigit(c):
			part = p.ident()
		case isIdent(c):
			name := strings.ToLower(p.ident())
			m, known := p.macros[name]
			if !known {
				m, known = monthMacros[name]
			}
			if !known {
				m = name
			}
			p.expanded += int64(len(m))
			if p.expanded > p.maxExpand {
				p.why = "@string macros expand past the size limit"
				return "", errBroken
			}
			part = m
		default:
			p.why = "a value that is not braced, quoted, a number or a macro"
			return "", errBroken
		}
		if err != nil {
			return "", err
		}
		if out.Len()+len(part) <= p.b.lim.MaxField+1 {
			out.WriteString(part)
		} else {
			out.WriteString(part[:max(0, p.b.lim.MaxField+1-out.Len())])
		}
		p.skipSpace()
		if c, ok := p.peek(); ok && c == '#' {
			p.read()
			p.skipSpace()
			continue
		}
		return out.String(), nil
	}
}

// balanced reads up to the closer that ends a group opened just before,
// keeping inner braces and escapes; with rec > 0 a line starting with
// "@" ends the read as a broken record.
func (p *bibParser) balanced(closer byte, rec int) (string, error) {
	var b strings.Builder
	depth := 0
	keep := func(c byte) {
		if b.Len() <= p.b.lim.MaxField {
			b.WriteByte(c)
		}
	}
	for {
		c, ok := p.read()
		if !ok {
			p.why = "not closed (the file ends inside it)"
			return b.String(), p.fatalOr(errBroken)
		}
		switch {
		case c == '\\':
			keep(c)
			if n, ok := p.read(); ok {
				keep(n)
			}
			continue
		case c == '{':
			depth++
			if depth > maxBraceDepth {
				p.why = "braces nested too deeply"
				return "", errBroken
			}
		case c == closer && depth == 0:
			return b.String(), nil
		case c == '}':
			depth--
		case c == '\n' && rec > 0:
			if n, ok := p.peek(); ok && n == '@' {
				p.why = "not closed before the next record"
				return "", errBroken
			}
		}
		keep(c)
	}
}

// quoted reads a "..." value; quotes inside braces do not end it.
func (p *bibParser) quoted(rec int) (string, error) {
	var b strings.Builder
	depth := 0
	for {
		c, ok := p.read()
		if !ok {
			p.why = "not closed (the file ends inside it)"
			return b.String(), p.fatalOr(errBroken)
		}
		switch {
		case c == '\\':
			if b.Len() <= p.b.lim.MaxField {
				b.WriteByte(c)
			}
			c, ok = p.read()
			if !ok {
				continue
			}
		case c == '{':
			depth++
			if depth > maxBraceDepth {
				p.why = "braces nested too deeply"
				return "", errBroken
			}
		case c == '}':
			depth--
		case c == '"' && depth <= 0:
			return b.String(), nil
		case c == '\n' && rec > 0:
			if n, ok := p.peek(); ok && n == '@' {
				p.why = "not closed before the next record"
				return "", errBroken
			}
		}
		if b.Len() <= p.b.lim.MaxField {
			b.WriteByte(c)
		}
	}
}

// recover skips the rest of a broken record, to just before the next
// line starting with "@".
func (p *bibParser) recover() error {
	prev := byte('\n')
	for {
		c, ok := p.peek()
		if !ok {
			return errBroken
		}
		if c == '@' && prev == '\n' {
			return errBroken
		}
		p.read()
		prev = c
	}
}

// err0 is the input's failure other than its end, or nil.
func (p *bibParser) err0() error {
	if p.err != nil && p.err != io.EOF {
		return p.err
	}
	return nil
}

// fatal keeps an input failure; a broken @comment or @preamble is no
// record and needs no problem.
func (p *bibParser) fatal(err error) error {
	if e := p.err0(); e != nil {
		return e
	}
	if err == errBroken {
		return nil
	}
	return err
}

// fatalOr is the input's failure when there is one, else err.
func (p *bibParser) fatalOr(err error) error {
	if e := p.err0(); e != nil {
		return e
	}
	return err
}
