package bibfmt

import (
	"bufio"
	"io"
	"strings"
)

// The line-tagged formats (RIS, MEDLINE, Refer, Web of Science) are read
// the same way: a line at a time, each line a new field or the
// continuation of the last one, the fields of a record gathered and then
// handed to the shared table (tagged.go) or the format's own mapping.
// What they share is here.

// lineReader reads lines of any length while keeping at most limit bytes
// of each, so one enormous line costs no more memory than the field
// limit.
type lineReader struct {
	r     *bufio.Reader
	limit int
	buf   []byte
	n     int // lines read, for naming one in a problem
}

func newLineReader(r io.Reader, limit int) *lineReader {
	return &lineReader{r: bufio.NewReaderSize(r, 64<<10), limit: limit}
}

// next is the next line without its line ending; long reports whether it
// was cut. err is io.EOF after the last line.
func (l *lineReader) next() (line string, long bool, err error) {
	l.buf = l.buf[:0]
	total := 0
	for {
		chunk, e := l.r.ReadSlice('\n')
		total += len(chunk)
		if room := l.limit - len(l.buf); room > 0 {
			l.buf = append(l.buf, chunk[:min(len(chunk), room)]...)
		}
		switch {
		case e == bufio.ErrBufferFull:
			continue
		case e == io.EOF && total == 0:
			return "", false, io.EOF
		case e != nil && e != io.EOF:
			return "", false, e
		}
		l.n++
		return strings.TrimRight(string(l.buf), "\r\n"), total > l.limit, nil
	}
}

// cutLine names a line lineReader cut at the field limit. It is named
// by its number, since the record it is in has none until it ends; the
// value it held is cut there too and would otherwise lose its end
// without a word, being no longer than the limit once its tag is off.
func cutLine(b *builder, l *lineReader) {
	b.problem(0, "line %d is longer than %d KB, cut", l.n, b.lim.MaxField>>10)
}

// fieldList gathers one record's fields as a line reader reads them. A
// value wrapped over lines is gathered in a buffer and made a string
// once, when the next field starts or the record ends: joining it a line
// at a time copied a long abstract once per line.
type fieldList struct {
	tags    []tagVal
	buf     []byte // the last field's value, while it is growing
	growing bool
}

// add starts a field.
func (f *fieldList) add(tag, val string) {
	f.settle()
	f.tags = append(f.tags, tagVal{tag, val})
}

// lastTag is the tag of the field a continuation line would continue,
// "" when there is none.
func (f *fieldList) lastTag() string {
	if len(f.tags) == 0 {
		return ""
	}
	return f.tags[len(f.tags)-1].tag
}

// cont adds a wrapped line to the last field, joined by sep, while that
// field is within the field limit: beyond it the text would only be cut
// again (builder.text), so a file of endless continuation lines costs no
// more than one long field. A line with no field to continue (text
// before the first) is dropped.
func (f *fieldList) cont(b *builder, sep, text string) {
	if len(f.tags) == 0 {
		return
	}
	if !f.growing {
		f.buf = append(f.buf[:0], f.tags[len(f.tags)-1].val...)
		f.growing = true
	}
	if len(f.buf) > b.lim.MaxField {
		return
	}
	if len(f.buf) > 0 {
		f.buf = append(f.buf, sep...)
	}
	f.buf = append(f.buf, text...)
}

// settle makes the growing value a string.
func (f *fieldList) settle() {
	if f.growing {
		f.tags[len(f.tags)-1].val = string(f.buf)
		f.growing = false
	}
}

// done is the record's fields, complete; they are valid until reset.
func (f *fieldList) done() []tagVal {
	f.settle()
	return f.tags
}

// reset empties the list for the next record, keeping its space.
func (f *fieldList) reset() {
	f.tags, f.growing = f.tags[:0], false
}

// repairTags repairs and bounds every field of record rec (builder.text).
func repairTags(b *builder, rec int, tags []tagVal) {
	for i := range tags {
		tags[i].val = b.text(rec, tags[i].tag, tags[i].val)
	}
}
