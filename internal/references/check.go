package references

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/csl"
	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/ncbi"
	"hearth/internal/preprints"
)

// Checking records at their sources (Maintainer, 2026-12-15: verify every
// reference against its official record when it is added, to stop
// duplicates and swapped papers; decisions.md, "References: records
// checked at their sources").
//
// A record's identifier is looked up where it is registered: a DOI at
// Crossref or DataCite (ncbi.ResolveDOI), a PMID at PubMed, an arXiv
// number at arXiv, a book's ISBN at Open Library. When the source's
// title agrees with the record's (sameTitle), the source's record is
// stored, its fields over the incoming ones (what the source lacks, an
// abstract or a note, is kept), and the identifier is the paper's
// identity: a second copy is filed into the collection instead of being
// added. When the titles disagree the identifier names another paper:
// the record is kept as it came, flagged mismatch, and its identifiers
// count for nothing in finding duplicates. A record with no identifier
// is looked for by title at OpenAlex, and a DOI attached only when
// exactly one work there is the same paper (foundBy).
//
// A source that cannot be asked leaves the record stored as it came,
// marked unreachable, and the background pass (CheckDue) asks the same
// source again later; nothing is taken from anywhere else in its place.
// The same pass checks the records stored before checks existed, once,
// without changing them: their data stands, and what the checks find
// (a DOI attached by title, an identifier that names another paper)
// shows in Duplicates and on the record.

// A record's check states (ref_items.check_state, migration 00238).
const (
	checkPending     = "pending"
	checkVerified    = "verified"
	checkMismatch    = "mismatch"
	checkNotFound    = "not_found"
	checkUnreachable = "unreachable"
	checkNoID        = "no_id"
	checkFound       = "found"
)

// Check is how a record was checked at its source, as the record shows
// it.
type Check struct {
	State string `json:"state" enum:"pending,verified,mismatch,not_found,unreachable,no_id,found"`
	// Source: the service asked ("Crossref", "DataCite", "PubMed",
	// "arXiv", "Open Library", "OpenAlex").
	Source  string     `json:"source,omitempty"`
	Checked *time.Time `json:"checked,omitempty"`
}

// Arxiv is arXiv's API as checks use it (internal/preprints).
type Arxiv interface {
	ArxivPaper(ctx context.Context, id string) (preprints.Paper, error)
}

// How long checks may take: an import or an add stops starting lookups
// after addBudget and leaves the rest to the background pass; one lookup
// gives up after lookupTimeout (the source is then unreachable).
const (
	addBudget     = 20 * time.Second
	lookupTimeout = 20 * time.Second
	// passEvery, passBudget and passRows: the background pass runs every
	// minute, starts no lookup after its budget, and takes this many
	// records a run.
	passEvery  = time.Minute
	passBudget = 3 * time.Minute
	passRows   = 500
	// retryFirst and retryMost: an unreachable source is asked again
	// after retryFirst, doubling each time up to retryMost.
	retryFirst = 5 * time.Minute
	retryMost  = 24 * time.Hour
)

// ident is the identifier a record is checked by: kind "DOI", "PMID",
// "arXiv" or "ISBN", and its value normalised; zero when it has none.
type ident struct{ kind, value string }

// identOf is the identifier a record is checked by: its DOI, else its
// PMID, else its arXiv number, else (a book's only: a chapter carries
// its book's) its ISBN.
func identOf(it csl.Item, extra map[string]string) ident {
	if d := ncbi.NormalizeDOI(it.DOI); d != "" {
		return ident{"DOI", d}
	}
	if p, ok := ncbi.ParsePMID(it.PMID); ok {
		return ident{"PMID", p}
	}
	if a := arxivOf(it, extra); a != "" {
		return ident{"arXiv", a}
	}
	if isBook(it.Type) {
		if l := isbns(it.ISBN); len(l) > 0 {
			return ident{"ISBN", l[0]}
		}
	}
	return ident{}
}

