package index

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"hearth/internal/fault"
	"hearth/internal/vectors"
)

// Searching: both finders at once, fused, checked, then the text read.
//
//  1. Filter: the person's areas now, from every source (filter.go).
//  2. Rank, inside the filter: parts by their words (Postgres full text),
//     documents by their titles, and parts by meaning (the query embedded,
//     the nearest points in Qdrant). Each list is turned into an order of
//     documents (a document's best part), and the orders are fused by
//     reciprocal rank (k = 60), the words and titles as one side and the
//     meaning as the other: a document found by both rises, one found well
//     by one side stays in.
//     Then the person's own signals lift what they work with (rank.go).
//  3. Check: the best documents go to their source, which keeps only what
//     the person may see now through the module's own read path.
//  4. Read: only for the documents kept, their best passages, with the
//     query's words marked. Counts are counted after the check, and no
//     score leaves this package, so nothing reveals what lies outside the
//     person's reach.

// Query is one search.
type Query struct {
	Text string
	// Kinds narrows to kinds of document ("file", "note", "mail",
	// "event", "task", "contact", "page", "row"); empty: all.
	Kinds []string
	// Mimes narrows to documents of these types ("application/pdf"):
	// Library's search reads books and PDFs only; empty: all.
	Mimes []string
	// NotMimes leaves documents of these types out (a word search of
	// mail's attachments without the messages); word finders only.
	NotMimes []string
	// After and Before narrow by the document's date (zero: no bound).
	After, Before time.Time
	// Folder narrows to one of the person's folders ("/Projects").
	Folder string
	// Person narrows to documents a person owns, wrote, sent, received
	// or attends (a user name or an address, as the source wrote it).
	Person string
	// Scopes narrows to these scopes among the person's areas (the Mail
	// screen's chosen mailboxes, "mail:7"); empty: every area.
	Scopes []string
	// Without leaves out the person's areas whose scope begins with one
	// of these ("table:": their own tables, which the Copilot keeps out
	// of with Files off): taken out before any finder runs, so a page
	// comes back as full as any other.
	Without []string
	// Limit is the most documents returned (1 to 50; 0 is 10).
	Limit int
	// Match chooses the finders: MatchBoth (the default), MatchWords or
	// MatchMeaning.
	Match string
	// Offset is the place in the fused order the page starts at (a
	// Result's End from the page before; 0: the first page).
	Offset int
	// Paged: the search is paged through (the search's group view), so
	// each finder ranks pagedDepth parts, not legDepth, and every page of
	// it ranks the same lists: the order a page's Offset points into is
	// the order of the pages before it. The header's few hits leave it
	// off and cost what they did.
	Paged bool
}

// Finders a query may choose.
const (
	MatchBoth    = "both"
	MatchWords   = "words"
	MatchMeaning = "meaning"
)

// What a Result's Contents says.
const (
	ContentsOn       = "on"
	ContentsOff      = "off"
	ContentsIndexing = "indexing"
)

// Result is what a search found.
type Result struct {
	Hits []Hit `json:"hits"`
	// Meaning says how the meaning finder went: "on", "off" (no model
	// chosen, or the query chose words), or "unavailable" (the model or
	// the vector store did not answer; the words alone were used).
	Meaning string `json:"meaning" enum:"on,off,unavailable"`
	// Contents says what the index could be asked: "on"; "off" (the
	// admins switched the index off: nothing in contents is found, and
	// only the modules' own searches, a file's name among them, answer);
	// or "indexing" (a backlog of documents is still being read: what is
	// ready is found, the rest not yet). The search page says so.
	Contents string `json:"contents" enum:"on,off,indexing"`
	// More: a hit the person may see follows this page; End is the place
	// in the fused order the next page starts at (its Query.Offset).
	More bool `json:"-"`
	End  int  `json:"-"`
}

