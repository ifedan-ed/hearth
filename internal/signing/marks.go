package signing

// A person's own signatures and initials: pictures they drew, typed in a
// script face, or uploaded (the browser draws all three into a PNG with a
// transparent background, so the server keeps one simple form). The
// default of each role is what signing offers first.

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// MaxMark is the largest signature picture accepted.
const MaxMark = 1 << 20

// maxMarks is how many signatures and initials one person keeps.
const maxMarks = 20

// SignatureMark is one saved signature or initials.
type SignatureMark struct {
	ID        int64     `json:"id"`
	Role      string    `json:"role" enum:"signature,initials"`
	Source    string    `json:"source" enum:"drawn,typed,image"`
	Default   bool      `json:"default"`
	CreatedAt time.Time `json:"createdAt"`
}

// NewSignatureMark is a signature to save.
type NewSignatureMark struct {
	Role   string `json:"role" enum:"signature,initials"`
	Source string `json:"source" enum:"drawn,typed,image"`
	// PNG is the picture (at most 1 MB, at most 2000 pixels a side).
	PNG []byte `json:"png"`
}

// Marks lists a person's signatures and initials.
func (s *Service) Marks(ctx context.Context, userID int64) ([]SignatureMark, error) {
	rows, err := s.q.ListSignatureMarks(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]SignatureMark, 0, len(rows))
	for _, r := range rows {
		out = append(out, SignatureMark{ID: r.ID, Role: r.Role, Source: r.Source, Default: r.IsDefault, CreatedAt: r.CreatedAt})
	}
	return out, nil
}

// checkPNG accepts only a real PNG picture of reasonable size: the bytes
// go into PDFs and to other people's browsers.
func checkPNG(data []byte) error {
	if len(data) == 0 || len(data) > MaxMark {
		return fault.Invalid("bad_picture", "The signature picture is empty or larger than 1 MB")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fault.Invalid("bad_picture", "The signature picture is not a PNG image")
	}
	if cfg.Width < 8 || cfg.Height < 8 || cfg.Width > 2000 || cfg.Height > 2000 {
		return fault.Invalid("bad_picture", "The signature picture must be 8 to 2000 pixels a side")
	}
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		return fault.Invalid("bad_picture", "The signature picture is damaged")
	}
	return nil
}

// AddMark saves a signature; the first of its role becomes the default.
func (s *Service) AddMark(ctx context.Context, userID int64, in NewSignatureMark) (SignatureMark, error) {
	if in.Role != "signature" && in.Role != "initials" {
		return SignatureMark{}, fault.Invalid("bad_role", "A signature or initials")
	}
	if in.Source != "drawn" && in.Source != "typed" && in.Source != "image" {
		return SignatureMark{}, fault.Invalid("bad_source", "Drawn, typed or an image")
	}
	if err := checkPNG(in.PNG); err != nil {
		return SignatureMark{}, err
	}
	if n, err := s.q.CountSignatureMarks(ctx, userID); err != nil {
		return SignatureMark{}, err
	} else if n >= maxMarks {
		return SignatureMark{}, fault.Conflict("too_many", "Remove a signature before adding another (20 at most)")
	}
	r, err := s.q.AddSignatureMark(ctx, store.AddSignatureMarkParams{UserID: userID, Role: in.Role, Source: in.Source, Png: in.PNG})
	if err != nil {
		return SignatureMark{}, err
	}
	return SignatureMark{ID: r.ID, Role: r.Role, Source: r.Source, Default: r.IsDefault, CreatedAt: r.CreatedAt}, nil
}

// MarkPNG is one of a person's pictures.
func (s *Service) MarkPNG(ctx context.Context, userID, id int64) ([]byte, error) {
	m, err := s.q.GetSignatureMark(ctx, store.GetSignatureMarkParams{ID: id, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return m.Png, err
}

// SetDefaultMark makes a signature the default of its role.
func (s *Service) SetDefaultMark(ctx context.Context, userID, id int64) error {
	n, err := s.q.SetDefaultSignatureMark(ctx, store.SetDefaultSignatureMarkParams{ID: id, UserID: userID})
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// DeleteMark removes a signature.
func (s *Service) DeleteMark(ctx context.Context, userID, id int64) error {
	n, err := s.q.DeleteSignatureMark(ctx, store.DeleteSignatureMarkParams{ID: id, UserID: userID})
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// markFor is the picture to sign with: the one named, or the default of
// role.
func (s *Service) markFor(ctx context.Context, userID, id int64, role string) ([]byte, error) {
	if id != 0 {
		return s.MarkPNG(ctx, userID, id)
	}
	m, err := s.q.DefaultSignatureMark(ctx, store.DefaultSignatureMarkParams{UserID: userID, Role: role})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoMark
	}
	return m.Png, err
}
