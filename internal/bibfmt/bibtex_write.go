package bibfmt

import (
	"bufio"
	"fmt"
	"io"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"hearth/internal/csl"
)

// The BibTeX and BibLaTeX writers share one field order and differ in
// names where the two differ (journal/journaltitle, address/location,
// year and month/date, school/institution), as Zotero's two translators
// do. Text is LaTeX-escaped, titles have their capitals protected with
// braces, addresses, DOIs and paths are written as they are, and personal
// notes go in annote, which bibliography styles do not print (note is
// printed). Fields kept from a BibTeX file ("bibtex:..." in Entry.Extra)
// are written back as they were read.

func writeBibTeX(w io.Writer, entries []Entry, latex bool) error {
	bw := bufio.NewWriter(w)
	keys := map[string]int{}
	for i := range entries {
		if i > 0 {
			bw.WriteString("\n")
		}
		writeBibEntry(bw, &entries[i], latex, keys)
	}
	return bw.Flush()
}

// bibOut collects one entry's fields in order, each name once.
type bibOut struct {
	fields []tagVal
	seen   map[string]bool
}

// text adds an escaped text field; title fields get their capitals
// protected.
func (o *bibOut) text(name, val string) {
	if val = strings.TrimSpace(val); val == "" {
		return
	}
	v := encodeLaTeX(val)
	switch name {
	case "title", "shorttitle", "booktitle", "series", "eventtitle":
		v = protectCaps(v)
	}
	o.raw(name, v)
}

// raw adds a field written as it is (balanced braces assumed).
func (o *bibOut) raw(name, val string) {
	if strings.TrimSpace(val) == "" || o.seen[name] {
		return
	}
	o.seen[name] = true
	o.fields = append(o.fields, tagVal{name, val})
}

// verbatim adds an address, DOI or path: written as is, with braces
// (which would end the field) percent-encoded.
func (o *bibOut) verbatim(name, val string) {
	o.raw(name, strings.NewReplacer("{", "%7B", "}", "%7D").Replace(strings.TrimSpace(val)))
}

func (o *bibOut) names(name string, ns []csl.Name) {
	parts := make([]string, 0, len(ns))
	for _, n := range ns {
		parts = append(parts, formatNameBibTeX(n))
	}
	o.raw(name, strings.Join(parts, " and "))
}