// arxivOf is the arXiv number a record carries, where imports put it:
// BibTeX's eprint with archivePrefix arXiv (kept in extra), an "arXiv"
// extra field, the number of a record published by arXiv, or an
// arxiv.org address.
func arxivOf(it csl.Item, extra map[string]string) string {
	var cands []string
	if strings.EqualFold(extra["bibtex:eprinttype"], "arxiv") {
		cands = append(cands, "arXiv:"+extra["bibtex:eprint"])
	}
	if v := extra["arXiv"]; v != "" {
		cands = append(cands, "arXiv:"+v)
	}
	if n := it.Number; n != "" {
		prefixed := len(n) > 6 && strings.EqualFold(n[:6], "arxiv:")
		if prefixed {
			n = n[6:]
		}
		if prefixed || strings.Contains(strings.ToLower(it.Publisher+" "+it.ContainerTitle), "arxiv") {
			cands = append(cands, "arXiv:"+n)
		}
	}
	if strings.Contains(strings.ToLower(it.URL), "arxiv.org/") {
		cands = append(cands, it.URL)
	}
	for _, c := range cands {
		if id, ok := preprints.ArxivID(c); ok {
			return id
		}
	}
	return ""
}

// checked is one record's check: the state, the source asked and what
// it said.
type checked struct {
	// state: one of the check states; "" when it was not checked (the
	// time for checks ran out first).
	state, source string
	id            ident
	// official is the source's record (verified); extra its fields with
	// no CSL home (PubMed's MeSH headings).
	official *csl.Item
	extra    map[string]string
	// officialTitle is the paper the identifier names (mismatch).
	officialTitle string
	// found is the DOI found by title (found).
	found string
}

// checker looks records up at their sources for one person (their own
// NCBI key, or the deployment's).
type checker struct {
	lit   *ncbi.Client
	arxiv Arxiv
	// until: no lookup starts after it.
	until time.Time
	now   func() time.Time
}

// checker is the checks for personID (0: the deployment's keys), with
// budget for starting lookups; nil when this server looks nothing up.
func (s *Service) checker(ctx context.Context, personID int64, budget time.Duration) (*checker, error) {
	if s.lit == nil || s.arxiv == nil {
		return nil, nil
	}
	lit, err := s.lit.For(ctx, personID)
	if err != nil {
		return nil, err
	}
	return &checker{lit: lit, arxiv: s.arxiv, until: s.now().Add(budget), now: s.now}, nil
}

// many checks records (extras beside them, nil for none), in order. PMIDs
// go to PubMed together; every other lookup is one request, paced by its
// source's limiter. Records not reached before the budget ends come back
// with state "".
func (c *checker) many(ctx context.Context, items []csl.Item, extras []map[string]string) []checked {
	out := make([]checked, len(items))
	var pmids []string
	var byPMID []int
	for i, it := range items {
		var ex map[string]string
		if i < len(extras) {
			ex = extras[i]
		}
		out[i].id = identOf(it, ex)
		if out[i].id.kind == "PMID" {
			pmids = append(pmids, out[i].id.value)
			byPMID = append(byPMID, i)
		}
	}
	if len(pmids) > 0 && c.now().Before(c.until) {
		c.pubmed(ctx, items, pmids, byPMID, out)
	}
	for i, it := range items {
		if out[i].state != "" || out[i].id.kind == "PMID" {
			continue
		}
		if ctx.Err() != nil || !c.now().Before(c.until) {
			break
		}
		out[i] = c.one(ctx, it, out[i].id)
	}
	return out
}

