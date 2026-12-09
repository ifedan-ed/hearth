package index

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"hearth/internal/fault"
)

// Searching inside one document: the reader's search in the PDF it has
// open. Search ranks documents against each other and shows a few
// passages of each; this lists every part of one document that holds all
// the words (or the quoted phrase), in the document's order, which is
// what a search inside a book shows. It reads only that document's parts
// (the parts' key starts with its text's hash), so it costs the same
// however large the index is, and the browser never has to fetch the
// whole text to search it.

// Inside is what a search inside a document found, and whether the
// document's text is there to search: "ready", or why not ("waiting":
// not read yet; "skipped" or "failed", with the reason; "none": not in
// the index, as when searching is switched off).
type Inside struct {
	State    string    `json:"state" enum:"ready,waiting,skipped,failed,none"`
	Reason   string    `json:"reason,omitempty"`
	Passages []Passage `json:"passages"`
	// More: there were more than the limit.
	More bool `json:"more"`
}

// errNotShown: the person may not read the document (as not found).
var errNotShown = fault.New(404, "not_found", "Not found")

// Within searches one document (kind and ref, as its source names it) for
// text, as the person: the source checks they may read it before
// anything is shown. At most limit passages (1 to 500).
func (s *Service) Within(ctx context.Context, v Viewer, kind, ref, text string, limit int) (Inside, error) {
	if text == "" {
		return Inside{}, ErrEmptyQuery
	}
	limit = min(max(limit, 1), 500)
	d, state, err := s.shownDoc(ctx, v, kind, ref)
	if err != nil || state != "" {
		return Inside{State: state, Reason: d.Reason, Passages: []Passage{}}, err
	}
	// All the words (websearch: "a phrase" in quotes, -word to leave out),
	// part by part in order; the passage around the first match in each.
	rows, err := s.Pool.Query(ctx, `
		WITH q AS (SELECT websearch_to_tsquery('english', $1) AS tq)
		SELECT p.n, p.heading, `+unhyphened+`,
		       ts_headline('english', `+unhyphened+`, q.tq, 'StartSel=`+markOpen+`, StopSel=`+markClose+`, MaxWords=30, MinWords=12, MaxFragments=1')
		FROM q, index_parts p
		WHERE p.hash = $2 AND p.tsv @@ q.tq
		ORDER BY p.n
		LIMIT $3`, text, d.Hash, limit+1)
	if err != nil {
		return Inside{}, err
	}
	defer rows.Close()
	out := Inside{State: "ready", Passages: []Passage{}}
	for rows.Next() {
		var (
			n                   int32
			heading, part, body string
		)
		if err := rows.Scan(&n, &heading, &part, &body); err != nil {
			return Inside{}, err
		}
		if len(out.Passages) == limit {
			out.More = true
			break
		}
		plain, marks := unmark(body)
		out.Passages = append(out.Passages, Passage{N: int(n), Heading: heading, Page: pageWithin(part, heading, plain, marks), Text: plain, Marks: marks})
	}
	return out, rows.Err()
}

// pageWithin is the page of a passage's first match: a part may hold
// several short pages (it is headed by the first), and the passage shown
// need not reach back to the page's line, so the passage is found in the
// part's text and the last page line before its match gives the page.
func pageWithin(part, heading, passage string, marks [][2]int) int {
	page := pageOf(heading)
	if len(marks) == 0 {
		return page
	}
	// The passage's words up to its first match, as they stand in the
	// part (ts_headline keeps the part's own words and spacing).
	units := utf16.Encode([]rune(passage))
	before := string(utf16.Decode(units[:min(marks[0][0], len(units))]))
	hit := string(utf16.Decode(units[marks[0][0]:min(marks[0][1], len(units))]))
	at := -1
	if i := strings.Index(part, before+hit); i >= 0 && before+hit != "" {
		at = i + len(before)
	} else if i := strings.Index(part, hit); i >= 0 && hit != "" {
		at = i
	}
	if at < 0 {
		return page
	}
	for _, m := range pageLine.FindAllStringSubmatchIndex(part[:at], -1) {
		if v, err := strconv.Atoi(part[m[2]:m[3]]); err == nil {
			page = v
		}
	}
	return page
}

// pageLine is how the text of a paged document starts each page
// (internal/extract).
var pageLine = regexp.MustCompile(`--- Page (\d+) ---`)

// Section is one heading of a document, at the part it starts.
type Section struct {
	N       int    `json:"n"`
	Heading string `json:"heading"`
}

// Sections lists a document's headings in its order, as the person (the
// source checks they may read it first): what Talk's smart picker offers
// to link to. One statement over the document's own parts.
func (s *Service) Sections(ctx context.Context, v Viewer, kind, ref string, limit int) (Inside, []Section, error) {
	limit = min(max(limit, 1), 500)
	d, state, err := s.shownDoc(ctx, v, kind, ref)
	if err != nil || state != "" {
		return Inside{State: state, Reason: d.Reason, Passages: []Passage{}}, []Section{}, err
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT min(p.n), p.heading FROM index_parts p
		WHERE p.hash = $1 AND p.heading <> ''
		GROUP BY p.heading ORDER BY min(p.n) LIMIT $2`, d.Hash, limit)
	if err != nil {
		return Inside{}, nil, err
	}
	defer rows.Close()
	out := []Section{}
	for rows.Next() {
		var n int32
		var h string
		if err := rows.Scan(&n, &h); err != nil {
			return Inside{}, nil, err
		}
		out = append(out, Section{N: int(n), Heading: h})
	}
	return Inside{State: "ready", Passages: []Passage{}}, out, rows.Err()
}
