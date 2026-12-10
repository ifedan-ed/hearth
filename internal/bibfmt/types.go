package bibfmt

import "strings"

// The item-type tables. Each format's types map to CSL types the way
// Zotero maps them to its own item types and those to CSL (schema.json,
// "csl"); where Zotero folds a type CSL keeps apart (RIS STAND and PAMP,
// BibLaTeX @standard) the CSL type is kept. Writing picks one format type
// per CSL type; CSL types a format has no type for are written as its
// generic type and come back as that; roundtrip_test.go lists which
// types survive which format.

// zoteroToCSL is Zotero's item types to CSL types (Zotero's schema.json).
var zoteroToCSL = map[string]string{
	"artwork": "graphic", "audioRecording": "song", "bill": "bill", "blogPost": "post-weblog", "book": "book",
	"bookSection": "chapter", "case": "legal_case", "computerProgram": "software", "conferencePaper": "paper-conference",
	"dataset": "dataset", "dictionaryEntry": "entry-dictionary", "document": "document", "email": "personal_communication",
	"encyclopediaArticle": "entry-encyclopedia", "film": "motion_picture", "forumPost": "post", "hearing": "hearing",
	"instantMessage": "personal_communication", "interview": "interview", "journalArticle": "article-journal",
	"letter": "personal_communication", "magazineArticle": "article-magazine", "manuscript": "manuscript", "map": "map",
	"newspaperArticle": "article-newspaper", "patent": "patent", "podcast": "song", "preprint": "article",
	"presentation": "speech", "radioBroadcast": "broadcast", "report": "report", "standard": "standard",
	"statute": "legislation", "thesis": "thesis", "tvBroadcast": "broadcast", "videoRecording": "motion_picture",
	"webpage": "webpage",
}

// cslToZotero is the Zotero item type written for each CSL type (Zotero
// RDF); the first Zotero type for a CSL type when several share it.
var cslToZotero = map[string]string{
	"graphic": "artwork", "song": "audioRecording", "bill": "bill", "post-weblog": "blogPost", "book": "book",
	"chapter": "bookSection", "legal_case": "case", "software": "computerProgram", "paper-conference": "conferencePaper",
	"dataset": "dataset", "entry-dictionary": "dictionaryEntry", "document": "document",
	"personal_communication": "letter", "entry-encyclopedia": "encyclopediaArticle", "motion_picture": "film",
	"post": "forumPost", "hearing": "hearing", "interview": "interview", "article-journal": "journalArticle",
	"article-magazine": "magazineArticle", "manuscript": "manuscript", "map": "map",
	"article-newspaper": "newspaperArticle", "patent": "patent", "article": "preprint", "speech": "presentation",
	"broadcast": "tvBroadcast", "report": "report", "standard": "standard", "legislation": "statute",
	"thesis": "thesis", "webpage": "webpage",
	// CSL types Zotero has no item type for: its nearest.
	"pamphlet": "manuscript", "figure": "artwork", "entry": "encyclopediaArticle", "review": "journalArticle",
	"review-book": "journalArticle", "classic": "book", "collection": "book", "periodical": "journalArticle",
	"musical_score": "audioRecording", "performance": "presentation", "event": "presentation",
	"regulation": "statute", "treaty": "statute",
}

