package bibfmt

import (
	"errors"
	"io"
	"net/url"
	"sort"
	"strings"

	"hearth/internal/csl"
	"hearth/internal/ncbi"
)

// Reading Zotero RDF follows Zotero's RDF import (RDF.js) and its export
// (Zotero RDF.js): every resource with a z:itemType other than
// attachment and note is an item; its journal, book or website is the
// resource it dcterms:isPartOf; its notes are the bib:Memo resources it
// dcterms:isReferencedBy; its files are the z:Attachment resources it
// link:links; collections are z:Collection resources whose dcterms:hasPart
// names items and other collections.

// rdfCreators are Zotero's creator properties and the CSL name variables
// they fill (Zotero's schema.json "csl" creator map); a primary creator
// (inventor, artist, director of a film...) is the author.
var rdfCreators = map[string]string{
	"bib:authors": "author", "bib:editors": "editor", "bib:contributors": "contributor",
	"z:seriesEditors": "collection-editor", "z:translators": "translator", "z:bookAuthors": "container-author",
	"z:recipients": "recipient", "z:interviewers": "interviewer", "z:interviewees": "author",
	"z:directors": "director", "z:producers": "producer", "z:scriptwriters": "script-writer",
	"z:inventors": "author", "z:artists": "author", "z:programmers": "author", "z:podcasters": "author",
	"z:presenters": "author", "z:sponsors": "author", "z:cartographers": "author", "z:composers": "composer",
	"z:performers": "performer", "z:castMembers": "performer", "z:reviewedAuthors": "reviewed-author",
	"z:guests": "guest", "z:cosponsors": "contributor", "z:counsels": "contributor", "z:commenters": "contributor",
	"z:wordsBy": "author", "z:attorneyAgents": "contributor",
}

// rdfFields are literal properties with a CSL variable of their own.
var rdfFields = map[string]string{
	"dc:title": "title", "z:publicationTitle": "container-title", "z:repository": "publisher", "z:shortTitle": "title-short", "dcterms:abstract": "abstract", "bib:pages": "page",
	"prism:edition": "edition", "dc:language": "language", "z:language": "language", "dc:rights": "license",
	"dc:type": "genre", "dc:coverage": "archive_location", "z:archive": "archive", "z:libraryCatalog": "source",
	"z:numPages": "number-of-pages", "z:numberOfVolumes": "number-of-volumes", "dcterms:medium": "medium",
	"z:runningTime": "dimensions", "z:artworkSize": "dimensions", "z:scale": "scale", "z:versionNumber": "version",
	"z:system": "medium", "z:programmingLanguage": "medium", "z:session": "chapter-number",
}

func readRDF(in *input, b *builder) error {
	g, err := parseRDF(newXMLReader(in), b)
	if err != nil && err != io.EOF {
		var deep errTooDeep
		if errors.As(err, &deep) {
			b.problem(0, "%v, the rest of the file skipped", err)
		} else if e := readError(b, err); e != nil {
			return e
		}
	}
	cols := rdfCollections(g)
	notes := map[*rdfNode]string{}
	memos := 0
	for _, n := range g.order {
		zt := n.first("z:itemType")
		switch {
		case n.typ == "bib:Memo" || zt == "note":
			memos++
			continue
		case zt == "" || zt == "attachment" || n.typ == "z:Collection":
			continue
		}
		rec := b.next()
		e := rdfEntry(g, n, zt, notes)
		e.Collections = cols[n.id]
		if err := b.add(rec, e); err != nil {
			return err
		}
	}
	if standalone := memos - len(notes); standalone > 0 {
		b.problem(0, "%d notes not attached to any item, skipped", standalone)
	}
	return nil
}

