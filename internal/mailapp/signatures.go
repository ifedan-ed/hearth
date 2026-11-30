package mailapp

// Signatures and the composer's defaults (docs/design.md, "Mail:
// signatures and the composer"; decisions.md, 2026-11-27).
//
// Hearth keeps one signature per sending address of each mailbox, with
// when it is added (new mail, replies and forwards) and where (above or
// below the quoted message). They live here rather than on the mail
// server: an IMAP or Gmail mailbox has nowhere to keep them, and a JMAP
// identity has no place for the choices. A server's own signature is
// copied in once (AdoptSignature), the first time the web app sees an
// address with no row, so the one source from then on is Hearth's.
//
// Pictures in a signature are stored here too and served to the person's
// own pages; the web app sends each inside every message as an inline
// part (cid:), which Gmail, Outlook and Apple Mail all show without
// fetching anything remote.

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// EventSignatures: a person's signatures changed; their other tabs
// read them again.
const EventSignatures = "mail.signatures"

// Signature is the signature of one sending address of a mailbox. HTML
// empty: the person removed it.
type Signature struct {
	Account int64  `json:"account"`
	Email   string `json:"email"`
	HTML    string `json:"html"`
	// OnNew and OnReply: added to new messages, to replies and forwards.
	OnNew   bool `json:"onNew"`
	OnReply bool `json:"onReply"`
	// Position: above or below the quoted message in a reply or forward.
	Position string    `json:"position" enum:"above,below"`
	Updated  time.Time `json:"updated"`
}

// ComposeFonts are the fonts the composer offers, by the names the web
// app uses (web/src/screens/mail/core/formats.ts FONTS: the same list).
var ComposeFonts = []string{"sans", "serif", "fixed", "wide", "narrow", "arial", "calibri", "comic", "garamond", "georgia", "tahoma", "times", "trebuchet", "verdana"}

// ComposeSizes are the text sizes the composer offers, in points
// (formats.ts SIZES: the same list).
var ComposeSizes = []int16{8, 9, 10, 11, 12, 14, 16, 18, 20, 24, 28, 36, 48}

const (
	// signatureMax: a signature's HTML. Pictures are stored apart, so
	// this is text and formatting only, generous for a long one.
	signatureMax = 64 << 10
	// SignaturePictureMax: one picture, after the web app has scaled it
	// to the size it is shown at.
	SignaturePictureMax = 1 << 20
	// signaturePicturesMax: pictures one person may keep at once.
	signaturePicturesMax = 100
)

var (
	ErrSignatureTooBig = fault.New(413, "signature_too_big", "The signature is too long")
	ErrBadSignature    = fault.New(400, "bad_signature", "Not a signature for one of your addresses")
	ErrBadPicture      = fault.New(415, "bad_picture", "Use a PNG, JPEG, GIF or WebP picture")
	ErrPictureTooBig   = fault.New(413, "picture_too_big", "The picture is larger than 1 MB")
	ErrTooManyPictures = fault.New(409, "too_many_pictures", "Too many signature pictures")
	ErrNoPicture       = fault.New(404, "no_picture", "No such picture")
	ErrBadComposeFont  = fault.New(400, "bad_compose_font", "Choose one of the fonts and sizes")
)

// picturePath is how a signature's HTML refers to a stored picture
// (served by GET /api/v1/mail/signature-pictures/{id}).
var picturePath = regexp.MustCompile(`/api/v1/mail/signature-pictures/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`)

// Signatures lists the person's signatures, every mailbox's.
func (s *Service) Signatures(ctx context.Context, u User) ([]Signature, error) {
	rows, err := store.New(s.pool).MailSignatures(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Signature, len(rows))
	for i, r := range rows {
		out[i] = Signature{Account: r.AccountID, Email: r.Email, HTML: r.Html, OnNew: r.OnNew, OnReply: r.OnReply, Position: r.Position, Updated: r.UpdatedAt}
	}
	return out, nil
}

// checkSignature normalises the address and refuses what cannot be
// stored.
func checkSignature(sig *Signature) error {
	sig.Email = strings.ToLower(strings.TrimSpace(sig.Email))
	if sig.Email == "" || len(sig.Email) > 254 || !strings.Contains(sig.Email, "@") {
		return ErrBadSignature
	}
	if len(sig.HTML) > signatureMax {
		return ErrSignatureTooBig
	}
	if sig.Position != "above" && sig.Position != "below" {
		return ErrBadSignature
	}
	return nil
}

