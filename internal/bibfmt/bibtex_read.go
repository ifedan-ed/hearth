package bibfmt

import (
	"strconv"
	"strings"

	"hearth/internal/csl"
	"hearth/internal/ncbi"
)

// BibTeX and BibLaTeX are read by one mapping: BibLaTeX's fields are
// BibTeX's renamed or extended (journaltitle, location, date, urldate),
// and real files mix them. Field meanings follow Zotero's BibTeX
// translator, BibLaTeX's own field list and Pandoc's reader for what
// Zotero does not know. A @set (a group of other records) is no record;
// crossref inheritance (a chapter taking its book's title, editors and
// publisher) is resolved once the whole file is read.

func readBibTeX(in *input, b *builder) error {
	err := parseBibTeX(in, b, func(raw bibRaw) error {
		if raw.typ == "set" || raw.typ == "xdata" {
			b.problem(raw.rec, "@%s groups other records, skipped", raw.typ)
			return nil
		}
		for i := range raw.fields {
			raw.fields[i].val = b.text(raw.rec, raw.fields[i].tag, raw.fields[i].val)
		}
		return b.add(raw.rec, bibEntry(b, raw))
	})
	inheritCrossrefs(b)
	return err
}

// bibReader maps one entry's fields.
type bibReader struct {
	e                     Entry
	typ                   string
	year, month, day, sub string
	eprint, eprintType    string
	others                bool // a list of names ended in "and others"
}

func bibEntry(b *builder, raw bibRaw) Entry {
	r := &bibReader{typ: raw.typ}
	r.e.Key, r.e.Item.ID = raw.key, raw.key
	t, known := bibToCSL[raw.typ]
	if !known {
		t = "document"
		keep(&r.e, "bibtex:@type", raw.typ)
	}
	switch raw.typ {
	case "mastersthesis":
		r.e.Item.Genre = "Master's thesis"
	case "phdthesis":
		r.e.Item.Genre = "PhD thesis"
	}
	r.e.Item.Type = t
	for _, f := range raw.fields {
		r.field(f.tag, f.val)
	}
	if r.others {
		b.problem(raw.rec, "the file cuts its list of names short (\"and others\")")
	}
	r.finish()
	return r.e
}

// thesisTypes are BibLaTeX's thesis type keys and what they say.
var thesisTypes = map[string]string{"phdthesis": "PhD thesis", "mathesis": "Master's thesis", "candthesis": "Candidate thesis", "bathesis": "Bachelor's thesis"}

