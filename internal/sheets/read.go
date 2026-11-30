package sheets

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/transform"
)

// The readers. Both stream: a CSV is read from the request body as it
// arrives and a workbook's sheet straight out of its zip entry, one row at
// a time, so a 50,000-row file is never held whole (a workbook's shared
// strings are, being what its cells point into).
//
// A file past the limits is refused, not read in part, so an import never
// silently drops rows, and a zip bomb stays small.
const (
	MaxRows    = 200_000
	MaxColumns = 500
	// MaxCell is the longest text a cell may hold: Excel's own limit, in
	// characters (checked as bytes, four a character at most).
	MaxCell = 32_767
	// maxPart is the most a workbook's shared strings or styles may unpack
	// to (they are held in memory while the sheet is read).
	maxPart = 64 << 20
	// sniffSize is how much of a text file is looked at for its encoding
	// and separator.
	sniffSize = 64 << 10
)

// ErrTooBig is a sheet past MaxRows, MaxColumns or MaxCell.
var ErrTooBig = errors.New("sheets: more rows, columns or text than an import takes")

// ErrNotSheet is a file that is not CSV, TSV or a workbook.
var ErrNotSheet = errors.New("sheets: not a CSV, TSV or .xlsx file")

// LineError is a text file that cannot be read from a line on (a quote
// left open).
type LineError struct {
	Line int
	Err  error
}

func (e *LineError) Error() string { return fmt.Sprintf("line %d: %v", e.Line, e.Err) }
func (e *LineError) Unwrap() error { return e.Err }

// Row is one row as read: N is its number in the file (the line a CSV
// record starts on, a workbook's row number), so a report names it as the
// person sees it in their spreadsheet.
type Row struct {
	N     int
	Cells []Cell
}

// Reader gives a sheet's rows in order; Next answers io.EOF after the
// last. Rows may be ragged.
type Reader interface {
	Next() (Row, error)
}

// IsWorkbook says whether a file's first bytes are a zip's (an .xlsx);
// anything else is read as delimited text.
func IsWorkbook(head []byte) bool { return bytes.HasPrefix(head, []byte("PK\x03\x04")) }

// ---------------------------------------------------------------- text --

// Delimited reads comma-, semicolon-, tab- or bar-separated text as it
// streams in.
type Delimited struct {
	r    *csv.Reader
	rows int
	// Sep is the separator found: the one that splits the first lines most
	// evenly (Excel in much of Europe writes semicolons).
	Sep rune
	// DecimalComma: numbers in the file write their decimals after a
	// comma ("1.234,5"). Assumed of semicolon-separated files, which is
	// where spreadsheets write them so.
	DecimalComma bool
}

// NewDelimited starts reading delimited text from r. Text that is not
// UTF-8 is read as Windows-1252, which is what Excel writes "CSV" in
// outside UTF-8; a UTF-8 byte order mark is dropped.
func NewDelimited(r io.Reader) (*Delimited, error) {
	br := bufio.NewReaderSize(r, sniffSize)
	head, err := br.Peek(sniffSize)
	if err != nil && err != io.EOF && !errors.Is(err, bufio.ErrBufferFull) {
		return nil, err
	}
	if bytes.HasPrefix(head, []byte("\ufeff")) {
		_, _ = br.Discard(3)
		head = head[3:]
	}
	if bytes.IndexByte(head, 0) >= 0 {
		// A binary file (an old .xls, a picture) is no text sheet.
		return nil, ErrNotSheet
	}
	var src io.Reader = br
	if !validUTF8Prefix(head) {
		if head, err = charmap.Windows1252.NewDecoder().Bytes(head); err != nil {
			return nil, ErrNotSheet
		}
		src = transform.NewReader(br, charmap.Windows1252.NewDecoder())
	}
	d := &Delimited{Sep: separator(head)}
	d.DecimalComma = d.Sep == ';'
	d.r = csv.NewReader(src)
	d.r.Comma = d.Sep
	d.r.FieldsPerRecord = -1
	d.r.LazyQuotes = true
	d.r.ReuseRecord = true
	return d, nil
}

// validUTF8Prefix says whether b is UTF-8, allowing a character cut off
// at its end (b is the first part of a longer file).
func validUTF8Prefix(b []byte) bool {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				b = b[:i]
			}
			break
		}
	}
	return utf8.Valid(b)
}