// SaveSignature stores the signature of one of the person's addresses
// and lets go of the pictures none of their signatures uses any more.
func (s *Service) SaveSignature(ctx context.Context, u User, sig Signature) (Signature, error) {
	if err := checkSignature(&sig); err != nil {
		return Signature{}, err
	}
	q := store.New(s.pool)
	n, err := q.SaveMailSignature(ctx, store.SaveMailSignatureParams{AccountID: sig.Account, UserID: u.ID, Email: sig.Email, Html: sig.HTML,
		OnNew: sig.OnNew, OnReply: sig.OnReply, Position: sig.Position})
	if err != nil {
		return Signature{}, err
	}
	if n == 0 {
		return Signature{}, ErrNoAccount
	}
	if err := s.dropUnusedPictures(ctx, q, u.ID); err != nil {
		// The signature is saved; a picture left over is removed at the
		// next save.
		s.log.WarnContext(ctx, "mail: unused signature pictures not removed", "err", err)
	}
	s.announceSignatures(ctx, u.ID)
	all, err := s.Signatures(ctx, u)
	if err != nil {
		return Signature{}, err
	}
	for _, x := range all {
		if x.Account == sig.Account && x.Email == sig.Email {
			return x, nil
		}
	}
	return Signature{}, ErrNoAccount
}

// AdoptSignature copies a mail server's own signature of an address into
// Hearth, once: when the address already has a row (even an empty one,
// a signature removed), nothing changes. Reports whether it was copied.
func (s *Service) AdoptSignature(ctx context.Context, u User, sig Signature) (bool, error) {
	sig.Position = "above"
	if err := checkSignature(&sig); err != nil {
		return false, err
	}
	n, err := store.New(s.pool).AdoptMailSignature(ctx, store.AdoptMailSignatureParams{AccountID: sig.Account, UserID: u.ID, Email: sig.Email, Html: sig.HTML})
	if err != nil {
		return false, err
	}
	if n > 0 {
		s.announceSignatures(ctx, u.ID)
	}
	return n > 0, nil
}

// pictureTypes are the stored pictures' types: raster only, so nothing
// a picture holds can run (an SVG can carry script).
var pictureTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// AddSignaturePicture stores a picture for the person's signatures and
// returns its id. The type is read from the bytes, never taken from the
// request.
func (s *Service) AddSignaturePicture(ctx context.Context, u User, data []byte) (string, error) {
	if len(data) > SignaturePictureMax {
		return "", ErrPictureTooBig
	}
	mime := http.DetectContentType(data)
	if !slices.Contains(pictureTypes, mime) {
		return "", ErrBadPicture
	}
	q := store.New(s.pool)
	count, err := q.CountMailSignaturePictures(ctx, u.ID)
	if err != nil {
		return "", err
	}
	if count >= signaturePicturesMax {
		// Pictures left from signatures since changed may be what fills
		// the allowance; let them go and count again.
		if err := s.dropUnusedPictures(ctx, q, u.ID); err != nil {
			return "", err
		}
		if count, err = q.CountMailSignaturePictures(ctx, u.ID); err != nil {
			return "", err
		}
		if count >= signaturePicturesMax {
			return "", ErrTooManyPictures
		}
	}
	id := uuid.New()
	if err := q.AddMailSignaturePicture(ctx, store.AddMailSignaturePictureParams{ID: pgtype.UUID{Bytes: id, Valid: true}, UserID: u.ID, Mime: mime, Data: data}); err != nil {
		return "", err
	}
	return id.String(), nil
}

// SignaturePicture is one of the person's stored pictures.
func (s *Service) SignaturePicture(ctx context.Context, u User, id string) (mime string, data []byte, err error) {
	pid, err := uuid.Parse(id)
	if err != nil {
		return "", nil, ErrNoPicture
	}
	r, err := store.New(s.pool).MailSignaturePicture(ctx, store.MailSignaturePictureParams{ID: pgtype.UUID{Bytes: pid, Valid: true}, UserID: u.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, ErrNoPicture
	}
	if err != nil {
		return "", nil, err
	}
	return r.Mime, r.Data, nil
}

// dropUnusedPictures removes the person's pictures that no signature of
// theirs refers to (older than an hour: one just added waits for Save).
func (s *Service) dropUnusedPictures(ctx context.Context, q *store.Queries, userID int64) error {
	rows, err := q.MailSignatures(ctx, userID)
	if err != nil {
		return err
	}
	used := []string{}
	for _, r := range rows {
		for _, m := range picturePath.FindAllStringSubmatch(r.Html, -1) {
			used = append(used, m[1])
		}
	}
	_, err = q.DropUnusedMailSignaturePictures(ctx, store.DropUnusedMailSignaturePicturesParams{UserID: userID, Used: used})
	return err
}

// SetComposeFont stores the font and size the person writes in.
func (s *Service) SetComposeFont(ctx context.Context, u User, font string, size int16) error {
	if !slices.Contains(ComposeFonts, font) || !slices.Contains(ComposeSizes, size) {
		return ErrBadComposeFont
	}
	return store.New(s.pool).SetMailComposePrefs(ctx, store.SetMailComposePrefsParams{UserID: u.ID, ComposeFont: font, ComposeSize: size})
}

// announceSignatures tells the person's open tabs to read their
// signatures again.
func (s *Service) announceSignatures(ctx context.Context, userID int64) {
	if err := s.hub.Publish(context.WithoutCancel(ctx), []int64{userID}, nil, EventSignatures, accountEvent{At: time.Now()}); err != nil {
		s.log.WarnContext(ctx, "mail: signature change not announced", "err", err)
	}
}