// Hit is one document found.
type Hit struct {
	Doc  int64  `json:"doc"`
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
	// Cite is Shown.Cite, for the Copilot's numbered sources only.
	Cite  string    `json:"-"`
	Title string    `json:"title"`
	Path  string    `json:"path"`
	Link  string    `json:"link"`
	Owner string    `json:"owner,omitempty"`
	Date  time.Time `json:"date"`
	Size  int64     `json:"size"`
	Mime  string    `json:"mime"`
	// Shared: shared with the person and not in their own files (Shown.Shared).
	Shared bool `json:"shared,omitempty"`
	// Words is the document's length in words, about.
	Words    int       `json:"words"`
	Passages []Passage `json:"passages"`
}

// Passage is a piece of a document where the match is.
type Passage struct {
	// N is the part's number (S2d's read takes it to start there).
	N       int    `json:"n"`
	Heading string `json:"heading,omitempty"`
	// Page is the PDF page the passage is on (0: not paged).
	Page int `json:"page,omitempty"`
	// Chapter is the EPUB chapter it is in, 1-based (0: not a book), and
	// Title that chapter's title, when its text opens with one.
	Chapter int    `json:"chapter,omitempty"`
	Title   string `json:"title,omitempty"`
	// Link opens the document at the passage, where its reader can (a
	// book: reader.PlaceLink, set by the search's route).
	Link string `json:"link,omitempty"`
	Text string `json:"text"`
	// Marks are the matched words in Text, as [start, end) offsets in
	// UTF-16 code units (as JavaScript counts a string).
	Marks [][2]int `json:"marks"`
}

// rrfK is the reciprocal-rank constant: the usual 60, which keeps a
// document ranked first by one finder from drowning one ranked well by
// both.
const rrfK = 60

// legDepth is how many parts each finder ranks before fusion.
const legDepth = 120

// pagedDepth is legDepth for a search paged through (Query.Paged): a
// few hundred documents deep, which is as far as a ranked order is worth
// reading; the order is the same for every page, since each page ranks
// the same lists again. The fused order is cut, never the person's view
// of it: what is past it is past the last page.
const pagedDepth = 400

// checkRounds bounds how many chunks of candidates one page of a paged
// search checks with their sources when the checks drop many (each chunk
// three times the page): the page then ends early, with More and End
// where it stopped.
const checkRounds = 3

// ErrEmptyQuery: nothing to search for.
var ErrEmptyQuery = fault.New(400, "empty_query", "Type something to search for")

