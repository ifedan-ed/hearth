package notes

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"

	"hearth/internal/files"
	"hearth/internal/notes/doc"
	"hearth/internal/notes/importer"
)

// Pages written by an importer that runs again and again (the Nextcloud
// importer, internal/ncimport): unlike an export file, which is read once
// into a new notebook, the same notes come back changed, and each must
// update its own page, never a page the person has since changed.

// ImportedPage is such a page: its id, and its file right after writing.
type ImportedPage struct {
	ID     string
	FileID int64
	Path   string
	ETag   string
}

// ImportedPageNow is the page with this id as it is now (ErrNotFound when
// it is gone).
func (s *Service) ImportedPageNow(ctx context.Context, u files.User, id string) (ImportedPage, error) {
	_, n, err := s.pageAt(ctx, u, id)
	if err != nil {
		return ImportedPage{}, err
	}
	return ImportedPage{ID: id, FileID: n.ID, Path: n.Path, ETag: n.ETag}, nil
}

// PutImportedPage writes p into notebook (the notebook's folder in u's
// Files), in the section p names, made when missing. With prev nil it is
// a new page. Otherwise it replaces prev's page, which must be as the
// importer left it (its file's etag still prev.ETag; ErrChanged if not):
// the content, title and section follow p; the id and creation date
// stay. mtime is the file's time.
func (s *Service) PutImportedPage(ctx context.Context, u files.User, notebook string, p importer.Page, mtime time.Time, prev *ImportedPage) (ImportedPage, error) {
	sec := notebook + "/" + sectionName(p.Section)
	if _, err := s.files.Mkdir(ctx, u, sec); err != nil && !errors.Is(err, files.ErrExists) {
		return ImportedPage{}, err
	}
	if prev != nil {
		p.ID = prev.ID
	}
	d, meta, err := s.importedDoc(ctx, u, notebook, p)
	if err != nil {
		return ImportedPage{}, err
	}
	if prev == nil {
		id, n, err := s.writeNewPage(ctx, u, sec, p.Title, meta, d, mtime)
		if err != nil {
			return ImportedPage{}, err
		}
		return ImportedPage{ID: id, FileID: n.ID, Path: n.Path, ETag: n.ETag}, nil
	}
	row, n, err := s.pageAt(ctx, u, prev.ID)
	if err != nil {
		return ImportedPage{}, err
	}
	if n.ETag != prev.ETag {
		return ImportedPage{}, ErrChanged
	}
	meta.Created = row.CreatedAt.UTC().Truncate(time.Second)
	saving := context.WithValue(ctx, savingKey{}, prev.ID)
	// A new title or category: the file moves first, to a free name.
	if name := pageFileName(p.Title); path.Dir(n.Path) != sec || !strings.EqualFold(n.Name, name) {
		_, children, err := s.files.List(ctx, u, sec)
		if err != nil {
			return ImportedPage{}, err
		}
		taken := map[string]bool{}
		for _, c := range children {
			taken[strings.ToLower(c.Name)] = true
		}
		if n, _, err = s.files.Move(saving, u, n.Path, freePath(sec, name, func(x string) bool { return taken[x] }), false, nil); err != nil {
			return ImportedPage{}, err
		}
	}
	content := doc.Render(meta, d)
	wn, _, err := s.files.Write(saving, u, n.Path, strings.NewReader(string(content)), int64(len(content)),
		files.WriteOptions{IfMatch: n.ETag, MTime: mtime})
	if errors.Is(err, files.ErrPrecondition) {
		return ImportedPage{}, ErrChanged
	}
	if err != nil {
		return ImportedPage{}, err
	}
	uid := u.ID
	e, err := s.fileEntry(ctx, wn)
	if err != nil {
		return ImportedPage{}, err
	}
	if _, err := s.indexDoc(ctx, e, meta, d, &uid); err != nil {
		return ImportedPage{}, err
	}
	return ImportedPage{ID: prev.ID, FileID: wn.ID, Path: wn.Path, ETag: wn.ETag}, nil
}