func writeBibEntry(w *bufio.Writer, e *Entry, latex bool, keys map[string]int) {
	it := &e.Item
	t := cslType(it.Type)
	o := &bibOut{seen: map[string]bool{}}
	typ := bibEntryType(e, t, latex)
	pick := func(bibtex, biblatex string) string {
		if latex {
			return biblatex
		}
		return bibtex
	}

	o.names("author", it.Author)
	o.names("editor", it.Editor)
	o.names("translator", getNames(it, "translator"))
	o.names("bookauthor", getNames(it, "container-author"))
	o.text("title", it.Title)
	o.text("shorttitle", it.TitleShort)
	switch t {
	case "chapter", "paper-conference", "entry-encyclopedia", "entry-dictionary", "entry":
		o.text("booktitle", it.ContainerTitle)
	default:
		o.text(pick("journal", "journaltitle"), it.ContainerTitle)
	}
	o.text("shortjournal", it.ContainerTitleShort)
	o.text("series", it.CollectionTitle)
	o.text("eventtitle", getText(it, "event-title"))
	o.text("venue", getText(it, "event-place"))
	writeBibDate(o, it, latex)
	o.text("volume", it.Volume)
	switch t {
	case "report", "patent", "standard", "legislation", "bill":
		o.text("number", it.Number)
		o.text("issue", it.Issue)
	case "book", "chapter":
		o.text("number", getText(it, "collection-number"))
		o.text("issue", it.Issue)
	default:
		o.text("number", it.Issue)
	}
	o.raw("pages", bibPages(it.Page))
	o.text("pagetotal", getText(it, "number-of-pages"))
	o.text("volumes", getText(it, "number-of-volumes"))
	o.text("part", getText(it, "part"))
	o.text("chapter", getText(it, "chapter-number"))
	o.text("edition", it.Edition)
	o.text("version", getText(it, "version"))
	switch {
	case t == "thesis":
		o.text(pick("school", "institution"), it.Publisher)
	case t == "report":
		o.text("institution", it.Publisher)
	default:
		o.text("publisher", it.Publisher)
	}
	o.text(pick("address", "location"), it.PublisherPlace)
	o.text("type", bibGenre(typ, it.Genre, latex))
	o.text("isbn", it.ISBN)
	o.text("issn", it.ISSN)
	o.verbatim("doi", it.DOI)
	o.verbatim("pmid", it.PMID)
	o.verbatim("pmcid", it.PMCID)
	o.verbatim("url", it.URL)
	if from, _, ok := dateParts(it.Accessed); ok {
		o.raw("urldate", formatISO(from))
	}
	o.text("howpublished", getText(it, "medium"))
	o.text("language", it.Language)
	o.text(pick("copyright", "rights"), getText(it, "license"))
	o.text("abstract", it.Abstract)
	o.raw("keywords", bibKeywords(e.Tags))
	o.text("addendum", it.Note)
	o.text("annote", strings.Join(e.Notes, "\n\n"))
	o.raw("file", fileField(e.Files))
	for _, k := range sortedKeys(e.Extra, "bibtex:") {
		name := k[len("bibtex:"):]
		if !strings.HasPrefix(name, "@") && validBibName(name) {
			if v := e.Extra[k]; balanced(v) {
				o.raw(name, v)
			} else {
				o.text(name, v) // it would end the record early, or never
			}
		}
	}

	fmt.Fprintf(w, "@%s{%s", typ, citeKey(e, keys))
	for _, f := range o.fields {
		val := "{" + f.val + "}"
		if f.tag == "month" && !latex {
			val = f.val // a month macro
		}
		fmt.Fprintf(w, ",\n  %s = %s", f.tag, val)
	}
	w.WriteString("\n}\n")
}

// balanced says whether every brace of a field's source is closed inside
// it, as the reader counts them.
func balanced(s string) bool {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if i++; i == len(s) {
				return false
			}
		case '{':
			depth++
		case '}':
			if depth--; depth < 0 {
				return false
			}
		}
	}
	return depth == 0
}

// bibPages writes a page range with BibTeX's "--" between its ends.
func bibPages(p string) string {
	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '-' || r == '–' || r == '—' })
	for i := range parts {
		parts[i] = encodeLaTeX(strings.TrimSpace(parts[i]))
	}
	return strings.Join(parts, "--")
}

// bibKeywords is the keywords field: tags joined with ", ", a tag with
// a comma of its own in braces.
func bibKeywords(tags []string) string {
	parts := make([]string, 0, len(tags))
	for _, t := range tags {
		v := encodeLaTeX(t)
		if strings.ContainsAny(t, ",;") {
			v = "{" + v + "}"
		}
		parts = append(parts, v)
	}
	return strings.Join(parts, ", ")
}

// bibEntryType is the entry type written: the type a BibTeX file named
// when no CSL type held it, else the table's.
func bibEntryType(e *Entry, t string, latex bool) string {
	if orig := e.Extra["bibtex:@type"]; orig != "" && validBibName(orig) {
		return orig
	}
	table := cslToBibTeX
	if latex {
		table = cslToBibLaTeX
	}
	typ := table[t]
	if typ == "" {
		typ = "misc"
	}
	if typ == "phdthesis" && strings.Contains(strings.ToLower(e.Item.Genre), "master") {
		typ = "mastersthesis"
	}
	return typ
}

