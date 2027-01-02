package references

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"

	"hearth/internal/bibfmt"
	"hearth/internal/csl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/ncbi"
	"hearth/internal/preprints"
)

// Imported is what an import did. Nothing is dropped without being
// named: every record already in the library is listed with the record
// it matched.
type Imported struct {
	Format string `json:"format"`
	// Added records, and their ids (the screen selects them).
	Added  int           `json:"added"`
	IDs    []int64       `json:"ids"`
	Recent []AddedRecord `json:"recent,omitempty" maxItems:"5" doc:"The first five new records in the order of ids."`
	// Duplicates: records already in the library (by DOI, PMID, ISBN, or
	// title, year and first author), not added again; Existing names
	// them (the first maxListed).
	Duplicates int     `json:"duplicates"`
	Existing   []Match `json:"existing"`
	// Linked: of those, how many were put into the collection imported
	// into (the folder is complete without a second copy).
	Linked int `json:"linked"`
	// Files: attachments from the export saved to Files and linked.
	Files int `json:"files"`
	// Unchecked: of the records added, how many could not be checked at
	// their sources yet (a source was down, or the import's time for
	// checks ran out); the background pass checks them.
	Unchecked int `json:"unchecked"`
	// Problems: what was skipped and why (the first 50).
	Problems []string `json:"problems"`
	Retry    []string `json:"retry,omitempty" doc:"Only for pasted identifiers. All failed inputs in paste order, including those beyond the first 50 problems."`
}

// AddedRecord names a record saved by the import.
type AddedRecord struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

// insertMany returns ids in row order. Take the titles from those
// same rows so that source corrections appear in the report too.
func (o *Imported) added(ids []int64, rows []newRow) {
	o.IDs, o.Added = ids, len(ids)
	for i, id := range ids[:min(5, len(ids))] {
		title := strings.TrimSpace(stripMarkup(rows[i].rec.CSL.Title))
		o.Recent = append(o.Recent, AddedRecord{ID: id, Title: title})
	}
}

// Match is a record of an import that was already in the library.
type Match struct {
	// Title is the imported record's title.
	Title string `json:"title"`
	// ID is the library's record it matched.
	ID     int64  `json:"id"`
	Reason string `json:"reason" enum:"doi,pmid,isbn,title"`
}

// maxListed bounds Imported.Existing (a re-import of a whole library
// lists only so many; the count is whole).
const maxListed = 500

// ImportOptions say where an import goes and what it does with records
// already in the library.
type ImportOptions struct {
	// Collection: the collection the records go into (0: none). A record
	// already in the library is put into it too.
	Collection int64
	// Copies imports records already in the library as copies, to merge
	// in Duplicates later, instead of using the library's record.
	Copies bool
}

// duplicate notes a record found in the library already.
func (o *Imported) duplicate(title string, id int64, why string) {
	o.Duplicates++
	if len(o.Existing) < maxListed {
		o.Existing = append(o.Existing, Match{Title: title, ID: id, Reason: why})
	}
}

// MaxImport is the largest file an import reads.
const MaxImport = 50 << 20

// pending is an added record and the files of the export to link to it.
type pending struct {
	id    int64
	files []bibfmt.File
}

// filesFolder is where an import puts the PDFs an export carries, in the
// importing person's own Files.
const filesFolder = "/References"

