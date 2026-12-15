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
	Added int     `json:"added"`
	IDs   []int64 `json:"ids"`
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
	idx, err := s.dupIndexOf(ctx, g.Library)
	if err != nil {
		return Imported{}, err
	}
	// Every record is checked at its source first (check.go), so the
	// duplicate search below works on the source's record and identifier.
	checks, checking, err := s.checkEntries(ctx, a, res.Entries, &out)
	if err != nil {
		return Imported{}, err
	}
	// What goes in: the records that are not duplicates (of the library or
	// of each other), with their notes, in the file's order; and where
	// each duplicate is (an earlier record of the file has a negative id,
	// -1 for the first, until it is stored).
	var rows []newRow
	var placed []placement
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
		k := keysFor(e.Item, trusted)
		if !opt.Copies {
			id, why, clash := idx.find(k)
			if id != 0 {
				placed = append(placed, placement{e: e, row: -1, id: id, why: why})
				continue
			}
			if clash != 0 {
				out.problem(fmt.Sprintf("record %d (%s): its DOI or PMID is another paper's in the library; added as a record of its own", i+1, quotedTitle(e.Item.Title)))
			}
			idx.add(-int64(len(rows))-1, k) // a later copy in the same file is a duplicate too
		}
		var notes []string
		for _, n := range e.Notes {
			if body, err := checkNote(n); err == nil {
				notes = append(notes, body)
			}
		}
		placed = append(placed, placement{e: e, row: len(rows)})
		r.notes = notes
		rows = append(rows, r)
		if checking && (r.check.state == checkPending || r.check.state == checkUnreachable) {
			out.Unchecked++
		}
	}
	out.sourcesDown(down)
	var withFiles []pending
	err = s.tx(ctx, func(q *store.Queries) error {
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
		out.Added, out.IDs = len(ids), ids
		return nil
	})
	if err != nil {
		return Imported{}, err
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
		o.Problems = append(lines, o.Problems...)[:min(len(lines)+len(o.Problems), 50)]
	}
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

func (o *Imported) problem(p string) {
	if len(o.Problems) < 50 {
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
	ids, rest := ncbi.FindList(text)
	out := Imported{Format: "identifiers", IDs: []int64{}, Existing: []Match{}, Problems: []string{}}
	var arxivs, books []string
	for _, r := range rest {
		if id, ok := preprints.ArxivID(r); ok && s.arxiv != nil {
			arxivs = append(arxivs, id)
		} else if l := isbns(r); len(l) == 1 {
			books = append(books, l[0])
		} else {
			out.problem(r + ": not a PMID, PMCID, DOI, arXiv number or ISBN")
		}
	}
	arxivs, books = once(arxivs), once(books)
	if len(arxivs) > maxPastedArxiv || len(books) > maxPastedISBNs {
		return Imported{}, fault.Invalid("references_too_many", fmt.Sprintf("Paste at most %d arXiv numbers and %d ISBNs at a time", maxPastedArxiv, maxPastedISBNs))
	}
	if len(ids) > maxPastedIDs {
		return Imported{}, fault.Invalid("references_too_many", fmt.Sprintf("Paste at most %d identifiers at a time", maxPastedIDs))
	}
	ids, err = lit.Convert(ctx, ids)
	if err != nil {
		return Imported{}, err
	}
	var pmids []string
	var dois []string
	for _, id := range ids {
		switch {
		case id.PMID != "":
			pmids = append(pmids, id.PMID)
		case id.DOI != "":
			dois = append(dois, id.DOI)
		default:
			out.problem(id.PMCID + ": not found in PMC")
		}
	}
	if len(dois) > maxPastedDOIs {
		return Imported{}, fault.Invalid("references_too_many", fmt.Sprintf("Paste at most %d DOIs at a time that are not in PubMed", maxPastedDOIs))
	}
	var recs []newRow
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
			recs = append(recs, from(nr.CSL, nr.Extra, "PubMed"))
		}
		for _, p := range pmids {
			if !found[p] {
				out.problem("PMID " + p + ": not in PubMed")
			}
		}
	}
	for _, d := range dois {
		it, source, err := lit.ResolveDOI(ctx, d)
		if err != nil {
			out.problem(d + ": " + litError(err))
			continue
		}
		recs = append(recs, from(it, nil, source))
	}
	for _, id := range arxivs {
		p, err := s.arxiv.ArxivPaper(ctx, id)
		if err != nil {
			if errors.Is(err, preprints.ErrNotFound) {
				err = ncbi.ErrNotFound
			}
			out.problem("arXiv " + id + ": " + litError(err))
			continue
		}
		recs = append(recs, from(p.CSL(), nil, "arXiv"))
	}
	for _, n := range books {
		it, err := lit.ISBN(ctx, n)
		if err != nil {
			out.problem("ISBN " + n + ": " + litError(err))
			continue
		}
		recs = append(recs, from(it, nil, "Open Library"))
	}
	if err := s.addRecords(ctx, a, g, recs, collection, &out); err != nil {
		return Imported{}, err
	}
	return out, nil
}

// once is the list with each value once, in the order first seen.
func once(l []string) []string {
	seen := map[string]bool{}
	return slices.DeleteFunc(l, func(v string) bool {
		dup := seen[v]
		seen[v] = true
		return dup
	})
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

// addRecords adds records that are not already in the library to it and
// to collection, and notes in out what it added and which were there
// already (those join the collection too).
func (s *Service) addRecords(ctx context.Context, a Actor, g Grant, recs []newRow, collection int64, out *Imported) error {
	idx, err := s.dupIndexOf(ctx, g.Library)
	if err != nil {
		return err
	}
	var rows []newRow
	var dups []placement
	for _, r := range recs {
		if err := checkItem(&r.rec.CSL); err != nil {
			continue
		}
		k := keysOf(r.rec.CSL)
		if id, why, _ := idx.find(k); id != 0 {
			dups = append(dups, placement{e: bibfmt.Entry{Item: r.rec.CSL}, row: -1, id: id, why: why})
			continue
		}
		idx.add(-int64(len(rows))-1, k)
		r.rec.Collection = collection
		rows = append(rows, r)
	}
	return s.tx(ctx, func(q *store.Queries) error {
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
		out.IDs, out.Added = added, len(added)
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
	got, err := lit.Records(ctx, pmids)
	if err != nil {
		return nil, err
	}
	idx, err := s.dupIndexOf(ctx, g.Library)
	if err != nil {
		return nil, err
	}
	out := []AddedPaper{}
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
	err = s.tx(ctx, func(q *store.Queries) error {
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
