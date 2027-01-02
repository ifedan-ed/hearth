package bibfmt

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"strings"

	"hearth/internal/ncbi"
)

// CSV exports (Zotero's, Scopus's, a spreadsheet of references) are a
// header row naming the columns (csvcols.go) and a row per record.
// Spreadsheets in much of Europe save with semicolons, so the separator
// is the one the header line uses more of. Quotes are read leniently
// (LazyQuotes): hand-edited files have stray ones, and a cell is better
// read a little wrong than the rest of the file lost.

func readCSV(in *input, b *builder) error {
	br := bufio.NewReaderSize(in, 64<<10)
	head, _ := br.Peek(64 << 10)
	r := csvReader(br, csvSeparator(firstLine(head)))
	row, err := r.Read()
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return err
	}
	for i := range row {
		// The names become Extra keys: repaired as any text.
		row[i] = b.text(0, "the header", row[i])
	}
	h, err := newCSVHeader(row)
	if err != nil {
		return err
	}
	var tags []tagVal
	for {
		row, err := r.Read()
		var pe *csv.ParseError
		switch {
		case err == io.EOF:
			return nil
		case errors.As(err, &pe):
			b.problem(0, "line %d of the CSV could not be read: %v", pe.Line, pe.Err)
			continue
		case err != nil:
			return err
		case blankRow(row):
			continue
		}
		rec := b.next()
		var e Entry
		e, tags = h.entry(b, rec, row, tags[:0])
		if err := b.add(rec, e); err != nil {
			return err
		}
	}
}

// csvReader reads records separated by sep; rows may have fewer or more
// cells than the header.
func csvReader(r io.Reader, sep rune) *csv.Reader {
	cr := csv.NewReader(r)
	cr.Comma = sep
	cr.LazyQuotes = true
	cr.FieldsPerRecord = -1
	cr.ReuseRecord = true
	return cr
}

// csvSeparator is the separator a header line uses: a semicolon when it
// has more semicolons than commas outside quotes, else a comma.
func csvSeparator(line []byte) rune {
	commas, semis, quoted := 0, 0, false
	for _, c := range line {
		switch {
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == ',':
			commas++
		case c == ';':
			semis++
		}
	}
	if semis > commas {
		return ';'
	}
	return ','
}

// firstLine is b up to its first line break.
func firstLine(b []byte) []byte {
	if i := bytes.IndexAny(b, "\r\n"); i >= 0 {
		return b[:i]
	}
	return b
}

func blankRow(row []string) bool {
	for _, c := range row {
		if strings.TrimSpace(c) != "" {
			return false
		}
	}
	return true
}

// entry reads one row: each cell repaired and bounded, renamed to its
// tag (or tags, for a list) and read by the shared table as the type
// the row names, or as a journal article when it names a journal and a
// generic document when not, as a RIS record without a type is. A type,
// PubMed ID or article number that cannot be used is kept under its
// column's name. tags is scratch space, returned for the next row.
func (h *csvHeader) entry(b *builder, rec int, row []string, tags []tagVal) (Entry, []tagVal) {
	typ := ""
	var typeCell, pmid, artNo tagVal // column name, cell
	pages := false
	for i, cell := range row {
		if i >= len(h.cols) {
			break
		}
		cell = strings.TrimSpace(cell)
		if cell == "" {
			continue
		}
		name := h.names[i]
		cell = b.text(rec, name, cell)
		c := h.cols[i]
		if strings.HasPrefix(c.tag, privateTag) && !b.repeat(len(name)) {
			continue // kept under its column's name, in every row
		}
		switch c.kind {
		case csvField:
			tags = append(tags, tagVal{c.tag, cell})
			pages = pages || c.tag == "SP"
		case csvNames, csvInitials, csvFullNames:
			tags = append(tags, tagVal{c.tag, csvNameLines(c.kind, cell)})
		case csvList:
			for _, v := range strings.Split(cell, ";") {
				tags = append(tags, tagVal{c.tag, v})
			}
		case csvZoteroType:
			typ, typeCell = zoteroToCSL[cell], tagVal{name, cell}
		case csvScopusType:
			typ, typeCell = scopusTypes[strings.ToLower(cell)], tagVal{name, cell}
		case csvPMID:
			pmid = tagVal{name, cell}
		case csvArticleNumber:
			artNo = tagVal{name, cell}
		}
	}
	if artNo.val != "" && !pages {
		tags = append(tags, tagVal{"SP", artNo.val})
		artNo.val = ""
	}
	known := typ != ""
	if !known {
		typ = risType("GEN", hasJournal(tags))
	}
	e := readTaggedAs(typ, tags, h.tags.extraKey)
	if p, ok := ncbi.ParsePMID(pmid.val); ok {
		setTextOnce(&e.Item, "PMID", p)
	} else {
		keep(&e, "csv:"+pmid.tag, pmid.val)
	}
	keep(&e, "csv:"+artNo.tag, artNo.val)
	if !known {
		keep(&e, "csv:"+typeCell.tag, typeCell.val)
	}
	return e, tags
}

// csvNameLines turns a cell's names, separated by semicolons, into the
// "Family, Given" lines the table reads.
func csvNameLines(kind csvKind, cell string) string {
	names := strings.Split(cell, ";")
	for i, n := range names {
		n = strings.TrimSpace(n)
		switch kind {
		case csvInitials:
			n = formatNameComma(parseNameInitials(n))
		case csvFullNames:
			n = dropBracketed(n)
		}
		names[i] = n
	}
	return strings.Join(names, "\n")
}

// sniffCSV says whether a file's first line is the header of a list of
// references (csvHeader.citable).
func sniffCSV(head []byte) bool {
	line := firstLine(head)
	if len(line) == 0 {
		return false
	}
	row, err := csvReader(bytes.NewReader(line), csvSeparator(line)).Read()
	if err != nil {
		return false
	}
	h, err := newCSVHeader(row)
	return err == nil && h.citable()
}