// risToCSL is RIS types (the RIS specification and the ones EndNote and
// Zotero write) to CSL types. GEN is handled by risType: a generic
// record with a journal is a journal article, as Zotero reads it.
var risToCSL = map[string]string{
	"ABST": "article-journal", "ADVS": "motion_picture", "AGGR": "dataset", "ANCIENT": "classic", "ART": "graphic",
	"BILL": "bill", "BLOG": "post-weblog", "BOOK": "book", "CASE": "legal_case", "CHAP": "chapter", "CHART": "graphic",
	"CLSWK": "classic", "COMP": "software", "CONF": "paper-conference", "CPAPER": "paper-conference", "CTLG": "book",
	"DATA": "dataset", "DBASE": "dataset", "DICT": "entry-dictionary", "EBOOK": "book", "ECHAP": "chapter",
	"EDBOOK": "book", "EJOUR": "article-journal", "ELEC": "webpage", "ENCYC": "entry-encyclopedia", "EQUA": "document",
	"FIGURE": "figure", "GOVDOC": "report", "GRNT": "document", "HEAR": "hearing", "ICOMM": "personal_communication",
	"INPR": "article-journal", "JFULL": "periodical", "JOUR": "article-journal", "LEGAL": "legal_case",
	"MANSCPT": "manuscript", "MAP": "map", "MGZN": "article-magazine", "MPCT": "motion_picture", "MULTI": "motion_picture",
	"MUSIC": "song", "NEWS": "article-newspaper", "PAMP": "pamphlet", "PAT": "patent", "PCOMM": "personal_communication",
	"RPRT": "report", "SER": "book", "SLIDE": "speech", "SOUND": "song", "STAND": "standard", "STAT": "legislation",
	"THES": "thesis", "UNBILL": "bill", "UNPB": "manuscript", "UNPD": "manuscript", "VIDEO": "motion_picture",
	"WEB": "webpage",
}

// cslToRIS is the RIS type written for each CSL type; GEN for the rest.
var cslToRIS = map[string]string{
	"article-journal": "JOUR", "article-magazine": "MGZN", "article-newspaper": "NEWS", "bill": "BILL",
	"book": "BOOK", "chapter": "CHAP", "classic": "CLSWK", "dataset": "DATA", "entry-dictionary": "DICT",
	"entry-encyclopedia": "ENCYC", "figure": "FIGURE", "graphic": "ART", "hearing": "HEAR", "legal_case": "CASE",
	"legislation": "STAT", "manuscript": "MANSCPT", "map": "MAP", "motion_picture": "MPCT", "pamphlet": "PAMP",
	"paper-conference": "CONF", "patent": "PAT", "periodical": "JFULL", "personal_communication": "PCOMM",
	"post-weblog": "BLOG", "report": "RPRT", "software": "COMP", "song": "SOUND", "speech": "SLIDE",
	"standard": "STAND", "thesis": "THES", "webpage": "ELEC",
}

// risType is the CSL type of a RIS record: TY through risToCSL; GEN (and
// anything unknown) is a journal article when the record names a
// journal, else a generic document.
func risType(ty string, hasJournal bool) string {
	if t, ok := risToCSL[ty]; ok {
		return t
	}
	if hasJournal {
		return "article-journal"
	}
	return "document"
}

// endnoteTypes is EndNote's reference types: number, the name EndNote
// writes beside it, and the RIS type EndNote's own RIS export uses for
// it, through which EndNote XML shares RIS's field table (endnote.go).
var endnoteTypes = []struct {
	num  string
	name string
	ris  string
}{
	{"17", "Journal Article", "JOUR"}, {"6", "Book", "BOOK"}, {"5", "Book Section", "CHAP"},
	{"10", "Conference Proceedings", "CONF"}, {"47", "Conference Paper", "CPAPER"}, {"32", "Thesis", "THES"},
	{"27", "Report", "RPRT"}, {"12", "Web Page", "ELEC"}, {"13", "Generic", "GEN"},
	{"23", "Newspaper Article", "NEWS"}, {"19", "Magazine Article", "MGZN"}, {"25", "Patent", "PAT"},
	{"28", "Edited Book", "EDBOOK"}, {"43", "Electronic Article", "EJOUR"}, {"44", "Electronic Book", "EBOOK"},
	{"60", "Electronic Book Section", "ECHAP"}, {"36", "Manuscript", "MANSCPT"}, {"34", "Unpublished Work", "UNPB"},
	{"59", "Dataset", "DATA"}, {"58", "Standard", "STAND"}, {"56", "Blog", "BLOG"}, {"9", "Computer Program", "COMP"},
	{"31", "Statute", "STAT"}, {"7", "Case", "CASE"}, {"4", "Bill", "BILL"}, {"14", "Hearing", "HEAR"},
	{"20", "Map", "MAP"}, {"21", "Film or Broadcast", "MPCT"}, {"3", "Audiovisual Material", "ADVS"},
	{"2", "Artwork", "ART"}, {"26", "Personal Communication", "PCOMM"}, {"52", "Dictionary", "DICT"},
	{"53", "Encyclopedia", "ENCYC"}, {"61", "Music", "MUSIC"}, {"54", "Grant", "GRNT"},
	{"46", "Government Document", "GOVDOC"}, {"55", "Aggregated Database", "AGGR"}, {"45", "Online Database", "DBASE"},
	{"48", "Online Multimedia", "MULTI"}, {"24", "Pamphlet", "PAMP"}, {"37", "Chart or Table", "CHART"},
	{"38", "Equation", "EQUA"}, {"39", "Figure", "FIGURE"}, {"8", "Catalog", "CTLG"}, {"49", "Ancient Text", "ANCIENT"},
	{"51", "Classical Work", "CLSWK"}, {"57", "Serial", "SER"}, {"50", "Legal Rule or Regulation", "LEGAL"},
	{"16", "Electronic Source", "ELEC"},
}

