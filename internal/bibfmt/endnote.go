package bibfmt

import (
	"bufio"
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// EndNote XML is EndNote's own export: <xml><records><record>, each
// field an element (titles/title, contributors/authors/author,
// dates/pub-dates/date) whose text sits in <style> runs. Its fields are
// its RIS tags spelt out, so the reader turns each record into RIS tags
// and the shared table (tagged.go) does the rest; the writer does the
// reverse. The label is the citation key (Zotero reads it so), the
// record number the record's own id.

// endnoteFields pairs element paths below <record> with RIS tags, in the
// order EndNote's DTD lists the elements, which the writer follows.
// "number" is the issue for periodicals and M1 for the rest; it is
// handled by enNumberTag.
var endnoteFields = []struct{ path, tag string }{
	{"contributors/authors/author", "AU"},
	{"contributors/secondary-authors/author", "A2"},
	{"contributors/tertiary-authors/author", "A3"},
	{"contributors/subsidiary-authors/author", "A4"},
	{"contributors/translated-authors/author", "TA"},
	{"auth-address", "AD"},
	{"titles/title", "TI"},
	{"titles/secondary-title", "T2"},
	{"titles/tertiary-title", "T3"},
	{"titles/alt-title", "J2"},
	{"titles/short-title", "ST"},
	{"titles/translated-title", "TT"},
	{"periodical/full-title", "JF"},
	{"periodical/abbr-1", "JA"},
	{"periodical/abbr-2", "J1"},
	{"pages", "SP"},
	{"volume", "VL"},
	{"number", ""},
	{"issue", "IS"},
	{"num-vols", "NV"},
	{"edition", "ET"},
	{"section", "SE"},
	{"reprint-edition", "RP"},
	{"keywords/keyword", "KW"},
	{"dates/year", "PY"},
	{"dates/pub-dates/date", "DA"},
	{"pub-location", "CY"},
	{"publisher", "PB"},
	{"orig-pub", "OP"},
	{"isbn", "SN"},
	{"accession-num", "AN"},
	{"call-num", "CN"},
	{"electronic-resource-num", "DO"},
	{"abstract", "AB"},
	{"label", "ID"},
	{"caption", "CA"},
	{"notes", "N1"},
	{"research-notes", "RN"},
	{"work-type", "M3"},
	{"reviewed-item", "RI"},
	{"urls/related-urls/url", "UR"},
	{"urls/pdf-urls/url", "L1"},
	{"urls/text-urls/url", "L2"},
	{"urls/image-urls/url", "L4"},
	{"urls/web-urls/url", "UR"},
	{"remote-database-name", "DB"},
	{"remote-database-provider", "DP"},
	{"language", "LA"},
	{"access-date", "Y2"},
	{"custom1", "C1"}, {"custom2", "C2"}, {"custom3", "C3"}, {"custom4", "C4"},
	{"custom5", "C5"}, {"custom6", "C6"}, {"custom7", "C7"},
	{"misc2", "M2"},
}

var (
	enPathTag = map[string]string{}
	enTagPath = map[string]string{}
)

func init() {
	for _, f := range endnoteFields {
		if f.tag == "" {
			continue
		}
		enPathTag[f.path] = f.tag
		if _, ok := enTagPath[f.tag]; !ok {
			enTagPath[f.tag] = f.path
		}
	}
	enTagPath["IS"] = "issue"
	enTagPath["M1"] = "number"
}

// periodical says whether a RIS type's EndNote "number" is its issue.
func periodical(ty string) bool {
	switch ty {
	case "JOUR", "EJOUR", "MGZN", "NEWS", "JFULL", "INPR", "ABST":
		return true
	}
	return false
}

// enRecord is one record as read: its type and fields by path.
type enRecord struct {
	refNum, refName string
	fields          []tagVal // path, text
}

func readEndNote(in *input, b *builder) error {
	x := newXMLReader(in)
	var (
		rec   *enRecord
		path  []string // elements below <record>
		text  strings.Builder
		child []bool // whether each open element has element children
		recN  int
	)
	for {
		tok, err := x.token()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			var deep errTooDeep
			if errors.As(err, &deep) {
				b.problem(recN, "%v, the rest of the file skipped", err)
				return nil
			}
			return readError(b, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			switch {
			case rec == nil && name == "record":
				rec, path, child, recN = &enRecord{}, nil, nil, b.next()
				continue
			case rec == nil:
				continue
			case name == "style":
				continue
			}
			if len(child) > 0 {
				child[len(child)-1] = true
			}
			path = append(path, name)
			child = append(child, false)
			text.Reset()
			if name == "ref-type" {
				for _, a := range t.Attr {
					if a.Name.Local == "name" {
						rec.refName = a.Value
					}
				}
			}
		case xml.CharData:
			if rec != nil && len(path) > 0 && text.Len() <= b.lim.MaxField {
				text.Write(t)
			}
		case xml.EndElement:
			name := t.Name.Local
			switch {
			case rec == nil || name == "style":
				continue
			case name == "record" && len(path) == 0:
				e := endnoteEntry(b, recN, rec)
				rec = nil
				if err := b.add(recN, e); err != nil {
					return err
				}
				continue
			case len(path) == 0:
				continue
			}
			size := 0
			for _, name := range path {
				size += len(name) + 1
			}
			// Each field is kept under its whole path.
			if !child[len(child)-1] && b.repeat(size) {
				p := strings.Join(path, "/")
				v := strings.TrimSpace(text.String())
				if p == "ref-type" {
					rec.refNum = v
				} else if v != "" {
					rec.fields = append(rec.fields, tagVal{p, b.text(recN, p, v)})
				}
			}
			text.Reset()
			path, child = path[:len(path)-1], child[:len(child)-1]
		}
	}
}

// endnoteEntry maps one record through the RIS table.
func endnoteEntry(b *builder, rec int, r *enRecord) Entry {
	// The name decides when it is known: files written by other tools
	// carry numbers that are not EndNote's (Zotero's own tests do).
	ty := endnoteTypeByName(r.refName)
	for _, t := range endnoteTypes {
		if ty == "" && t.num == r.refNum {
			ty = t.ris
		}
	}
	if ty == "" {
		ty = "GEN"
		if r.refNum != "" || r.refName != "" {
			b.problem(rec, "unknown EndNote type %q, read as generic", firstNonEmpty(r.refName, r.refNum))
		}
	}
	var tags []tagVal
	recNumber := ""
	var unknown []tagVal
	for _, f := range r.fields {
		switch {
		case f.tag == "number":
			tag := "M1"
			if periodical(ty) {
				tag = "IS"
			}
			tags = append(tags, tagVal{tag, f.val})
		case f.tag == "rec-number":
			recNumber = f.val
		case enPathTag[f.tag] != "":
			tags = append(tags, tagVal{enPathTag[f.tag], f.val})
		default:
			unknown = append(unknown, f)
		}
	}
	e := readTagged(ty, tags, func(tag string) string {
		if p, ok := enTagPath[tag]; ok {
			return "endnote:" + p
		}
		return "endnote:" + tag
	})
	for _, f := range unknown {
		keep(&e, "endnote:"+f.tag, f.val)
	}
	if e.Item.ID == "" {
		e.Item.ID = recNumber
	}
	return e
}

func writeEndNote(w io.Writer, entries []Entry) error {
	bw := bufio.NewWriter(w)
	bw.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n<xml><records>\n")
	for i := range entries {
		writeEndNoteRecord(bw, &entries[i], i+1)
	}
	bw.WriteString("</records></xml>\n")
	return bw.Flush()
}

func writeEndNoteRecord(w *bufio.Writer, e *Entry, n int) {
	ty, tags := writeTags(e)
	num, name := "13", "Generic"
	for _, t := range endnoteTypes {
		if t.ris == ty {
			num, name = t.num, t.name
			break
		}
	}
	// Values by element path; EndNote keeps the page range in one field.
	byPath := map[string][]string{}
	sp, ep := "", ""
	for _, t := range tags {
		switch t.tag {
		case "SP":
			sp = t.val
		case "EP":
			ep = t.val
		case "PY":
			byPath["dates/year"] = []string{strings.TrimRight(t.val, "/")} // RIS's "2019///"
		case "IS":
			if periodical(ty) {
				byPath["number"] = append(byPath["number"], t.val)
			} else {
				byPath["issue"] = append(byPath["issue"], t.val)
			}
		default:
			if p, ok := enTagPath[t.tag]; ok {
				byPath[p] = append(byPath[p], t.val)
			}
		}
	}
	if sp != "" && ep != "" {
		sp += "-" + ep
	}
	if sp != "" {
		byPath["pages"] = []string{sp}
	}
	for _, k := range sortedKeys(e.Extra, "endnote:") {
		p := k[len("endnote:"):]
		if validXMLPath(p) && len(byPath[p]) == 0 {
			byPath[p] = lines(e.Extra[k])
		}
	}
	w.WriteString("<record>")
	writeXMLText(w, "rec-number", recNumber(e.Item.ID, n))
	w.WriteString(`<ref-type name="`)
	xml.EscapeText(w, []byte(name))
	w.WriteString(`">` + num + "</ref-type>")
	// Elements are written in the table's order (kept fields EndNote's
	// table does not list after them, sorted), opening and closing the
	// groups (contributors, titles, dates, urls) around their members.
	var order []string
	for _, f := range endnoteFields {
		if len(byPath[f.path]) > 0 && !slices.Contains(order, f.path) {
			order = append(order, f.path)
		}
	}
	var rest []string
	for p := range byPath {
		if !slices.Contains(order, p) {
			rest = append(rest, p)
		}
	}
	sort.Strings(rest)
	var open []string
	for _, p := range append(order, rest...) {
		parts := strings.Split(p, "/")
		groups, leaf := parts[:len(parts)-1], parts[len(parts)-1]
		same := 0
		for same < len(open) && same < len(groups) && open[same] == groups[same] {
			same++
		}
		for i := len(open) - 1; i >= same; i-- {
			w.WriteString("</" + open[i] + ">")
		}
		for _, g := range groups[same:] {
			w.WriteString("<" + g + ">")
		}
		open = groups
		for _, v := range byPath[p] {
			writeXMLText(w, leaf, v)
		}
	}
	for i := len(open) - 1; i >= 0; i-- {
		w.WriteString("</" + open[i] + ">")
	}
	w.WriteString("</record>\n")
}

// writeXMLText writes <name><style ...>text</style></name>, the form
// EndNote writes and reads.
func writeXMLText(w *bufio.Writer, name, val string) {
	w.WriteString("<" + name + `><style face="normal" font="default" size="100%">`)
	xml.EscapeText(w, []byte(val))
	w.WriteString("</style></" + name + ">")
}

// validXMLPath says whether a kept field's path can be written as
// elements (letters, digits, "-" and "/").
func validXMLPath(p string) bool {
	if p == "" || p == "rec-number" {
		return false
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		if !isASCIILetter(c) && !isDigit(c) && c != '-' && c != '/' {
			return false
		}
	}
	return isASCIILetter(p[0])
}

// recNumber is the record number written: the entry's own id when it is
// one (read from EndNote), else its place in the file.
func recNumber(id string, n int) string {
	if allDigits(id) {
		return id
	}
	return strconv.Itoa(n)
}
