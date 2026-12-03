package bibfmt

import (
	"net/url"
	"path"
	"regexp"
	"strings"

	"hearth/internal/csl"
	"hearth/internal/ncbi"
)

// RIS and EndNote XML describe a record with the same fields: EndNote
// wrote both, and its XML elements are its RIS tags spelt out
// (secondary-title is T2, pub-location is CY). So both formats share
// this one table, keyed by RIS tag. Which CSL variable a tag fills
// depends on the type, as in Zotero's RIS translator (T2 is a journal for
// an article, the series for a book, the conference for a paper); the
// *Var functions say which, and the writer uses the same functions, so a
// record written and read back lands where it started.

// tagVal is one tagged field of a record.
type tagVal struct{ tag, val string }

// t2Var is the variable of T2 (EndNote's secondary-title).
func t2Var(t string) string {
	switch t {
	case "book", "report", "map", "software":
		return "collection-title"
	case "paper-conference":
		return "event-title"
	}
	return "container-title"
}

// a2Var, a3Var and a4Var are the name variables of the secondary,
// tertiary and subsidiary authors.
func a2Var(t string) string {
	switch t {
	case "book", "report":
		return "collection-editor"
	case "personal_communication":
		return "recipient"
	case "interview":
		return "interviewer"
	case "song":
		return "performer"
	}
	return "editor"
}

func a3Var(t string) string {
	switch t {
	case "book":
		return "editor"
	case "thesis":
		return "contributor"
	case "motion_picture", "broadcast":
		return "producer"
	}
	return "collection-editor"
}

func a4Var(t string) string {
	switch t {
	case "paper-conference", "motion_picture", "dataset":
		return "contributor"
	}
	return "translator"
}

// m1Var is the variable of M1 ("Number"), "" where it has none and is
// kept as it was.
func m1Var(t string) string {
	switch t {
	case "book":
		return "collection-number"
	case "article-journal", "article-magazine", "article-newspaper":
		return "issue"
	case "bill", "legislation", "hearing", "broadcast":
		return "number"
	}
	return ""
}

// m3Var is the variable of M3 ("Type of Work"): the genre, except for
// articles and books, whose "type" is a database's label ("Journal
// Article") and is kept as it was.
func m3Var(t string) string {
	switch t {
	case "article-journal", "article-magazine", "article-newspaper", "book", "chapter", "paper-conference":
		return ""
	}
	return "genre"
}

// snNumber says whether SN is the type's number (a report's or patent's
// number) rather than an ISBN or ISSN.
func snNumber(t string) bool { return t == "report" || t == "patent" || t == "standard" }

// pagesAreCount says whether SP is the number of pages for the type.
func pagesAreCount(t string) bool { return t == "book" || t == "thesis" || t == "manuscript" }

var issnRe = regexp.MustCompile(`^\d{4}-?\d{3}[\dXx]$`)

// fileTagMIME is the attachment tags' kind of file.
var fileTagMIME = map[string]string{"L1": "application/pdf", "L2": "text/html", "L4": ""}

// taggedReader turns one record's tags into an Entry.
type taggedReader struct {
	e        Entry
	typ      string
	extraKey func(tag string) string
	dates    map[string]string // DA, PY, Y1: combined at the end
	sp, ep   string
	an, db   string
	keywords []string
}

// readTagged is the Entry of a record of RIS type ty (EndNote records
// arrive with their RIS type, Refer and Web of Science records with the
// RIS type of theirs). extraKey names a tag with no CSL home in
// Entry.Extra.
func readTagged(ty string, tags []tagVal, extraKey func(string) string) Entry {
	e := readTaggedAs(risType(ty, hasJournal(tags)), tags, extraKey)
	if ty == "INPR" {
		setText(&e.Item, "status", "in press")
	}
	return e
}