// Search runs a query as the person.
func (s *Service) Search(ctx context.Context, v Viewer, q Query) (Result, error) {
	res := Result{Hits: []Hit{}, Meaning: "off", Contents: ContentsOn}
	q.Text = strings.TrimSpace(q.Text)
	if q.Text == "" {
		return res, ErrEmptyQuery
	}
	if q.Limit <= 0 {
		q.Limit = 10
	}
	q.Limit = min(q.Limit, 50)
	if q.Match == "" {
		q.Match = MatchBoth
	}
	if !s.Enabled(ctx) {
		res.Contents = ContentsOff
		return res, nil
	}
	if s.behind(ctx) {
		res.Contents = ContentsIndexing
	}
	if !s.leaveOutOff(ctx, &q) {
		return res, nil
	}
	areas, err := s.areas(ctx, v, q)
	if err != nil {
		return res, err
	}
	f := newFilter(areas, q)
	if f.empty() {
		return res, nil
	}

	// The legs run side by side: the meaning leg's time is mostly the
	// embedding call, the word leg's Postgres.
	type leg struct {
		parts []rankedPart
		err   error
	}
	words, titles, meaning := make(chan leg, 1), make(chan leg, 1), make(chan leg, 1)
	if q.Match != MatchMeaning {
		go func() { p, err := s.wordParts(ctx, f, q.Text); words <- leg{p, err} }()
		go func() { p, err := s.titleDocs(ctx, f, q.Text); titles <- leg{p, err} }()
	} else {
		words <- leg{}
		titles <- leg{}
	}
	if q.Match != MatchWords {
		go func() { p, err := s.meaningParts(ctx, f, q.Text); meaning <- leg{p, err} }()
	} else {
		meaning <- leg{}
	}
	w, t, m := <-words, <-titles, <-meaning
	if w.err != nil {
		return res, w.err
	}
	if t.err != nil {
		return res, t.err
	}
	switch {
	case errors.Is(m.err, errMeaningOff):
		res.Meaning = "off"
	case m.err != nil:
		res.Meaning = "unavailable"
		s.Log.WarnContext(ctx, "index: search by meaning unavailable; words only", "err", m.err)
	case q.Match != MatchWords:
		res.Meaning = "on"
	}
	if q.Match == MatchMeaning && m.err != nil {
		return res, nil
	}

	order := fuse(w.parts, t.parts, m.parts)
	// What the person works with rises among near-equals (rank.go).
	order = s.personal(ctx, v.ID, order)
	// From the page's place, check a few more than asked (some may be
	// dropped), until the page is full and one more hit says another page
	// follows. A chunk at a time, and one chunk only unless paged: the
	// header's few hits check what they always did.
	pos := min(q.Offset, len(order))
	shown := map[int64]Shown{}
	var kept []fused
	res.End = len(order)
	rounds := 1
	if q.Paged {
		rounds = checkRounds
	}
check:
	for round := 0; round < rounds && pos < len(order); round++ {
		cands := order[pos:min(len(order), pos+q.Limit*3)]
		got, err := s.check(ctx, v, cands)
		if err != nil {
			return res, err
		}
		for i, c := range cands {
			if _, ok := got[c.doc]; !ok {
				continue
			}
			if len(kept) == q.Limit {
				res.More, res.End = true, pos+i
				break check
			}
			kept = append(kept, c)
			shown[c.doc] = got[c.doc]
		}
		pos += len(cands)
		res.End = pos
	}
	if !res.More && pos < len(order) {
		// Chunks ran out with candidates left: a next page goes on there.
		res.More = true
	}
	if len(kept) == 0 {
		return res, nil
	}
	passages, err := s.passages(ctx, kept, q.Text)
	if err != nil {
		return res, err
	}
	for _, c := range kept {
		sh := shown[c.doc]
		ps := passages[c.doc]
		cite := sh.Cite
		if cite == "" {
			cite = c.ref
		}
		res.Hits = append(res.Hits, Hit{Doc: c.doc, Kind: c.kind, Ref: c.ref, Cite: cite, Title: sh.Title, Path: sh.Path, Link: sh.Link,
			Owner: sh.Owner, Date: sh.Date, Size: sh.Size, Mime: sh.Mime, Shared: sh.Shared, Words: ps.words, Passages: ps.list})
	}
	return res, nil
}

// areas are the person's readable areas across the sources, or the one
// folder the query names.
func (s *Service) areas(ctx context.Context, v Viewer, q Query) ([]Area, error) {
	var out []Area
	for _, src := range s.sources {
		if !wantsAny(src.Kinds(), q.Kinds) {
			continue
		}
		if q.Folder != "" {
			a, err := src.Within(ctx, v, q.Folder)
			if err != nil {
				return nil, err
			}
			out = append(out, a)
			continue
		}
		as, err := src.Areas(ctx, v)
		if err != nil {
			return nil, err
		}
		for _, a := range as {
			// Only narrowing: a scope named that is not among the
			// person's areas matches nothing.
			if (len(q.Scopes) == 0 || slices.Contains(q.Scopes, a.Scope)) && !leftOut(a.Scope, q.Without) {
				out = append(out, a)
			}
		}
	}
	return out, nil
}

// SetOff gives the index what to leave out of every search: the documents
// of apps switched off on this server, by kind and by the beginning of
// their scope (internal/appswitch). They stay indexed, so an app that is
// switched on again is found at once. Set at start.
func (s *Service) SetOff(off func(ctx context.Context) (kinds, scopes []string)) { s.off = off }

