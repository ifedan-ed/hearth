// Package typstbib keeps a Typst document's bibliography from the
// person's References library (docs/typst-v2.md, step 2): "Use my
// References library" writes a library's records, or one collection's,
// as a BibLaTeX file in the document's folder, and rewrites it when they
// have changed. The document cites them with @key and lists them with
// #bibliography("references.bib"), in any of typst's own styles or a CSL
// file, exactly as with a .bib file of its own: to typst it is one.
//
// Why a file and not a virtual one the compiler is handed: the file is
// what both compilers already read (the preview's worker through Files,
// the export's jail through its Source), it is shared, versioned and
// downloaded with the folder, and a co-author without access to the
// library still compiles the document from it.
//
// The file is refreshed as whoever opens the document, cites in it or
// exports it, with their own right to read the library; someone without
// it compiles the file as it was last written. Nothing is written when
// the records are unchanged (written holds the last file's SHA-256), so
// refreshing costs no new version.
package typstbib

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"path"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/references"
)

// Service keeps the bibliographies.
type Service struct {
	q     *store.Queries
	files *files.Service
	refs  *references.Service
}

// New returns the service.
func New(q *store.Queries, f *files.Service, r *references.Service) *Service {
	return &Service{q: q, files: f, refs: r}
}

// Bib is one kept bibliography file and its records' citation keys.
type Bib struct {
	ID         int64  `json:"id"`
	FileID     int64  `json:"fileId"`
	Name       string `json:"name" doc:"The file's name in the document's folder"`
	Library    int64  `json:"library"`
	Collection int64  `json:"collection,omitempty" doc:"0: the whole library"`
	// Keys are the records' citation keys by record id; empty when the
	// person may not read the library (the file is kept as it was).
	Keys     map[int64]string `json:"keys"`
	Readable bool             `json:"readable" doc:"Whether this person may read the library (and so refresh the file)"`
}

// Refusals.
var (
	ErrName   = fault.Invalid("bib_name", "The file name must end in .bib and have no folder in it")
	ErrExists = fault.Conflict("bib_exists", "A file of that name is in the folder already")
	ErrDoc    = fault.Invalid("not_typst", "Only a Typst document keeps a bibliography this way")
)

// MaxBib is the largest bibliography written (a library of tens of
// thousands of records; typst reads it on every compile).
const MaxBib = 32 << 20

// document is the .typ file id names, as u sees it.
func (s *Service) document(ctx context.Context, u files.User, id int64) (files.Node, error) {
	ns, err := s.files.ByIDs(ctx, u, []int64{id})
	if err != nil {
		return files.Node{}, err
	}
	if len(ns) == 0 {
		return files.Node{}, files.ErrNotFound
	}
	if ns[0].IsDir || !strings.EqualFold(path.Ext(ns[0].Name), ".typ") {
		return files.Node{}, ErrDoc
	}
	return ns[0], nil
}

// grant checks the actor may read the library (and that collection, when
// given, is in it).
func (s *Service) grant(ctx context.Context, a references.Actor, lib, coll int64) (references.Grant, error) {
	if coll > 0 {
		g, err := s.refs.Authorize(ctx, a, references.Target{Kind: references.OnCollection, ID: coll}, references.NeedRead)
		if err != nil {
			return g, err
		}
		if g.Library != lib {
			return g, fault.Invalid("bib_collection", "That collection is in another library")
		}
		return g, nil
	}
	return s.refs.Authorize(ctx, a, references.Target{Kind: references.OnLibrary, ID: lib}, references.NeedRead)
}