// bibGenre is the type field: nothing when the entry type already says
// it (@phdthesis, or BibLaTeX's @thesis with its own keys).
func bibGenre(typ, genre string, latex bool) string {
	switch {
	case typ == "phdthesis" && genre == "PhD thesis", typ == "mastersthesis" && genre == "Master's thesis":
		return ""
	case latex && typ == "thesis":
		for k, v := range thesisTypes {
			if v == genre {
				return k
			}
		}
	}
	return genre
}

// writeBibDate writes the date: BibLaTeX's date (ranges too), BibTeX's
// year, month (a macro) and day. A date without parts keeps its text in
// year, where BibTeX prints it.
func writeBibDate(o *bibOut, it *csl.Item, latex bool) {
	from, _, ok := dateParts(it.Issued)
	if !ok {
		if s := firstNonEmpty(dateText(it.Issued), getText(it, "status")); s != "" {
			o.text("year", s)
		}
		return
	}
	if latex {
		o.raw("date", formatEDTF(it.Issued))
		return
	}
	o.raw("year", fmt.Sprintf("%d", from.y))
	// A CSL date may hold a season (13 to 24) where the month goes, which
	// BibTeX has no macro for.
	if from.m > 0 && from.m <= 12 {
		o.raw("month", monthFull(from.m)[:3])
		if from.d > 0 {
			o.raw("day", fmt.Sprintf("%d", from.d))
		}
	}
}

// fileField is the file field as Zotero writes it:
// "title:path:type;...", with "\" before ":", ";" and "\" inside.
func fileField(files []File) string {
	esc := strings.NewReplacer(`\`, `\\`, `:`, `\:`, `;`, `\;`, "{", "", "}", "")
	var parts []string
	for _, f := range files {
		p := firstNonEmpty(f.Path, f.URL)
		if p == "" {
			continue
		}
		parts = append(parts, esc.Replace(f.Title)+":"+esc.Replace(p)+":"+esc.Replace(f.MIME))
	}
	return strings.Join(parts, ";")
}

func validBibName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isIdent(s[i]) || s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// citeKey is the entry's key, or one made as Zotero makes them
// (author_titleword_year, in ASCII), unique within the file: a repeated
// key gets a, b, c... and then _27, _28 (keys counts the uses of each
// base, so a file of many repeats costs no more than one of none).
func citeKey(e *Entry, keys map[string]int) string {
	key := strings.TrimSpace(e.Key)
	if key == "" || strings.ContainsAny(key, ",{}() \t\n\"") {
		key = makeKey(&e.Item)
	}
	base := strings.ToLower(key)
	for {
		n := keys[base]
		keys[base] = n + 1
		cand := key
		switch {
		case n == 0:
		case n <= 26:
			cand = fmt.Sprintf("%s%c", key, 'a'+rune(n-1))
		default:
			cand = fmt.Sprintf("%s_%d", key, n)
		}
		if n == 0 || keys[strings.ToLower(cand)] == 0 {
			if n > 0 {
				keys[strings.ToLower(cand)] = 1
			}
			return cand
		}
	}
}

// makeKey builds author_titleword_year.
func makeKey(it *csl.Item) string {
	who := "noauthor"
	if ns := append(append([]csl.Name{}, it.Author...), it.Editor...); len(ns) > 0 {
		who = firstNonEmpty(ns[0].Family, ns[0].Literal)
	}
	word := ""
	for _, w := range strings.Fields(it.Title) {
		if a := asciiWord(w); len(a) > 3 || (len(a) > 0 && word == "" && len(strings.Fields(it.Title)) == 1) {
			word = a
			break
		}
	}
	year := "????"
	if y := it.Year(); y > 0 {
		year = fmt.Sprintf("%d", y)
	}
	first, _, _ := strings.Cut(who, " ")
	parts := []string{firstNonEmpty(asciiWord(first), "noauthor")}
	if word != "" {
		parts = append(parts, word)
	}
	return strings.Join(append(parts, year), "_")
}

// asciiWord is w in lower-case ASCII letters and digits (accents
// removed: "Müller" is "muller").
func asciiWord(w string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(w) {
		switch {
		case r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}