// leaveOutOff narrows a query to the apps that are on; false when nothing
// it asks for is.
func (s *Service) leaveOutOff(ctx context.Context, q *Query) bool {
	if s.off == nil {
		return true
	}
	kinds, scopes := s.off(ctx)
	if len(scopes) > 0 {
		q.Without = append(slices.Clone(q.Without), scopes...)
	}
	if len(kinds) == 0 {
		return true
	}
	if len(q.Kinds) == 0 {
		q.Kinds = s.Kinds()
	}
	q.Kinds = slices.DeleteFunc(slices.Clone(q.Kinds), func(k string) bool { return slices.Contains(kinds, k) })
	return len(q.Kinds) > 0
}

// leftOut says whether a scope begins with one of the prefixes left out.
func leftOut(scope string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(scope, p) {
			return true
		}
	}
	return false
}

func wantsAny(have, want []string) bool {
	if len(want) == 0 {
		return true
	}
	for _, h := range have {
		for _, w := range want {
			if h == w {
				return true
			}
		}
	}
	return false
}

// check asks each document's source which of the candidates the person
// may see.
func (s *Service) check(ctx context.Context, v Viewer, cands []fused) (map[int64]Shown, error) {
	bySource := map[Source][]Candidate{}
	for _, c := range cands {
		if src := s.byKind[c.kind]; src != nil {
			bySource[src] = append(bySource[src], Candidate{ID: c.doc, Kind: c.kind, Ref: c.ref})
		}
	}
	out := map[int64]Shown{}
	for src, list := range bySource {
		got, err := src.Check(ctx, v, list)
		if err != nil {
			return nil, err
		}
		for id, sh := range got {
			out[id] = sh
		}
	}
	return out, nil
}

// rankedPart is one finder's result: a document's part, best first. n is
// -1 for a title match; named: the title holds every word of the query.
type rankedPart struct {
	doc       int64
	kind, ref string
	n         int
	named     bool
}

// fused is a document in the fused order, with its best part in each
// finder (-1: not found by it).
type fused struct {
	doc        int64
	kind, ref  string
	score      float64
	wordN      int
	meaningN   int
	titleMatch bool
	// named: its title holds every word of the query (fuse).
	named bool
}

// namedBonus is what a document gains when its title holds every word
// of the query: one more first-place vote. A search by a thing's name
// ("Dock Road warehouse calibration summary Q3 2026") then puts that
// thing above documents that share some of its words and lie near it in
// meaning; with mail in the index, short messages about the same place
// outranked the report itself by a hair, the two sides' ranks being
// near-ties (docs/performance.md, "One index: the evaluation"). A query
// no title holds whole (a question, a code inside a document) gains
// nothing, so nothing else moves.
const namedBonus = 1.0 / (rrfK + 1)