// Next reads the next record. Every cell is text; the ' that a
// spreadsheet (or Tables' own export) puts before = + - @ to keep a text
// from being read as a formula is taken off again (Unguard).
func (d *Delimited) Next() (Row, error) {
	rec, err := d.r.Read()
	if err != nil {
		var pe *csv.ParseError
		if errors.As(err, &pe) {
			return Row{}, &LineError{Line: pe.StartLine, Err: pe.Err}
		}
		return Row{}, err
	}
	line, _ := d.r.FieldPos(0)
	if d.rows++; d.rows > MaxRows+1 || len(rec) > MaxColumns {
		return Row{}, ErrTooBig
	}
	cells := make([]Cell, len(rec))
	for i, v := range rec {
		if len(v) > MaxCell*utf8.UTFMax {
			return Row{}, ErrTooBig
		}
		cells[i] = Cell{Text: Unguard(v)}
	}
	return Row{N: line, Cells: cells}, nil
}

// Unguard takes off the ' put before a text that starts like a formula
// (= + - @, a tab or a return): the CSV guard of Tables' export and of
// spreadsheets, so a round trip gives the text back as it was.
func Unguard(s string) string {
	if len(s) >= 2 && s[0] == '\'' && strings.IndexByte("=+-@\t\r", s[1]) >= 0 {
		return s[1:]
	}
	return s
}

// separator is the delimiter that gives the first lines (up to twenty)
// the same number of fields, more than one, most often. Only whole lines
// of head count (it is the start of a longer file).
func separator(head []byte) rune {
	if i := bytes.LastIndexByte(head, '\n'); i > 0 {
		head = head[:i]
	}
	best, bestScore := ',', -1
	for _, sep := range []rune{',', ';', '\t', '|'} {
		r := csv.NewReader(bytes.NewReader(head))
		r.Comma, r.FieldsPerRecord, r.LazyQuotes = sep, -1, true
		counts := map[int]int{}
		for lines := 0; lines < 20; lines++ {
			rec, err := r.Read()
			if err != nil {
				break
			}
			counts[len(rec)]++
		}
		score := 0
		for n, c := range counts {
			if n > 1 && c > score {
				score = c
			}
		}
		if score > bestScore {
			best, bestScore = sep, score
		}
	}
	return best
}

// ---------------------------------------------------------------- xlsx --

// Workbook reads a workbook's first sheet (in the workbook's order, found
// through its relationships, so a file whose parts are named otherwise
// still opens) row by row out of its zip entry.
type Workbook struct {
	sheet  io.ReadCloser
	d      *xml.Decoder
	shared []string
	styles []style
	d1904  bool
	rows   int
}

// style is what a cell format's number format shows: a plain number, a
// date, a date and time, or a time of day alone.
type style uint8

const (
	plain style = iota
	dateStyle
	dateTimeStyle
	timeStyle
)

// OpenWorkbook opens a workbook (an .xlsx) from r, size bytes long.
func OpenWorkbook(r io.ReaderAt, size int64) (*Workbook, error) {
	z, err := zip.NewReader(r, size)
	if err != nil {
		return nil, ErrNotSheet
	}
	find := func(name string) *zip.File {
		for _, f := range z.File {
			if strings.EqualFold(f.Name, name) {
				return f
			}
		}
		return nil
	}
	part := func(name string) ([]byte, error) {
		f := find(name)
		if f == nil {
			return nil, nil
		}
		rc, err := f.Open()
		if err != nil {
			return nil, ErrNotSheet
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, maxPart+1))
		if err != nil {
			return nil, ErrNotSheet
		}
		if len(b) > maxPart {
			return nil, ErrTooBig
		}
		return b, nil
	}
	wb, err := part("xl/workbook.xml")
	if err != nil || wb == nil {
		return nil, ErrNotSheet
	}
	w := &Workbook{}
	target, id := "xl/worksheets/sheet1.xml", ""
	_ = each(wb, func(_ *xml.Decoder, e xml.StartElement) error {
		switch e.Name.Local {
		case "workbookPr":
			v := attr(e, "date1904")
			w.d1904 = v == "1" || v == "true"
		case "sheet":
			id = attr(e, "id")
			return errStop
		}
		return nil
	})
	if id != "" {
		if rels, _ := part("xl/_rels/workbook.xml.rels"); rels != nil {
			if t := relTarget(rels, id); t != "" {
				if strings.HasPrefix(t, "/") {
					target = strings.TrimPrefix(t, "/")
				} else {
					target = path.Join("xl", t)
				}
			}
		}
	}
	if b, err := part("xl/sharedStrings.xml"); err != nil {
		return nil, err
	} else if b != nil {
		if w.shared, err = sharedStrings(b); err != nil {
			return nil, err
		}
	}
	if b, err := part("xl/styles.xml"); err != nil {
		return nil, err
	} else if b != nil {
		w.styles = cellStyles(b)
	}
	f := find(target)
	if f == nil {
		return nil, ErrNotSheet
	}
	if w.sheet, err = f.Open(); err != nil {
		return nil, ErrNotSheet
	}
	w.d = xml.NewDecoder(bufio.NewReaderSize(w.sheet, 64<<10))
	w.d.Strict = false
	return w, nil
}

