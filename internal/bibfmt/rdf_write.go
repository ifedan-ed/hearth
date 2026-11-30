package bibfmt

import (
	"bufio"
	"encoding/xml"
	"io"
	"strconv"
	"strings"

	"hearth/internal/csl"
)

// The Zotero RDF writer writes what Zotero's own export writes for the
// fields Hearth holds: the item as its bib: class with z:itemType, the
// journal or book as a nested resource carrying volume, issue, ISSN and
// DOI, creators as rdf:Seq lists of foaf:Person, notes as bib:Memo (HTML),
// files as z:Attachment with z:path, and the collections as z:Collection
// trees. Identifiers Zotero keeps in Extra (PMID, PMCID) go in
// dc:description as "PMID: ..." lines, as Zotero writes them.

// rdfClasses are each Zotero type's class and container class (Zotero
// RDF.js, generateItem).
var rdfClasses = map[string][2]string{
	"book": {"bib:Book", ""}, "bookSection": {"bib:BookSection", "bib:Book"},
	"journalArticle": {"bib:Article", "bib:Journal"}, "magazineArticle": {"bib:Article", "bib:Periodical"},
	"newspaperArticle": {"bib:Article", "bib:Newspaper"}, "thesis": {"bib:Thesis", ""}, "letter": {"bib:Letter", ""},
	"manuscript": {"bib:Manuscript", ""}, "interview": {"bib:Interview", ""}, "film": {"bib:MotionPicture", ""},
	"artwork": {"bib:Illustration", ""}, "webpage": {"bib:Document", "z:Website"}, "report": {"bib:Report", ""},
	"bill": {"bib:Legislation", ""}, "case": {"bib:Document", "bib:CourtReporter"}, "hearing": {"bib:Report", ""},
	"patent": {"bib:Patent", ""}, "statute": {"bib:Legislation", ""}, "map": {"bib:Image", ""},
	"blogPost": {"bib:Document", "z:Blog"}, "forumPost": {"bib:Document", "z:Forum"},
	"audioRecording": {"bib:Recording", ""}, "presentation": {"bib:ConferenceProceedings", ""},
	"videoRecording": {"bib:Recording", ""}, "tvBroadcast": {"bib:Recording", ""}, "computerProgram": {"bib:Data", ""},
	"encyclopediaArticle": {"rdf:Description", "bib:Book"}, "dictionaryEntry": {"rdf:Description", "bib:Book"},
	"conferencePaper": {"rdf:Description", "bib:Journal"},
}

// rdfCreatorOut is the creator property written for each CSL name
// variable.
var rdfCreatorOut = []struct{ v, pred string }{
	{"author", "bib:authors"}, {"editor", "bib:editors"}, {"contributor", "bib:contributors"},
	{"collection-editor", "z:seriesEditors"}, {"translator", "z:translators"}, {"container-author", "z:bookAuthors"},
	{"recipient", "z:recipients"}, {"interviewer", "z:interviewers"}, {"director", "z:directors"},
	{"producer", "z:producers"}, {"script-writer", "z:scriptwriters"}, {"composer", "z:composers"},
	{"performer", "z:performers"}, {"reviewed-author", "z:reviewedAuthors"}, {"guest", "z:guests"},
}

// rdfLiteralsOut are the literal properties written from CSL variables,
// in order.
var rdfLiteralsOut = []struct{ v, pred string }{
	{"title", "dc:title"}, {"title-short", "z:shortTitle"}, {"abstract", "dcterms:abstract"}, {"page", "bib:pages"},
	{"language", "z:language"}, {"license", "dc:rights"}, {"genre", "dc:type"}, {"archive_location", "dc:coverage"},
	{"archive", "z:archive"}, {"source", "z:libraryCatalog"}, {"number-of-pages", "z:numPages"},
	{"number-of-volumes", "z:numberOfVolumes"}, {"medium", "dcterms:medium"},
}

const rdfHeader = `<rdf:RDF
 xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"
 xmlns:z="http://www.zotero.org/namespaces/export#"
 xmlns:dcterms="http://purl.org/dc/terms/"
 xmlns:dc="http://purl.org/dc/elements/1.1/"
 xmlns:bib="http://purl.org/net/biblio#"
 xmlns:foaf="http://xmlns.com/foaf/0.1/"
 xmlns:prism="http://prismstandard.org/namespaces/1.2/basic/"
 xmlns:link="http://purl.org/rss/1.0/modules/link/"
 xmlns:vcard="http://nwalsh.com/rdf/vCard#">
`

// rdfOut writes indented elements.
type rdfOut struct{ w *bufio.Writer }

func (o rdfOut) el(indent int, name, text string) {
	if text = strings.TrimSpace(text); text == "" {
		return
	}
	o.w.WriteString(strings.Repeat("  ", indent) + "<" + name + ">")
	xml.EscapeText(o.w, []byte(text))
	o.w.WriteString("</" + name + ">\n")
}