// ImportFile reads a reference file (any format bibfmt reads, or a .zip
// of an export with its files) into the library. Records go into the
// chosen collection (0: none) and, for a Zotero RDF export, into the
// export's own collections made under it. A record already in the
// library is not added again (unless opt.Copies): it is listed, and put
// into those collections instead.
func (s *Service) ImportFile(ctx context.Context, a Actor, g Grant, name string, raw []byte, opt ImportOptions) (Imported, error) {
	collection := opt.Collection
	if len(raw) > MaxImport {
		return Imported{}, fault.New(413, "too_large", "The file is larger than 50 MB")
	}
	if err := s.checkCollection(ctx, g, collection); err != nil {
		return Imported{}, err
	}
	var (
		res     bibfmt.Result
		inZip   map[string]*zip.File
		err     error
		limits  = bibfmt.DefaultLimits()
		isZip   = bytes.HasPrefix(raw, []byte("PK\x03\x04"))
		fmtName string
	)
	if isZip {
		res, inZip, err = bibfmt.ReadZip(bytes.NewReader(raw), int64(len(raw)), limits)
	} else {
		f, ok := bibfmt.Detect(name, raw[:min(len(raw), 4096)])
		if !ok {
			return Imported{}, fault.Invalid("references_format", "This is not a reference file Hearth reads (RIS, BibTeX, CSL JSON, Zotero RDF, EndNote XML or .enw, PubMed, Web of Science, CSV)")
		}
		res, err = bibfmt.Read(f, bytes.NewReader(raw), limits)
	}
	if err != nil {
		return Imported{}, fault.Invalid("references_unreadable", "The file could not be read: "+err.Error())
	}
	fmtName = string(res.Format)
	out := Imported{Format: fmtName, IDs: []int64{}, Existing: []Match{}, Problems: []string{}}
	for _, p := range res.Problems {
		out.problem(p)
	}
	// Every record is checked at its source first (check.go), so the
	// duplicate search below works on the source's record and identifier.
	checks, checking, err := s.checkEntries(ctx, a, res.Entries, &out)
	if err != nil {
		return Imported{}, err
	}
	// Prepare the rows, notes and keys before locking the library. The
	// file position stays in placement.row until we pick the rows to save.
	var rows []newRow
	var placed []placement
	var keys []dupKeys
	down := map[string]int{}
	for i, e := range res.Entries {
		c, ok := checks[i]
		if !ok {
			continue // refused by checkItem (checkEntries named it)
		}
		r := newRow{rec: NewRecord{CSL: e.Item, Tags: e.Tags, Extra: e.Extra, Collection: collection}}
		trusted, err := s.settle(&r, c)
		if err != nil {
			out.problem(fmt.Sprintf("record %d: %s", i+1, faultText(err)))
			continue
		}
		switch c.state {
		case checkMismatch:
			out.problem(fmt.Sprintf("record %d (%s): %s", i+1, quotedTitle(e.Item.Title), mismatchText(c)))
		case checkUnreachable:
			down[c.source]++
		}
		e.Item, e.Extra = r.rec.CSL, r.rec.Extra
		if !opt.Copies {
			keys = append(keys, keysFor(e.Item, trusted))
		}
		var notes []string
		for _, n := range e.Notes {
			if body, err := checkNote(n); err == nil {
				notes = append(notes, body)
			}
		}
		placed = append(placed, placement{e: e, row: i})
		r.notes = notes
		rows = append(rows, r)
	}
	out.sourcesDown(down)
	if len(rows) == 0 {
		return out, nil
	}
	var withFiles []pending
	left := 0 // files of records the library has already
	err = s.addTx(ctx, g.Library, func(q *store.Queries) error {
		var idx *dupIndex
		if !opt.Copies {
			var err error
			idx, err = dupIndexOf(ctx, q, g.Library)
			if err != nil {
				return err
			}
		}
		// Compact the new rows in file order. A negative id denotes an
		// earlier new row of this file, in the same order as insertMany.
		fresh := rows[:0]
		for i := range placed {
			p := &placed[i]
			if idx != nil {
				id, why, clash := idx.find(keys[i])
				if id != 0 {
					p.row, p.id, p.why = -1, id, why
					continue
				}
				if clash != 0 {
					out.problem(fmt.Sprintf("record %d (%s): its DOI or PMID is another paper's in the library; added as a record of its own", p.row+1, quotedTitle(p.e.Item.Title)))
				}
				idx.add(-int64(len(fresh))-1, keys[i])
			}
			p.row = len(fresh)
			fresh = append(fresh, rows[i])
			if checking && (rows[i].check.state == checkPending || rows[i].check.state == checkUnreachable) {
				out.Unchecked++
			}
		}
		rows = fresh
		ids, err := s.insertMany(ctx, q, g.Library, a.ID, rows)
		if err != nil {
			return err
		}
		// Each placed record's id: new, the library's, or an earlier new
		// one of this file.
		idOf := func(p placement) int64 {
			switch {
			case p.row >= 0:
				return ids[p.row]
			case p.id < 0:
				return ids[-p.id-1]
			}
			return p.id
		}
		var existing []int64
		for _, p := range placed {
			if p.row < 0 {
				id := idOf(p)
				out.duplicate(p.e.Item.Title, id, p.why)
				existing = append(existing, id)
				for _, f := range p.e.Files {
					if inZip[f.Path] != nil {
						left++
					}
				}
			}
		}
		if collection > 0 && len(existing) > 0 {
			if err := q.RefAddToCollection(ctx, store.RefAddToCollectionParams{CollectionID: collection, Ids: existing, LibraryID: g.Library}); err != nil {
				return err
			}
			out.Linked = len(existing)
		}
		// The export's own collections (Zotero RDF), made as needed, under
		// the chosen collection when there is one; records already in the
		// library join them too.
		byPath := map[string]int64{}
		for _, p := range placed {
			id := idOf(p)
			for _, path := range p.e.Collections {
				key := strings.Join(path, "\x00")
				cid, ok := byPath[key]
				if !ok {
					if collection > 0 {
						cid, err = s.collectionUnder(ctx, q, g.Library, collection, path)
					} else {
						cid, err = s.collectionPath(ctx, q, g.Library, path)
					}
					if err != nil {
						return err
					}
					byPath[key] = cid
				}
				if cid > 0 {
					if err := q.RefAddToCollection(ctx, store.RefAddToCollectionParams{CollectionID: cid, Ids: []int64{id}, LibraryID: g.Library}); err != nil {
						return err
					}
				}
			}
			if p.row >= 0 && len(p.e.Files) > 0 && inZip != nil {
				withFiles = append(withFiles, pending{id, p.e.Files})
			}
		}
		out.added(ids, rows)
		return nil
	})
	if err != nil {
		return Imported{}, err
	}
	if left > 0 {
		out.first(fmt.Sprintf("Attached files left out, as their references were in the library already: %d", left))
	}
	// The export's files go to Files after the records are in: a failed
	// file (quota, a virus) costs that file only.
	for _, p := range withFiles {
		for _, f := range p.files {
			zf := inZip[f.Path]
			if zf == nil {
				continue
			}
			if err := s.saveAttachment(ctx, a, g, p.id, zf); err != nil {
				out.problem(f.Path + ": " + faultText(err))
				continue
			}
			out.Files++
		}
	}
	return out, nil
}