// Close lets go of the sheet's entry.
func (w *Workbook) Close() error { return w.sheet.Close() }

// Next reads the next row that has cells, each at its own column (a
// cell's r, so empty cells a file leaves out keep their place).
func (w *Workbook) Next() (Row, error) {
	for {
		tok, err := w.d.Token()
		if err == io.EOF {
			return Row{}, io.EOF
		}
		if err != nil {
			return Row{}, ErrNotSheet
		}
		e, ok := tok.(xml.StartElement)
		if !ok || e.Name.Local != "row" {
			continue
		}
		n, err := strconv.Atoi(attr(e, "r"))
		if err != nil || n < 1 {
			n = w.rows + 1
		}
		if w.rows++; n > MaxRows+1 || w.rows > MaxRows+1 {
			return Row{}, ErrTooBig
		}
		cells, err := w.row()
		if err != nil {
			return Row{}, err
		}
		if len(cells) > 0 {
			return Row{N: n, Cells: cells}, nil
		}
	}
}

// row reads a <row>'s cells, to its end.
func (w *Workbook) row() ([]Cell, error) {
	var cells []Cell
	for {
		tok, err := w.d.Token()
		if err != nil {
			return nil, ErrNotSheet
		}
		switch e := tok.(type) {
		case xml.EndElement:
			if e.Name.Local == "row" {
				return cells, nil
			}
		case xml.StartElement:
			if e.Name.Local != "c" {
				if err := w.d.Skip(); err != nil {
					return nil, ErrNotSheet
				}
				continue
			}
			col := len(cells)
			if ref := attr(e, "r"); ref != "" {
				if c, ok := column(ref); ok && c >= len(cells) {
					col = c
				}
			}
			if col >= MaxColumns {
				return nil, ErrTooBig
			}
			st := plain
			if i, err := strconv.Atoi(attr(e, "s")); err == nil && i >= 0 && i < len(w.styles) {
				st = w.styles[i]
			}
			cell, err := w.cell(attr(e, "t"), st)
			if err != nil {
				return nil, err
			}
			for len(cells) < col {
				cells = append(cells, Cell{})
			}
			cells = append(cells, cell)
		}
	}
}

// cell reads a <c> element's value (to its end) by its type and style.
func (w *Workbook) cell(kind string, st style) (Cell, error) {
	var v, inline string
	for depth := 1; depth > 0; {
		tok, err := w.d.Token()
		if err != nil {
			return Cell{}, ErrNotSheet
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "v":
				if v, err = text1(w.d); err != nil {
					return Cell{}, err
				}
				continue
			case "is":
				if inline, err = text(w.d); err != nil {
					return Cell{}, err
				}
				continue
			}
			depth++
		case xml.EndElement:
			depth--
		}
	}
	switch kind {
	case "s":
		i, err := strconv.Atoi(strings.TrimSpace(v))
		if err == nil && i >= 0 && i < len(w.shared) {
			return Cell{Text: w.shared[i]}, nil
		}
		return Cell{}, nil
	case "inlineStr":
		return Cell{Text: inline}, nil
	case "str":
		return Cell{Text: v}, nil
	case "b":
		return Cell{Kind: Bool, Bool: strings.TrimSpace(v) == "1"}, nil
	case "e":
		return Cell{}, nil // an error value (#DIV/0!) is no value
	}
	if v = strings.TrimSpace(v); v == "" {
		return Cell{}, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return Cell{Text: v}, nil
	}
	if st == plain || f < 0 || f >= 2958466 { // dates run to 9999-12-31
		return Cell{Kind: Number, Num: f}, nil
	}
	if w.d1904 {
		f += 1462 // the 1904 system counts from 1 January 1904
	}
	switch {
	case st == timeStyle:
		// A time of day alone: Tables has no kind for it, so its text.
		return Cell{Text: FromSerial(f - math.Floor(f)).Format("15:04:05")}, nil
	case st == dateStyle && f == math.Floor(f):
		return Cell{Kind: Date, Time: FromSerial(f)}, nil
	}
	return Cell{Kind: DateTime, Time: FromSerial(f)}, nil
}

// attr is an element's attribute by local name.
func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// errStop ends each early, without an error.
var errStop = errors.New("stop")

// each calls fn for every start element of an XML part, until fn
// answers errStop or an error.
func each(data []byte, fn func(d *xml.Decoder, e xml.StartElement) error) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return ErrNotSheet
		}
		if e, ok := tok.(xml.StartElement); ok {
			if err := fn(d, e); err == errStop {
				return nil
			} else if err != nil {
				return err
			}
		}
	}
}

