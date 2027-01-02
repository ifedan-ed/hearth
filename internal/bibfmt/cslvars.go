package bibfmt

import (
	"encoding/json"
	"strings"

	"hearth/internal/csl"
)

// The formats' field tables name CSL variables by their CSL names
// ("container-title", "collection-editor"); these accessors reach a
// variable whether csl.Item has a typed field for it or keeps it in
// Item.Extra, so the tables stay declarative and one mapping serves both
// reading and writing.

// textField is the typed field holding text variable v, or nil when v
// lives in Item.Extra.
func textField(it *csl.Item, v string) *string {
	switch v {
	case "title":
		return &it.Title
	case "title-short":
		return &it.TitleShort
	case "container-title":
		return &it.ContainerTitle
	case "container-title-short":
		return &it.ContainerTitleShort
	case "collection-title":
		return &it.CollectionTitle
	case "volume":
		return &it.Volume
	case "issue":
		return &it.Issue
	case "page":
		return &it.Page
	case "number":
		return &it.Number
	case "edition":
		return &it.Edition
	case "publisher":
		return &it.Publisher
	case "publisher-place":
		return &it.PublisherPlace
	case "genre":
		return &it.Genre
	case "language":
		return &it.Language
	case "abstract":
		return &it.Abstract
	case "note":
		return &it.Note
	case "URL":
		return &it.URL
	case "DOI":
		return &it.DOI
	case "PMID":
		return &it.PMID
	case "PMCID":
		return &it.PMCID
	case "ISSN":
		return &it.ISSN
	case "ISBN":
		return &it.ISBN
	}
	return nil
}

// getText is text variable v, "" when unset. A number kept in Extra
// (CSL-JSON allows "number-of-pages": 300) reads as its digits.
func getText(it *csl.Item, v string) string {
	if p := textField(it, v); p != nil {
		return *p
	}
	raw, ok := it.Extra[v]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return ""
}

// setText sets text variable v; "" clears it.
func setText(it *csl.Item, v, val string) {
	if p := textField(it, v); p != nil {
		*p = val
		return
	}
	if val == "" {
		delete(it.Extra, v)
		return
	}
	// JSON's quoting, not Go's: strconv.Quote writes control characters
	// as \x01 and \a, which are not JSON, and the CSL-JSON writer then
	// failed on a record with one (found by fuzzing the Web of Science
	// reader).
	b, _ := json.Marshal(val)
	setExtra(it, v, string(b))
}

// hasText says whether text variable v is set, without decoding a long
// value to find out.
func hasText(it *csl.Item, v string) bool {
	if raw := it.Extra[v]; len(raw) > 2 && raw[0] == '"' {
		return true
	}
	return getText(it, v) != ""
}

// setTextOnce sets v only when it is still empty, so the first of two
// tags naming the same variable wins (as Zotero's translators do).
func setTextOnce(it *csl.Item, v, val string) {
	if val != "" && !hasText(it, v) {
		setText(it, v, val)
	}
}

func setExtra(it *csl.Item, v string, raw string) {
	if it.Extra == nil {
		it.Extra = map[string]json.RawMessage{}
	}
	it.Extra[v] = json.RawMessage(raw)
}

// getNames is name variable v.
func getNames(it *csl.Item, v string) []csl.Name {
	switch v {
	case "author":
		return it.Author
	case "editor":
		return it.Editor
	}
	var ns []csl.Name
	if raw, ok := it.Extra[v]; ok {
		_ = json.Unmarshal(raw, &ns) // a malformed variable reads as none
	}
	return ns
}

// addName appends n to name variable v. The variables kept as JSON are
// written once the record is whole (settle): writing the list again for
// each name made a record with very many of them take hours.
func addName(e *Entry, v string, n csl.Name) {
	switch v {
	case "author":
		e.Item.Author = append(e.Item.Author, n)
		return
	case "editor":
		e.Item.Editor = append(e.Item.Editor, n)
		return
	}
	if e.names == nil {
		e.names = map[string][]csl.Name{}
	}
	e.names[v] = append(e.names[v], n)
}

// settle writes what addName and keep gathered.
func (e *Entry) settle() {
	for v, ns := range e.names {
		b, _ := json.Marshal(ns) // csl.Name always encodes
		setExtra(&e.Item, v, string(b))
	}
	for k, vals := range e.kept {
		if e.Extra == nil {
			e.Extra = map[string]string{}
		}
		e.Extra[k] = strings.Join(vals, "\n")
	}
	e.names, e.kept = nil, nil
}

// getDate is date variable v, nil when unset.
func getDate(it *csl.Item, v string) *csl.Date {
	switch v {
	case "issued":
		return it.Issued
	case "accessed":
		return it.Accessed
	}
	raw, ok := it.Extra[v]
	if !ok {
		return nil
	}
	var d csl.Date
	if json.Unmarshal(raw, &d) != nil {
		return nil
	}
	return &d
}

// setDate sets date variable v; nil clears it.
func setDate(it *csl.Item, v string, d *csl.Date) {
	switch v {
	case "issued":
		it.Issued = d
		return
	case "accessed":
		it.Accessed = d
		return
	}
	if d == nil {
		delete(it.Extra, v)
		return
	}
	b, _ := json.Marshal(d) // csl.Date always encodes
	setExtra(it, v, string(b))
}