// readTaggedAs is readTagged for a record whose CSL type t is already
// known: a CSV export names Zotero's or Scopus's own types, which map to
// CSL directly and would lose detail passing through a RIS type.
func readTaggedAs(t string, tags []tagVal, extraKey func(string) string) Entry {
	r := &taggedReader{typ: t, extraKey: extraKey, dates: map[string]string{}}
	r.e.Item.Type = t
	for _, tv := range tags {
		r.field(tv.tag, tv.val)
	}
	r.finish()
	return r.e
}

// hasJournal says whether a record names a journal (or another
// container), which makes a generic record a journal article.
func hasJournal(tags []tagVal) bool {
	for _, t := range tags {
		switch t.tag {
		case "T2", "JF", "JO", "JA", "J2", "J1":
			if strings.TrimSpace(t.val) != "" {
				return true
			}
		}
	}
	return false
}

func (r *taggedReader) field(tag, val string) {
	if r.multiLine(tag, val) {
		return
	}
	it := &r.e.Item
	t := r.typ
	line := oneLine(val)
	switch tag {
	case "TY", "ER":
	case "TI", "T1", "CT":
		setTextOnce(it, "title", line)
	case "BT":
		if t == "book" || t == "manuscript" {
			setTextOnce(it, "title", line)
		} else {
			setTextOnce(it, "container-title", line)
		}
	case "T2":
		setTextOnce(it, t2Var(t), line)
	case "T3":
		setTextOnce(it, "collection-title", line)
	case "C3":
		if t == "paper-conference" {
			setTextOnce(it, "container-title", line)
		} else {
			r.keep(tag, val)
		}
	case "JF":
		setTextOnce(it, "container-title", line)
	case "JO", "JA", "J2", "J1":
		setTextOnce(it, "container-title-short", line)
	case "ST":
		setTextOnce(it, "title-short", line)
	case "VL":
		if t == "patent" || t == "webpage" {
			// EndNote puts other things here for these (Zotero).
			r.keep(tag, val)
		} else {
			setTextOnce(it, "volume", line)
		}
	case "IS":
		if t == "patent" {
			setTextOnce(it, "number", line)
		} else {
			setTextOnce(it, "issue", line)
		}
	case "SP":
		r.sp = line
	case "EP":
		r.ep = line
	case "CY":
		setTextOnce(it, "publisher-place", line)
	case "C1":
		if t == "paper-conference" {
			setTextOnce(it, "event-place", line)
		} else {
			r.keep(tag, val)
		}
	case "PB":
		setTextOnce(it, "publisher", line)
	case "SN":
		r.serial(line)
	case "ET":
		if t == "software" || t == "dataset" {
			setTextOnce(it, "version", line)
		} else {
			setTextOnce(it, "edition", line)
		}
	case "SE":
		setTextOnce(it, "section", line)
	case "NV":
		setTextOnce(it, "number-of-volumes", line)
	case "M1":
		if v := m1Var(t); v != "" && getText(it, v) == "" {
			setText(it, v, line)
		} else {
			r.keep(tag, val)
		}
	case "M3":
		switch {
		case ncbi.NormalizeDOI(line) != "" && strings.Contains(line, "10."):
			setTextOnce(it, "DOI", line)
		case m3Var(t) != "":
			setTextOnce(it, m3Var(t), line)
		default:
			r.keep(tag, val)
		}
	case "DA", "PY", "Y1":
		if r.dates[tag] == "" {
			r.dates[tag] = line
		}
	case "Y2":
		if it.Accessed == nil {
			if p, ok := parseRISDate(line); ok && p.y > 0 {
				it.Accessed = toDate(p, ymd{})
			} else {
				it.Accessed = parseDate(line)
			}
		}
	case "DO":
		setTextOnce(it, "DOI", line)
	case "AN":
		r.an = line
	case "DB":
		r.db = line
	case "DP":
		setTextOnce(it, "source", line)
	case "H1":
		// Citavi's library catalogue.
		setTextOnce(it, "source", line)
	case "CN", "H2":
		setTextOnce(it, "call-number", line)
	case "LA":
		setTextOnce(it, "language", line)
	case "C2":
		if p, ok := ncbi.ParsePMCID(line); ok && strings.HasPrefix(strings.ToUpper(line), "PMC") {
			setTextOnce(it, "PMCID", p)
		} else {
			r.keep(tag, val)
		}
	case "ID":
		if r.e.Key == "" {
			r.e.Key, it.ID = line, line
		}
	default:
		r.keep(tag, val)
	}
}