// relTarget is a relationship's target by its id.
func relTarget(rels []byte, id string) (target string) {
	_ = each(rels, func(_ *xml.Decoder, e xml.StartElement) error {
		if e.Name.Local == "Relationship" && attr(e, "Id") == id {
			target = attr(e, "Target")
			return errStop
		}
		return nil
	})
	return target
}

// text is the character data inside the element just started, its <t>
// runs joined and phonetic runs (<rPh>) left out, to its end.
func text(d *xml.Decoder) (string, error) {
	var b strings.Builder
	depth, inT, skip := 1, false, 0
	for depth > 0 {
		tok, err := d.Token()
		if err != nil {
			return "", ErrNotSheet
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "rPh":
				skip++
			case "t":
				inT = true
			}
		case xml.EndElement:
			depth--
			switch t.Name.Local {
			case "rPh":
				skip--
			case "t":
				inT = false
			}
		case xml.CharData:
			if inT && skip == 0 {
				if b.Len()+len(t) > MaxCell*utf8.UTFMax {
					return "", ErrTooBig
				}
				b.Write(t)
			}
		}
	}
	return b.String(), nil
}

// text1 is an element's character data, to its end.
func text1(d *xml.Decoder) (string, error) {
	var b strings.Builder
	for depth := 1; depth > 0; {
		tok, err := d.Token()
		if err != nil {
			return "", ErrNotSheet
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if b.Len()+len(t) > MaxCell*utf8.UTFMax {
				return "", ErrTooBig
			}
			b.Write(t)
		}
	}
	return b.String(), nil
}

// sharedStrings is xl/sharedStrings.xml: one string per <si>.
func sharedStrings(data []byte) ([]string, error) {
	var out []string
	err := each(data, func(d *xml.Decoder, e xml.StartElement) error {
		if e.Name.Local == "si" {
			s, err := text(d)
			if err != nil {
				return err
			}
			out = append(out, s)
		}
		return nil
	})
	return out, err
}

// builtinFormats are the number formats a workbook may name by id alone
// that show a date, a time or both (ECMA-376 18.8.30).
var builtinFormats = map[int]style{14: dateStyle, 15: dateStyle, 16: dateStyle, 17: dateStyle, 22: dateTimeStyle,
	18: timeStyle, 19: timeStyle, 20: timeStyle, 21: timeStyle, 45: timeStyle, 46: timeStyle, 47: timeStyle,
	27: dateStyle, 30: dateStyle, 36: dateStyle, 50: dateStyle, 57: dateStyle}

// cellStyles says, for each cell format (a cell's s), what its number
// shows.
func cellStyles(data []byte) []style {
	custom := map[int]style{}
	var out []style
	inXfs := false
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	for {
		tok, err := d.Token()
		if err != nil {
			return out
		}
		switch e := tok.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "numFmt":
				id, _ := strconv.Atoi(attr(e, "numFmtId"))
				custom[id] = formatStyle(attr(e, "formatCode"))
			case "cellXfs":
				inXfs = true
			case "xf":
				if inXfs {
					id, _ := strconv.Atoi(attr(e, "numFmtId"))
					st, ok := custom[id]
					if !ok {
						st = builtinFormats[id]
					}
					out = append(out, st)
				}
			}
		case xml.EndElement:
			if e.Name.Local == "cellXfs" {
				inXfs = false
			}
		}
	}
}

// formatStyle reads a custom format code, outside its quoted text,
// escapes and brackets: a d or y shows a date, an h or s (or [h], [mm],
// [ss], elapsed time) a time of day; an m is months beside no h or s and
// minutes beside one.
func formatStyle(code string) style {
	var b strings.Builder
	quoted, bracket, clock := false, false, false
	for i := 0; i < len(code); i++ {
		c := code[i]
		switch {
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '\\' || c == '_' || c == '*':
			i++
		case c == '[':
			bracket = true
			if i+1 < len(code) && strings.IndexByte("hHmMsS", code[i+1]) >= 0 {
				clock = true
			}
		case c == ']':
			bracket = false
		case bracket:
		default:
			b.WriteByte(c)
		}
	}
	s := b.String()
	clock = clock || strings.ContainsAny(s, "hHsS")
	date := strings.ContainsAny(s, "dDyY") || (!clock && strings.ContainsAny(s, "mM"))
	switch {
	case date && clock:
		return dateTimeStyle
	case date:
		return dateStyle
	case clock:
		return timeStyle
	}
	return plain
}

// column is a cell reference's column ("C12" is 2).
func column(ref string) (int, bool) {
	n, i := 0, 0
	for ; i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z'; i++ {
		n = n*26 + int(ref[i]-'A'+1)
	}
	return n - 1, i > 0
}
