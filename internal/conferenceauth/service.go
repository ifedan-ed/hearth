// Package conferenceauth manages a member's delegated meeting accounts.
// The scheduler supplies the original owner, provider and connection ID
// for each occurrence. Only this package hands tokens to conferenceapi.
package conferenceauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/auth/session"
	"hearth/internal/conferenceapi"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/secretbox"
)

// Refusals contain no provider replies, sign-in state or credentials.
var (
	ErrUnavailable  = fault.New(400, "conference_unavailable", "This meeting provider is unavailable.")
	ErrState        = fault.New(400, "conference_state", "Start the sign-in again in the original browser.")
	ErrDisconnected = fault.New(404, "conference_disconnected", "This meeting connection is unavailable.")
	ErrHost         = fault.New(409, "conference_host", "Sign in with the original meeting account.")
	ErrReconnect    = fault.New(409, "conference_reconnect", "Connect this meeting account again.")
	ErrBusy         = fault.New(409, "conference_busy", "The meeting connection changed. Try again.")
	errConfig       = errors.New("invalid meeting connection settings")
)

const (
	ready      = "ready"
	refreshing = "refreshing"
	checking   = "checking"
	reconnect  = "reconnect"
)

// Client is the fixed-endpoint provider client. Its errors are sanitised at
// the HTTP boundary. Tests substitute a provider without using the network.
type Client interface {
	Exchange(context.Context, conferenceapi.OAuthConfig, string, string) (conferenceapi.Tokens, error)
	Refresh(context.Context, conferenceapi.OAuthConfig, string) (conferenceapi.Tokens, error)
	Identity(context.Context, conferenceapi.Provider, string) (conferenceapi.Host, error)
	Create(context.Context, conferenceapi.Provider, string, conferenceapi.Schedule) (conferenceapi.Meeting, error)
	Update(context.Context, conferenceapi.Provider, string, string, conferenceapi.Schedule) (conferenceapi.Meeting, error)
	Delete(context.Context, conferenceapi.Provider, string, string) error
	EndActiveConference(context.Context, string, string) error
}

// Deps are server-side dependencies. An empty set of registrations enables
// no provider, but an owner can still remove a previous connection.
type Deps struct {
	Pool          *pgxpool.Pool
	KV            valkey.Client
	Sessions      *session.Store
	MasterKey     []byte                      `json:"-"`
	Registrations []conferenceapi.OAuthConfig `json:"-"`
	Client        Client
}

func (Deps) String() string   { return "meeting connection settings" }
func (Deps) GoString() string { return "meeting connection settings" }

// Service shares no in-process credential cache. A disconnect or rotation
// on any instance takes effect on the next meeting operation everywhere.
type Service struct {
	q                        *store.Queries
	kv                       valkey.Client
	sessions                 *session.Store
	client                   Client
	regs                     map[conferenceapi.Provider]registration
	access, refresh, pending *secretbox.Box
}

func (*Service) String() string   { return "meeting connection service" }
func (*Service) GoString() string { return "meeting connection service" }

// registration binds a connection to one installation's OAuth app. A
// rotation of the app secret leaves the public registration unchanged.
type registration struct {
	cfg conferenceapi.OAuthConfig
	id  string
}

// New validates all registrations locally. Distinct callbacks let the
// receiving route select the expected provider independently of state.
func New(d Deps) (*Service, error) {
	if d.Pool == nil || d.KV == nil || d.Sessions == nil {
		return nil, errConfig
	}
	s := &Service{
		q: store.New(d.Pool), kv: d.KV, sessions: d.Sessions, client: d.Client,
		regs: make(map[conferenceapi.Provider]registration),
	}
	if s.client == nil {
		s.client = conferenceapi.New()
	}
	callbacks := make(map[string]bool)
	for _, cfg := range d.Registrations {
		if _, ok := s.regs[cfg.Provider]; ok || callbacks[cfg.RedirectURL] || cfg.Validate() != nil {
			return nil, errConfig
		}
		callbacks[cfg.RedirectURL] = true
		s.regs[cfg.Provider] = registration{cfg, digest(string(cfg.Provider), cfg.ClientID, cfg.RedirectURL)}
	}
	var err error
	if s.access, err = purposeBox(d.MasterKey, "access_sealed"); err != nil {
		return nil, err
	}
	if s.refresh, err = purposeBox(d.MasterKey, "refresh_sealed"); err != nil {
		return nil, err
	}
	if s.pending, err = purposeBox(d.MasterKey, "pending"); err != nil {
		return nil, err
	}
	return s, nil
}

func randomID() string {
	var raw [32]byte
	_, _ = rand.Read(raw[:])
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

// validID accepts just the canonical form emitted by randomID, before a
// caller-supplied path or sign-in state can reach either store.
func validID(id string) bool {
	if len(id) != 43 {
		return false
	}
	var raw [32]byte
	n, err := base64.RawURLEncoding.Strict().Decode(raw[:], []byte(id))
	return err == nil && n == len(raw)
}

func digest(values ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(values, "\x00")))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Connection is all that host settings need. Only the email label is for
// display. The immutable provider account IDs remain with the service.
type Connection struct {
	ID       string                 `json:"id"`
	Provider conferenceapi.Provider `json:"provider"`
	Email    string                 `json:"email,omitempty"`
	Status   string                 `json:"status"`
}

// Settings is the part of the service that does not need a registered
// client or any key material.
type Settings interface {
	List(context.Context, int64) ([]Connection, error)
	Disconnect(context.Context, int64, conferenceapi.Provider, string) error
}

// DisabledSettings lets a person remove saved credentials after the last
// provider was switched off. Every connection is marked unavailable.
func DisabledSettings(pool *pgxpool.Pool) Settings {
	return &Service{q: store.New(pool)}
}

// List never reads the sealed columns or contacts a provider. The caller
// supplies the signed-in member's own ID.
func (s *Service) List(ctx context.Context, userID int64) ([]Connection, error) {
	rows, err := s.q.ConferenceList(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Connection, 0, len(rows))
	for _, r := range rows {
		p := conferenceapi.Provider(r.Provider)
		status := r.Status
		if s.regs[p].id != r.Registration {
			status = "unavailable"
		} else if (status == refreshing || status == checking) && time.Since(r.UpdatedAt) >= time.Minute {
			// A cancelled refresh may have saved the new credentials
			// before checking the host. A busy worker can still verify
			// them. Offer the same host a way back after a stalled check
			// without forcing a disconnect that strands their meetings.
			status = reconnect
		}
		out = append(out, Connection{ID: r.ID, Provider: p, Email: r.Email, Status: status})
	}
	return out, nil
}

// Disconnect removes Hearth's local credentials. It does not delete
// meetings at the provider or move existing occurrences to another grant.
func (s *Service) Disconnect(ctx context.Context, userID int64, p conferenceapi.Provider, id string) error {
	if !validID(id) || len(conferenceapi.Scopes(p)) == 0 {
		return ErrDisconnected
	}
	n, err := s.q.ConferenceDisconnect(ctx, store.ConferenceDisconnectParams{ID: id, UserID: userID, Provider: string(p)})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrDisconnected
	}
	return nil
}
