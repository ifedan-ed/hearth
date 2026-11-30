package references

import (
	"context"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// LinkedFile is a file in Files linked to a record (its PDF). A record in
// a team's library may link a file that only some members can open: for
// the others it shows as "not shared with you" (Visible false) and its
// name and path are left out.
type LinkedFile struct {
	ID      int64     `json:"id"`
	FileID  int64     `json:"fileId"`
	Visible bool      `json:"visible"`
	Name    string    `json:"name,omitempty"`
	Path    string    `json:"path,omitempty"`
	Mime    string    `json:"mime,omitempty"`
	Size    int64     `json:"size,omitempty"`
	Added   time.Time `json:"added"`
}

// itemFiles lists a record's files as the actor sees them.
func (s *Service) itemFiles(ctx context.Context, a Actor, item int64) ([]LinkedFile, error) {
	rows, err := s.q.RefFilesOfItem(ctx, item)
	if err != nil || len(rows) == 0 {
		return []LinkedFile{}, err
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.FileID
	}
	nodes, err := s.files.ByIDs(ctx, a.FileUser(), ids)
	if err != nil {
		return nil, err
	}
	seen := map[int64]int{}
	for i, n := range nodes {
		seen[n.ID] = i
	}
	out := make([]LinkedFile, len(rows))
	for i, r := range rows {
		out[i] = LinkedFile{ID: r.ID, FileID: r.FileID, Added: r.CreatedAt}
		if j, ok := seen[r.FileID]; ok {
			n := nodes[j]
			out[i].Visible, out[i].Name, out[i].Path, out[i].Mime, out[i].Size = true, n.Name, n.Path, n.Mime, n.Size
		}
	}
	return out, nil
}

// LinkFile links a file the actor can see (by its path in their Files) to
// a record. Nothing is copied: the file keeps its own sharing.
func (s *Service) LinkFile(ctx context.Context, a Actor, g Grant, item int64, path string) (LinkedFile, error) {
	n, err := s.files.Stat(ctx, a.FileUser(), path)
	if err != nil {
		return LinkedFile{}, err
	}
	if n.IsDir {
		return LinkedFile{}, fault.Invalid("references_folder", "Choose a file, not a folder")
	}
	if lib, err := s.q.RefItemLibrary(ctx, item); err != nil || lib.LibraryID != g.Library {
		return LinkedFile{}, ErrNotFound
	}
	r, err := s.q.RefLinkFile(ctx, store.RefLinkFileParams{ItemID: item, FileID: n.ID, AddedBy: &a.ID})
	if err != nil {
		return LinkedFile{}, err
	}
	return LinkedFile{ID: r.ID, FileID: n.ID, Visible: true, Name: n.Name, Path: n.Path, Mime: n.Mime, Size: n.Size, Added: r.CreatedAt}, nil
}

// UnlinkFile removes a link (the file stays in Files).
func (s *Service) UnlinkFile(ctx context.Context, id int64) error {
	return s.q.RefUnlinkFile(ctx, id)
}

// isPDF says whether a name or type is a PDF.
func isPDF(name, mime string) bool {
	return mime == "application/pdf" || strings.HasSuffix(strings.ToLower(name), ".pdf")
}
