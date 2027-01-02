package pim

// A vCard as its lines, for editing. go-vcard (used to check what is
// stored) unescapes only some of the escapes RFC 6350 defines, so a card
// read and written back through it can change lines nobody touched. Here a
// card is kept as its content lines with their values still escaped: lines
// Hearth does not edit are written back exactly as they came, and only the
// properties a person changed are written anew.

import (
	"bytes"
	"errors"
	"io"
	"mime/quotedprintable"
	"strings"
)

// vParam is one parameter: NAME=v1,v2.
type vParam struct {
	Name   string
	Values []string
}

// vLine is one content line: [group.]NAME[;params]:value, value escaped.
type vLine struct {
	Group  string
	Name   string // upper case
	Params []vParam
	Value  string
	// head is the name and parameters as they came ("item1.TEL;type=CELL"),
	// written back unchanged unless the parameters or group were changed.
	head string
}

// param is the first value of a parameter, or "".
func (l *vLine) param(name string) string {
	for _, p := range l.Params {
		if strings.EqualFold(p.Name, name) && len(p.Values) > 0 {
			return p.Values[0]
		}
	}
	return ""
}

// types are every TYPE value, lower case (TYPE=a,b and TYPE=a;TYPE=b, and
// vCard 2.1's bare parameters).
func (l *vLine) types() []string {
	var out []string
	for _, p := range l.Params {
		if strings.EqualFold(p.Name, "TYPE") {
			for _, v := range p.Values {
				for _, x := range strings.Split(v, ",") {
					if x = strings.ToLower(strings.TrimSpace(x)); x != "" {
						out = append(out, x)
					}
				}
			}
		}
	}
	return out
}

// setParam replaces a parameter (nil values: removes it).
func (l *vLine) setParam(name string, values ...string) {
	var out []vParam
	for _, p := range l.Params {
		if !strings.EqualFold(p.Name, name) {
			out = append(out, p)
		}
	}
	if len(values) > 0 {
		out = append(out, vParam{Name: name, Values: values})
	}
	l.Params = out
	l.head = ""
}

// vCardLines is one card: its lines between BEGIN and END.
type vCardLines struct {
	Lines []vLine
}

// errNoCard is a text with no BEGIN:VCARD in it.
var errNoCard = errors.New("no contact in this file")

// parseVRaw reads every card in a text.
func parseVRaw(data []byte) ([]*vCardLines, error) {
	var cards []*vCardLines
	var cur *vCardLines
	for _, raw := range unfold(data) {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		l, err := parseVLine(raw)
		if err != nil {
			if cur == nil {
				continue // junk outside a card
			}
			return nil, err
		}
		switch {
		case l.Name == "BEGIN" && strings.EqualFold(l.Value, "VCARD"):
			if cur != nil {
				return nil, errors.New("a card inside a card")
			}
			cur = &vCardLines{}
		case l.Name == "END" && strings.EqualFold(l.Value, "VCARD"):
			if cur == nil {
				return nil, errors.New("END:VCARD without BEGIN")
			}
			cards = append(cards, cur)
			cur = nil
		default:
			if cur != nil {
				cur.Lines = append(cur.Lines, l)
			}
		}
	}
	if cur != nil {
		return nil, errors.New("a card without END:VCARD")
	}
	if len(cards) == 0 {
		return nil, errNoCard
	}
	return cards, nil
}

// unfold joins folded lines (a line starting with a space or tab goes on
// the previous one) and splits on CRLF or LF. vCard 2.1's quoted-printable
// soft breaks ("=" at the end of a line) are joined too.
func unfold(data []byte) []string {
	const quotedFold = "QUOTED-PRINTABLE="             // broken right after the encoding's name
	text := strings.TrimPrefix(string(data), "\ufeff") // a byte order mark, as Windows programs write
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	var out []string
	// The line being gathered, in one buffer: a photo is thousands of
	// folded lines, and joining strings copied all before it for each.
	var line []byte
	named := false  // its colon has come, which ends its name and parameters
	quoted := false // those say quoted-printable
	for i, next := range strings.Split(text, "\n") {
		switch {
		case i == 0:
		case quoted && bytes.HasSuffix(line, []byte("=")),
			!named && bytes.EqualFold(line[max(0, len(line)-len(quotedFold)):], []byte(quotedFold)):
			line = line[:len(line)-1]
		case strings.HasPrefix(next, " ") || strings.HasPrefix(next, "\t"):
			next = next[1:]
		default:
			out = append(out, string(line))
			line, named, quoted = line[:0], false, false
		}
		from := len(line)
		line = append(line, next...)
		if c := strings.IndexByte(next, ':'); !named && c >= 0 {
			named = true
			quoted = bytes.Contains(bytes.ToUpper(line[:from+c]), []byte("QUOTED-PRINTABLE"))
		}
	}
	return append(out, string(line))
}