// fuse turns each finder's parts into an order of documents and fuses
// them by reciprocal rank, as two lists of equal weight: the words
// (parts by their words and documents by their titles, first fused
// between themselves) and the meaning. Three lists of equal weight gave
// the word side two votes to meaning's one, and on the evaluation
// corpus that pushed paraphrased questions' documents down (meaning
// alone found 0.81 of them at 10, the three-way fusion 0.62).
func fuse(words, titles, meaning []rankedPart) []fused {
	byDoc := map[int64]*fused{}
	get := func(p rankedPart) *fused {
		f := byDoc[p.doc]
		if f == nil {
			f = &fused{doc: p.doc, kind: p.kind, ref: p.ref, wordN: -1, meaningN: -1}
			byDoc[p.doc] = f
		}
		return f
	}
	// rrf gives each document of a list 1/(k + its rank), the list's
	// documents in order of their first appearance.
	rrf := func(list []rankedPart, score map[int64]float64, set func(f *fused, p rankedPart)) {
		rank := 0
		seen := map[int64]bool{}
		for _, p := range list {
			if seen[p.doc] {
				continue
			}
			seen[p.doc] = true
			rank++
			score[p.doc] += 1 / float64(rrfK+rank)
			set(get(p), p)
		}
	}
	lexical := map[int64]float64{}
	rrf(words, lexical, func(f *fused, p rankedPart) { f.wordN = p.n })
	rrf(titles, lexical, func(f *fused, p rankedPart) { f.titleMatch, f.named = true, p.named })
	byMeaning := map[int64]float64{}
	rrf(meaning, byMeaning, func(f *fused, p rankedPart) { f.meaningN = p.n })
	// The word side as one list, by its fused score.
	lex := make([]*fused, 0, len(lexical))
	for id := range lexical {
		lex = append(lex, byDoc[id])
	}
	sort.Slice(lex, func(i, j int) bool {
		if lexical[lex[i].doc] != lexical[lex[j].doc] {
			return lexical[lex[i].doc] > lexical[lex[j].doc]
		}
		return lex[i].doc < lex[j].doc
	})
	for i, f := range lex {
		f.score += 1 / float64(rrfK+i+1)
	}
	for id, sc := range byMeaning {
		// byMeaning holds 1/(k+rank) already.
		byDoc[id].score += sc
	}
	out := make([]fused, 0, len(byDoc))
	for _, f := range byDoc {
		if f.named {
			// The thing asked for by its name: a first place's worth more.
			f.score += namedBonus
		}
		out = append(out, *f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].doc < out[j].doc
	})
	return out
}

// wordQuery is the query's words for Postgres, any of them (the words
// as plainto_tsquery reads them, stemmed, stop words dropped, joined by
// "or"): the title finder's query and the passages' marks.
const wordQuery = `replace(plainto_tsquery('english', $1)::text, ' & ', ' | ')::tsquery`

// termsQuery is the word finder's query from wordTerms' lexemes ($1),
// any of them, as they are (already stemmed).
const termsQuery = `array_to_string(ARRAY(SELECT quote_literal(x) FROM unnest($1::text[]) x), ' | ')::tsquery`

