package bibfmt

import (
	"bytes"
	"path"
	"regexp"
	"strings"
)

// Detect names the format of a file from its name and its first bytes
// (up to 4 KB are looked at). The content decides when it is clear, since
// people rename files and tools reuse extensions (.xml for EndNote, PubMed
// and RDF; .txt for RIS and MEDLINE); the extension decides otherwise.
// ok is false when neither says.
func Detect(name string, head []byte) (Format, bool) {
	if len(head) > 4096 {
		head = head[:4096]
	}
	head = bytes.TrimPrefix(head, []byte("\xef\xbb\xbf"))
	if f, ok := sniff(head); ok {
		return f, true
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".ris":
		return RIS, true
	case ".bib", ".bibtex":
		return BibTeX, true
	case ".nbib", ".medline":
		return MEDLINE, true
	case ".rdf":
		return ZoteroRDF, true
	case ".json":
		return CSLJSON, true
	}
	return "", false
}

var (
	risStart     = regexp.MustCompile(`(?m)^TY {1,2}- `)
	medlineStart = regexp.MustCompile(`(?m)^(PMID|OWN |TI  |FAU )- `)
	bibStart     = regexp.MustCompile(`(?mi)^\s*@[a-z]+\s*[{(]`)
	cslStart     = regexp.MustCompile(`^\s*[\[{]\s*(\{\s*)?"(id|type|title|author|issued|items|citation-key)"`)
)

// sniff recognises each format's opening.
func sniff(head []byte) (Format, bool) {
	s := string(head)
	trimmed := strings.TrimSpace(s)
	switch {
	case strings.HasPrefix(trimmed, "<") || strings.HasPrefix(trimmed, "<?xml"):
		switch {
		case strings.Contains(s, "<PubmedArticleSet") || strings.Contains(s, "<PubmedBookArticle") || strings.Contains(s, "pubmed_"):
			return PubMedXML, true
		case strings.Contains(s, "<rdf:RDF") || strings.Contains(s, "22-rdf-syntax-ns#"):
			return ZoteroRDF, true
		case strings.Contains(s, "<records>") || strings.Contains(s, "<record>") && strings.Contains(s, "<ref-type"):
			return EndNoteXML, true
		}
	case cslStart.MatchString(s):
		return CSLJSON, true
	case risStart.MatchString(s):
		return RIS, true
	case medlineStart.MatchString(s):
		return MEDLINE, true
	case bibStart.MatchString(s):
		if strings.Contains(s, "journaltitle") || strings.Contains(s, "date ") && strings.Contains(s, "location") {
			return BibLaTeX, true
		}
		return BibTeX, true
	}
	return "", false
}
