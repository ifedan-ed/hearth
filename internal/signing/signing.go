// Package signing is Hearth's document signing: people's own signatures (drawn, typed or an
// image), certificate signatures on PDFs (PAdES with a timestamp and
// long-term validation), signing requests sent to others with an order,
// reminders, an audit trail and a completion certificate, and verifying
// signed files.
//
// The PDF work itself is the PDF engine's (internal/pdfengine): this
// package decides who may sign what, with which certificate, and keeps
// the record. Certificates come from two places, one store each: a
// person's own (the PEM certificate, key and chain Office already keeps,
// internal/office) or one issued by Hearth's own signing certificate
// authority (ca.go).
package signing

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/auth/tries"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	hmail "hearth/internal/mail"
	"hearth/internal/notifications"
	"hearth/internal/office"
	"hearth/internal/pdfengine"
	"hearth/internal/secretbox"
	"hearth/internal/typst"
)

// MaxPDF is the largest PDF that can be signed or sent for signing.
const MaxPDF = 100 << 20

// Mailer sends mail (internal/mail); nil or disabled: no mail is sent and
// the owner shares the signing links themselves.
type Mailer interface {
	Enabled() bool
	Send(ctx context.Context, msg hmail.Message) error
}

// Jobs schedules work (internal/jobs): reminders and expiry.
type Jobs interface {
	Enqueue(ctx context.Context, kind, key string, payload any, runAt time.Time) (int64, error)
}

// Deps is what the service needs.
type Deps struct {
	Pool   *pgxpool.Pool
	Files  *files.Service
	Engine *pdfengine.Engine
	// Typst sets the signing records and production statements as PDFs
	// (typeset.go); without it a request cannot be completed.
	Typst     *typst.Engine
	Office    *office.Service
	Mailer    Mailer
	Notes     *notifications.Service
	Jobs      Jobs
	MasterKey []byte
	// Origin is Hearth's address (https://hearth.example.org): links in
	// mail, and the certificate authority's published addresses.
	Origin string
	Log    *slog.Logger
	// SystemRoots is the file of trusted root certificates (PEM) the
	// verify screen trusts besides Hearth's own authority ("" none).
	SystemRoots string
	// Tries holds back guessing of the codes mailed to signers (Hearth's
	// one count of wrong tries for every secret, internal/auth/tries).
	Tries *tries.Counter
	// Build names the running build in production statements
	// (observe.Release).
	Build string
	// Instance is the instance's name, from Theming, for the mails'
	// {instance} and "Sign in to" (nil: Hearth).
	Instance func(ctx context.Context) string
}

// Service is document signing.
type Service struct {
	d   Deps
	q   *store.Queries
	box *secretbox.Box
	// places are what place gives out (finish.go).
	places chan struct{}
	// now is the clock (tests move it).
	now func() time.Time
	// evidence gives revocation lists to add to every document's
	// validation data besides Hearth's own (SetEvidence).
	evidence func() [][]byte
	// qtspHTTP reaches the remote signing service (nil: the default client).
	qtspHTTP *http.Client
}

// New makes the service.
func New(d Deps) (*Service, error) {
	box, err := secretbox.New(d.MasterKey)
	if err != nil {
		return nil, err
	}
	return &Service{d: d, q: store.New(d.Pool), box: box, now: time.Now,
		places: make(chan struct{}, max(1, d.Pool.Config().MaxConns/4))}, nil
}

// SetMailer replaces the mailer (tests record what would be sent).
func (s *Service) SetMailer(m Mailer) { s.d.Mailer = m }

// SetEvidence adds revocation lists (DER) to every document's validation
// data: the tests' timestamp authority publishes its list nowhere the
// engine may fetch from, so the tests hand it over this way.
func (s *Service) SetEvidence(f func() [][]byte) { s.evidence = f }

// SetTypst replaces the Typst engine (nil: none). Tests take it away to
// make a request's closing work fail and see it finished later.
func (s *Service) SetTypst(e *typst.Engine) { s.d.Typst = e }