func (r *bibReader) field(name, raw string) {
	it := &r.e.Item
	text := func() string { return oneLine(decodeLaTeX(raw)) }
	switch name {
	case "author":
		r.names("author", raw)
	case "editor":
		r.names("editor", raw)
	case "translator":
		r.names("translator", raw)
	case "bookauthor":
		r.names("container-author", raw)
	case "title":
		it.Title = text()
	case "subtitle":
		r.sub = text()
	case "shorttitle":
		it.TitleShort = text()
	case "journal", "journaltitle":
		if it.ContainerTitle == "" {
			it.ContainerTitle = text()
		} else {
			setTextOnce(it, "container-title-short", text())
		}
	case "fjournal":
		if it.ContainerTitle != "" {
			setTextOnce(it, "container-title-short", it.ContainerTitle)
		}
		it.ContainerTitle = text()
	case "shortjournal", "journalabbr":
		it.ContainerTitleShort = text()
	case "booktitle":
		// A book's own booktitle (a @proceedings carries one for its
		// papers to inherit) is not its container.
		if it.Type == "book" {
			setTextOnce(it, "title", text())
		} else {
			setTextOnce(it, "container-title", text())
		}
	case "eventtitle":
		setText(it, "event-title", text())
	case "venue":
		setText(it, "event-place", text())
	case "series":
		it.CollectionTitle = text()
	case "number":
		switch it.Type {
		case "report", "patent", "standard", "legislation", "bill":
			it.Number = text()
		case "book", "chapter":
			setText(it, "collection-number", text())
		default:
			setTextOnce(it, "issue", text())
		}
	case "issue":
		it.Issue = text()
	case "volume":
		it.Volume = text()
	case "volumes":
		setText(it, "number-of-volumes", text())
	case "part":
		setText(it, "part", text())
	case "pages":
		p := strings.ReplaceAll(text(), "–", "-")
		if pagesAreCount(it.Type) && !strings.Contains(p, "-") {
			setText(it, "number-of-pages", p)
		} else {
			it.Page = p
		}
	case "pagetotal":
		setText(it, "number-of-pages", text())
	case "chapter":
		setText(it, "chapter-number", text())
	case "year":
		r.year = text()
	case "month":
		r.month = text()
	case "day":
		r.day = text()
	case "date":
		it.Issued = parseDate(text())
	case "urldate", "lastchecked":
		it.Accessed = parseDate(text())
	case "origdate":
		setDate(it, "original-date", parseDate(text()))
	case "eventdate":
		setDate(it, "event-date", parseDate(text()))
	case "publisher":
		it.Publisher = text()
	case "school", "institution", "organization":
		setTextOnce(it, "publisher", text())
	case "address", "location":
		it.PublisherPlace = text()
	case "edition":
		it.Edition = text()
	case "version":
		setText(it, "version", text())
	case "isbn":
		it.ISBN = text()
	case "issn":
		it.ISSN = text()
	case "doi":
		it.DOI = urlText(raw)
	case "pmid":
		it.PMID = text()
	case "pmcid":
		it.PMCID = text()
	case "eprint":
		r.eprint = urlText(raw)
	case "eprinttype", "archiveprefix":
		r.eprintType = strings.ToLower(text())
	case "url":
		it.URL = urlText(raw)
	case "howpublished":
		if u := urlText(raw); strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			setTextOnce(it, "URL", u)
		} else {
			setText(it, "medium", text())
		}
	case "abstract":
		it.Abstract = paragraphs(raw)
	case "keywords", "keyword":
		// Split at commas and semicolons outside braces: a braced
		// keyword keeps its comma ({Child, Preschool}).
		for _, part := range splitTopLevel(strings.ReplaceAll(raw, ";", ","), ',') {
			r.e.Tags = append(r.e.Tags, oneLine(decodeLaTeX(part)))
		}
	case "note":
		// Identifier lines ("PMID: 123") fill identifiers, as Zotero
		// reads them; the rest is a note.
		r.e.Notes = append(r.e.Notes, idLines(it, paragraphs(raw)))
	case "annote", "annotation", "comment", "review", "notes":
		r.e.Notes = append(r.e.Notes, paragraphs(raw))
	case "addendum":
		it.Note = idLines(it, paragraphs(raw))
	case "file":
		r.e.Files = append(r.e.Files, parseFileField(raw)...)
	case "pdf", "path":
		r.e.Files = append(r.e.Files, File{Path: urlText(raw), MIME: "application/pdf"})
	case "language", "langid":
		setTextOnce(it, "language", text())
	case "type":
		if g, ok := thesisTypes[strings.ToLower(text())]; ok {
			it.Genre = g
		} else {
			it.Genre = text()
		}
	case "entrysubtype":
		switch strings.ToLower(text()) {
		case "magazine":
			it.Type = "article-magazine"
		case "newspaper":
			it.Type = "article-newspaper"
		default:
			keep(&r.e, "bibtex:"+name, raw)
		}
	case "copyright", "rights":
		setText(it, "license", text())
	case "callnumber":
		setText(it, "call-number", text())
	default:
		keep(&r.e, "bibtex:"+name, raw)
	}
}

// names reads a list of names. A last "others" is BibTeX's "et al.", not
// somebody's name; in braces it would be one.
func (r *bibReader) names(v, raw string) {
	list := splitBibNames(raw)
	if n := len(list) - 1; n > 0 && list[n] == "others" {
		r.others, list = true, list[:n]
	}
	for _, s := range list {
		if n := parseNameBibTeX(s); n != (csl.Name{}) {
			addName(&r.e, v, n)
		}
	}
}

// finish settles fields that need others: subtitle, the date from year,
// month and day, eprints.
func (r *bibReader) finish() {
	it := &r.e.Item
	if r.sub != "" {
		if it.Title == "" || strings.ContainsAny(it.Title[len(it.Title)-1:], ":?!.") {
			it.Title = strings.TrimSpace(it.Title + " " + r.sub)
		} else {
			it.Title += ": " + r.sub
		}
	}
	if it.Issued == nil && r.year != "" {
		it.Issued = bibDate(r.year, r.month, r.day)
		if it.Issued == nil {
			setText(it, "status", r.year)
		}
	}
	switch r.eprintType {
	case "pubmed":
		setTextOnce(it, "PMID", r.eprint)
	case "pmc":
		setTextOnce(it, "PMCID", r.eprint)
	case "":
		if r.eprint != "" {
			keep(&r.e, "bibtex:eprint", r.eprint)
		}
	default:
		keep(&r.e, "bibtex:eprint", r.eprint)
		keep(&r.e, "bibtex:eprinttype", r.eprintType)
	}
	// An ID that is not one (Zotero's test has "pmid = {P123456}") is
	// kept as written rather than dropped by tidy.
	if it.PMID != "" {
		if _, ok := ncbi.ParsePMID(it.PMID); !ok {
			keep(&r.e, "bibtex:pmid", it.PMID)
			it.PMID = ""
		}
	}
}

// paragraphs is a long text field as TeX reads it: a line break is a
// space and a blank line starts a paragraph, so the source's wrapping and
// indentation go.
func paragraphs(raw string) string {
	var paras []string
	for _, p := range strings.Split(strings.ReplaceAll(raw, "\r", ""), "\n\n") {
		if p = oneLine(decodeLaTeX(p)); p != "" {
			paras = append(paras, p)
		}
	}
	return strings.Join(paras, "\n\n")
}

