package index

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/vectors"
)

// Working inside one long document (the Copilot's book tools,
// internal/copilot/tools/books): finding passages by meaning in it alone,
// and reading a range of its pages from the text the index already holds.
// Search ranks documents against each other, so a 1,000-page book's best
// parts can lose to a short note; these look only at the one document,
// and read only its rows (its parts' key starts with its text's hash), so
// they cost the same however large the index is. Like Within, they show
// nothing before the document's source has checked the person may read
// it.

// shownDoc is a document's row once its source has said the person may
// read it. state is "" when its text is ready to read; otherwise why not
// ("waiting", "skipped", "failed" with the row's reason, or "none": not
// in the index). Someone who may not read it gets errNotShown.
func (s *Service) shownDoc(ctx context.Context, v Viewer, kind, ref string) (store.IndexDocRow, string, error) {
	src := s.byKind[kind]
	if src == nil {
		return store.IndexDocRow{}, "", errNotShown
	}
	d, err := s.q.IndexDoc(ctx, store.IndexDocParams{Kind: kind, Ref: ref})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.IndexDocRow{}, "none", nil
	}
	if err != nil {
		return store.IndexDocRow{}, "", err
	}
	shown, err := src.Check(ctx, v, []Candidate{{ID: d.ID, Kind: kind, Ref: ref}})
	if err != nil {
		return store.IndexDocRow{}, "", err
	}
	if _, ok := shown[d.ID]; !ok {
		return store.IndexDocRow{}, "", errNotShown
	}
	if d.State != "ready" || d.Hash == nil {
		return d, d.State, nil
	}
	return d, "", nil
}

// Nearby is what a search by meaning inside one document found: the
// passages most like the question, best first, and how the search went
// ("on"; "off": no embedding model or the document has no vectors of
// it; "unavailable": the model or the vector store did not answer;
// or the document's state, as Inside's, when its text is not ready).
type Nearby struct {
	PageLimit int       `json:"pageLimit"`
	State     string    `json:"state"`
	Passages  []Passage `json:"passages"`
}