func (o rdfOut) open(indent int, tag string) {
	o.w.WriteString(strings.Repeat("  ", indent) + tag + "\n")
}

func (o rdfOut) ref(indent int, name, id string) {
	o.w.WriteString(strings.Repeat("  ", indent) + "<" + name + ` rdf:resource="`)
	xml.EscapeText(o.w, []byte(id))
	o.w.WriteString(`"/>` + "\n")
}

func writeRDF(w io.Writer, entries []Entry) error {
	bw := bufio.NewWriter(w)
	o := rdfOut{bw}
	bw.WriteString(rdfHeader)
	for i := range entries {
		writeRDFItem(o, &entries[i], "#item_"+strconv.Itoa(i+1))
	}
	writeRDFCollections(o, entries)
	bw.WriteString("</rdf:RDF>\n")
	return bw.Flush()
}

func writeRDFItem(o rdfOut, e *Entry, id string) {
	it := &e.Item
	t := cslType(it.Type)
	zt := cslToZotero[t]
	if zt == "" {
		zt = "document"
	}
	class := rdfClasses[zt]
	if class[0] == "" {
		class[0] = "rdf:Description"
	}
	o.open(1, `<`+class[0]+` rdf:about="`+id+`">`)
	o.el(2, "z:itemType", zt)
	o.el(2, "z:citationKey", e.Key)
	// The container (or the item itself) holds volume, number and the
	// identifiers, as in Zotero's export.
	holder := 2
	if class[1] != "" {
		o.open(2, "<dcterms:isPartOf>")
		o.open(3, "<"+class[1]+">")
		holder = 4
		o.el(holder, "dc:title", it.ContainerTitle)
		o.el(holder, "dcterms:alternative", it.ContainerTitleShort)
	}
	o.el(holder, "prism:volume", it.Volume)
	o.el(holder, "prism:number", firstNonEmpty(it.Issue, it.Number))
	for _, id := range []struct{ label, v string }{{"ISSN", it.ISSN}, {"ISBN", it.ISBN}, {"DOI", it.DOI}} {
		if id.v != "" {
			o.el(holder, "dc:identifier", id.label+" "+id.v)
		}
	}
	if it.CollectionTitle != "" || getText(it, "collection-number") != "" {
		o.open(holder, "<dcterms:isPartOf>")
		o.open(holder+1, "<bib:Series>")
		o.el(holder+2, "dc:title", it.CollectionTitle)
		o.el(holder+2, "dc:identifier", getText(it, "collection-number"))
		o.open(holder+1, "</bib:Series>")
		o.open(holder, "</dcterms:isPartOf>")
	}
	if class[1] != "" {
		o.open(3, "</"+class[1]+">")
		o.open(2, "</dcterms:isPartOf>")
	} else if it.ContainerTitle != "" {
		o.el(2, "z:publicationTitle", it.ContainerTitle)
	}
	if s := getText(it, "section"); s != "" {
		o.open(2, "<dcterms:isPartOf>")
		o.open(3, "<bib:Part>")
		o.el(4, "dc:title", s)
		o.open(3, "</bib:Part>")
		o.open(2, "</dcterms:isPartOf>")
	}
	if it.Publisher != "" || it.PublisherPlace != "" {
		o.open(2, "<dc:publisher>")
		o.open(3, "<foaf:Organization>")
		if it.PublisherPlace != "" {
			o.open(4, "<vcard:adr>")
			o.open(5, "<vcard:Address>")
			o.el(6, "vcard:locality", it.PublisherPlace)
			o.open(5, "</vcard:Address>")
			o.open(4, "</vcard:adr>")
		}
		o.el(4, "foaf:name", it.Publisher)
		o.open(3, "</foaf:Organization>")
		o.open(2, "</dc:publisher>")
	}
	for _, c := range rdfCreatorOut {
		writeRDFNames(o, c.pred, getNames(it, c.v))
	}
	for j := range e.Notes {
		o.ref(2, "dcterms:isReferencedBy", id+"_note_"+strconv.Itoa(j+1))
	}
	for j := range e.Files {
		o.ref(2, "link:link", id+"_file_"+strconv.Itoa(j+1))
	}
	for _, tag := range e.Tags {
		o.el(2, "dc:subject", tag)
	}
	if cn := getText(it, "call-number"); cn != "" {
		o.open(2, "<dc:subject>")
		o.open(3, "<dcterms:LCC>")
		o.el(4, "rdf:value", cn)
		o.open(3, "</dcterms:LCC>")
		o.open(2, "</dc:subject>")
	}
	if it.URL != "" {
		writeRDFURI(o, 2, it.URL)
	}
	for _, l := range rdfLiteralsOut {
		o.el(2, l.pred, getText(it, l.v))
	}
	if t == "software" || t == "dataset" {
		o.el(2, "prism:edition", getText(it, "version"))
	} else {
		o.el(2, "prism:edition", it.Edition)
	}
	o.el(2, "dc:date", formatEDTF(it.Issued))
	if from, _, ok := dateParts(it.Accessed); ok {
		o.el(2, "dcterms:dateSubmitted", formatISO(from))
	}
	if ev := getText(it, "event-title"); ev != "" {
		o.open(2, "<bib:presentedAt>")
		o.open(3, "<bib:Conference>")
		o.el(4, "dc:title", ev)
		o.open(3, "</bib:Conference>")
		o.open(2, "</bib:presentedAt>")
	}
	desc := it.Note
	for _, idl := range []struct{ label, v string }{{"PMID", it.PMID}, {"PMCID", it.PMCID}} {
		if idl.v != "" {
			desc = strings.TrimSpace(desc + "\n" + idl.label + ": " + idl.v)
		}
	}
	o.el(2, "dc:description", desc)
	for _, k := range sortedKeys(e.Extra, "rdf:") {
		pred := k[len("rdf:"):]
		if prefix, local, ok := strings.Cut(pred, ":"); ok && validXMLPath(local) && rdfKnownPrefix(prefix) && !strings.Contains(local, "/") {
			o.el(2, pred, e.Extra[k])
		}
	}
	o.open(1, "</"+class[0]+">")
	for j, n := range e.Notes {
		o.open(1, `<bib:Memo rdf:about="`+id+"_note_"+strconv.Itoa(j+1)+`">`)
		o.el(2, "rdf:value", noteHTML(n))
		o.open(1, "</bib:Memo>")
	}
	for j, f := range e.Files {
		o.open(1, `<z:Attachment rdf:about="`+id+"_file_"+strconv.Itoa(j+1)+`">`)
		o.el(2, "z:itemType", "attachment")
		if f.Path != "" {
			o.ref(2, "z:path", f.Path)
		}
		if f.URL != "" {
			writeRDFURI(o, 2, f.URL)
		}
		o.el(2, "dc:title", f.Title)
		o.el(2, "link:type", f.MIME)
		o.open(1, "</z:Attachment>")
	}
}

