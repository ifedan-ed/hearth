package bibfmt

import (
	"io"
	"strings"

	"hearth/internal/ncbi"
)

// Web of Science's tagged export (savedrecs.txt, .ciw) is a file header
// ("FN Clarivate Analytics Web of Science", "VR 1.0"), then records from
// PT to ER, then EF. A field is a two-character tag, a space and the
// value; a value goes on over lines indented three spaces (some
// databases on Web of Science write them unindented), and a list of
// names has one name a line. The mapping is Zotero's "Web of Science
// Tagged" translator's: each field is renamed to its RIS tag where the
// meaning is the same, and the shared table (tagged.go) does the rest.
// Tag names repeat RIS's with other meanings (Web of Science's C1 is an
// address, SP a sponsor, CN a CAS number, DA the export date), so every
// tag goes through the table here, never straight to the RIS one.

// wosTags renames the fields whose meaning does not depend on the type;
// wosField handles the rest.
var wosTags = newTagMap("wos", [][2]string{
	{"TI", "TI"}, {"SO", "JF"}, {"JI", "J2"}, {"SE", "T3"}, {"AB", "AB"},
	{"VL", "VL"}, {"IS", "IS"}, {"BP", "SP"}, {"PS", "SP"}, {"EP", "EP"},
	{"PY", "PY"}, {"PD", "DA"}, {"DI", "DO"}, {"SN", "SN"}, {"EI", "SN"},
	{"BN", "SN"}, {"PU", "PB"}, {"PI", "CY"}, {"LA", "LA"}, {"UR", "UR"},
	{"AU", "AU"}, {"AF", "AU"}, {"BE", "ED"}, {"ED", "ED"}, {"TR", "A4"},
	{"NO", "N1"}, {"NT", "N1"},
	{"DE", "KW"}, {"ID", "KW"}, {"BD", "KW"}, {"IP", "KW"}, {"MC", "KW"}, {"MQ", "KW"}, {"OR", "KW"},
	{"UT", "AN"}, {"FN", "DP"},
})

// wosLineTags hold an item a line (a name, an address), where every
// other field's lines are one wrapped text (the keyword fields, KW in
// wosTags, a list separated by semicolons).
var wosLineTags = map[string]bool{"AU": true, "AF": true, "BE": true, "ED": true, "TR": true, "CA": true, "AA": true, "C1": true}

// wosTypes are the RIS types of PT's letters and of the DT values that
// say more than PT does (Zotero's table: S, a book in a series, is read
// as a chapter of it).
var wosTypes = map[string]string{
	"J": "JOUR", "B": "BOOK", "S": "CHAP", "P": "PAT",
	"PROCEEDINGS PAPER": "CONF", "DATA SET": "DATA",
}

// wosTag reads "TI A title" or a bare "ER": the tag and value; ok is
// false for a continuation line.
func wosTag(line string) (tag, val string, ok bool) {
	if len(line) < 2 || !isUpper(line[0]) || !isUpper(line[1]) && !isDigit(line[1]) || len(line) > 2 && line[2] != ' ' {
		return "", "", false
	}
	return line[:2], strings.TrimSpace(line[2:]), true
}

func readWoS(in *input, b *builder) error {
	lr := newLineReader(in, b.lim.MaxField+1)
	var (
		f      fieldList
		source string // the header's FN: the database
	)
	flush := func() error {
		tags := f.done()
		if len(tags) == 0 {
			return nil
		}
		rec := b.next()
		repairTags(b, rec, tags)
		if !b.repeat(len(source)) {
			source = ""
		}
		e := wosEntry(tags, source)
		f.reset()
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
		if long {
			cutLine(b, lr)
		}
		line = strings.TrimRight(line, " \t\r")
		if line == "" {
			continue
		}
		tag, val, isTag := wosTag(line)
		switch {
		case !isTag:
			sep := " "
			if wosLineTags[f.lastTag()] {
				sep = "\n"
			}
			f.cont(b, sep, strings.TrimSpace(line))
		case tag == "EF":
			return flush()
		case tag == "ER":
			if err := flush(); err != nil {
				return err
			}
		case f.lastTag() == "" && (tag == "FN" || tag == "VR"):
			// The file header, before any record.
			if tag == "FN" {
				source = b.text(0, "FN", val)
			}
		default:
			if tag == "PT" {
				// A record that starts without the ER of the one before.
				if err := flush(); err != nil {
					return err
				}
			}
			f.add(tag, val)
		}
	}
}