// pubmed checks the records with PMIDs, 200 to a request.
func (c *checker) pubmed(ctx context.Context, items []csl.Item, pmids []string, at []int, out []checked) {
	lctx, cancel := context.WithTimeout(ctx, lookupTimeout+time.Duration(len(pmids)/200)*lookupTimeout)
	defer cancel()
	recs, err := c.lit.Records(lctx, pmids)
	if err != nil {
		if ctx.Err() == nil {
			for _, i := range at {
				out[i].state, out[i].source = checkUnreachable, "PubMed"
			}
		}
		return
	}
	got := make(map[string]ncbi.Record, len(recs))
	for _, r := range recs {
		got[r.PMID] = r
	}
	for _, i := range at {
		r, ok := got[out[i].id.value]
		if !ok {
			out[i].state, out[i].source = checkNotFound, "PubMed"
			continue
		}
		nr := fromPubMed(r)
		out[i] = judge(items[i], nr.CSL, "PubMed", out[i].id)
		out[i].extra = nr.Extra
	}
}

// one checks a record by its identifier, or by its title when it has
// none.
func (c *checker) one(ctx context.Context, it csl.Item, id ident) checked {
	lctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	var (
		off    csl.Item
		source string
		err    error
	)
	switch id.kind {
	case "":
		return c.byTitle(lctx, it)
	case "DOI":
		off, source, err = c.lit.ResolveDOI(lctx, id.value)
	case "arXiv":
		source = "arXiv"
		var p preprints.Paper
		if p, err = c.arxiv.ArxivPaper(lctx, id.value); err == nil {
			off = p.CSL()
		} else if errors.Is(err, preprints.ErrNotFound) {
			err = ncbi.ErrNotFound
		}
	case "ISBN":
		source = "Open Library"
		off, err = c.lit.ISBN(lctx, id.value)
	case "PMID":
		recs, e := c.lit.Records(lctx, []string{id.value})
		source, err = "PubMed", e
		if err == nil && len(recs) == 0 {
			err = ncbi.ErrNotFound
		}
		if err == nil {
			nr := fromPubMed(recs[0])
			out := judge(it, nr.CSL, source, id)
			out.extra = nr.Extra
			return out
		}
	}
	switch {
	case errors.Is(err, ncbi.ErrNotFound):
		if id.kind == "DOI" {
			source = "Crossref, DataCite"
		}
		return checked{state: checkNotFound, source: source, id: id}
	case err != nil:
		return checked{state: checkUnreachable, source: source, id: id}
	}
	return judge(it, off, source, id)
}

// judge compares a record with its source's: the same paper when their
// titles agree (sameTitle, as duplicates are judged), else the
// identifier names another paper.
func judge(it, off csl.Item, source string, id ident) checked {
	if sameTitle(foldKey(stripMarkup(it.Title)), foldKey(stripMarkup(off.Title))) {
		return checked{state: checkVerified, source: source, id: id, official: &off}
	}
	return checked{state: checkMismatch, source: source, id: id, officialTitle: stripMarkup(off.Title)}
}

// byTitle looks a record without an identifier up at OpenAlex by its
// title (no_id when it is too short to look for, or nothing fits).
func (c *checker) byTitle(ctx context.Context, it csl.Item) checked {
	k := keysOf(it)
	if len(k.Title) < minTitleKey || !c.lit.TitleLookups() {
		return checked{state: checkNoID}
	}
	works, err := c.lit.WorksByTitle(ctx, stripMarkup(it.Title))
	if err != nil {
		return checked{state: checkUnreachable, source: "OpenAlex"}
	}
	if doi := foundBy(k, works); doi != "" {
		return checked{state: checkFound, source: "OpenAlex", found: doi}
	}
	return checked{state: checkNoID, source: "OpenAlex"}
}

// foundBy is the DOI of the one work that is the record's paper: a close
// title (closeTitle, stricter than sameTitle: a DOI is being attached,
// not a copy kept), a year at most one apart (online first and print)
// and the same first author, each where both sides know it. "" when none
// fits, or when two different DOIs fit (a paper and the letter about it
// with its title): attaching either could be wrong.
func foundBy(k dupKeys, works []ncbi.Work) string {
	doi := ""
	for _, w := range works {
		if w.DOI == "" {
			continue
		}
		title, author := foldKey(stripMarkup(w.Title)), foldKey(w.FirstFamily())
		if !closeTitle(k.Title, title) || k.Year > 0 && w.Year > 0 && (k.Year-w.Year > 1 || w.Year-k.Year > 1) ||
			k.Author != "" && author != "" && !sameSurname(k.Author, author) {
			continue
		}
		if doi != "" && doi != w.DOI {
			return ""
		}
		doi = w.DOI
	}
	return doi
}

