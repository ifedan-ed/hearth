package officerepair

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"sort"
	"strings"
	"unicode/utf8"
)

// The text of a document: what people would call its content (the words
// of a document, the cells of a sheet, the words on slides), one line per
// paragraph or cell. Used to keep the step whose result has the most of
// it, to count what a copy holds (Report.Text), and by the tests and the
// comparison with other repairers.

// Text returns the text of an office file (any kind this package takes),
// as well as it reads; "" when nothing does.
func Text(file []byte) string {
	zr, err := zip.NewReader(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		return ""
	}
	byName := map[string]*zip.File{}
	for _, f := range zr.File {
		byName[strings.ToLower(f.Name)] = f
	}
	var b strings.Builder
	read := func(name string, isText func(local string) bool, sheet bool) {
		f, ok := byName[name]
		if !ok || f.UncompressedSize64 > uint64(DefaultLimits.MaxPart) {
			return
		}
		r, err := f.Open()
		if err != nil {
			return
		}
		defer r.Close()
		textOf(&b, io.LimitReader(r, DefaultLimits.MaxPart), isText, sheet)
	}
	sorted := func(prefix string) []string {
		var out []string
		for k := range byName {
			if strings.HasPrefix(k, prefix) && strings.HasSuffix(k, ".xml") && !strings.Contains(k[len(prefix):], "/") {
				out = append(out, k)
			}
		}
		sort.Slice(out, func(i, j int) bool { return numericLess(out[i], out[j]) })
		return out
	}
	isT := func(l string) bool { return l == "t" }
	switch {
	case byName["word/document.xml"] != nil:
		read("word/document.xml", isT, false)
	case byName["xl/workbook.xml"] != nil:
		read("xl/sharedstrings.xml", isT, false)
		for _, s := range sorted("xl/worksheets/") {
			read(s, func(l string) bool { return l == "t" || l == "v" }, true)
		}
	case byName["ppt/presentation.xml"] != nil:
		for _, s := range sorted("ppt/slides/") {
			read(s, isT, false)
		}
	case byName["content.xml"] != nil:
		read("content.xml", nil, false)
	}
	return b.String()
}

// TextLength is the number of characters of text in an office file,
// spaces and line breaks left out.
func TextLength(file []byte) int {
	n := 0
	for _, r := range Text(file) {
		if r != ' ' && r != '\n' && r != '\t' {
			n++
		}
	}
	return n
}

// textOf writes the text of one part: the character data of elements
// isText accepts (nil: all inside the document's body), a line break
// after each paragraph. In a sheet, a cell holding a shared string's
// number is skipped (the string is counted from the shared strings).
func textOf(b *strings.Builder, r io.Reader, isText func(string) bool, sheet bool) {
	dec := xml.NewDecoder(r)
	dec.Strict = false
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	in := 0
	// meta > 0: inside a picture's title or description, which is not
	// the document's text.
	meta := 0
	shared := false
	body := isText != nil
	for {
		tok, err := dec.RawToken()
		if err != nil {
			return
		}
		switch t := tok.(type) {
		case xml.StartElement:
			l := t.Name.Local
			if isText == nil && l == "body" {
				body = true
			}
			if l == "desc" || l == "title" {
				meta++
			}
			if sheet && l == "c" {
				shared = false
				for _, a := range t.Attr {
					if a.Name.Local == "t" && a.Value == "s" {
						shared = true
					}
				}
			}
			if isText != nil && isText(l) && !(sheet && l == "v" && shared) {
				in++
			}
			if l == "tab" {
				b.WriteByte('\t')
			}
		case xml.EndElement:
			l := t.Name.Local
			if (l == "desc" || l == "title") && meta > 0 {
				meta--
			}
			if isText != nil && isText(l) && !(sheet && l == "v" && shared) && in > 0 {
				in--
			}
			switch l {
			case "p", "h", "si", "c":
				b.WriteByte('\n')
			}
		case xml.CharData:
			if meta == 0 && ((isText == nil && body) || in > 0) {
				if utf8.Valid(t) {
					b.Write(t)
				}
			}
		}
	}
}

// numericLess orders "slide2.xml" before "slide10.xml".
func numericLess(a, b string) bool {
	na, nb := trailingNumber(a), trailingNumber(b)
	if na != nb && na >= 0 && nb >= 0 {
		return na < nb
	}
	return a < b
}

func trailingNumber(s string) int {
	s = strings.TrimSuffix(s, ".xml")
	i := len(s)
	for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
		i--
	}
	if i == len(s) {
		return -1
	}
	n := 0
	for _, c := range s[i:] {
		n = n*10 + int(c-'0')
		if n > 1<<20 {
			return -1
		}
	}
	return n
}