// checkEntries checks an import's records at their sources (check.go),
// by their place in entries; a record checkItem refuses is named in
// out's problems and has no place. checking says whether this server
// checks records at all.
func (s *Service) checkEntries(ctx context.Context, a Actor, entries []bibfmt.Entry, out *Imported) (map[int]checked, bool, error) {
	var items []csl.Item
	var extras []map[string]string
	var at []int
	for i := range entries {
		e := &entries[i]
		if err := checkItem(&e.Item); err != nil {
			out.problem(fmt.Sprintf("record %d: %s", i+1, faultText(err)))
			continue
		}
		items, extras, at = append(items, e.Item), append(extras, e.Extra), append(at, i)
	}
	checks := make(map[int]checked, len(at))
	for _, i := range at {
		checks[i] = checked{}
	}
	chk, err := s.checker(ctx, a.ID, addBudget)
	if err != nil || chk == nil {
		return checks, false, err
	}
	for j, c := range chk.many(ctx, items, extras) {
		checks[at[j]] = c
	}
	return checks, true, nil
}

// sourcesDown puts one line for each source that could not be reached
// at the head of the problems (a long list of others must not hide it).
func (o *Imported) sourcesDown(down map[string]int) {
	var lines []string
	for _, src := range slices.Sorted(maps.Keys(down)) {
		n := down[src]
		what := "1 record"
		if n > 1 {
			what = fmt.Sprintf("%d records", n)
		}
		lines = append(lines, fmt.Sprintf("%s: %s could not be reached; added as they came and checked again later", what, src))
	}
	if len(lines) > 0 {
		o.first(lines...)
	}
}

// first puts lines at the head of the problems.
func (o *Imported) first(lines ...string) {
	o.Problems = append(lines, o.Problems...)[:min(len(lines)+len(o.Problems), maxProblems)]
}

// quotedTitle is a title as a problem line names it: quoted, at most 80
// characters.
func quotedTitle(t string) string {
	if r := []rune(strings.TrimSpace(t)); len(r) > 80 {
		t = string(r[:79]) + "…"
	}
	return "\u201c" + strings.TrimSpace(t) + "\u201d"
}