// wosEntry maps one record, as Zotero does: the type from DT when DT
// says more, else PT, else a journal article; AF's full names in place
// of AU's short ones; the page range PS in place of BP and EP, and the
// article number AR only when there are no pages; the city PI in place
// of the address PA; PD (a month or day, perhaps without the year)
// beside PY. UT, the record's accession number, is kept as its archive
// location in Web of Science, or read as the PMID of a MEDLINE record;
// PM is the PMID. A field set aside is still kept in Extra.
func wosEntry(tags []tagVal, source string) Entry {
	r := newWoSRecord(tags)
	ris := make([]tagVal, 0, len(tags)+2)
	add := func(tag, val string) { ris = append(ris, tagVal{tag, val}) }
	if source != "" {
		add("DP", source)
	}
	pmid := ""
	for _, t := range tags {
		switch t.tag {
		case "PT":
		case "PM":
			pmid = oneLine(t.val)
		case "UT":
			if p, ok := strings.CutPrefix(oneLine(t.val), "MEDLINE:"); ok {
				add("AN", p)
				add("DB", "MEDLINE")
			} else {
				add("AN", t.val)
				add("DB", "Web of Science")
			}
		default:
			switch tag := r.field(t.tag, t.val); {
			case tag == "KW":
				for _, k := range strings.Split(oneLine(t.val), ";") {
					add("KW", k)
				}
			case tag == "AU" || tag == "ED" || tag == "A4":
				add(tag, wosNames(t.val))
			default:
				add(tag, t.val)
			}
		}
	}
	e := readTagged(r.ty, ris, wosTags.extraKey)
	if p, ok := ncbi.ParsePMID(pmid); ok {
		setTextOnce(&e.Item, "PMID", p)
	} else if pmid != "" {
		keep(&e, "wos:PM", pmid)
	}
	return e
}

// wosRecord is what the mapping of one field needs to know about the
// rest of its record.
type wosRecord struct {
	ty, title                  string
	hasAF, hasPS, hasBP, hasPI bool
}

// newWoSRecord reads that from a record's fields; the type is DT's when
// DT names one wosTypes knows, else PT's, else a journal article's.
func newWoSRecord(tags []tagVal) wosRecord {
	var r wosRecord
	pt, dt := "", ""
	for _, t := range tags {
		switch t.tag {
		case "PT":
			pt = firstNonEmpty(pt, wosTypes[strings.ToUpper(oneLine(t.val))])
		case "DT":
			dt = firstNonEmpty(dt, wosTypes[strings.ToUpper(oneLine(t.val))])
		case "TI":
			r.title = oneLine(t.val)
		case "AF":
			r.hasAF = true
		case "PS":
			r.hasPS = true
		case "BP":
			r.hasBP = true
		case "PI":
			r.hasPI = true
		}
	}
	r.ty = firstNonEmpty(dt, pt, "JOUR")
	return r
}

// field is the RIS tag of one field, or a private tag for a field set
// aside or with no RIS meaning in this record. SO is the journal or
// proceedings, but a book's series (or its own title again, set aside)
// and a patent's gazette; CT and CL are a conference's name and place
// only for a conference paper; a patent's ISSNs are its gazette's, and
// its number is PN.
func (r *wosRecord) field(tag, val string) string {
	aside := false
	switch tag {
	case "AU":
		aside = r.hasAF
	case "BP", "EP":
		aside = r.hasPS
	case "AR":
		if r.hasPS || r.hasBP {
			aside = true
		} else {
			return "SP"
		}
	case "PA":
		if r.hasPI {
			aside = true
		} else {
			return "CY"
		}
	case "SO":
		switch r.ty {
		case "BOOK":
			if strings.EqualFold(strings.TrimSuffix(oneLine(val), "."), strings.TrimSuffix(r.title, ".")) {
				aside = true
			} else {
				return "T2"
			}
		case "PAT":
			aside = true
		}
	case "SN", "EI":
		aside = r.ty == "PAT"
	case "PN":
		if r.ty == "PAT" {
			return "IS"
		}
	case "CT":
		if r.ty == "CONF" {
			return "T2"
		}
	case "CL":
		if r.ty == "CONF" {
			return "C1"
		}
	}
	if aside {
		return privateTag + tag
	}
	return wosTags.ris(tag)
}

// wosNames turns a list of names, one a line, into the "Family, Given"
// lines the table reads: an e-mail address in brackets after a name is
// dropped, and a name without a comma is the "Family Initials" form.
func wosNames(val string) string {
	if strings.IndexByte(val, '(') < 0 && commaNames(val) {
		return val // as the table reads them, the usual case
	}
	var out []string
	for _, l := range lines(val) {
		l = dropBracketed(l)
		if !strings.Contains(l, ",") {
			l = formatNameComma(parseNameInitials(l))
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}