// rdfEntry maps one item resource. notes are the notes read so far as
// Markdown: one that many items name is converted once.
func rdfEntry(g *rdfGraph, n *rdfNode, zt string, notes map[*rdfNode]string) Entry {
	var e Entry
	it := &e.Item
	it.Type = cslType(zt)
	it.ID = strings.TrimPrefix(n.id, "#")
	if strings.HasPrefix(n.id, "_:") {
		it.ID = ""
	}
	e.Key = n.first("z:citationKey")
	for _, p := range n.props {
		if p.pred == "z:itemType" || p.pred == "z:citationKey" || p.pred == "dc:relation" {
			continue
		}
		target := g.follow(p)
		switch {
		case rdfCreators[p.pred] != "":
			rdfNames(g, &e, rdfCreators[p.pred], target)
		case rdfFields[p.pred] != "" && p.lit != "":
			v := rdfFields[p.pred]
			if v == "edition" && (it.Type == "software" || it.Type == "dataset") {
				v = "version"
			}
			setTextOnce(it, v, p.lit)
		case p.pred == "dc:date":
			it.Issued = parseDate(p.lit)
		case p.pred == "dcterms:dateSubmitted":
			it.Accessed = parseDate(p.lit)
		case p.pred == "dc:description":
			it.Note = idLines(it, p.lit)
		case p.pred == "dc:identifier":
			rdfIdentifier(it, p.lit, target)
		case p.pred == "dc:subject":
			rdfSubject(&e, p.lit, target)
		case p.pred == "dc:publisher" && target != nil:
			setTextOnce(it, "publisher", target.first("foaf:name"))
			for _, q := range target.props {
				if q.pred != "vcard:adr" {
					continue
				}
				if adr := g.follow(q); adr != nil {
					setTextOnce(it, "publisher-place", adr.first("vcard:locality"))
				}
			}
		case p.pred == "dcterms:isPartOf" && target != nil:
			rdfContainer(g, it, target, 0)
		case p.pred == "prism:volume" || p.pred == "prism:number":
			rdfNumbers(it, p.pred, p.lit)
		case p.pred == "bib:presentedAt" && target != nil:
			setTextOnce(it, "event-title", target.first("dc:title"))
		case p.pred == "dcterms:isReferencedBy" && target != nil:
			md, ok := notes[target]
			if !ok {
				md = g.b.text(0, "a note", noteMarkdown(target.first("rdf:value")))
				notes[target] = md
			}
			if md != "" && g.b.repeat(len(md)) {
				e.Notes = append(e.Notes, md)
			}
		case p.pred == "link:link" && target != nil:
			if f, ok := rdfFile(g, target); ok {
				e.Files = append(e.Files, f)
			}
		case p.lit != "":
			keep(&e, "rdf:"+p.pred, p.lit)
		}
	}
	return e
}

// rdfNames reads a creator list: an rdf:Seq of foaf:Person resources
// (surname and given name; a surname alone is an organisation, as Zotero
// writes single-field names).
func rdfNames(g *rdfGraph, e *Entry, v string, seq *rdfNode) {
	if seq == nil {
		return
	}
	people := []*rdfNode{seq}
	if seq.typ == "rdf:Seq" || seq.typ == "rdf:Bag" || seq.first("foaf:surname") == "" {
		people = people[:0]
		for _, li := range seq.props {
			if p := g.follow(li); p != nil {
				people = append(people, p)
			}
		}
	}
	for _, p := range people {
		fam, given := p.first("foaf:surname"), p.first("foaf:givenName")
		if fam == "" {
			fam = p.first("foaf:name")
		}
		switch {
		case fam == "":
		case given == "":
			addName(e, v, csl.Name{Literal: fam})
		default:
			n := csl.Name{Given: given}
			n.NonDroppingParticle, n.Family = splitParticle(fam)
			addName(e, v, n)
		}
	}
}

// rdfIdentifier reads dc:identifier: "DOI 10.x/y", "ISBN ...", "ISSN
// ..." as Zotero writes them, or a dcterms:URI resource holding the
// item's address.
func rdfIdentifier(it *csl.Item, lit string, target *rdfNode) {
	if target != nil {
		if u := target.first("rdf:value"); u != "" && (target.typ == "dcterms:URI" || target.typ == "") {
			setTextOnce(it, "URL", u)
		}
		return
	}
	label, val, _ := strings.Cut(strings.TrimSpace(lit), " ")
	switch strings.ToUpper(label) {
	case "DOI":
		setTextOnce(it, "DOI", val)
	case "ISBN":
		setTextOnce(it, "ISBN", val)
	case "ISSN":
		setTextOnce(it, "ISSN", val)
	default:
		if d := ncbi.NormalizeDOI(lit); d != "" {
			setTextOnce(it, "DOI", d)
		} else {
			setTextOnce(it, "archive_location", lit)
		}
	}
}

// rdfSubject reads dc:subject: a tag (a literal, or an automatic tag's
// rdf:value), or a call number (a dcterms:LCC resource).
func rdfSubject(e *Entry, lit string, target *rdfNode) {
	switch {
	case target == nil:
		e.Tags = append(e.Tags, lit)
	case target.typ == "dcterms:LCC":
		setTextOnce(&e.Item, "call-number", target.first("rdf:value"))
	default:
		e.Tags = append(e.Tags, target.first("rdf:value"))
	}
}

