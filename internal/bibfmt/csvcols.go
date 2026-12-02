package bibfmt

import (
	"errors"
	"strings"
)

// A CSV export names its fields in its header row, each tool in its own
// words: Zotero writes "Publication Title" and "Abstract Note", Scopus
// "Source title" and "Abstract". csvColumns maps those names (in any
// case) to RIS tags, so a row is read by the shared table (tagged.go)
// like any tagged record; a few columns need more than a rename and say
// how in their kind.

// csvKind is how a column's cells are read.
type csvKind uint8

const (
	// csvField is one value of its tag.
	csvField csvKind = iota
	// csvNames is a list of "Family, Given" names separated by
	// semicolons (Zotero).
	csvNames
	// csvInitials is a list of "Family Initials" names separated by
	// semicolons (Scopus's Authors).
	csvInitials
	// csvFullNames is a list of "Family, Given (author id)" names
	// separated by semicolons (Scopus's Author full names).
	csvFullNames
	// csvList is a list separated by semicolons, one tag each (tags,
	// keywords, attachments).
	csvList
	// csvZoteroType and csvScopusType name the item type in Zotero's or
	// Scopus's words.
	csvZoteroType
	csvScopusType
	// csvPMID is a PubMed ID, which the table has no tag for.
	csvPMID
	// csvArticleNumber is an article number, the pages of an article
	// that has none.
	csvArticleNumber
)

// csvColumn is what a header names: a RIS tag and how to read the cells.
type csvColumn struct {
	tag  string
	kind csvKind
}

// csvColumns are the header names known, lower case: Zotero's CSV
// export first (its translator, CSV.js), then Scopus's, then the common
// names other tools and hand-made lists use.
var csvColumns = map[string]csvColumn{
	// Zotero.
	"key": {"ID", csvField}, "item type": {"", csvZoteroType}, "publication year": {"PY", csvField},
	"author": {"AU", csvNames}, "title": {"TI", csvField}, "publication title": {"JF", csvField},
	"isbn": {"SN", csvField}, "issn": {"SN", csvField}, "doi": {"DO", csvField}, "url": {"UR", csvField},
	"abstract note": {"AB", csvField}, "date": {"DA", csvField}, "access date": {"Y2", csvField},
	"pages": {"SP", csvField}, "issue": {"IS", csvField}, "volume": {"VL", csvField},
	"number of volumes": {"NV", csvField}, "journal abbreviation": {"J2", csvField},
	"short title": {"ST", csvField}, "series": {"T3", csvField}, "series title": {"T3", csvField},
	"publisher": {"PB", csvField}, "place": {"CY", csvField}, "language": {"LA", csvField},
	"type": {"M3", csvField}, "archive": {"DB", csvField}, "archive location": {"AN", csvField},
	"library catalog": {"DP", csvField}, "call number": {"CN", csvField}, "extra": {"M2", csvField},
	"notes": {"N1", csvField}, "file attachments": {"L4", csvList}, "link attachments": {"UR", csvList},
	"manual tags": {"KW", csvList}, "automatic tags": {"KW", csvList}, "editor": {"ED", csvNames},
	"translator": {"A4", csvNames}, "number": {"M1", csvField}, "edition": {"ET", csvField},
	"section": {"SE", csvField}, "conference name": {"T2", csvField},
	// Scopus.
	"authors": {"AU", csvInitials}, "author full names": {"AU", csvFullNames}, "year": {"PY", csvField},
	"source title": {"JF", csvField}, "art. no.": {"", csvArticleNumber}, "page start": {"SP", csvField},
	"page end": {"EP", csvField}, "link": {"UR", csvField}, "abstract": {"AB", csvField},
	"author keywords": {"KW", csvList}, "index keywords": {"KW", csvList}, "pubmed id": {"", csvPMID},
	"document type": {"", csvScopusType}, "language of original document": {"LA", csvField},
	"abbreviated source title": {"J2", csvField}, "editors": {"ED", csvInitials}, "source": {"DP", csvField},
	// Common elsewhere.
	"journal": {"JF", csvField}, "keywords": {"KW", csvList}, "pmid": {"", csvPMID},
}

// scopusTypes are Scopus's document types as CSL types; the kinds of
// journal item Scopus tells apart (review, letter, editorial, erratum)
// are all journal articles to a citation.
var scopusTypes = map[string]string{
	"article": "article-journal", "review": "article-journal", "letter": "article-journal",
	"editorial": "article-journal", "note": "article-journal", "erratum": "article-journal",
	"short survey": "article-journal", "data paper": "article-journal", "retracted": "article-journal",
	"conference paper": "paper-conference", "conference review": "paper-conference",
	"book chapter": "chapter", "book": "book", "report": "report",
}

// csvHeader is one file's columns, by position.
type csvHeader struct {
	names []string
	cols  []csvColumn
	tags  *tagMap
}

// errNoTitleColumn refuses a CSV that is not a reference list.
var errNoTitleColumn = errors.New("the CSV file has no Title column, so it is not a list of references")

// newCSVHeader reads a header row. Columns it does not know are kept in
// Extra under their own name ("csv:Cited by"). When Scopus gives both
// its short and its full author names, the full ones are read and the
// short ones kept.
func newCSVHeader(row []string) (*csvHeader, error) {
	h := &csvHeader{names: make([]string, len(row)), cols: make([]csvColumn, len(row)), tags: newTagMap("csv", nil)}
	full := false
	for _, n := range row {
		full = full || strings.EqualFold(strings.TrimSpace(n), "author full names")
	}
	title := false
	for i, n := range row {
		n = strings.TrimSpace(n)
		h.names[i] = n
		c, ok := csvColumns[strings.ToLower(n)]
		if !ok || c.kind == csvInitials && c.tag == "AU" && full {
			c = csvColumn{tag: privateTag + n}
		}
		if c.tag != "" && c.tag[0] != privateTag[0] {
			h.tags.add(n, c.tag)
		}
		title = title || c.tag == "TI"
		h.cols[i] = c
	}
	if !title {
		return nil, errNoTitleColumn
	}
	return h, nil
}

// citable says whether the header has, beside its title, a column only
// a reference list has (authors, a year or date, a DOI): Detect's test
// for a CSV of references rather than any table with a Title column.
func (h *csvHeader) citable() bool {
	for _, c := range h.cols {
		switch c.tag {
		case "AU", "PY", "DA", "DO":
			return true
		}
	}
	return false
}