// withOfficial is the record as its source has it: the source's fields
// over the incoming record's, the incoming record's where the source
// has none (an abstract, a note, a PMID Crossref does not carry).
func withOfficial(in, off csl.Item) (csl.Item, error) {
	fields := func(it csl.Item) (map[string]json.RawMessage, error) {
		raw, err := json.Marshal(it)
		if err != nil {
			return nil, err
		}
		var m map[string]json.RawMessage
		return m, json.Unmarshal(raw, &m)
	}
	merged, err := fields(in)
	if err != nil {
		return csl.Item{}, err
	}
	theirs, err := fields(off)
	if err != nil {
		return csl.Item{}, err
	}
	// A type that is no CSL type (a source's own name) is not taken: the
	// incoming record's stands.
	if !csl.IsType(off.Type) {
		delete(theirs, "type")
	}
	for k, v := range theirs {
		if k != "id" && !empty(v) {
			merged[k] = v
		}
	}
	raw, err := json.Marshal(merged)
	if err != nil {
		return csl.Item{}, err
	}
	var it csl.Item
	if err := json.Unmarshal(raw, &it); err != nil {
		return csl.Item{}, err
	}
	it.ID = in.ID
	return it, nil
}

// mark is the check a new record is stored with.
type mark struct {
	state, source string
	// fill: take the source's record when a later check succeeds.
	fill  bool
	after *time.Time
}

// settle applies a check to a record about to be added: the source's
// record when verified, the DOI found by title, and the check it is
// stored with. trusted says whether its identifiers are its identity
// (false for one that names another paper).
func (s *Service) settle(r *newRow, c checked) (trusted bool, err error) {
	switch c.state {
	case "":
		// Not checked (lookups are off, or the time ran out): checked
		// by the background pass, which then takes the source's data.
		r.check = mark{state: checkPending, fill: true}
	case checkUnreachable:
		after := s.now().Add(retryFirst)
		r.check = mark{state: checkUnreachable, source: c.source, fill: true, after: &after}
	case checkVerified:
		it, err := withOfficial(r.rec.CSL, *c.official)
		if err != nil {
			return false, err
		}
		if err := checkItem(&it); err != nil {
			return false, err
		}
		r.rec.CSL = it
		if len(c.extra) > 0 {
			if r.rec.Extra == nil {
				r.rec.Extra = map[string]string{}
			}
			for k, v := range c.extra {
				if _, ok := r.rec.Extra[k]; !ok {
					r.rec.Extra[k] = v
				}
			}
		}
		r.check = mark{state: checkVerified, source: c.source}
	case checkFound:
		r.rec.CSL.DOI = c.found
		r.check = mark{state: checkFound, source: c.source}
	default:
		r.check = mark{state: c.state, source: c.source}
	}
	return c.state != checkMismatch, nil
}

// keysFor is a new record's duplicate keys, without its identifiers when
// they name another paper.
func keysFor(it csl.Item, trusted bool) dupKeys {
	k := keysOf(it)
	if !trusted {
		k.DOI, k.PMID, k.ISBN = "", "", nil
	}
	return k
}

// mismatchText is an import's problem line for a record whose
// identifier names another paper.
func mismatchText(c checked) string {
	return "identifier doesn't match title: " + c.source + " has " + c.id.kind + " " + c.id.value + " as " + quotedTitle(c.officialTitle) +
		"; added as a record of its own"
}