// multiLine reads the fields whose value is read line by line or kept as
// written (names, abstracts, notes, addresses, keywords), and reports
// whether tag was one. They are the long values, so they are kept apart
// from field's other cases, which read the value folded to one line:
// folding a long abstract only to drop the result was most of the time
// a record took.
func (r *taggedReader) multiLine(tag, val string) bool {
	it := &r.e.Item
	t := r.typ
	switch tag {
	case "AU", "A1":
		r.names("author", val)
	case "A2":
		r.names(a2Var(t), val)
	case "A3":
		r.names(a3Var(t), val)
	case "A4":
		r.names(a4Var(t), val)
	case "ED":
		r.names("editor", val)
	case "AB", "N2":
		if it.Abstract == "" {
			it.Abstract = strings.TrimSpace(val)
		} else if strings.TrimSpace(val) != it.Abstract {
			r.e.Notes = append(r.e.Notes, val)
		}
	case "M2":
		if it.Note == "" {
			it.Note = idLines(it, val)
		} else {
			r.keep(tag, val)
		}
	case "UR":
		for _, u := range lines(val) {
			if it.URL == "" {
				it.URL = u
			} else {
				r.e.Files = append(r.e.Files, File{URL: u})
			}
		}
	case "L1", "L2", "L4":
		for _, v := range lines(val) {
			r.e.Files = append(r.e.Files, fileFromTag(v, fileTagMIME[tag]))
		}
	case "KW":
		r.keywords = append(r.keywords, lines(val)...)
	case "N1", "RN":
		r.e.Notes = append(r.e.Notes, val)
		for _, l := range strings.Split(val, "\n") {
			idLine(it, l)
		}
	default:
		return false
	}
	return true
}

func (r *taggedReader) keep(tag, val string) { keep(&r.e, r.extraKey(tag), val) }

func (r *taggedReader) names(v, val string) {
	for _, l := range lines(val) {
		if n := parseNameComma(l); n != (csl.Name{}) {
			addName(&r.e.Item, v, n)
		}
	}
}

// serial reads SN: a report's or patent's number, else ISSNs and ISBNs
// told apart by their shape (a record may carry several, one per line or
// separated by commas; they are kept as one comma-separated text).
func (r *taggedReader) serial(val string) {
	it := &r.e.Item
	if snNumber(r.typ) && it.Number == "" {
		it.Number = val
		return
	}
	for _, s := range strings.FieldsFunc(val, func(c rune) bool { return c == ',' || c == ';' || c == ' ' }) {
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "(") {
			continue // "(Print)", "(Electronic)"
		}
		v := "ISBN"
		if issnRe.MatchString(s) {
			v = "ISSN"
		}
		if old := getText(it, v); old == "" {
			setText(it, v, s)
		} else if !strings.Contains(old, s) {
			setText(it, v, old+", "+s)
		}
	}
}