// placement is where a record of an import ends up: a new row (row, its
// place in the rows inserted), or a record already there (id; negative
// for an earlier new record of the same file) and why it matched.
type placement struct {
	e   bibfmt.Entry
	row int
	id  int64
	why string
}

// collectionUnder finds or makes the path of collections under parent.
func (s *Service) collectionUnder(ctx context.Context, q *store.Queries, lib, parent int64, names []string) (int64, error) {
	id := parent
	for _, name := range names {
		n, err := cleanName(name)
		if err != nil {
			continue
		}
		p := id
		got, err := q.RefCollectionByName(ctx, store.RefCollectionByNameParams{LibraryID: lib, ParentID: &p, Name: n})
		if err != nil {
			if got, err = q.RefCreateCollection(ctx, store.RefCreateCollectionParams{LibraryID: lib, ParentID: &p, Name: n}); err != nil {
				return 0, err
			}
		}
		id = got
	}
	return id, nil
}

// saveAttachment writes one file of an export into the person's Files
// (filesFolder, a free name) and links it to the record.
func (s *Service) saveAttachment(ctx context.Context, a Actor, g Grant, item int64, zf *zip.File) error {
	u := a.FileUser()
	if _, err := s.files.Stat(ctx, u, filesFolder); err != nil {
		if _, err := s.files.Mkdir(ctx, u, filesFolder); err != nil && !errors.Is(err, files.ErrExists) {
			return err
		}
	}
	base := path.Base(zf.Name)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for n := 1; n < 100; n++ {
		name := base
		if n > 1 {
			name = fmt.Sprintf("%s (%d)%s", stem, n, ext)
		}
		r, err := zf.Open()
		if err != nil {
			return err
		}
		node, _, err := s.files.Write(ctx, u, filesFolder+"/"+name, io.LimitReader(r, int64(zf.UncompressedSize64)), int64(zf.UncompressedSize64), files.WriteOptions{IfNoneMatch: "*"})
		r.Close()
		if err != nil {
			var f *fault.Error
			if errors.As(err, &f) && f.Status == 412 {
				continue // the name is taken: the next one
			}
			return err
		}
		_, err = s.q.RefLinkFile(ctx, store.RefLinkFileParams{ItemID: item, FileID: node.ID, AddedBy: &a.ID})
		return err
	}
	return errors.New("no free name")
}

// maxProblems bounds the messages in every import report. A person can
// still retry each failed input from a paste.
const maxProblems = 50

func (o *Imported) problem(p string) {
	if len(o.Problems) < maxProblems {
		o.Problems = append(o.Problems, p)
	}
}

func faultText(err error) string {
	var f *fault.Error
	if errors.As(err, &f) {
		return f.Message
	}
	return err.Error()
}

// The most identifiers one paste looks up: PMIDs and PMCIDs go 200 to a
// PubMed request, DOIs one each to Crossref or DataCite (10 a second),
// arXiv numbers one each to arXiv (one every three seconds), ISBNs one
// each to Open Library (one a second).
const (
	maxPastedIDs   = 1000
	maxPastedDOIs  = 100
	maxPastedArxiv = 10
	maxPastedISBNs = 30
)

