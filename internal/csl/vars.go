package csl

// The variables and item types of CSL 1.0.2
// (docs.citationstyles.org/en/stable/specification.html, appendix IV,
// and the CSL-JSON schema), plus the identifiers citeproc-js reads
// (PMID, PMCID). Used to keep what a service sends to what a style can
// use, and to check imported types.

var variables = map[string]bool{}

var types = map[string]bool{}

func init() {
	for _, v := range []string{
		// standard
		"abstract", "annote", "archive", "archive_collection", "archive_location", "archive-place", "authority",
		"call-number", "chapter-number", "citation-key", "citation-label", "citation-number", "collection-number",
		"collection-title", "container-title", "container-title-short", "dimensions", "division", "DOI", "edition",
		"event", "event-title", "event-place", "first-reference-note-number", "genre", "ISBN", "ISSN", "issue",
		"jurisdiction", "keyword", "language", "license", "locator", "medium", "note", "number", "number-of-pages",
		"number-of-volumes", "original-publisher", "original-publisher-place", "original-title", "page", "page-first",
		"part", "part-title", "PMCID", "PMID", "printing", "publisher", "publisher-place", "references", "reviewed-genre",
		"reviewed-title", "scale", "section", "source", "status", "supplement", "title", "title-short", "URL", "version",
		"volume", "volume-title", "volume-title-short", "year-suffix",
		// dates
		"accessed", "available-date", "event-date", "issued", "original-date", "submitted",
		// names
		"author", "chair", "collection-editor", "compiler", "composer", "container-author", "contributor", "curator",
		"director", "editor", "editorial-director", "editor-translator", "executive-producer", "guest", "host",
		"illustrator", "interviewer", "narrator", "organizer", "original-author", "performer", "producer", "recipient",
		"reviewed-author", "script-writer", "series-creator", "translator",
		// CSL-JSON's own
		"id", "type", "categories", "custom",
	} {
		variables[v] = true
	}
	for _, t := range []string{
		"article", "article-journal", "article-magazine", "article-newspaper", "bill", "book", "broadcast", "chapter",
		"classic", "collection", "dataset", "document", "entry", "entry-dictionary", "entry-encyclopedia", "event",
		"figure", "graphic", "hearing", "interview", "legal_case", "legislation", "manuscript", "map", "motion_picture",
		"musical_score", "pamphlet", "paper-conference", "patent", "performance", "periodical", "personal_communication",
		"post", "post-weblog", "regulation", "report", "review", "review-book", "software", "song", "speech", "standard",
		"thesis", "treaty", "webpage",
	} {
		types[t] = true
	}
}

// IsVariable says whether name is a CSL variable (or id/type).
func IsVariable(name string) bool { return variables[name] }

// IsType says whether t is a CSL item type.
func IsType(t string) bool { return types[t] }