func writeRDFNames(o rdfOut, pred string, ns []csl.Name) {
	if len(ns) == 0 {
		return
	}
	o.open(2, "<"+pred+">")
	o.open(3, "<rdf:Seq>")
	for _, n := range ns {
		o.open(4, "<rdf:li>")
		o.open(5, "<foaf:Person>")
		if n.Literal != "" {
			o.el(6, "foaf:surname", n.Literal)
		} else {
			o.el(6, "foaf:surname", strings.TrimSpace(n.NonDroppingParticle+" "+n.Family))
			given := n.Given
			if n.Suffix != "" {
				given = strings.TrimSpace(given + ", " + n.Suffix)
			}
			o.el(6, "foaf:givenName", given)
		}
		o.open(5, "</foaf:Person>")
		o.open(4, "</rdf:li>")
	}
	o.open(3, "</rdf:Seq>")
	o.open(2, "</"+pred+">")
}

func writeRDFURI(o rdfOut, indent int, u string) {
	o.open(indent, "<dc:identifier>")
	o.open(indent+1, "<dcterms:URI>")
	o.el(indent+2, "rdf:value", u)
	o.open(indent+1, "</dcterms:URI>")
	o.open(indent, "</dc:identifier>")
}

func rdfKnownPrefix(p string) bool {
	for _, known := range rdfPrefixes {
		if known == p && p != "rdf" && p != "vcard2" {
			return true
		}
	}
	return false
}

// writeRDFCollections writes the collection tree the entries' paths
// describe, each collection once, in order of first mention.
func writeRDFCollections(o rdfOut, entries []Entry) {
	type col struct {
		id, title string
		parts     []string
	}
	var cols []*col
	byPath := map[string]*col{}
	for i, e := range entries {
		item := "#item_" + strconv.Itoa(i+1)
		for _, path := range e.Collections {
			var parent *col
			for depth := range path {
				key := strings.Join(path[:depth+1], "\x00")
				c, ok := byPath[key]
				if !ok {
					c = &col{id: "#collection_" + strconv.Itoa(len(cols)+1), title: path[depth]}
					byPath[key] = c
					cols = append(cols, c)
					if parent != nil {
						parent.parts = append(parent.parts, c.id)
					}
				}
				parent = c
			}
			if parent != nil {
				parent.parts = append(parent.parts, item)
			}
		}
	}
	for _, c := range cols {
		o.open(1, `<z:Collection rdf:about="`+c.id+`">`)
		o.el(2, "dc:title", c.title)
		for _, p := range c.parts {
			o.ref(2, "dcterms:hasPart", p)
		}
		o.open(1, "</z:Collection>")
	}
}