// Nearest finds the parts of one document closest in meaning to text, as
// the person: at most limit (1 to 50). Only the parts that have vectors
// are searched (a paged document's first Settings.EmbedPages pages);
// the rest of a book is found by its words (Within). The search reads
// every point of the document exactly (its scope's tenant, its doc id),
// so its few hundred points are compared whole rather than walked.
func (s *Service) Nearest(ctx context.Context, v Viewer, kind, ref, text string, limit int) (Nearby, error) {
	if strings.TrimSpace(text) == "" {
		return Nearby{}, ErrEmptyQuery
	}
	limit = min(max(limit, 1), 50)
	d, state, err := s.shownDoc(ctx, v, kind, ref)
	if err != nil || state != "" {
		return Nearby{State: state, Passages: []Passage{}}, err
	}
	emb, vec, err := s.meaning(ctx)
	if err != nil || vec == nil {
		return Nearby{State: "off", Passages: []Passage{}}, nil
	}
	if d.VecModel != emb.Model() {
		return Nearby{State: "off", Passages: []Passage{}}, nil
	}
	set, err := s.settings(ctx)
	if err != nil {
		return Nearby{}, err
	}
	qctx, cancel := context.WithTimeout(ctx, meaningTimeout)
	defer cancel()
	vecs, err := emb.Embed(qctx, []string{text})
	if err != nil {
		return Nearby{State: "unavailable", Passages: []Passage{}}, nil
	}
	lists, err := vec.QueryBatch(qctx, vecs[0], []vectors.Search{{
		Filter: vectors.Filter{Must: []any{vectors.Match("scope", d.Scope), vectors.Match("doc", d.ID)}},
		Limit:  limit, MinScore: roundScore(set.EmbedMinScore), Exact: true,
	}}, []string{"n"})
	if err != nil {
		return Nearby{State: "unavailable", Passages: []Passage{}}, nil
	}
	var ns []int32
	for _, l := range lists {
		for _, h := range l {
			if n, ok := h.Payload["n"].(float64); ok {
				ns = append(ns, int32(n))
			}
		}
	}
	out := Nearby{State: "on", PageLimit: int(set.EmbedPages), Passages: []Passage{}}
	if len(ns) == 0 {
		return out, nil
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT p.n, p.heading, p.body
		FROM unnest($2::int[]) WITH ORDINALITY AS x (n, o)
		JOIN index_parts p ON p.hash = $1 AND p.n = x.n
		ORDER BY x.o`, d.Hash, ns)
	if err != nil {
		return Nearby{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			n             int32
			heading, body string
		)
		if err := rows.Scan(&n, &heading, &body); err != nil {
			return Nearby{}, err
		}
		out.Passages = append(out.Passages, Passage{N: int(n), Heading: heading, Page: firstPage(heading, body), Text: strings.TrimSpace(body), Marks: [][2]int{}})
	}
	return out, rows.Err()
}

// firstPage is the page a part starts on: its heading's ("Page 3"), else
// the first page line in its body, else 0.
func firstPage(heading, body string) int {
	if p := pageOf(heading); p > 0 {
		return p
	}
	if m := pageLine.FindStringSubmatch(body); m != nil {
		p, _ := strconv.Atoi(m[1])
		return p
	}
	return 0
}

// PageText is one page's text.
type PageText struct {
	Page int    `json:"page"`
	Text string `json:"text"`
}

// Paged is what reading pages of a document gave: the pages asked for
// that have text (a page with none is left out), in order, and Last, the
// highest page the index holds text of; or the document's state, as
// Inside's, when its text is not ready ("waiting", "none" and the rest).
type Paged struct {
	State string     `json:"state"`
	Pages []PageText `json:"pages"`
	Last  int        `json:"last"`
}

// Pages reads pages from to to (1-based, inclusive) of a paged document
// (a PDF) from the index's text of it, as the person. It reads the
// headings of the document's parts to find which parts hold those pages,
// then only those parts' text: a page range of a 3,000-page book reads a
// few rows, never the whole text.
func (s *Service) Pages(ctx context.Context, v Viewer, kind, ref string, from, to int) (Paged, error) {
	d, state, err := s.shownDoc(ctx, v, kind, ref)
	if err != nil || state != "" {
		return Paged{State: state, Pages: []PageText{}}, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT n, heading FROM index_parts WHERE hash = $1 ORDER BY n`, d.Hash)
	if err != nil {
		return Paged{}, err
	}
	type head struct {
		n    int32
		page int
	}
	var heads []head
	for rows.Next() {
		var h head
		var heading string
		if err := rows.Scan(&h.n, &heading); err != nil {
			rows.Close()
			return Paged{}, err
		}
		h.page = pageOf(heading)
		heads = append(heads, h)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Paged{}, err
	}
	out := Paged{State: "ready", Pages: []PageText{}}
	for _, h := range heads {
		out.Last = max(out.Last, h.page)
	}
	// The parts to read: from the part before the first one headed by
	// the first page asked for or a later page (a page's line can lie
	// inside the part before it, and a page longer than a part goes on in
	// parts headed by the same page that do not hold its line), or else
	// the last part that starts on or before it, to the last one that
	// starts on or before the last page asked for.
	first, last, before := -1, -1, -1
	for i, h := range heads {
		if first < 0 && h.page >= from {
			first = max(i-1, 0)
		}
		if h.page > 0 && h.page <= from || before < 0 && i == 0 {
			before = i
		}
		if h.page > 0 && h.page <= to || last < 0 && i == 0 {
			last = i
		}
	}
	if first < 0 {
		first = before
	}
	if first < 0 || from > to {
		return out, nil
	}
	// A part with no page heading of its own continues the page before
	// it: the range runs on to the next part that starts a later page.
	for last+1 < len(heads) && heads[last+1].page == 0 {
		last++
	}
	first = min(first, last)
	ns := make([]int32, 0, last-first+1)
	for _, h := range heads[first : last+1] {
		ns = append(ns, h.n)
	}
	bodies, err := s.Pool.Query(ctx, `SELECT body FROM index_parts WHERE hash = $1 AND n = ANY($2::int[]) ORDER BY n`, d.Hash, ns)
	if err != nil {
		return Paged{}, err
	}
	defer bodies.Close()
	var text strings.Builder
	for bodies.Next() {
		var b string
		if err := bodies.Scan(&b); err != nil {
			return Paged{}, err
		}
		text.WriteString(b)
	}
	if err := bodies.Err(); err != nil {
		return Paged{}, err
	}
	out.Pages = splitPages(text.String(), from, to)
	return out, nil
}

// splitPages cuts a run of a document's text at its page lines and keeps
// the pages from to to that have text.
func splitPages(text string, from, to int) []PageText {
	out := []PageText{}
	marks := pageLine.FindAllStringSubmatchIndex(text, -1)
	if len(marks) == 0 {
		// A one-page PDF's text has no page lines (internal/extract).
		if body := strings.TrimSpace(text); body != "" && from <= 1 && to >= 1 {
			out = append(out, PageText{Page: 1, Text: body})
		}
		return out
	}
	for i, m := range marks {
		p, _ := strconv.Atoi(text[m[2]:m[3]])
		if p < from || p > to {
			continue
		}
		end := len(text)
		if i+1 < len(marks) {
			end = marks[i+1][0]
		}
		if body := strings.TrimSpace(text[m[1]:end]); body != "" {
			out = append(out, PageText{Page: p, Text: body})
		}
	}
	// A document's own text can hold a line that reads like a page line:
	// each page is kept once, the first time.
	return slices.CompactFunc(out, func(a, b PageText) bool { return a.Page == b.Page })
}

// LastPage is the highest page of a paged document (a PDF) whose text the
// index holds, as the person; 0 when it holds none (not read yet, not
// paged). A book longer than the pages the index reads is found by its
// words only up to this page; the book tools read the rest from the file.
func (s *Service) LastPage(ctx context.Context, v Viewer, kind, ref string) (int, error) {
	d, state, err := s.shownDoc(ctx, v, kind, ref)
	if err != nil || state != "" {
		return 0, err
	}
	var last *int32
	err = s.Pool.QueryRow(ctx, `SELECT max(substring(heading FROM '^Page ([0-9]+)$')::int) FROM index_parts WHERE hash = $1`, d.Hash).Scan(&last)
	if err != nil || last == nil {
		return 0, err
	}
	return int(*last), nil
}
