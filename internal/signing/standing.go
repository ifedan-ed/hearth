package signing

// Whose file a request is about. A request keeps its own copy of the
// document, so it outlives the sender's access to the file: the sender's
// right to share is therefore asked again each time the document would go
// to someone (a signer added or named, an invitation, a reminder), and
// whoever the file belongs to sees the open requests on it and can cancel
// them.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/fault"
	"hearth/internal/files"
)

// ErrFileGone refuses new signers on a file that is not there any more:
// nobody can say whether it may still be shared.
var ErrFileGone = fault.Conflict("file_gone", "The file is no longer there, so nobody can be added")

// maySend: u may still send the file to others. One that has gone (deleted
// for good, or in the trash) does not stop what was already sent for it:
// ErrFileGone, which only new signers are refused for.
func (s *Service) maySend(ctx context.Context, u User, fileID int64) error {
	n, err := s.fileByID(ctx, u.files(), fileID)
	switch {
	case err == nil && n.Perm.Has(files.PermShare):
		return nil
	case err == nil:
		return ErrNoShare
	case !errors.Is(err, ErrNotFound):
		return err
	}
	e, err := s.q.GetEntryByID(ctx, fileID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && strings.HasPrefix(e.StorageKey, "trash:")) {
		return ErrFileGone
	}
	if err != nil {
		return err
	}
	return ErrNoShare
}

// stopped says that a request's invitations and reminders are not to go
// out: its sender may no longer share the file.
func (s *Service) stopped(ctx context.Context, sender, fileID int64) (bool, error) {
	u, err := s.userByID(ctx, sender)
	if err != nil {
		return false, err
	}
	err = s.maySend(ctx, u, fileID)
	if errors.Is(err, ErrNoShare) {
		return true, nil
	}
	if errors.Is(err, ErrFileGone) {
		err = nil
	}
	return false, err
}

// RequestOnFile is an open request someone else sent for a file of u's.
type RequestOnFile struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	File      string     `json:"file"`
	Sender    string     `json:"sender"`
	SentAt    *time.Time `json:"sentAt,omitempty"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	Signers   int64      `json:"signers"`
	Signed    int64      `json:"signed"`
}

// OnFilesOf lists the open requests other people sent for u's files, and
// for the files of spaces u manages.
func (s *Service) OnFilesOf(ctx context.Context, u User) ([]RequestOnFile, error) {
	rows, err := s.q.OthersRequestsOnFiles(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]RequestOnFile, len(rows))
	for i, r := range rows {
		out[i] = RequestOnFile{ID: r.ID, Name: r.Name, File: r.FileName, Sender: r.Sender, SentAt: r.SentAt, ExpiresAt: r.ExpiresAt,
			Signers: r.Signers, Signed: r.Signed}
	}
	return out, nil
}

// cancelOnFile is Cancel by whoever the file belongs to. They get the
// request's state alone: its signers, links and trail are the sender's.
func (s *Service) cancelOnFile(ctx context.Context, u User, id int64, c Client) (SignRequest, error) {
	list, err := s.OnFilesOf(ctx, u)
	if err != nil {
		return SignRequest{}, err
	}
	if !slices.ContainsFunc(list, func(r RequestOnFile) bool { return r.ID == id }) {
		return SignRequest{}, ErrNotFound
	}
	if err := s.close(ctx, id, "cancelled", u.name(), c, "by whoever the file belongs to"); err != nil {
		return SignRequest{}, err
	}
	r, err := s.q.GetSignRequest(ctx, id)
	return SignRequest{ID: r.ID, Name: r.Name, Status: r.Status, CreatedAt: r.CreatedAt, Signers: []RequestSigner{}}, err
}
