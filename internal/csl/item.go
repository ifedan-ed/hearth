// Package csl is CSL-JSON, the Citation Style Language's data format for
// one reference: what citation processors (citeproc-js, which Hearth and
// Zotero format with) read, what Zotero, Mendeley and Pandoc exchange, and
// what Hearth's reference library stores as each record's view.
//
// The type is typed for the variables Hearth reads and writes itself
// (title, names, dates, identifiers) and keeps every other variable it
// meets in Extra, so an item read from a file or a service and written
// out again loses nothing, even variables a later CSL version adds.
// The specification: https://citeproc-js.readthedocs.io/en/latest/csl-json/markup.html
// and the schema at github.com/citation-style-language/schema.
package csl

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Name is one person (family and given) or an organisation (literal).
type Name struct {
	// Other name parts some writers add ("parse-names", "isInstitution")
	// are accepted by the API and dropped.
	_      struct{} `json:"-" additionalProperties:"true"`
	Family string   `json:"family,omitempty"`
	Given  string   `json:"given,omitempty"`
	// Literal is a name kept whole (an organisation, a consortium).
	Literal string `json:"literal,omitempty"`
	// NonDroppingParticle ("van", "de") and Suffix ("Jr.") as CSL
	// defines them; read so they survive, rarely written by Hearth.
	NonDroppingParticle string `json:"non-dropping-particle,omitempty"`
	DroppingParticle    string `json:"dropping-particle,omitempty"`
	Suffix              string `json:"suffix,omitempty"`
}

// String is the name as a person reads it: "Given Family" or the literal.
func (n Name) String() string {
	if n.Literal != "" {
		return n.Literal
	}
	return strings.TrimSpace(strings.Join(nonEmpty(n.Given, n.DroppingParticle, n.NonDroppingParticle, n.Family, n.Suffix), " "))
}

// Short is the name as a list shows it: "Family G" (Vancouver's way), or
// the literal.
func (n Name) Short() string {
	if n.Literal != "" || n.Family == "" {
		return n.String()
	}
	initials := ""
	for _, part := range strings.FieldsFunc(n.Given, func(r rune) bool { return r == ' ' || r == '-' || r == '.' }) {
		r := []rune(part)
		initials += strings.ToUpper(string(r[0]))
	}
	return strings.TrimSpace(strings.Join(nonEmpty(n.NonDroppingParticle, n.Family, initials), " "))
}

// Date is a CSL date: date-parts ([[year, month, day]], a second entry
// for a range), or a raw or literal text when the parts are unknown.
type Date struct {
	_         struct{} `json:"-" additionalProperties:"true"`
	DateParts [][]any  `json:"date-parts,omitempty"`
	Raw       string   `json:"raw,omitempty"`
	Literal   string   `json:"literal,omitempty"`
	Season    any      `json:"season,omitempty"`
	Circa     any      `json:"circa,omitempty"`
}

// NewDate is a date from its parts; zero month or day are left out.
func NewDate(year, month, day int) *Date {
	if year == 0 {
		return nil
	}
	parts := []any{year}
	if month > 0 {
		parts = append(parts, month)
		if day > 0 {
			parts = append(parts, day)
		}
	}
	return &Date{DateParts: [][]any{parts}}
}

// Year is the date's (first) year, or 0. CSL-JSON in the wild writes the
// parts as numbers or as strings ("2019"); both are read.
func (d *Date) Year() int {
	if d == nil {
		return 0
	}
	if len(d.DateParts) > 0 && len(d.DateParts[0]) > 0 {
		return toInt(d.DateParts[0][0])
	}
	for _, s := range []string{d.Raw, d.Literal} {
		for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r < '0' || r > '9' }) {
			if len(f) == 4 {
				y, _ := strconv.Atoi(f)
				return y
			}
		}
	}
	return 0
}

func toInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	}
	return 0
}

