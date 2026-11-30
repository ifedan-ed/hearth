package references

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"hearth/internal/bibfmt"
	"hearth/internal/csl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/ncbi"
)

// Imported is what an import did.
type Imported struct {
	Format string `json:"format"`
	// Added records, and their ids (the screen selects them).
	Added int     `json:"added"`
	IDs   []int64 `json:"ids"`
	// Duplicates: records already in the library (by DOI, PMID or title,
	// year and first author), not added again.
	Duplicates int `json:"duplicates"`
	// Files: attachments from the export saved to Files and linked.
	Files int `json:"files"`
	// Problems: what was skipped and why (the first 50).
	Problems []string `json:"problems"`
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

// ImportFile reads a reference file (RIS, BibTeX, BibLaTeX, CSL-JSON,
// Zotero RDF, EndNote XML, PubMed XML or MEDLINE; or a .zip of an export
// with its files) into the library, skipping duplicates. Records go into
// collection (0: none) and, for a Zotero RDF export, into the export's own
// collections made under it.
func (s *Service) ImportFile(ctx context.Context, a Actor, g Grant, name string, raw []byte, collection int64) (Imported, error) {
	if len(raw) > MaxImport {
		return Imported{}, fault.New(413, "too_large", "The file is larger than 50 MB")
	}
	if collection > 0 {
		if lib, err := s.q.RefCollectionLibrary(ctx, collection); err != nil || lib != g.Library {
			return Imported{}, fault.Invalid("references_collection", "The collection is not in this library")
		}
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
			return Imported{}, fault.Invalid("references_format", "This is not a reference file Hearth reads (RIS, BibTeX, CSL JSON, Zotero RDF, EndNote XML, PubMed)")
		}
		res, err = bibfmt.Read(f, bytes.NewReader(raw), limits)
	}
	if err != nil {
		return Imported{}, fault.Invalid("references_unreadable", "The file could not be read: "+err.Error())
	}
	fmtName = string(res.Format)
	out := Imported{Format: fmtName, IDs: []int64{}, Problems: []string{}}
	for _, p := range res.Problems {
		out.problem(p)
	}
	idx, err := s.dupIndexOf(ctx, g.Library)
	if err != nil {
		return Imported{}, err
	}
	// What goes in: the records that are not duplicates (of the library or
	// of each other), with their notes, in the file's order.
	var rows []newRow
	var kept []bibfmt.Entry
	for i, e := range res.Entries {
		if err := checkItem(&e.Item); err != nil {
			out.problem(fmt.Sprintf("record %d: %s", i+1, faultText(err)))
			continue
		}
		k := keysOf(e.Item)
		if idx.find(k) != 0 {
			out.Duplicates++
			continue
		}
		idx.add(-int64(i)-1, k) // a later copy in the same file is a duplicate too
		var notes []string
		for _, n := range e.Notes {
			if body, err := checkNote(n); err == nil {
				notes = append(notes, body)
			}
		}
		rows = append(rows, newRow{rec: NewRecord{CSL: e.Item, Tags: e.Tags, Extra: e.Extra, Collection: collection}, notes: notes})
		kept = append(kept, e)
	}
	var withFiles []pending
	err = s.tx(ctx, func(q *store.Queries) error {
		ids, err := s.insertMany(ctx, q, g.Library, a.ID, rows)
		if err != nil {
			return err
		}
		// The export's own collections (Zotero RDF), made as needed, under
		// the chosen collection when there is one.
		byPath := map[string]int64{}
		for i, e := range kept {
			for _, p := range e.Collections {
				key := strings.Join(p, "\x00")
				cid, ok := byPath[key]
				if !ok {
					if collection > 0 {
						cid, err = s.collectionUnder(ctx, q, g.Library, collection, p)
					} else {
						cid, err = s.collectionPath(ctx, q, g.Library, p)
					}
					if err != nil {
						return err
					}
					byPath[key] = cid
				}
				if cid > 0 {
					if err := q.RefAddToCollection(ctx, store.RefAddToCollectionParams{CollectionID: cid, Ids: []int64{ids[i]}, LibraryID: g.Library}); err != nil {
						return err
					}
				}
			}
			if len(e.Files) > 0 && inZip != nil {
				withFiles = append(withFiles, pending{ids[i], e.Files})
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
// PubMed request, DOIs one each to Crossref (10 a second).
const (
	maxPastedIDs  = 1000
	maxPastedDOIs = 100
)

// ImportIDs adds the papers named in a pasted list of PMIDs, PMCIDs and
// DOIs, looked up at PubMed and Crossref. A DOI known to PubMed is taken
// from PubMed (fuller records: abstracts, MeSH); others from Crossref.
func (s *Service) ImportIDs(ctx context.Context, a Actor, g Grant, text string, collection int64) (Imported, error) {
	lit, err := s.literature(ctx, a)
	if err != nil {
		return Imported{}, err
	}
	ids, rest := ncbi.FindList(text)
	out := Imported{Format: "identifiers", IDs: []int64{}, Problems: []string{}}
	for _, r := range rest {
		out.problem(r + ": not a PMID, PMCID or DOI")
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
	var recs []NewRecord
	if len(pmids) > 0 {
		got, err := lit.Records(ctx, pmids)
		if err != nil {
			return Imported{}, err
		}
		found := map[string]bool{}
		for _, r := range got {
			found[r.PMID] = true
			recs = append(recs, fromPubMed(r))
		}
		for _, p := range pmids {
			if !found[p] {
				out.problem("PMID " + p + ": not in PubMed")
			}
		}
	}
	for _, d := range dois {
		it, err := lit.DOI(ctx, d)
		if err != nil {
			out.problem(d + ": " + litError(err))
			continue
		}
		recs = append(recs, NewRecord{CSL: it})
	}
	added, dup, err := s.addRecords(ctx, a, g, recs, collection)
	if err != nil {
		return Imported{}, err
	}
	out.IDs, out.Added, out.Duplicates = added, len(added), dup
	return out, nil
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

// addRecords adds records that are not already in the library and
// returns the ids of the added ones and how many were duplicates.
func (s *Service) addRecords(ctx context.Context, a Actor, g Grant, recs []NewRecord, collection int64) ([]int64, int, error) {
	idx, err := s.dupIndexOf(ctx, g.Library)
	if err != nil {
		return nil, 0, err
	}
	dup := 0
	var rows []newRow
	for i, r := range recs {
		if err := checkItem(&r.CSL); err != nil {
			continue
		}
		k := keysOf(r.CSL)
		if idx.find(k) != 0 {
			dup++
			continue
		}
		idx.add(-int64(i)-1, k)
		r.Collection = collection
		rows = append(rows, newRow{rec: r})
	}
	var added []int64
	err = s.tx(ctx, func(q *store.Queries) error {
		added, err = s.insertMany(ctx, q, g.Library, a.ID, rows)
		return err
	})
	return added, dup, err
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
		if id := idx.find(k); id != 0 {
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
		rows = append(rows, newRow{rec: nr})
		fresh = append(fresh, len(out))
		out = append(out, AddedPaper{PMID: r.PMID})
	}
	err = s.tx(ctx, func(q *store.Queries) error {
		ids, err := s.insertMany(ctx, q, g.Library, a.ID, rows)
		for j, i := range fresh {
			if err == nil {
				out[i].ID = ids[j]
			}
		}
		return err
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