// ImportIDs adds the papers named in a pasted list of PMIDs, PMCIDs,
// DOIs, arXiv numbers and ISBNs, each from its own source: PubMed, the
// DOI's registry (Crossref or DataCite), arXiv, Open Library. A DOI known
// to PubMed is taken from PubMed (fuller records: abstracts, MeSH).
// Every record comes from its source, so each is stored as verified.
func (s *Service) ImportIDs(ctx context.Context, a Actor, g Grant, text string, collection int64) (Imported, error) {
	if err := s.checkCollection(ctx, g, collection); err != nil {
		return Imported{}, err
	}
	lit, err := s.literature(ctx, a)
	if err != nil {
		return Imported{}, err
	}
	inputs, ids, arxivs, books := s.pastedIDs(text)
	out := Imported{Format: "identifiers", IDs: []int64{}, Existing: []Match{}, Problems: []string{}}
	if len(arxivs) > maxPastedArxiv || len(books) > maxPastedISBNs {
		return Imported{}, fault.Invalid("references_too_many", fmt.Sprintf("Paste at most %d arXiv numbers and %d ISBNs at a time", maxPastedArxiv, maxPastedISBNs))
	}
	if len(ids) > maxPastedIDs {
		return Imported{}, fault.Invalid("references_too_many", fmt.Sprintf("Paste at most %d identifiers at a time", maxPastedIDs))
	}
	// A PMID already names the full record. Only PMCIDs and DOIs
	// need the converter to find out which paper to ask PubMed for.
	var need []ncbi.IDs
	var at []int
	for i, id := range ids {
		if id.PMID == "" {
			need = append(need, id)
			at = append(at, i)
		}
	}
	converted, err := lit.Convert(ctx, need)
	if err != nil {
		return Imported{}, err
	}
	// Several inputs can lead to the same PubMed record. Keep their
	// original spellings for retry if the shared lookup or validation fails.
	targets := make(map[ident]ident, len(converted))
	for i, id := range converted {
		targets[pasteKey(need[i])] = pasteKey(id)
		ids[at[i]] = id
	}
	failed := map[ident]string{{}: "not a PMID, PMCID, DOI, arXiv number or ISBN"}
	var pmids []string
	var dois []string
	for _, id := range ids {
		switch {
		case id.PMID != "":
			pmids = append(pmids, id.PMID)
		case id.DOI != "":
			dois = append(dois, id.DOI)
		default:
			failed[pasteKey(id)] = "not found in PMC"
		}
	}
	if len(dois) > maxPastedDOIs {
		return Imported{}, fault.Invalid("references_too_many", fmt.Sprintf("Paste at most %d DOIs at a time that are not in PubMed", maxPastedDOIs))
	}
	var recs []newRow
	accept := func(id ident, row newRow) {
		if err := checkItem(&row.rec.CSL); err != nil {
			failed[id] = faultText(err)
			return
		}
		recs = append(recs, row)
	}
	from := func(it csl.Item, extra map[string]string, source string) newRow {
		return newRow{rec: NewRecord{CSL: it, Extra: extra}, check: mark{state: checkVerified, source: source}}
	}
	if len(pmids) > 0 {
		got, err := lit.Records(ctx, pmids)
		if err != nil {
			return Imported{}, err
		}
		found := map[string]bool{}
		for _, r := range got {
			found[r.PMID] = true
			nr := fromPubMed(r)
			accept(ident{"PMID", r.PMID}, from(nr.CSL, nr.Extra, "PubMed"))
		}
		for _, p := range pmids {
			if !found[p] {
				failed[ident{"PMID", p}] = "not in PubMed"
			}
		}
	}
	var lookups []ident
	for _, d := range dois {
		lookups = append(lookups, ident{"DOI", d})
	}
	for _, id := range arxivs {
		lookups = append(lookups, ident{"arXiv", id})
	}
	for _, n := range books {
		lookups = append(lookups, ident{"ISBN", n})
	}
	rows := make([]newRow, len(lookups))
	errs := make([]error, len(lookups))
	runLookups(ctx, lookups, func(id ident, at []int) bool {
		it, source, err := official(ctx, lit, s.arxiv, id)
		for _, i := range at {
			rows[i], errs[i] = from(it, nil, source), err
		}
		return true
	})
	if err := ctx.Err(); err != nil {
		return Imported{}, err
	}
	for i, id := range lookups {
		if err := errs[i]; err != nil {
			failed[id] = litError(err)
			continue
		}
		accept(id, rows[i])
	}
	if err := s.addRecords(ctx, a, g, recs, collection, &out); err != nil {
		return Imported{}, err
	}
	for _, input := range inputs {
		id := input.id
		if target, ok := targets[id]; ok {
			id = target
		}
		reason, rejected := failed[id]
		if !rejected {
			continue
		}
		out.Retry = append(out.Retry, input.raw)
		if len(out.Problems) >= maxProblems {
			continue
		}
		label := id.value
		switch id.kind {
		case "":
			label = input.raw
		case "PMID", "arXiv", "ISBN":
			label = id.kind + " " + id.value
		}
		out.problem(label + ": " + reason)
	}
	return out, nil
}

// A pastedID pairs the original input with its normalised lookup key.
type pastedID struct {
	raw string
	id  ident
}