// finish settles what needs the whole record: the date from DA, PY and
// Y1, the pages, PubMed accession numbers, tags.
func (r *taggedReader) finish() {
	it := &r.e.Item
	it.Issued = risIssued(r.dates["DA"], r.dates["PY"], r.dates["Y1"])
	// Some publishers (Nature) give only the journal's abbreviation.
	if it.ContainerTitle == "" && it.ContainerTitleShort != "" && t2Var(r.typ) == "container-title" {
		it.ContainerTitle = it.ContainerTitleShort
	}
	switch {
	case r.sp != "" && r.ep != "" && !strings.ContainsAny(r.sp, "-–"):
		it.Page = r.sp + "-" + r.ep
	case r.sp != "" && pagesAreCount(r.typ) && !strings.ContainsAny(r.sp, "-–"):
		setText(it, "number-of-pages", r.sp)
	case r.sp != "":
		it.Page = r.sp
	case r.ep != "":
		it.Page = r.ep
	}
	if r.an != "" {
		low := strings.ToLower(r.db)
		if p, ok := ncbi.ParsePMID(r.an); ok && (strings.Contains(low, "pubmed") || strings.Contains(low, "medline") || low == "nlm") {
			setTextOnce(it, "PMID", p)
			r.db = ""
		} else {
			setText(it, "archive_location", r.an)
		}
	}
	if r.db != "" {
		setText(it, "archive", r.db)
	}
	// One keyword line holding a list is split at commas and semicolons,
	// as Zotero does.
	if len(r.keywords) == 1 {
		r.keywords = strings.FieldsFunc(r.keywords[0], func(c rune) bool { return c == ',' || c == ';' })
	}
	r.e.Tags = r.keywords
}

// risIssued is the date of a record from its DA (full date), PY
// (year, perhaps with more) and the old Y1: DA wins; a DA without a year
// ("Mar 3", as EndNote writes it) takes PY's year.
func risIssued(da, py, y1 string) *csl.Date {
	if py == "" {
		py = y1
	}
	pd, pyOK := parseRISDate(py)
	if da != "" {
		dd, ok := parseRISDate(da)
		if ok && dd.y == 0 && pyOK && pd.y > 0 {
			dd.y = pd.y
		}
		if ok && dd.y > 0 {
			return toDate(dd, ymd{})
		}
		if !pyOK {
			return parseDate(da)
		}
	}
	if pyOK && pd.y > 0 {
		return toDate(pd, ymd{})
	}
	if py != "" {
		return parseDate(py)
	}
	return nil
}

// fileFromTag is an attachment named by L1, L2 or L4: a web address, or
// a path in the export (EndNote's internal-pdf:// is its PDF folder, as
// Zotero reads it).
func fileFromTag(v, mime string) File {
	v = strings.TrimSpace(v)
	low := strings.ToLower(v)
	switch {
	case strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://"):
		return File{URL: v, MIME: mime}
	case strings.HasPrefix(low, "internal-pdf://"):
		v = "PDF/" + v[len("internal-pdf://"):]
	case strings.HasPrefix(low, "file://"):
		v = strings.TrimPrefix(v[len("file://"):], "localhost")
		if u, err := url.PathUnescape(v); err == nil {
			v = u
		}
	}
	if mime == "" && strings.EqualFold(path.Ext(v), ".pdf") {
		mime = "application/pdf"
	}
	title := strings.TrimSuffix(path.Base(v), path.Ext(v))
	return File{Path: v, MIME: mime, Title: title}
}

