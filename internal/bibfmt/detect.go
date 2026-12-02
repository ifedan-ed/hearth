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
// and RDF; .txt for RIS, MEDLINE and Web of Science); the extension
// decides otherwise.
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
	case ".enw", ".refer":
		return Refer, true
	case ".ciw":
		return WoS, true
	case ".csv":
		return CSV, true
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
	case sniffWoS(s):
		return WoS, true
	case sniffRefer(s):
		return Refer, true
	case bibStart.MatchString(s):
		if strings.Contains(s, "journaltitle") || strings.Contains(s, "date ") && strings.Contains(s, "location") {
			return BibLaTeX, true
		}
		return BibTeX, true
	case sniffCSV(head):
		return CSV, true
	}
	return "", false
}

var wosEnd = regexp.MustCompile(`(?m)^ER\s*$`)

// sniffWoS knows Web of Science's opening: its header, FN then VR (or
// PT), or a record's "PT J" line and another field, with an ER line
// ending a record (savedrecs.txt is a .txt, so the content must say).
func sniffWoS(s string) bool {
	first, rest := nextLine(s)
	second, _ := nextLine(rest)
	switch {
	case strings.HasPrefix(first, "FN "):
		return strings.HasPrefix(second, "VR ") || strings.HasPrefix(second, "PT ")
	case len(first) == 4 && strings.HasPrefix(first, "PT ") && isUpper(first[3]):
		_, _, ok := wosTag(second)
		return ok && wosEnd.MatchString(rest)
	}
	return false
}

// sniffRefer knows Refer's opening as Zotero does: the first two lines
// are fields ("%0 Journal Article", "%T ..."), or the first is and a
// record names its type.
func sniffRefer(s string) bool {
	first, rest := nextLine(s)
	if !isReferTag(first) {
		return false
	}
	second, _ := nextLine(rest)
	return isReferTag(second) || strings.HasPrefix(first, "%0 ") || strings.Contains(rest, "\n%0 ")
}

// nextLine is the first non-blank line of s without its surrounding
// white space, and the text after it.
func nextLine(s string) (line, rest string) {
	for s != "" {
		line, s, _ = strings.Cut(s, "\n")
		if line = strings.TrimSpace(line); line != "" {
			return line, s
		}
	}
	return "", ""
}