// RegisterJobs gives the scheduler the background pass over records
// still to check (CheckDue). Nothing is registered when this server
// looks nothing up.
func (s *Service) RegisterJobs(r *jobs.Runner) {
	if s.lit == nil || s.arxiv == nil {
		return
	}
	r.Register(jobs.Kind{Name: "references.check", Every: passEvery, Timeout: passBudget + 2*lookupTimeout,
		Handler: func(ctx context.Context, _ json.RawMessage) error {
			_, err := s.CheckDue(ctx, passRows, passBudget)
			return err
		}})
}

// CheckDue checks up to max records still to check, in every library:
// those never checked (records stored before checks existed, or added
// while lookups were off or an import's time ran out) and those whose
// source could not be asked, once their wait is over. It says how many
// it checked. A record edited while its check ran is left for the next
// pass.
func (s *Service) CheckDue(ctx context.Context, max int, budget time.Duration) (int, error) {
	chk, err := s.checker(ctx, 0, budget)
	if err != nil || chk == nil {
		return 0, err
	}
	rows, err := s.q.RefCheckDue(ctx, int32(max))
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	items := make([]csl.Item, len(rows))
	extras := make([]map[string]string, len(rows))
	for i, r := range rows {
		if err := json.Unmarshal(r.Csl, &items[i]); err != nil {
			return 0, err
		}
		if len(r.Extra) > 2 {
			if err := json.Unmarshal(r.Extra, &extras[i]); err != nil {
				return 0, err
			}
		}
	}
	res := chk.many(ctx, items, extras)
	n := 0
	for i, r := range rows {
		if res[i].state == "" {
			continue
		}
		if err := s.storeCheck(ctx, r, res[i]); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// storeCheck stores one record's check from the background pass: the
// source's record when it verified and the record waits for it
// (check_fill), a DOI found by title, or the state alone.
func (s *Service) storeCheck(ctx context.Context, due store.RefCheckDueRow, c checked) error {
	return s.tx(ctx, func(q *store.Queries) error {
		cur, err := q.RefItemForCheck(ctx, due.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if cur.DeletedAt != nil || !cur.UpdatedAt.Equal(due.UpdatedAt) {
			return nil // trashed or edited meanwhile: the next pass sees it
		}
		set := store.RefSetCheckParams{ID: due.ID, CheckState: c.state, CheckSource: c.source}
		var it csl.Item
		if err := json.Unmarshal(cur.Csl, &it); err != nil {
			return err
		}
		switch c.state {
		case checkUnreachable:
			set.CheckFill, set.CheckTries = cur.CheckFill, due.CheckTries+1
			after := s.now().Add(retryAfter(int(set.CheckTries)))
			set.CheckAfter = &after
		case checkVerified:
			if cur.CheckFill {
				r := newRow{rec: NewRecord{CSL: it}}
				if len(cur.Extra) > 2 {
					if err := json.Unmarshal(cur.Extra, &r.rec.Extra); err != nil {
						return err
					}
				}
				// A source's record this library cannot hold (too large)
				// leaves the stored one as it is, verified all the same.
				if _, err := s.settle(&r, c); err == nil {
					extra, err := json.Marshal(cleanExtra(r.rec.Extra))
					if err != nil {
						return err
					}
					if err := s.rewrite(ctx, q, due.ID, r.rec.CSL, extra, cur.Tags); err != nil {
						return err
					}
					slog.InfoContext(ctx, "references: record filled from its source", "item", due.ID, "source", c.source,
						"type_was", it.Type, "type", r.rec.CSL.Type)
				}
			}
		case checkFound:
			it.DOI = c.found
			if err := s.rewrite(ctx, q, due.ID, it, cur.Extra, cur.Tags); err != nil {
				return err
			}
		}
		return q.RefSetCheck(ctx, set)
	})
}

// retryAfter is how long an unreachable source is left before the n-th
// try: retryFirst, doubling, at most retryMost.
func retryAfter(n int) time.Duration {
	d := retryFirst
	for i := 1; i < n && d < retryMost; i++ {
		d *= 2
	}
	return min(d, retryMost)
}