// pasteKey names the source the import will use, before or after conversion.
func pasteKey(id ncbi.IDs) ident {
	switch {
	case id.PMID != "":
		return ident{"PMID", id.PMID}
	case id.DOI != "":
		return ident{"DOI", id.DOI}
	case id.PMCID != "":
		return ident{"PMCID", id.PMCID}
	default:
		return ident{}
	}
}

// pastedIDs keeps all inputs for the report. Only the first occurrence
// of each identifier goes to its source.
func (s *Service) pastedIDs(text string) (inputs []pastedID, ids []ncbi.IDs, arxivs, books []string) {
	seen := map[ident]bool{}
	ncbi.WalkList(text, func(raw string, entry ncbi.IDs) {
		id := pasteKey(entry)
		if id.kind == "" {
			if a, ok := preprints.ArxivID(raw); ok && s.arxiv != nil {
				id = ident{"arXiv", a}
			} else if l := isbns(raw); len(l) == 1 {
				id = ident{"ISBN", l[0]}
			}
		}
		inputs = append(inputs, pastedID{raw, id})
		if id.kind == "" || seen[id] {
			return
		}
		seen[id] = true
		switch id.kind {
		case "arXiv":
			arxivs = append(arxivs, id.value)
		case "ISBN":
			books = append(books, id.value)
		default:
			ids = append(ids, entry)
		}
	})
	return
}

// fromPubMed is a PubMed record as a new library record: the citation,
// and MeSH headings, keywords and publication types kept as extra fields.
func fromPubMed(r ncbi.Record) NewRecord {
	extra := map[string]string{}
	if len(r.MeSH) > 0 {
		extra["MeSH"] = strings.Join(r.MeSH, "; ")
	}
	if len(r.Keywords) > 0 {
		extra["Keywords"] = strings.Join(r.Keywords, "; ")
	}
	if len(r.PubTypes) > 0 {
		extra["Publication types"] = strings.Join(r.PubTypes, "; ")
	}
	return NewRecord{CSL: r.CSL, Extra: extra}
}

// litError is a literature failure in words for the person.
func litError(err error) string {
	switch {
	case errors.Is(err, ncbi.ErrNotFound):
		return "not found"
	case errors.Is(err, ncbi.ErrBusy):
		return "the service is busy; try again in a minute"
	}
	return err.Error()
}

// addRecords takes validated records. It saves new ones in the library,
// puts both new and existing records in the collection and reports each.
func (s *Service) addRecords(ctx context.Context, a Actor, g Grant, recs []newRow, collection int64, out *Imported) error {
	if len(recs) == 0 {
		return nil
	}
	return s.addTx(ctx, g.Library, func(q *store.Queries) error {
		idx, err := addIndex(ctx, q, g.Library, len(recs), recs[0].rec.CSL)
		if err != nil {
			return err
		}
		var rows []newRow
		var dups []placement
		for _, r := range recs {
			k := keysOf(r.rec.CSL)
			if id, why, _ := idx.find(k); id != 0 {
				dups = append(dups, placement{e: bibfmt.Entry{Item: r.rec.CSL}, row: -1, id: id, why: why})
				continue
			}
			idx.add(-int64(len(rows))-1, k)
			r.rec.Collection = collection
			rows = append(rows, r)
		}
		added, err := s.insertMany(ctx, q, g.Library, a.ID, rows)
		if err != nil {
			return err
		}
		var existing []int64
		for _, d := range dups {
			id := d.id
			if id < 0 {
				id = added[-id-1]
			}
			out.duplicate(d.e.Item.Title, id, d.why)
			existing = append(existing, id)
		}
		if collection > 0 && len(existing) > 0 {
			if err := q.RefAddToCollection(ctx, store.RefAddToCollectionParams{CollectionID: collection, Ids: existing, LibraryID: g.Library}); err != nil {
				return err
			}
			out.Linked = len(existing)
		}
		out.added(added, rows)
		return nil
	})
}

// AddedPaper is a PubMed paper's record in the library: added now, or
// found there already.
type AddedPaper struct {
	PMID   string `json:"pmid"`
	ID     int64  `json:"id"`
	Exists bool   `json:"exists"`
}