// parseVLine reads one unfolded content line.
func parseVLine(s string) (vLine, error) {
	var l vLine
	// The name part runs to the first ':' outside a quoted parameter value.
	inQuote, colon := false, -1
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			inQuote = !inQuote
		case ':':
			if !inQuote {
				colon = i
			}
		}
		if colon >= 0 {
			break
		}
	}
	if colon <= 0 {
		return l, errors.New("a line without a name and a value: " + truncate(s, 40))
	}
	head, value := s[:colon], s[colon+1:]
	parts := splitQuoted(head, ';')
	name := parts[0]
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		l.Group, name = name[:i], name[i+1:]
	}
	l.Name = strings.ToUpper(strings.TrimSpace(name))
	if l.Name == "" {
		return l, errors.New("a line without a name")
	}
	for _, p := range parts[1:] {
		k, v, ok := strings.Cut(p, "=")
		if !ok {
			// vCard 2.1: TEL;CELL;VOICE: bare values are TYPEs, or an
			// encoding (NOTE;QUOTED-PRINTABLE:...).
			switch up := strings.ToUpper(strings.TrimSpace(p)); up {
			case "QUOTED-PRINTABLE", "BASE64", "8BIT", "7BIT":
				l.Params = append(l.Params, vParam{Name: "ENCODING", Values: []string{up}})
			default:
				l.Params = append(l.Params, vParam{Name: "TYPE", Values: []string{strings.ToLower(p)}})
			}
			continue
		}
		var vals []string
		for _, x := range splitQuoted(v, ',') {
			vals = append(vals, strings.Trim(x, `"`))
		}
		l.Params = append(l.Params, vParam{Name: strings.ToUpper(k), Values: vals})
	}
	l.Value = value
	l.head = head
	return l, nil
}