// bibDate is BibTeX's year, month and day as a date; nil when the year
// is not a year ("in press").
func bibDate(year, month, day string) *csl.Date {
	y, err := strconv.Atoi(strings.TrimSpace(year))
	if err != nil {
		if d := parseDate(year); d != nil && d.Raw == "" {
			return d
		}
		return nil
	}
	p := ymd{y: y}
	m := strings.ToLower(strings.TrimSpace(month))
	if n, err := strconv.Atoi(m); err == nil && n >= 1 && n <= 12 {
		p.m = n
	} else if n := monthNames[m]; n > 0 {
		p.m = n
	} else if len(m) >= 3 {
		p.m = monthNames[m[:3]]
	}
	if p.m > 0 {
		if d, err := strconv.Atoi(strings.TrimSpace(day)); err == nil && d >= 1 && d <= 31 {
			p.d = d
		}
	}
	return toDate(p, ymd{})
}

// urlText is a field kept as written (an address, a DOI, a path): only
// braces and \url{} come off, and LaTeX's escaped specials are unescaped.
func urlText(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, `\url{`) || strings.HasPrefix(s, `\href{`) {
		if arg, _ := argument(s, strings.IndexByte(s, '{')); arg != "" {
			s = arg
		}
	}
	s = strings.NewReplacer(`\_`, "_", `\%`, "%", `\&`, "&", `\#`, "#", `\$`, "$", `\~`, "~", "{", "", "}", "").Replace(s)
	return strings.TrimSpace(s)
}

// parseFileField reads the file field Zotero, JabRef and Mendeley write:
// attachments separated by ";", each "title:path:type" or just a path,
// with "\" escaping ":" and ";" inside.
func parseFileField(raw string) []File {
	var files []File
	for _, rec := range splitEscaped(raw, ';') {
		parts := splitEscaped(rec, ':')
		var f File
		switch len(parts) {
		case 1:
			f.Path = unescapeFile(parts[0])
		case 3:
			f.Title, f.Path, f.MIME = unescapeFile(parts[0]), unescapeFile(parts[1]), unescapeFile(parts[2])
			if strings.Contains(strings.ToLower(f.MIME), "pdf") {
				f.MIME = "application/pdf"
			}
		default:
			// "C:\dir\file.pdf" written unescaped: the colon after a
			// drive letter is no separator, and Zotero cannot place the
			// file either; it is skipped.
			continue
		}
		if f.Path = strings.TrimSpace(f.Path); f.Path != "" {
			files = append(files, f)
		}
	}
	return files
}

// splitEscaped splits s at sep where sep is not escaped with "\".
func splitEscaped(s string, sep byte) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case sep:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// unescapeFile drops the "\" before escaped characters of a file field
// and Mendeley's $\backslash$.
func unescapeFile(s string) string {
	s = strings.ReplaceAll(s, `$\backslash$`, `\`)
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && !isASCIILetter(s[i+1]) && !isDigit(s[i+1]) {
			i++
		}
		b.WriteByte(s[i])
	}
	return strings.TrimSpace(b.String())
}

// inherited are the text variables a record takes from its parent.
var inherited = []string{"publisher", "publisher-place", "volume", "collection-title", "collection-number", "ISBN", "edition", "language", "event-title", "event-place"}

// inheritCrossrefs fills what a record leaves empty from the record its
// crossref field names (BibTeX's and BibLaTeX's inheritance): the
// parent's title becomes the child's container, and editors, publisher,
// place, date, volume, series and ISBN carry over. Any number of records
// may name one parent, so what they take counts as repeated text.
func inheritCrossrefs(b *builder) {
	entries := b.entries
	byKey := map[string]int{}
	for i := range entries {
		if k := entries[i].Key; k != "" {
			if _, dup := byKey[strings.ToLower(k)]; !dup {
				byKey[strings.ToLower(k)] = i
			}
		}
	}
	for i := range entries {
		ref := entries[i].Extra["bibtex:crossref"]
		pi, ok := byKey[strings.ToLower(strings.TrimSpace(stripBraces(ref)))]
		if ref == "" || !ok || pi == i {
			continue
		}
		c, p := &entries[i].Item, &entries[pi].Item
		size := len(p.ContainerTitle) + len(p.Title)
		for _, n := range p.Editor {
			size += 16 + len(n.Family) + len(n.Given) + len(n.Literal)
		}
		for _, v := range inherited {
			size += len(getText(p, v))
		}
		if !b.repeat(size) {
			return
		}
		if c.ContainerTitle == "" {
			c.ContainerTitle = firstNonEmpty(p.ContainerTitle, p.Title)
		}
		if len(c.Editor) == 0 {
			c.Editor = p.Editor
		}
		for _, v := range inherited {
			setTextOnce(c, v, getText(p, v))
		}
		if c.Issued == nil {
			c.Issued = p.Issued
		}
	}
}