// AddFromPubMed puts PubMed papers into the library (full records) and
// names each one's record, new or existing: what "cite" from a PubMed
// search needs.
func (s *Service) AddFromPubMed(ctx context.Context, a Actor, g Grant, pmids []string, collection int64) ([]AddedPaper, error) {
	if err := s.checkCollection(ctx, g, collection); err != nil {
		return nil, err
	}
	lit, err := s.literature(ctx, a)
	if err != nil {
		return nil, err
	}
	got, err := lit.RecordsForAdd(ctx, pmids)
	if err != nil {
		return nil, err
	}
	if len(got) == 0 {
		return []AddedPaper{}, nil
	}
	out := []AddedPaper{}
	err = s.addTx(ctx, g.Library, func(q *store.Queries) error {
		idx, err := addIndex(ctx, q, g.Library, len(got), got[0].CSL)
		if err != nil {
			return err
		}
		var rows []newRow
		var fresh []int // the indexes in out of the papers to add
		for _, r := range got {
			nr := fromPubMed(r)
			k := keysOf(nr.CSL)
			if id, _, _ := idx.find(k); id != 0 {
				// Negative: the same paper twice in this request.
				if id > 0 {
					out = append(out, AddedPaper{PMID: r.PMID, ID: id, Exists: true})
				}
				continue
			}
			if err := checkItem(&nr.CSL); err != nil {
				continue
			}
			idx.add(-int64(len(out))-1, k)
			nr.Collection = collection
			// PubMed is the PMID's own source: verified as it comes.
			rows = append(rows, newRow{rec: nr, check: mark{state: checkVerified, source: "PubMed"}})
			fresh = append(fresh, len(out))
			out = append(out, AddedPaper{PMID: r.PMID})
		}
		ids, err := s.insertMany(ctx, q, g.Library, a.ID, rows)
		if err != nil {
			return err
		}
		for j, i := range fresh {
			out[i].ID = ids[j]
		}
		// Papers already in the library join the collection too.
		var there []int64
		for _, p := range out {
			if p.Exists {
				there = append(there, p.ID)
			}
		}
		if collection > 0 && len(there) > 0 {
			return q.RefAddToCollection(ctx, store.RefAddToCollectionParams{CollectionID: collection, Ids: there, LibraryID: g.Library})
		}
		return nil
	})
	return out, err
}

// entries reads stored records as CSL items with their tags, notes and
// extra fields, for exporting, with each entry's record id beside it.
func (s *Service) entries(ctx context.Context, ids []int64, lib int64) ([]bibfmt.Entry, []int64, error) {
	var rows []store.RefItemsOfLibraryRow
	if ids == nil {
		r, err := s.q.RefItemsOfLibrary(ctx, lib)
		if err != nil {
			return nil, nil, err
		}
		rows = r
	} else {
		r, err := s.q.RefItemsByIDs(ctx, ids)
		if err != nil {
			return nil, nil, err
		}
		for _, x := range r {
			if x.LibraryID == lib && x.DeletedAt == nil {
				rows = append(rows, store.RefItemsOfLibraryRow(x))
			}
		}
	}
	out := make([]bibfmt.Entry, 0, len(rows))
	of := make([]int64, 0, len(rows))
	for _, r := range rows {
		rec, err := s.record("", r.ID, r.LibraryID, r.Key, r.Csl, r.Extra, r.Tags, r.CreatedAt, r.UpdatedAt, r.DeletedAt)
		if err != nil {
			return nil, nil, err
		}
		notes, err := s.q.RefNoteTexts(ctx, &r.ID)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, bibfmt.Entry{Item: rec.CSL, Key: citeKey(rec.CSL, r.Key), Tags: rec.Tags, Notes: notes, Extra: rec.Extra})
		of = append(of, r.ID)
	}
	return out, of, nil
}

// citeKey is a BibTeX-style key: the first author's family name, the
// year, and the record's key for uniqueness ("smith2019ABCD2345").
func citeKey(it csl.Item, key string) string {
	k := keysOf(it)
	// At most 20 letters, cut between letters: a byte cut split a
	// name in another script and wrote a key that was not UTF-8.
	a := k.Author
	if r := []rune(a); len(r) > 20 {
		a = string(r[:20])
	}
	if a == "" {
		a = "ref"
	}
	y := ""
	if k.Year > 0 {
		y = fmt.Sprint(k.Year)
	}
	return a + y + key
}