// splitQuoted splits on sep outside double quotes.
func splitQuoted(s string, sep byte) []string {
	var out []string
	inQuote, start := false, 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '"':
			inQuote = !inQuote
		case s[i] == sep && !inQuote:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// encode writes the card, folding lines at 75 octets (never inside a
// UTF-8 character), with CRLF endings.
func (c *vCardLines) encode() []byte {
	var b bytes.Buffer
	b.WriteString("BEGIN:VCARD\r\n")
	// VERSION first (RFC 6350 6.7.9 wants it right after BEGIN).
	for _, l := range c.Lines {
		if l.Name == "VERSION" {
			writeFolded(&b, l.String())
		}
	}
	for _, l := range c.Lines {
		if l.Name != "VERSION" {
			writeFolded(&b, l.String())
		}
	}
	b.WriteString("END:VCARD\r\n")
	return b.Bytes()
}

// String is the line, unfolded.
func (l vLine) String() string {
	if l.head != "" {
		return l.head + ":" + l.Value
	}
	var b strings.Builder
	if l.Group != "" {
		b.WriteString(l.Group + ".")
	}
	b.WriteString(l.Name)
	for _, p := range l.Params {
		b.WriteString(";" + p.Name + "=")
		for i, v := range p.Values {
			if i > 0 {
				b.WriteByte(',')
			}
			if strings.ContainsAny(v, ",;:") {
				b.WriteString(`"` + strings.ReplaceAll(v, `"`, "'") + `"`)
			} else {
				b.WriteString(v)
			}
		}
	}
	b.WriteByte(':')
	b.WriteString(l.Value)
	return b.String()
}

func writeFolded(b *bytes.Buffer, s string) {
	const width = 75
	first := true
	for len(s) > 0 {
		limit := width
		if !first {
			limit = width - 1 // the leading space counts
		}
		if len(s) <= limit {
			if !first {
				b.WriteByte(' ')
			}
			b.WriteString(s)
			break
		}
		cut := limit
		for cut > 0 && s[cut]&0xC0 == 0x80 { // inside a UTF-8 character
			cut--
		}
		if cut == 0 { // not UTF-8: no character starts here
			cut = limit
		}
		if !first {
			b.WriteByte(' ')
		}
		b.WriteString(s[:cut])
		b.WriteString("\r\n")
		s = s[cut:]
		first = false
	}
	b.WriteString("\r\n")
}

// get is every line of a property.
func (c *vCardLines) get(name string) []*vLine {
	var out []*vLine
	for i := range c.Lines {
		if c.Lines[i].Name == name {
			out = append(out, &c.Lines[i])
		}
	}
	return out
}

// first is the first line of a property, or nil.
func (c *vCardLines) first(name string) *vLine {
	for i := range c.Lines {
		if c.Lines[i].Name == name {
			return &c.Lines[i]
		}
	}
	return nil
}

// value is the first line's value, unescaped as text.
func (c *vCardLines) value(name string) string {
	if l := c.first(name); l != nil {
		return unescText(l.Value)
	}
	return ""
}

// set replaces every line of a property with these, where the first of
// them stood (or at the end).
func (c *vCardLines) set(name string, lines []vLine) {
	at := -1
	var kept []vLine
	for _, l := range c.Lines {
		if l.Name == name {
			if at < 0 {
				at = len(kept)
			}
			continue
		}
		kept = append(kept, l)
	}
	if at < 0 {
		at = len(kept)
	}
	out := make([]vLine, 0, len(kept)+len(lines))
	out = append(out, kept[:at]...)
	out = append(out, lines...)
	out = append(out, kept[at:]...)
	c.Lines = out
}

// setText sets a text property shown as one field, which holds the card's
// first such line ("" removes them all). Further lines stay as they are,
// and so does everything when the field was not changed.
func (c *vCardLines) setText(name, v string) { c.setField(name, v, escText(v)) }

// setField is setText with the value as the card writes it.
func (c *vCardLines) setField(name, v, raw string) {
	l := c.first(name)
	switch {
	case strings.TrimSpace(v) == "":
		c.set(name, nil)
	case l == nil:
		c.set(name, []vLine{{Name: name, Value: raw}})
	case unescText(l.Value) != v:
		l.Value = raw
	}
}

// version is "3.0" or "4.0" (or what the card says).
func (c *vCardLines) version() string { return strings.TrimSpace(c.value("VERSION")) }

// newlines makes every kind of line end one. A CR left in a value ends the
// line when the card is read again, which made the whole card unreadable.
var newlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// escText escapes a text value (RFC 6350 3.4).
func escText(s string) string {
	return strings.NewReplacer(`\`, `\\`, "\n", `\n`, ",", `\,`, ";", `\;`).Replace(newlines.Replace(s))
}

// unescText undoes escText (and accepts \N, as some writers use).
func unescText(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n', 'N':
				b.WriteByte('\n')
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// splitEsc splits a raw value on an unescaped separator, each part
// unescaped (N and ADR on ';', CATEGORIES and NICKNAME on ',').
func splitEsc(s string, sep byte) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == sep {
			out = append(out, unescText(s[start:i]))
			start = i + 1
		}
	}
	return append(out, unescText(s[start:]))
}

// joinEsc is splitEsc's inverse.
func joinEsc(parts []string, sep string) string {
	esc := make([]string, len(parts))
	for i, p := range parts {
		esc[i] = escText(p)
	}
	return strings.Join(esc, sep)
}

// upgrade21 turns a vCard 2.1 card (old Android and Nokia exports) into
// 3.0: quoted-printable values decoded, BASE64 named "b", CHARSET dropped
// (the text is UTF-8 by then).
func (c *vCardLines) upgrade21() {
	if c.version() != "2.1" {
		return
	}
	for i := range c.Lines {
		l := &c.Lines[i]
		enc := strings.ToUpper(l.param("ENCODING"))
		switch enc {
		case "QUOTED-PRINTABLE":
			dec, err := io.ReadAll(quotedprintable.NewReader(strings.NewReader(l.Value)))
			if err == nil {
				// The decoded text keeps its structure (';' in N and ADR),
				// so only newlines and backslashes need escaping.
				l.Value = strings.NewReplacer(`\`, `\\`, "\r\n", `\n`, "\n", `\n`).Replace(string(dec))
			}
			l.setParam("ENCODING")
		case "BASE64":
			l.setParam("ENCODING", "b")
		}
		l.setParam("CHARSET")
		l.head = "" // 2.1's bare parameters are written as TYPE= in 3.0
		if l.Name == "VERSION" {
			l.Value = "3.0"
		}
	}
}