// rdfContainer reads the resource an item is part of: its journal, book
// or website (title, abbreviation, volume, issue, ISSN, and the DOI
// Zotero writes there), the series that is part of (one level more),
// or the section (bib:Part) it sits in.
func rdfContainer(g *rdfGraph, it *csl.Item, c *rdfNode, depth int) {
	if depth > 2 {
		return
	}
	switch c.typ {
	case "bib:Series":
		setTextOnce(it, "collection-title", c.first("dc:title"))
		setTextOnce(it, "collection-number", c.first("dc:identifier"))
		return
	case "bib:Part":
		setTextOnce(it, "section", c.first("dc:title"))
	default:
		setTextOnce(it, "container-title", c.first("dc:title"))
		setTextOnce(it, "container-title-short", c.first("dcterms:alternative"))
	}
	for _, p := range c.props {
		switch p.pred {
		case "prism:volume", "prism:number":
			rdfNumbers(it, p.pred, p.lit)
		case "dc:identifier":
			if p.lit != "" {
				rdfIdentifier(it, p.lit, nil)
			}
		case "dcterms:isPartOf":
			if s := g.follow(p); s != nil && s != c {
				rdfContainer(g, it, s, depth+1)
			}
		}
	}
}

// rdfNumbers reads prism:volume and prism:number (an issue for
// periodicals, the number otherwise: a report's, a patent's).
func rdfNumbers(it *csl.Item, pred, val string) {
	if pred == "prism:volume" {
		setTextOnce(it, "volume", val)
		return
	}
	switch it.Type {
	case "article-journal", "article-magazine", "article-newspaper", "paper-conference":
		setTextOnce(it, "issue", val)
	default:
		setTextOnce(it, "number", val)
	}
}

// rdfFile reads an attachment: its path inside the export (z:path, or
// the older rdf:resource) and its address.
func rdfFile(g *rdfGraph, a *rdfNode) (File, bool) {
	f := File{Title: a.first("dc:title"), MIME: a.first("link:type")}
	for _, p := range a.props {
		switch p.pred {
		case "z:path", "rdf:resource":
			if f.Path == "" {
				f.Path = firstNonEmpty(p.ref, p.lit)
				if u, err := url.PathUnescape(f.Path); err == nil && strings.Contains(f.Path, "%") {
					f.Path = u
				}
			}
		case "dc:identifier":
			if t := g.follow(p); t != nil {
				f.URL = t.first("rdf:value")
			}
		}
	}
	return f, f.Path != "" || f.URL != ""
}

// rdfCollections is each item's collection paths, outermost first,
// from the z:Collection resources' dcterms:hasPart. A collection inside
// itself (a cycle) or nested deeper than maxXMLDepth stops the walk.
func rdfCollections(g *rdfGraph) map[string][][]string {
	parent := map[*rdfNode]*rdfNode{}
	var collections []*rdfNode
	for _, n := range g.byID {
		if n.typ == "z:Collection" {
			collections = append(collections, n)
		}
	}
	title := make(map[*rdfNode]string, len(collections))
	for _, c := range collections {
		title[c] = c.first("dc:title")
		for _, p := range c.props {
			if child := g.resolve(p); p.pred == "dcterms:hasPart" && child != nil && child.typ == "z:Collection" {
				parent[child] = c
			}
		}
	}
	pathOf := func(c *rdfNode) []string {
		var names []string
		seen := map[*rdfNode]bool{}
		for ; c != nil && !seen[c] && len(names) < maxXMLDepth; c = parent[c] {
			seen[c] = true
			names = append([]string{title[c]}, names...)
		}
		return names
	}
	out := map[string][][]string{}
	for _, c := range sortedNodes(collections) {
		path := pathOf(c)
		size := 0
		for _, name := range path {
			size += 16 + len(name)
		}
		for _, p := range c.props {
			child := g.resolve(p)
			id := p.ref
			if child != nil {
				if child.typ == "z:Collection" {
					continue
				}
				id = child.id
			}
			if p.pred == "dcterms:hasPart" && id != "" && g.b.repeat(size) {
				out[id] = append(out[id], path)
			}
		}
	}
	return out
}

// sortedNodes orders nodes by id, so collection paths come out the same
// on every read.
func sortedNodes(ns []*rdfNode) []*rdfNode {
	out := append([]*rdfNode(nil), ns...)
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}