// Link starts keeping a bibliography for the document doc: the library's
// records (or the collection's) written as name in its folder. A file of
// that name must not be there yet, unless it is one Hearth keeps already
// (then it is pointed at the new library or collection).
func (s *Service) Link(ctx context.Context, u files.User, a references.Actor, doc, lib, coll int64, name string) (Bib, error) {
	if name == "" {
		name = "references.bib"
	}
	if strings.ContainsAny(name, "/\\\x00") || strings.HasPrefix(name, ".") || !strings.EqualFold(path.Ext(name), ".bib") || len(name) > 200 {
		return Bib{}, ErrName
	}
	n, err := s.document(ctx, u, doc)
	if err != nil {
		return Bib{}, err
	}
	g, err := s.grant(ctx, a, lib, coll)
	if err != nil {
		return Bib{}, err
	}
	data, keys, err := s.refs.Bibliography(ctx, g, coll)
	if err != nil {
		return Bib{}, err
	}
	if len(data) > MaxBib {
		return Bib{}, fault.New(413, "bib_too_large", "The library is too large for one bibliography file; pick a collection")
	}
	p := path.Join(path.Dir(n.Path), name)
	opt := files.WriteOptions{IfNoneMatch: "*"}
	if cur, err := s.files.Stat(ctx, u, p); err == nil {
		rows, err := s.q.TypstBibsByFiles(ctx, []int64{cur.ID})
		if err != nil {
			return Bib{}, err
		}
		if len(rows) == 0 {
			return Bib{}, ErrExists
		}
		opt = files.WriteOptions{}
	}
	out, _, err := s.files.Write(ctx, u, p, bytes.NewReader(data), int64(len(data)), opt)
	if err != nil {
		return Bib{}, err
	}
	sum := sha256.Sum256(data)
	var cp *int64
	if coll > 0 {
		cp = &coll
	}
	row, err := s.q.CreateTypstBib(ctx, store.CreateTypstBibParams{UserID: u.ID, FileID: out.ID, LibraryID: lib, CollectionID: cp, Written: sum[:]})
	if err != nil {
		return Bib{}, err
	}
	return Bib{ID: row.ID, FileID: out.ID, Name: name, Library: lib, Collection: coll, Keys: keys, Readable: true}, nil
}

// Refresh brings every kept bibliography in the document's folder up to
// date as this person, and returns them with their keys. One the person
// may not read is left as it is (Readable false); one whose file is gone
// is forgotten.
func (s *Service) Refresh(ctx context.Context, u files.User, a references.Actor, doc int64) ([]Bib, error) {
	n, err := s.document(ctx, u, doc)
	if err != nil {
		return nil, err
	}
	return s.RefreshFolder(ctx, u, a, path.Dir(n.Path))
}

// RefreshFolder is Refresh for a folder (the export's, before it
// compiles).
func (s *Service) RefreshFolder(ctx context.Context, u files.User, a references.Actor, dir string) ([]Bib, error) {
	_, kids, err := s.files.List(ctx, u, dir)
	if err != nil {
		return nil, err
	}
	byID := map[int64]files.Node{}
	ids := make([]int64, 0, len(kids))
	for _, k := range kids {
		if !k.IsDir && strings.EqualFold(path.Ext(k.Name), ".bib") {
			byID[k.ID] = k
			ids = append(ids, k.ID)
		}
	}
	out := []Bib{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.TypstBibsByFiles(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		k := byID[r.FileID]
		b := Bib{ID: r.ID, FileID: r.FileID, Name: k.Name, Library: r.LibraryID, Keys: map[int64]string{}}
		if r.CollectionID != nil {
			b.Collection = *r.CollectionID
		}
		g, err := s.grant(ctx, a, r.LibraryID, b.Collection)
		if err != nil {
			if f, ok := fault.As(err); ok && (f.Status == 403 || f.Status == 404) {
				out = append(out, b)
				continue
			}
			return nil, err
		}
		b.Readable = true
		data, keys, err := s.refs.Bibliography(ctx, g, b.Collection)
		if err != nil {
			return nil, err
		}
		b.Keys = keys
		sum := sha256.Sum256(data)
		if !bytes.Equal(sum[:], r.Written) && len(data) <= MaxBib {
			if _, _, err := s.files.Write(ctx, u, k.Path, bytes.NewReader(data), int64(len(data)), files.WriteOptions{}); err != nil {
				// A folder this person may read but not write, a file
				// somebody has locked, or no space left: the file stays as
				// it was, the keys are still right for citing.
				if !errors.Is(err, files.ErrForbidden) && !errors.Is(err, files.ErrLocked) && !errors.Is(err, files.ErrQuota) {
					return nil, err
				}
			} else if err := s.q.SetTypstBibWritten(ctx, store.SetTypstBibWrittenParams{ID: r.ID, Written: sum[:]}); err != nil {
				return nil, err
			}
		}
		out = append(out, b)
	}
	return out, nil
}

// Unlink stops keeping the bibliography id; the file stays as it is. Any
// person who may write the document's folder may stop it.
func (s *Service) Unlink(ctx context.Context, u files.User, id int64) error {
	r, err := s.q.TypstBib(ctx, id)
	if err != nil {
		return files.ErrNotFound
	}
	ns, err := s.files.ByIDs(ctx, u, []int64{r.FileID})
	if err != nil {
		return err
	}
	if len(ns) == 0 {
		return files.ErrNotFound
	}
	if !ns[0].Perm.Has(files.PermUpdate) {
		return files.ErrForbidden
	}
	return s.q.DeleteTypstBib(ctx, id)
}