// Item is one reference in CSL-JSON. Fields Hearth reads are typed; every
// other variable is kept in Extra and written back unchanged.
type Item struct {
	// Every CSL variable is accepted (the API's schema allows more than
	// the typed fields); the others go to Extra.
	_    struct{} `json:"-" additionalProperties:"true"`
	ID   string   `json:"id,omitempty"`
	Type string   `json:"type"`

	Title               string `json:"title,omitempty"`
	TitleShort          string `json:"title-short,omitempty"`
	ContainerTitle      string `json:"container-title,omitempty"`
	ContainerTitleShort string `json:"container-title-short,omitempty"`
	CollectionTitle     string `json:"collection-title,omitempty"`

	Author []Name `json:"author,omitempty"`
	Editor []Name `json:"editor,omitempty"`

	Issued   *Date `json:"issued,omitempty"`
	Accessed *Date `json:"accessed,omitempty"`

	Volume         string `json:"volume,omitempty"`
	Issue          string `json:"issue,omitempty"`
	Page           string `json:"page,omitempty"`
	Number         string `json:"number,omitempty"`
	Edition        string `json:"edition,omitempty"`
	Publisher      string `json:"publisher,omitempty"`
	PublisherPlace string `json:"publisher-place,omitempty"`
	Genre          string `json:"genre,omitempty"`
	Language       string `json:"language,omitempty"`
	Abstract       string `json:"abstract,omitempty"`
	Note           string `json:"note,omitempty"`
	URL            string `json:"URL,omitempty"`

	DOI   string `json:"DOI,omitempty"`
	PMID  string `json:"PMID,omitempty"`
	PMCID string `json:"PMCID,omitempty"`
	ISSN  string `json:"ISSN,omitempty"`
	ISBN  string `json:"ISBN,omitempty"`

	// Extra holds every other CSL variable as it was read.
	Extra map[string]json.RawMessage `json:"-"`
}

// typedKeys are the JSON names of Item's typed fields, which Extra never
// holds.
var typedKeys = map[string]bool{
	"id": true, "type": true, "title": true, "title-short": true, "container-title": true, "container-title-short": true,
	"collection-title": true, "author": true, "editor": true, "issued": true, "accessed": true, "volume": true, "issue": true,
	"page": true, "number": true, "edition": true, "publisher": true, "publisher-place": true, "genre": true, "language": true,
	"abstract": true, "note": true, "URL": true, "DOI": true, "PMID": true, "PMCID": true, "ISSN": true, "ISBN": true,
}

// item is Item without its methods, for the default encoding.
type item Item

// UnmarshalJSON reads the typed fields and keeps the rest in Extra. Some
// writers put numbers where CSL has strings (volume 12, page 3); those
// are read as their text.
func (it *Item) UnmarshalJSON(b []byte) error {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return err
	}
	for k, v := range all {
		if typedKeys[k] && len(v) > 0 && v[0] >= '0' && v[0] <= '9' || typedKeys[k] && len(v) > 0 && v[0] == '-' {
			// A number where a string belongs: quote it.
			all[k] = json.RawMessage(strconv.Quote(string(v)))
		}
	}
	fixed, err := json.Marshal(all)
	if err != nil {
		return err
	}
	var plain item
	if err := json.Unmarshal(fixed, &plain); err != nil {
		return err
	}
	*it = Item(plain)
	for k, v := range all {
		if !typedKeys[k] {
			if it.Extra == nil {
				it.Extra = map[string]json.RawMessage{}
			}
			it.Extra[k] = v
		}
	}
	return nil
}

// MarshalJSON writes the typed fields and Extra together.
func (it Item) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(item(it))
	if err != nil || len(it.Extra) == 0 {
		return b, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, err
	}
	for k, v := range it.Extra {
		if !typedKeys[k] {
			all[k] = v
		}
	}
	return json.Marshal(all)
}

// Year is the year of publication, or 0.
func (it *Item) Year() int { return it.Issued.Year() }

// AuthorsShort is the authors as a list shows them ("Smith J, Lee K, et
// al."), at most max names.
func (it *Item) AuthorsShort(max int) string {
	names := it.Author
	if len(names) == 0 {
		names = it.Editor
	}
	var parts []string
	for i, n := range names {
		if i == max {
			parts = append(parts, "et al.")
			break
		}
		parts = append(parts, n.Short())
	}
	return strings.Join(parts, ", ")
}

func nonEmpty(s ...string) []string {
	out := s[:0:0]
	for _, x := range s {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}