// Typst is the Typst engine records are set with.
func (s *Service) Typst() *typst.Engine { return s.d.Typst }

// SetClock replaces the clock (tests of expiry).
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// Refusals.
var (
	ErrNoEngine     = fault.New(503, "pdf_off", "Signing needs the PDF tools, which are not set up on this server")
	ErrNotPDF       = fault.Invalid("not_pdf", "Only PDF files can be signed")
	ErrNoShare      = fault.New(403, "no_permission", "You may not share this PDF, so you cannot ask others to sign it")
	ErrNoMark       = fault.Invalid("no_signature", "Add your signature first")
	ErrNoCert       = fault.Invalid("no_certificate", "You have no certificate of that kind yet")
	ErrNotFound     = fault.New(404, "not_found", "Not found")
	ErrNotYourTurn  = fault.Conflict("not_your_turn", "Others sign before you; you will be told when it is your turn")
	ErrClosed       = fault.New(410, "closed", "This signing request is no longer open")
	ErrAlreadyDone  = fault.Conflict("already_signed", "You have already answered this request")
	ErrConsent      = fault.Invalid("consent", "Agree to sign electronically first")
	ErrDraftOnly    = fault.Conflict("not_draft", "This request has been sent and can no longer be changed")
	ErrIncomplete   = fault.Invalid("incomplete", "Every signer needs at least one signature field")
	ErrMissingValue = fault.Invalid("missing_value", "Fill in every field")
)

// User is who acts: a signed-in person.
type User struct {
	ID          int64
	Username    string
	DisplayName string
	Email       string
	Guest       bool
}

func (u User) files() files.User { return files.User{ID: u.ID, Username: u.Username, Guest: u.Guest} }

// name is how a person is shown in signatures and the audit trail.
func (u User) name() string {
	if strings.TrimSpace(u.DisplayName) != "" {
		return u.DisplayName
	}
	return u.Username
}

// Client is where a request came from, for the audit trail.
type Client struct {
	IP        string
	UserAgent string
}

// readPDF reads a person's file, refusing anything that is not a PDF or
// is too large.
func (s *Service) readPDF(ctx context.Context, u files.User, path string) ([]byte, files.Node, error) {
	n, err := s.d.Files.Stat(ctx, u, path)
	if err != nil {
		return nil, files.Node{}, err
	}
	if n.IsDir || !strings.HasSuffix(strings.ToLower(n.Name), ".pdf") {
		return nil, files.Node{}, ErrNotPDF
	}
	if n.Size > MaxPDF {
		return nil, files.Node{}, fault.New(413, "too_large", "The PDF is larger than 100 MB")
	}
	r, n, err := s.d.Files.Read(ctx, u, path, 0, -1)
	if err != nil {
		return nil, files.Node{}, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, MaxPDF+1))
	if err != nil {
		return nil, files.Node{}, err
	}
	if len(data) < 5 || string(data[:5]) != "%PDF-" {
		return nil, files.Node{}, ErrNotPDF
	}
	return data, n, nil
}

// fileByID finds a person's file by its id.
func (s *Service) fileByID(ctx context.Context, u files.User, id int64) (files.Node, error) {
	nodes, err := s.d.Files.ByIDs(ctx, u, []int64{id})
	if err != nil {
		return files.Node{}, err
	}
	if len(nodes) == 0 {
		return files.Node{}, ErrNotFound
	}
	return nodes[0], nil
}

// userByID loads an account as the signing service needs it.
func (s *Service) userByID(ctx context.Context, id int64) (User, error) {
	row, err := s.q.GetUser(ctx, id)
	if err != nil {
		return User{}, err
	}
	u := User{ID: row.ID, Username: row.Username, DisplayName: row.DisplayName, Guest: row.Kind == "guest"}
	if row.Email != nil {
		u.Email = *row.Email
	}
	return u, nil
}