// wordParts ranks parts by their words (terms.go): each word's parts
// found and their weights summed, reading only the narrow rows (hash and
// number); then, for the best few hundred alone, their words read to
// order equals by ts_rank.
//
// Only the person's own documents are read from the start (v: the
// documents the filter lets them see, gathered through the indexes of
// its three kinds of place, whole scopes, single files and shared
// folders, with the whole filter checked on them; then only those
// documents' parts). The filter's own WHERE, one OR across the three,
// fits no index and read every document row.
// The finder once matched the words across every person's parts and
// applied the filter afterwards, so each search cost what the whole
// server's matches cost: 38 ms at 50 people and 110 ms at 500 on the
// load test's 82,000 parts, most of the database's time
// (docs/performance.md, "Many people at once"). With v first, a person
// with up to fewParts parts has them read by their key, and one who can
// read more is answered through the words' index, v's parts kept. The
// statement chooses (few), not Postgres: it takes every word it has no
// statistics of for one in two hundred parts, and for a common word it
// read the word's whole list again for each document (2 s for a person
// with 200 documents; docs/performance.md, "A common word"). The answer
// is the same either way; ties are broken by document and part, so it is the same
// list every time too.
func (s *Service) wordParts(ctx context.Context, f filter, text string) ([]rankedPart, error) {
	terms, err := s.wordTerms(ctx, text)
	if err != nil || len(terms) == 0 {
		return nil, err
	}
	lexemes, weights := make([]string, len(terms)), make([]float64, len(terms))
	for i, t := range terms {
		lexemes[i], weights[i] = t.lexeme, t.weight
	}
	sql, args := wordSQL(f, lexemes, weights)
	rows, err := s.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []rankedPart
	for rows.Next() {
		var p rankedPart
		if err := rows.Scan(&p.doc, &p.kind, &p.ref, &p.n); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// fewParts is how many parts are read one by one rather than through the
// words' index: about where the two cost the same (a test sets it).
var fewParts = 4000

// wordSQL is the word finder's statement and its arguments: the query's
// lexemes and their weights, then the filter's.
func wordSQL(f filter, lexemes []string, weights []float64) (string, []any) {
	// $3 to $6 are the filter's places (filter.sql: whole scopes, single
	// files as "kind:ref", shared folders' scopes and their folders).
	cond, args := f.sql(3)
	return `
		WITH v AS MATERIALIZED (
			SELECT d.id, d.kind, d.ref, d.hash FROM index_docs d
			WHERE d.id IN (
				SELECT x.id FROM index_docs x WHERE x.scope = ANY($3::text[])
				UNION SELECT x.id FROM unnest($4::text[]) AS r
					JOIN index_docs x ON x.kind = split_part(r, ':', 1) AND x.ref = substr(r, strpos(r, ':') + 1)
				UNION SELECT x.id FROM unnest($5::text[], $6::bigint[]) AS a (s, dir)
					JOIN index_docs x ON x.scope = a.s AND x.dirs @> ARRAY[a.dir])
			AND d.state = 'ready' AND ` + cond + `),
		few AS MATERIALIZED (
			SELECT count(*) <= ` + itoa(fewParts) + ` AS yes
			FROM (SELECT FROM v JOIN index_parts p ON p.hash = v.hash LIMIT ` + itoa(fewParts+1) + `) x),
		m AS (
			SELECT x.hash, x.n, sum(t.w) AS sc
			FROM unnest($1::text[], $2::float8[]) AS t (l, w)
			JOIN LATERAL (
				SELECT y.hash, y.n FROM (SELECT DISTINCT v.hash FROM v) h
				CROSS JOIN LATERAL (SELECT p.hash, p.n FROM index_parts p
					WHERE p.hash = h.hash AND (p.tsv @@ quote_literal(t.l)::tsquery) IS TRUE OFFSET 0) y
				WHERE (SELECT yes FROM few)
				UNION ALL
				SELECT y.hash, y.n FROM (SELECT p.hash, p.n FROM index_parts p
					WHERE p.tsv @@ quote_literal(t.l)::tsquery OFFSET 0) y
				WHERE NOT (SELECT yes FROM few) AND y.hash IN (SELECT v.hash FROM v)) x ON true
			GROUP BY x.hash, x.n),
		c AS (
			SELECT v.id, v.kind, v.ref, m.hash, m.n, m.sc
			FROM m JOIN v ON v.hash = m.hash
			ORDER BY m.sc DESC, v.id, m.n LIMIT ` + itoa(5*f.legs()) + `),
		q AS (SELECT ` + termsQuery + ` AS tq)
		SELECT c.id, c.kind, c.ref, c.n FROM c JOIN index_parts p ON p.hash = c.hash AND p.n = c.n, q
		ORDER BY c.sc DESC, ts_rank(p.tsv, q.tq, 1) DESC, c.id, c.n
		LIMIT ` + itoa(f.legs()), append([]any{lexemes, weights}, args...)
}

// titleDocs ranks documents by their titles (file names): the name
// finder, so a search by a document's name needs no second tool.
func (s *Service) titleDocs(ctx context.Context, f filter, text string) ([]rankedPart, error) {
	cond, args := f.sql(2)
	rows, err := s.Pool.Query(ctx, `
		WITH q AS (SELECT `+wordQuery+` AS tq)
		SELECT d.id, d.kind, d.ref, d.title_tsv @@ plainto_tsquery('english', $1) AS named
		FROM q, index_docs d
		WHERE d.state IN ('ready', 'waiting') AND numnode(q.tq) > 0 AND d.title_tsv @@ q.tq AND `+cond+`
		ORDER BY ts_rank(d.title_tsv, q.tq, 1) DESC, d.doc_date DESC, d.id
		LIMIT `+itoa(f.legs()/3), append([]any{text}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []rankedPart
	for rows.Next() {
		p := rankedPart{n: -1}
		if err := rows.Scan(&p.doc, &p.kind, &p.ref, &p.named); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// errMeaningOff: no embedding model is chosen (or the server has no
// vector store); not a failure.
var errMeaningOff = errors.New("index: search by meaning is off")

// meaningTimeout bounds the meaning leg: an embedding model that is slow
// to answer must not hold the words' results back for long.
const meaningTimeout = 4 * time.Second

// meaningParts ranks parts by meaning: the query embedded, the nearest
// points inside the filter at least as similar as the model's cutoff
// (cutoff.go), each joined to its document row (which the filter is
// applied to again, so a point whose row moved or went is never a
// result).
//
// Qdrant is asked once per scope the person reads in, in one request
// (filter.searches): the collection has a graph per scope and none
// across them, so each search walks one scope's graph (or reads a small
// scope's points exactly). The lists are merged by score; the best
// legDepth parts across them are the leg's answer.
func (s *Service) meaningParts(ctx context.Context, f filter, text string) ([]rankedPart, error) {
	parts, _, err := s.meaningOf(ctx, f, text, nil)
	return parts, err
}

// meaningOf is the meaning leg's work: the nearest parts inside the
// filter to the query's text (embedded here) or, when vector is given,
// to that vector (Similar), with each part's similarity beside it. The
// similarities stay inside this package except through Meaning and
// Similar, which give a person the scores of their own documents only.
func (s *Service) meaningOf(ctx context.Context, f filter, text string, vector []float32) ([]rankedPart, []float64, error) {
	emb, vec, err := s.meaning(ctx)
	if err != nil {
		return nil, nil, err
	}
	if vec == nil {
		return nil, nil, errMeaningOff
	}
	set, err := s.settings(ctx)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, meaningTimeout)
	defer cancel()
	if vector == nil {
		vecs, err := emb.Embed(ctx, []string{text})
		if err != nil {
			return nil, nil, err
		}
		vector = vecs[0]
	}
	lists, err := vec.QueryBatch(ctx, vector, f.searches(f.legs(), roundScore(set.EmbedMinScore)), []string{"doc", "n"})
	if err != nil {
		return nil, nil, err
	}
	hits := mergeHits(lists, f.legs())
	if len(hits) == 0 {
		return nil, nil, nil
	}
	ids := make([]int64, 0, len(hits))
	for _, h := range hits {
		if d, ok := h.Payload["doc"].(float64); ok {
			ids = append(ids, int64(d))
		}
	}
	cond, args := f.sql(3)
	rows, err := s.Pool.Query(ctx, `SELECT d.id, d.kind, d.ref FROM index_docs d
		WHERE d.id = ANY($1::bigint[]) AND d.state = 'ready' AND d.vec_model = $2 AND `+cond,
		append([]any{ids, emb.Model()}, args...)...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	type info struct{ kind, ref string }
	ok := map[int64]info{}
	for rows.Next() {
		var id int64
		var in info
		if err := rows.Scan(&id, &in.kind, &in.ref); err != nil {
			return nil, nil, err
		}
		ok[id] = in
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var out []rankedPart
	var scores []float64
	for _, h := range hits {
		d, _ := h.Payload["doc"].(float64)
		n, _ := h.Payload["n"].(float64)
		if in, found := ok[int64(d)]; found {
			out = append(out, rankedPart{doc: int64(d), kind: in.kind, ref: in.ref, n: int(n)})
			scores = append(scores, h.Score)
		}
	}
	return out, scores, nil
}

// mergeHits merges the per-scope lists into one, best first, each point
// once (a single shared file can also lie in a shared folder's scope),
// at most limit.
func mergeHits(lists [][]vectors.Hit, limit int) []vectors.Hit {
	seen := map[string]bool{}
	var out []vectors.Hit
	for _, l := range lists {
		for _, h := range l {
			if id := string(h.ID); !seen[id] {
				seen[id] = true
				out = append(out, h)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out[:min(len(out), limit)]
}

// docPassages are one document's passages and length.
type docPassages struct {
	list  []Passage
	words int
}

// Sentinels ts_headline puts around a matched word. markOpen is also
// PDFium's mark for a hyphen it took off at a line's end, which texts
// read before extract's tidy took it out still hold ("for\x02tified"):
// the passages are made from unhyphened, the part's body without it, so
// a stored one is never taken for a match's start.
const (
	markOpen  = "\x02"
	markClose = "\x03"
	// unhyphened is a part's body (p.body) with PDFium's \x02 taken out.
	unhyphened = `replace(p.body, chr(2), '')`
)

// passages reads the best passages of the documents kept: the word
// finder's best part and the meaning finder's (one when they are the
// same; the first part for a document found by its title alone), with
// the query's words marked.
func (s *Service) passages(ctx context.Context, kept []fused, text string) (map[int64]docPassages, error) {
	var ids []int64
	var ns []int32
	for _, c := range kept {
		parts := []int{}
		for _, n := range []int{c.wordN, c.meaningN} {
			if n >= 0 && (len(parts) == 0 || parts[0] != n) {
				parts = append(parts, n)
			}
		}
		if len(parts) == 0 {
			parts = []int{0}
		}
		for _, n := range parts {
			ids, ns = append(ids, c.doc), append(ns, int32(n))
		}
	}
	rows, err := s.Pool.Query(ctx, `
		WITH q AS (SELECT `+wordQuery+` AS tq)
		SELECT x.id, x.n, p.heading,
		       ts_headline('english', `+unhyphened+`, q.tq, 'StartSel=`+markOpen+`, StopSel=`+markClose+`, MaxWords=45, MinWords=20, MaxFragments=2, FragmentDelimiter=" … "'),
		       t.chars, d.mime,
		       -- A book's chapter opens with its title: the first part under
		       -- the heading, read by the parts' key. Books only.
		       coalesce((SELECT left(c.body, 400) FROM index_parts c
		           WHERE d.mime = '`+epubMime+`' AND c.hash = d.hash AND c.n <= x.n AND c.heading = p.heading
		           ORDER BY c.n LIMIT 1), '')
		FROM q, unnest($2::bigint[], $3::int[]) WITH ORDINALITY AS x (id, n, o)
		JOIN index_docs d ON d.id = x.id
		JOIN index_parts p ON p.hash = d.hash AND p.n = x.n
		JOIN index_texts t ON t.hash = d.hash
		ORDER BY x.o`, text, ids, ns)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]docPassages{}
	for rows.Next() {
		var (
			id            int64
			n             int32
			heading, body string
			chars         int32
			mime, opening string
		)
		if err := rows.Scan(&id, &n, &heading, &body, &chars, &mime, &opening); err != nil {
			return nil, err
		}
		dp := out[id]
		plain, marks := unmark(body)
		p := Passage{N: int(n), Heading: heading, Page: pageOf(heading), Text: plain, Marks: marks}
		if mime == epubMime {
			p.inBook(opening)
		}
		dp.list = append(dp.list, p)
		dp.words = int(chars) / 6
		out[id] = dp
	}
	return out, rows.Err()
}

// unmark takes ts_headline's sentinels out of a passage (trimmed of
// surrounding space) and gives where they were, in UTF-16 code units, as
// the web app's strings count them.
func unmark(s string) (string, [][2]int) {
	s = strings.TrimSpace(s)
	var b strings.Builder
	marks := [][2]int{}
	start, units := -1, 0
	for _, r := range s {
		switch string(r) {
		case markOpen:
			start = units
		case markClose:
			if start >= 0 {
				marks = append(marks, [2]int{start, units})
				start = -1
			}
		default:
			b.WriteRune(r)
			units += utf16.RuneLen(r)
		}
	}
	return b.String(), marks
}

// pageOf is the page number in a "Page 3" heading (the reader heads each
// PDF page so), or 0.
func pageOf(heading string) int {
	rest, ok := strings.CutPrefix(heading, "Page ")
	if !ok {
		return 0
	}
	n := 0
	for _, c := range rest {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}
