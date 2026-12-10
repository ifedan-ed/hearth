package bibfmt

import (
	"io"
	"strings"

	"hearth/internal/ncbi"
)

// Refer (BibIX) is the old Unix bibliography format that EndNote kept as
// its "tagged" export: what journals offer as an EndNote download
// (.enw). A field is a line "%T The title"; a line without a tag
// continues the field before it; a blank line ends the record. %0 names
// the type in EndNote's words ("Journal Article"). The tags mean what
// EndNote's tagged format says they mean, which is what .enw files are
// written to; each is renamed to its RIS tag and the shared table
// (tagged.go) does the rest, as EndNote XML is read. Where Zotero's
// Refer/BibIX translator reads a tag otherwise, the choice is named
// below.

// referTags renames Refer's tags. %Y is the translator, as Zotero reads
// it (EndNote calls it the tertiary author); %R is EndNote's "electronic
// resource number", the DOI, where Zotero reads Refer's report type (it
// is read as a DOI only when it holds one, see referField); %Q is kept
// as it is, since Refer means a corporate author by it and EndNote a
// translated title. %N is the issue or the number by type (referField);
// it is listed under both so either is named %N when kept.
var referTags = newTagMap("refer", [][2]string{
	{"%N", "IS"}, {"%N", "M1"},
	{"%A", "AU"}, {"%E", "ED"}, {"%Y", "A4"}, {"%?", "A4"},
	{"%T", "TI"}, {"%J", "JF"}, {"%B", "T2"}, {"%S", "T3"}, {"%!", "ST"},
	{"%V", "VL"}, {"%P", "SP"}, {"%7", "ET"}, {"%6", "NV"}, {"%&", "SE"},
	{"%C", "CY"}, {"%I", "PB"}, {"%D", "PY"}, {"%8", "DA"}, {"%[", "Y2"},
	{"%R", "DO"}, {"%U", "UR"}, {"%>", "L1"}, {"%X", "AB"}, {"%K", "KW"},
	{"%@", "SN"}, {"%G", "LA"}, {"%Z", "N1"}, {"%<", "RN"}, {"%M", "AN"},
	{"%~", "DB"}, {"%W", "DP"}, {"%L", "CN"}, {"%9", "M3"}, {"%F", "ID"},
	{"%+", "AD"},
})

// referExtraTypes are the type names Refer files use that are not
// EndNote's own (Zotero's translator reads them so).
var referExtraTypes = map[string]string{"audio": "SOUND"}

// isReferTag says whether a line (leading white space dropped) starts a
// field: "%", one tag character, a space.
func isReferTag(line string) bool {
	return len(line) >= 3 && line[0] == '%' && line[1] != ' ' && line[1] != '%' && line[2] == ' '
}

func readRefer(in *input, b *builder) error {
	lr := newLineReader(in, b.lim.MaxField+1)
	var f fieldList
	flush := func() error {
		tags := f.done()
		if len(tags) == 0 {
			return nil
		}
		rec := b.next()
		repairTags(b, rec, tags)
		e := referEntry(b, rec, tags)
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
		line = strings.TrimLeft(line, " \t")
		switch {
		case strings.TrimSpace(line) == "":
			if err := flush(); err != nil {
				return err
			}
		case isReferTag(line):
			f.add(line[:2], strings.TrimSpace(line[3:]))
		default:
			// Text before the first field (a header) has no field to
			// continue and is dropped.
			f.cont(b, "\n", strings.TrimSpace(line))
		}
	}
}

// referEntry maps one record: its type from the last %0 (Zotero takes
// the last; a record without one is a book, as Zotero and the library
// catalogues that still write Refer have it), its fields through
// referTags.
func referEntry(b *builder, rec int, tags []tagVal) Entry {
	ty, name := "BOOK", ""
	for _, t := range tags {
		if t.tag == "%0" {
			name = oneLine(t.val)
		}
	}
	if name != "" {
		ty = endnoteTypeByName(name)
		if ty == "" {
			ty = referExtraTypes[strings.ToLower(name)]
		}
		if ty == "" {
			ty = "GEN"
			b.problem(rec, "unknown EndNote type %q, read as generic", name)
		}
	}
	ris := make([]tagVal, 0, len(tags))
	for _, t := range tags {
		if t.tag != "%0" {
			ris = append(ris, referField(ty, t))
		}
	}
	return readTagged(ty, ris, referTags.extraKey)
}

// referField renames one field. Names are made "Family, Given", the
// form the table reads, since Refer files write both that and "Given
// Family"; %N is the issue of a periodical and the number of anything
// else, as EndNote XML's "number" is; %R is a DOI only when it is one
// (library catalogues put other identifiers there).
func referField(ty string, t tagVal) tagVal {
	switch t.tag {
	case "%A", "%E", "%Y", "%?":
		if commaNames(t.val) {
			break
		}
		var names []string
		for _, l := range lines(t.val) {
			names = append(names, formatNameComma(parseNameWritten(l)))
		}
		return tagVal{referTags.ris(t.tag), strings.Join(names, "\n")}
	case "%N":
		if periodical(ty) {
			return tagVal{"IS", t.val}
		}
		return tagVal{"M1", t.val}
	case "%R":
		if ncbi.NormalizeDOI(oneLine(t.val)) == "" {
			return tagVal{privateTag + t.tag, t.val}
		}
	}
	return tagVal{referTags.ris(t.tag), t.val}
}
