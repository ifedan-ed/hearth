package office

import (
	"context"
	"io"

	"hearth/internal/files"
)

// A reader of a space's library under content approval opens a document at
// its approved version: not the file as it is now, which may hold a draft
// nobody has approved. Spaces decides which version that is, each time the
// engine asks, so the reader never gets the draft's bytes and never joins
// the editors' session: the engine keys a document opened to read by its
// id and time (its wopiClient's createDocId), and approvedTime keeps that
// time apart from every draft's.

// ApprovedFiles finds and reads approved versions (internal/spaces, wired
// by internal/app).
type ApprovedFiles interface {
	// ApprovedFile is the file as u is shown it, or files.ErrNotFound when
	// u reaches it some other way or not at all.
	ApprovedFile(ctx context.Context, u files.User, id int64) (files.Node, error)
	// OpenApproved reads that version; its node is what was opened.
	OpenApproved(ctx context.Context, u files.User, id int64) (io.ReadCloser, files.Node, error)
}

// SetApproved wires in the approved versions. Called at start-up only.
func (s *Service) SetApproved(a ApprovedFiles) { s.approved = a }

// approvedNode is the approved version of a file for u.
func (s *Service) approvedNode(ctx context.Context, u files.User, id int64) (files.Node, error) {
	if s.approved == nil {
		return files.Node{}, files.ErrNotFound
	}
	return s.approved.ApprovedFile(ctx, u, id)
}