// lines are a value's non-empty lines, trimmed.
func lines(val string) []string {
	var out []string
	for _, l := range strings.Split(val, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// writeTags is an entry as its RIS type and tags, in a fixed order, for
// RIS and EndNote XML (each writes its own kept fields from Entry.Extra
// after these).
func writeTags(e *Entry) (ty string, tags []tagVal) {
	it := &e.Item
	t := cslType(it.Type)
	ty = cslToRIS[t]
	if ty == "" {
		ty = "GEN"
	}
	if t == "article-journal" && getText(it, "status") == "in press" {
		ty = "INPR"
	}
	add := func(tag, val string) {
		if val = strings.TrimSpace(val); val != "" {
			tags = append(tags, tagVal{tag, val})
		}
	}
	addNames := func(tag, v string) {
		for _, n := range getNames(it, v) {
			add(tag, formatNameComma(n))
		}
	}
	add("ID", e.Key)
	add("TI", it.Title)
	add("T2", getText(it, t2Var(t)))
	if t2Var(t) != "collection-title" {
		add("T3", it.CollectionTitle)
	}
	if t == "paper-conference" {
		add("C3", it.ContainerTitle)
	} else if t2Var(t) != "container-title" {
		add("JF", it.ContainerTitle)
	}
	addNames("AU", "author")
	addNames("A2", a2Var(t))
	addNames("A3", a3Var(t))
	addNames("A4", a4Var(t))
	if a2Var(t) != "editor" && a3Var(t) != "editor" {
		addNames("ED", "editor")
	}
	if from, _, ok := dateParts(it.Issued); ok {
		add("PY", formatRISDate(ymd{y: from.y}))
		if from.m > 0 {
			add("DA", formatRISDate(from))
		}
	} else {
		add("DA", dateText(it.Issued))
	}
	if from, _, ok := dateParts(it.Accessed); ok {
		add("Y2", formatRISDate(from))
	}
	if t == "software" || t == "dataset" {
		add("ET", getText(it, "version"))
	} else {
		add("ET", it.Edition)
	}
	add("VL", it.Volume)
	add("IS", it.Issue)
	writePages(it, t, add)
	add("NV", getText(it, "number-of-volumes"))
	add("SE", getText(it, "section"))
	if v := m1Var(t); v != "" && v != "issue" {
		add("M1", getText(it, v))
	}
	if t == "paper-conference" {
		add("C1", getText(it, "event-place"))
	}
	add("M3", getText(it, m3Var(t)))
	add("CY", it.PublisherPlace)
	add("PB", it.Publisher)
	if snNumber(t) {
		add("SN", it.Number)
	}
	for _, s := range splitList(it.ISBN) {
		add("SN", s)
	}
	for _, s := range splitList(it.ISSN) {
		add("SN", s)
	}
	add("DO", it.DOI)
	add("UR", it.URL)
	for _, f := range e.Files {
		add(fileTag(f), firstNonEmpty(f.Path, f.URL))
	}
	add("J2", it.ContainerTitleShort)
	add("ST", it.TitleShort)
	add("LA", it.Language)
	note := it.Note
	if it.PMID != "" && getText(it, "archive_location") == "" {
		add("AN", it.PMID)
		add("DB", firstNonEmpty(getText(it, "archive"), "PubMed"))
	} else {
		add("AN", getText(it, "archive_location"))
		add("DB", getText(it, "archive"))
		if it.PMID != "" {
			note = strings.TrimSpace(note + "\nPMID: " + it.PMID)
		}
	}
	add("DP", getText(it, "source"))
	add("CN", getText(it, "call-number"))
	add("C2", it.PMCID)
	add("M2", note)
	add("AB", it.Abstract)
	for _, n := range e.Notes {
		add("N1", n)
	}
	for _, k := range e.Tags {
		add("KW", k)
	}
	return ty, tags
}

// writePages adds SP and EP from the page range (or SP from the number
// of pages, for types whose SP is that).
func writePages(it *csl.Item, t string, add func(tag, val string)) {
	if it.Page == "" {
		if pagesAreCount(t) {
			add("SP", getText(it, "number-of-pages"))
		}
		return
	}
	if i := strings.IndexAny(it.Page, "-–"); i > 0 && !strings.Contains(it.Page, ",") {
		add("SP", strings.TrimSpace(it.Page[:i]))
		add("EP", strings.TrimLeft(strings.TrimSpace(it.Page[i:]), "-– "))
		return
	}
	add("SP", it.Page)
}

// fileTag is the RIS tag for an attachment: L1 for a PDF, L2 for a web
// page, L4 for anything else.
func fileTag(f File) string {
	switch {
	case f.MIME == "application/pdf" || strings.EqualFold(path.Ext(f.Path), ".pdf"):
		return "L1"
	case f.MIME == "text/html" || f.Path == "" && f.MIME == "":
		return "L2"
	}
	return "L4"
}

// splitList splits a comma-separated list (several ISSNs) into its items.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
