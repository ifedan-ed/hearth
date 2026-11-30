package bibfmt

import (
	"bufio"
	"io"
	"sort"
	"strings"
)

// RIS is a line per field, "TY  - JOUR", from TY to ER. Readers in the
// wild write one space or two before the dash and wrap long values onto
// lines without a tag; both are read, as Zotero reads them.

// lineReader reads lines of any length while keeping at most limit bytes
// of each, so one enormous line costs no more memory than the field
// limit.
type lineReader struct {
	r     *bufio.Reader
	limit int
	buf   []byte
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
		return strings.TrimRight(string(l.buf), "\r\n"), total > l.limit, nil
	}
}

// risTag reads "TG  - value" (one or two spaces), the tag and value; ok
// is false for a continuation line.
func risTag(line string) (tag, val string, ok bool) {
	if len(line) < 4 || !isUpper(line[0]) || !isUpper(line[1]) && !isDigit(line[1]) {
		return "", "", false
	}
	rest := line[2:]
	switch {
	case strings.HasPrefix(rest, "  -"):
		rest = rest[3:]
	case strings.HasPrefix(rest, " -"):
		rest = rest[2:]
	default:
		return "", "", false
	}
	if rest != "" && rest[0] != ' ' {
		return "", "", false
	}
	return line[:2], strings.TrimSpace(rest), true
}

func isUpper(c byte) bool { return c >= 'A' && c <= 'Z' }
func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func readRIS(in *input, b *builder) error {
	lr := newLineReader(in, b.lim.MaxField+1)
	var (
		ty   string
		tags []tagVal
		open bool
		rec  int
	)
	flush := func() error {
		if !open {
			return nil
		}
		open = false
		for i := range tags {
			tags[i].val = b.text(rec, tags[i].tag, tags[i].val)
		}
		e := readTagged(ty, tags, func(tag string) string { return "ris:" + tag })
		tags = nil
		return b.add(rec, e)
	}
	for {
		line, long, err := lr.next()
		if err == io.EOF {
			return flush()
		}
		if err != nil {
			if ferr := flush(); ferr != nil {
				return ferr
			}
			return err
		}
		tag, val, isTag := risTag(line)
		switch {
		case isTag && tag == "TY":
			if err := flush(); err != nil {
				return err
			}
			ty, tags, open, rec = strings.ToUpper(val), nil, true, b.next()
		case !open:
			// Text between records (a header, blank lines) is not part of
			// any record.
		case isTag && tag == "ER":
			if err := flush(); err != nil {
				return err
			}
		case isTag:
			tags = append(tags, tagVal{tag, val})
		case strings.TrimSpace(line) != "" && len(tags) > 0:
			// A wrapped value continues the previous field, kept to the
			// field limit.
			last := &tags[len(tags)-1]
			if len(last.val) <= b.lim.MaxField {
				last.val += "\n" + strings.TrimSpace(line)
			}
		}
		if long && open {
			b.problem(rec, "a line longer than %d KB, cut", b.lim.MaxField>>10)
		}
	}
}

func writeRIS(w io.Writer, entries []Entry) error {
	bw := bufio.NewWriter(w)
	for i := range entries {
		e := &entries[i]
		ty, tags := writeTags(e)
		writeRISLine(bw, "TY", ty)
		for _, t := range tags {
			writeRISLine(bw, t.tag, t.val)
		}
		for _, k := range sortedKeys(e.Extra, "ris:") {
			tag := k[len("ris:"):]
			if _, _, ok := risTag(tag + "  - x"); !ok {
				continue
			}
			for _, v := range lines(e.Extra[k]) {
				writeRISLine(bw, tag, v)
			}
		}
		bw.WriteString("ER  - \r\n\r\n")
	}
	return bw.Flush()
}

// writeRISLine writes one field; a value's own line breaks become RIS
// continuation lines.
func writeRISLine(w *bufio.Writer, tag, val string) {
	w.WriteString(tag)
	w.WriteString("  - ")
	w.WriteString(strings.ReplaceAll(strings.ReplaceAll(val, "\r\n", "\n"), "\n", "\r\n"))
	w.WriteString("\r\n")
}

// sortedKeys are m's keys starting with prefix, sorted, so kept fields
// are written in a stable order.
func sortedKeys(m map[string]string, prefix string) []string {
	var ks []string
	for k := range m {
		if strings.HasPrefix(k, prefix) {
			ks = append(ks, k)
		}
	}
	sort.Strings(ks)
	return ks
}
