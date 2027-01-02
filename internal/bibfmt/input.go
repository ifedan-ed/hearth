package bibfmt

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// errOver stops a reader when the input passes Limits.MaxBytes; Read
// turns it into ErrTooLarge.
var errOver = errors.New("input over the limit")

// errEnough stops a reader once Limits.MaxEntries records are kept; it is
// not an error for the caller (Problems says so).
var errEnough = errors.New("enough records")

// input is the file being read, counted so that no reader can take more
// than Limits.MaxBytes from it however it reads (a line at a time, a
// token at a time, or all at once), and with a leading byte-order mark
// dropped, which Windows tools write and every format here ignores.
type input struct {
	r     io.Reader
	n     int64
	max   int64
	over  bool
	first bool
}

func newInput(r io.Reader, lim Limits) *input {
	// One byte past the limit is read to tell "exactly the limit" from
	// "more than the limit".
	return &input{r: io.LimitReader(r, lim.MaxBytes+1), max: lim.MaxBytes, first: true}
}

func (in *input) Read(p []byte) (int, error) {
	if in.over {
		return 0, errOver
	}
	n, err := in.r.Read(p)
	if in.first && n > 0 {
		in.first = false
		if bytes.HasPrefix(p[:n], []byte("\xef\xbb\xbf")) {
			copy(p, p[3:n])
			n -= 3
			in.n += 3
		}
	}
	in.n += int64(n)
	if in.n > in.max {
		in.over = true
		n -= int(in.n - in.max)
		return max(n, 0), errOver
	}
	return n, err
}

// all reads the whole input (bounded by the limit), for the one format
// whose parser wants bytes (PubMed XML, parsed by internal/ncbi).
func (in *input) all() ([]byte, error) {
	b, err := io.ReadAll(in)
	return b, err
}

// maxProblems bounds Problems: a hostile file of a million broken records
// should not produce a million lines.
const maxProblems = 200

// builder collects one Read's entries and problems and applies the rules
// every format shares: the entry limit, the field limit, text repair and
// the final tidy of each entry (tidy.go).
type builder struct {
	f        Format
	lim      Limits
	entries  []Entry
	problems []string
	dropped  int   // problems past maxProblems
	rec      int   // records seen, for "record N" in problems
	repeats  int64 // bytes of repeated text still allowed, below zero once used up
}

// newBuilder allows repeated text (see repeat) twice the input limit.
func newBuilder(f Format, lim Limits) *builder {
	return &builder{f: f, lim: lim, repeats: 2 * lim.MaxBytes}
}

// repeat asks for n bytes of text that one place of the file gives to
// many records (a shared note, a parent's title, a column's name). The
// input limit counts such text once, so what a file may make of it is
// bounded here; past the bound the answer is false, the text is left
// out and the file's problems say so.
func (b *builder) repeat(n int) bool {
	if b.repeats < 0 {
		return false
	}
	if b.repeats -= int64(n); b.repeats < 0 {
		b.problem(0, "text shared by many records grows past the size limit, the rest of it left out")
		return false
	}
	return true
}

// next starts a new record and returns its number (from 1).
func (b *builder) next() int {
	b.rec++
	return b.rec
}

// problem notes something skipped or cut in record rec (0 for the file).
func (b *builder) problem(rec int, format string, args ...any) {
	if len(b.problems) >= maxProblems {
		b.dropped++
		return
	}
	msg := fmt.Sprintf(format, args...)
	if rec > 0 {
		msg = fmt.Sprintf("record %d: %s", rec, msg)
	}
	b.problems = append(b.problems, msg)
}

// add tidies e and keeps it, or skips it with a problem when it holds
// nothing to cite. It returns errEnough once the entry limit is reached.
func (b *builder) add(rec int, e Entry) error {
	if len(b.entries) >= b.lim.MaxEntries {
		b.problem(0, "stopped after %d records: the limit is %d a file", b.lim.MaxEntries, b.lim.MaxEntries)
		return errEnough
	}
	if !tidy(&e) {
		b.problem(rec, "nothing to cite (no title, authors or identifiers), skipped")
		return nil
	}
	if e.Item.Title == "" {
		b.problem(rec, "no title")
	}
	b.entries = append(b.entries, e)
	return nil
}

// text repairs and bounds one field's value: invalid UTF-8 is read as
// Windows-1252 (what old EndNote and RIS exports are in when they are not
// UTF-8), and a value longer than MaxField is cut at a character boundary
// with a problem naming the field.
func (b *builder) text(rec int, field, s string) string {
	if !utf8.ValidString(s) {
		s = fromWindows1252(s)
	}
	if len(s) > b.lim.MaxField {
		cut := b.lim.MaxField
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
		b.problem(rec, "%s longer than %d KB, cut", field, b.lim.MaxField>>10)
	}
	return s
}

func fromWindows1252(s string) string {
	out, err := charmap.Windows1252.NewDecoder().String(s)
	if err != nil {
		return strings.ToValidUTF8(s, "�")
	}
	return out
}

func (b *builder) result() Result {
	p := b.problems
	if b.dropped > 0 {
		p = append(p, fmt.Sprintf("and %d more problems", b.dropped))
	}
	return Result{Entries: b.entries, Problems: p, Format: b.f}
}