// endnoteTypeByName is the RIS type of an EndNote reference type by the
// name EndNote writes for it ("Journal Article"), in any case; "" when
// the name is not EndNote's. EndNote XML and Refer files both name
// their types so.
func endnoteTypeByName(name string) string {
	name = strings.TrimSpace(name)
	for _, t := range endnoteTypes {
		if strings.EqualFold(t.name, name) {
			return t.ris
		}
	}
	return ""
}

// bibToCSL is BibTeX and BibLaTeX entry types to CSL types (Zotero's
// BibTeX translator, extended with BibLaTeX's types as citation.js and
// Pandoc read them).
var bibToCSL = map[string]string{
	"article": "article-journal", "book": "book", "booklet": "pamphlet", "bookinbook": "chapter", "collection": "book",
	"conference": "paper-conference", "dataset": "dataset", "electronic": "webpage", "inbook": "chapter",
	"incollection": "chapter", "inproceedings": "paper-conference", "inreference": "entry-encyclopedia",
	"manual": "book", "mastersthesis": "thesis", "misc": "document", "movie": "motion_picture", "mvbook": "book",
	"mvcollection": "book", "mvproceedings": "book", "mvreference": "book", "online": "webpage", "patent": "patent",
	"periodical": "periodical", "phdthesis": "thesis", "proceedings": "book", "reference": "book", "report": "report",
	"software": "software", "standard": "standard", "suppbook": "chapter", "suppcollection": "chapter",
	"techreport": "report", "thesis": "thesis", "unpublished": "manuscript", "www": "webpage", "artwork": "graphic",
	"audio": "song", "video": "motion_picture", "music": "song", "letter": "personal_communication",
	"legislation": "legislation", "jurisdiction": "legal_case", "legal": "legislation", "review": "review",
	"image": "graphic", "performance": "performance", "commentary": "book", "suppperiodical": "article-journal",
}

// cslToBibTeX is the BibTeX entry type written for each CSL type (Zotero's
// BibTeX translator); misc for the rest.
var cslToBibTeX = map[string]string{
	"article-journal": "article", "article-magazine": "article", "article-newspaper": "article", "book": "book",
	"chapter": "incollection", "paper-conference": "inproceedings", "thesis": "phdthesis", "report": "techreport",
	"manuscript": "unpublished", "patent": "patent", "pamphlet": "booklet",
}

// cslToBibLaTeX is the BibLaTeX entry type written for each CSL type
// (Zotero's BibLaTeX translator, plus BibLaTeX's @dataset, @software and
// @standard); misc for the rest.
var cslToBibLaTeX = map[string]string{
	"article-journal": "article", "article-magazine": "article", "article-newspaper": "article", "book": "book",
	"chapter": "incollection", "paper-conference": "inproceedings", "thesis": "thesis", "report": "report",
	"manuscript": "unpublished", "patent": "patent", "pamphlet": "booklet", "webpage": "online",
	"post-weblog": "online", "dataset": "dataset", "software": "software", "standard": "standard",
	"motion_picture": "movie", "graphic": "artwork", "song": "audio", "personal_communication": "letter",
	"legislation": "legislation", "legal_case": "jurisdiction", "entry-encyclopedia": "inreference",
	"entry-dictionary": "inreference", "periodical": "periodical", "review": "review",
}
