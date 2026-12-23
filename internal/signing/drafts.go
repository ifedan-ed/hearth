package signing

// Drafts: a signing request being prepared and not yet sent, saved as its
// owner works on the request screen so they can leave and come back to
// it exactly as they left it (Maintainer, 2026-12-10).
//
// A draft is the screen's state, not a request: signers as typed so far
// (an address half written, a placeholder's label), every placed field
// with the screen's own marks (unassigned boxes, the party the document
// named, whether the field still follows the analysis), the order, the
// message, closing and reminders. It lives in its own table, so it has no
// signer rows: no links, no tokens, no inbox entries, no mail and no
// trail. Nobody but its owner can read it. Sending is the ordinary Create
// with the draft's id, which checks everything as for any request and
// removes the draft in the same transaction.

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/fault"
	"hearth/internal/fieldrules"
)

// DraftBody is what a draft keeps: the request screen's state.
type DraftBody struct {
	Ordered     bool          `json:"ordered"`
	Message     string        `json:"message" maxLength:"4000"`
	ExpiresDays int           `json:"expiresDays" minimum:"0" maximum:"365"`
	RemindDays  int           `json:"remindDays" minimum:"0" maximum:"60"`
	Signers     []DraftSigner `json:"signers" maxItems:"20"`
	// Fields: twice a request's limit, as unassigned boxes found in the
	// document are kept with the draft but never sent.
	Fields []DraftField `json:"fields" maxItems:"400"`
}

// DraftSigner is one signer as typed so far: not checked, since a draft
// may hold an address half written.
type DraftSigner struct {
	Placeholder bool   `json:"placeholder"`
	Hearth      bool   `json:"hearth"`
	Username    string `json:"username" maxLength:"100"`
	Name        string `json:"name" maxLength:"200"`
	Email       string `json:"email" maxLength:"320"`
	Verify      string `json:"verify" enum:"link,email_code,account"`
}

// DraftField is one placed field. Signer is the signer's index, or -1 for
// a box nobody has been given yet. Role is the party the document named
// for it; Auto, placed from the analysis and not changed since.
type DraftField struct {
	Signer int                    `json:"signer" minimum:"-1" maximum:"19"`
	Kind   string                 `json:"kind" enum:"signature,initials,date,name,text"`
	Box    PageBox                `json:"box"`
	Label  string                 `json:"label,omitempty" maxLength:"100"`
	Role   string                 `json:"role,omitempty" maxLength:"100"`
	Auto   bool                   `json:"auto,omitempty"`
	Rules  *fieldrules.FieldRules `json:"rules,omitempty"`
	Field  string                 `json:"field,omitempty" maxLength:"200"`
}

// NewSignDraft is a draft to save for the first time: the document and
// the screen's state.
type NewSignDraft struct {
	FileID int64     `json:"fileId"`
	Draft  DraftBody `json:"draft"`
}

// SignDraft is a saved draft. Draft is left out of the list.
type SignDraft struct {
	ID        int64      `json:"id"`
	FileID    int64      `json:"fileId"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
	Draft     *DraftBody `json:"draft,omitempty"`
}

// ErrDraftSigner: a field names a signer the draft does not have.
var ErrDraftSigner = fault.Invalid("bad_field", "A field names a signer that is not on the list")

// checkDraft refuses fields that name a signer not on the list (the
// API's schema holds every other limit).
func checkDraft(b DraftBody) error {
	for _, f := range b.Fields {
		if f.Signer >= len(b.Signers) {
			return ErrDraftSigner
		}
	}
	return nil
}

// SaveDraft keeps a new draft of a request for file in.FileID, which must
// be u's.
func (s *Service) SaveDraft(ctx context.Context, u User, in NewSignDraft) (SignDraft, error) {
	if err := checkDraft(in.Draft); err != nil {
		return SignDraft{}, err
	}
	node, err := s.fileByID(ctx, u.files(), in.FileID)
	if err != nil {
		return SignDraft{}, err
	}
	if !node.Perm.Has(files.PermShare) {
		return SignDraft{}, ErrNoShare
	}
	body, err := json.Marshal(in.Draft)
	if err != nil {
		return SignDraft{}, err
	}
	r, err := s.q.CreateSignDraft(ctx, store.CreateSignDraftParams{OwnerID: u.ID, FileID: node.ID, Name: node.Name, Body: body})
	if err != nil {
		return SignDraft{}, err
	}
	return toDraft(r)
}

// UpdateDraft replaces draft id's state. The document stays the one the
// draft was made for; its name is read again, as it may have been
// renamed meanwhile.
func (s *Service) UpdateDraft(ctx context.Context, u User, id int64, b DraftBody) (SignDraft, error) {
	if err := checkDraft(b); err != nil {
		return SignDraft{}, err
	}
	old, err := s.draft(ctx, u, id)
	if err != nil {
		return SignDraft{}, err
	}
	name := old.Name
	if node, err := s.fileByID(ctx, u.files(), old.FileID); err == nil {
		name = node.Name
	}
	body, err := json.Marshal(b)
	if err != nil {
		return SignDraft{}, err
	}
	r, err := s.q.UpdateSignDraft(ctx, store.UpdateSignDraftParams{ID: id, OwnerID: u.ID, Name: name, Body: body})
	if errors.Is(err, pgx.ErrNoRows) {
		return SignDraft{}, ErrNotFound
	}
	if err != nil {
		return SignDraft{}, err
	}
	return toDraft(r)
}

// Draft is one of u's drafts with its state.
func (s *Service) Draft(ctx context.Context, u User, id int64) (SignDraft, error) {
	r, err := s.draft(ctx, u, id)
	if err != nil {
		return SignDraft{}, err
	}
	return toDraft(r)
}

// Drafts lists u's drafts, the last changed first, without their state.
func (s *Service) Drafts(ctx context.Context, u User) ([]SignDraft, error) {
	rows, err := s.q.ListSignDrafts(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]SignDraft, len(rows))
	for i, r := range rows {
		out[i] = SignDraft{ID: r.ID, FileID: r.FileID, Name: r.Name, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	}
	return out, nil
}

// DeleteDraft removes one of u's drafts.
func (s *Service) DeleteDraft(ctx context.Context, u User, id int64) error {
	n, err := s.q.DeleteSignDraft(ctx, store.DeleteSignDraftParams{ID: id, OwnerID: u.ID})
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// draft reads one of u's drafts; anyone else's is not found.
func (s *Service) draft(ctx context.Context, u User, id int64) (store.SignDraft, error) {
	r, err := s.q.GetSignDraft(ctx, store.GetSignDraftParams{ID: id, OwnerID: u.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// toDraft is a stored draft as the API gives it, with its state.
func toDraft(r store.SignDraft) (SignDraft, error) {
	d := SignDraft{ID: r.ID, FileID: r.FileID, Name: r.Name, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	var b DraftBody
	if err := json.Unmarshal(r.Body, &b); err != nil {
		return d, err
	}
	d.Draft = &b
	return d, nil
}
