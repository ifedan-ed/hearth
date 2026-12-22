package conferences_test

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/auth/session"
	api "hearth/internal/conferenceapi"
	"hearth/internal/conferenceauth"
	"hearth/internal/conferences"
	"hearth/internal/testenv"
)

// Only external calls are emulated. Sessions, encryption, grant lookup,
// migrations, transactions and row-level exclusion use real test stores.
type provider struct {
	mu       sync.Mutex
	commands []command
	reply    func(context.Context, command) (api.Meeting, error)
}

type command struct {
	method   string
	kind     api.Provider
	id       string
	schedule api.Schedule
}

func (*provider) Exchange(_ context.Context, cfg api.OAuthConfig, _, _ string) (api.Tokens, error) {
	return api.Tokens{AccessToken: "test-access-" + string(cfg.Provider), RefreshToken: "test-refresh", Expiry: time.Now().Add(time.Hour)}, nil
}

func (*provider) Refresh(context.Context, api.OAuthConfig, string) (api.Tokens, error) {
	return api.Tokens{}, api.ErrAuth
}

func (*provider) Identity(_ context.Context, p api.Provider, _ string) (api.Host, error) {
	h := api.Host{Provider: p, UserID: "organiser", Email: "host@example.invalid"}
	if p != api.GoogleMeet {
		h.OrganizationID = "organisation"
	}
	return h, nil
}

func (p *provider) Create(ctx context.Context, kind api.Provider, token string, when api.Schedule) (api.Meeting, error) {
	return p.dispatch(ctx, token, command{"create", kind, "", when})
}

func (p *provider) Update(ctx context.Context, kind api.Provider, token, id string, when api.Schedule) (api.Meeting, error) {
	return p.dispatch(ctx, token, command{"update", kind, id, when})
}

func (p *provider) Delete(ctx context.Context, kind api.Provider, token, id string) error {
	_, err := p.dispatch(ctx, token, command{method: "delete", kind: kind, id: id})
	return err
}

func (p *provider) EndActiveConference(ctx context.Context, token, id string) error {
	_, err := p.dispatch(ctx, token, command{method: "end", kind: api.GoogleMeet, id: id})
	return err
}

func (p *provider) dispatch(ctx context.Context, token string, c command) (api.Meeting, error) {
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 46*time.Second || token != "test-access-"+string(c.kind) {
		return api.Meeting{}, api.ErrAuth
	}
	p.mu.Lock()
	p.commands = append(p.commands, c)
	p.mu.Unlock()
	if p.reply != nil {
		return p.reply(ctx, c)
	}
	m := meeting(c.kind)
	if c.method == "update" && c.kind == api.Zoom {
		m.JoinURL = ""
	}
	return m, nil
}

func meeting(p api.Provider) api.Meeting {
	switch p {
	case api.GoogleMeet:
		return api.Meeting{ID: "spaces/Qwerty123", JoinURL: "https://meet.google.com/abc-defg-hij"}
	case api.Zoom:
		return api.Meeting{ID: "98765432101", JoinURL: "https://us02web.zoom.us/j/98765432101?pwd=visitorPass"}
	case api.Webex:
		return api.Meeting{ID: "0123456789abcdef0123456789abcdef", JoinURL: "https://example.webex.com/example/j.php?MTID=m0123456789abcdef0123456789abcdef"}
	default:
		return api.Meeting{ID: "Team_Meeting+1=", JoinURL: "https://teams.microsoft.com/meet/1234567890?p=visitorPass"}
	}
}

func (p *provider) calls() []command {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.commands)
}

// world opens independent workers against one database and provider.
type world struct {
	deps  conferenceauth.Deps
	auth  *conferenceauth.Service
	s     *conferences.Service
	p     *provider
	owner *session.Session
}

func setup(t *testing.T) *world {
	t.Helper()
	w := &world{p: &provider{}}
	w.deps = conferenceauth.Deps{Pool: testenv.Postgres(t), KV: testenv.Valkey(t), Client: w.p, MasterKey: bytes.Repeat([]byte{7}, 32)}
	w.deps.Sessions = session.NewStore(w.deps.KV, time.Hour, 24*time.Hour, time.Hour)
	for _, p := range []api.Provider{api.GoogleMeet, api.Zoom, api.Teams, api.Webex} {
		w.deps.Registrations = append(w.deps.Registrations, api.OAuthConfig{
			Provider: p, ClientID: "test-client", ClientSecret: "test-secret", RedirectURL: "https://hearth.example/provider/" + string(p),
		})
	}
	w.s, w.auth = worker(t, w.deps)
	var id int64
	err := w.deps.Pool.QueryRow(t.Context(), `INSERT INTO users (username, kind, password_hash, webauthn_handle)
		VALUES ('owner','user','x',sha256('owner'::bytea)) RETURNING id`).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	_, w.owner, err = w.deps.Sessions.Create(t.Context(), id, session.Full, session.SigninPassword, "127.0.0.1", "fixture", false)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func worker(t *testing.T, d conferenceauth.Deps) (*conferences.Service, *conferenceauth.Service) {
	t.Helper()
	auth, err := conferenceauth.New(d)
	if err != nil {
		t.Fatal(err)
	}
	s, err := conferences.New(d.Pool, auth, d.MasterKey)
	if err != nil {
		t.Fatal(err)
	}
	return s, auth
}

func (w *world) connect(t *testing.T, p api.Provider) conferenceauth.Binding {
	t.Helper()
	u, err := w.auth.Begin(t.Context(), w.owner, p)
	if err != nil {
		t.Fatal(err)
	}
	link, err := url.Parse(u)
	if err != nil {
		t.Fatal("bad sign-in URL")
	}
	conn, err := w.auth.Finish(t.Context(), w.owner, p, link.Query().Get("state"), "fixture-code")
	if err != nil {
		t.Fatal(err)
	}
	return conferenceauth.Binding{OwnerID: w.owner.UserID, Provider: p, ConnectionID: conn.ID}
}

// Use the same insert for a booking's immediate schedule, a calendar's
// placeholder, and an uncommitted reservation that must disappear.
type queryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func insert(t *testing.T, q queryer, b conferenceauth.Binding, bounded bool) conferences.Ref {
	t.Helper()
	ref := conferences.Ref{Binding: b}
	err := q.QueryRow(t.Context(), `WITH room AS (
		INSERT INTO talk_rooms (kind,name,created_by,members,standard,rotate)
		VALUES ('meeting','Review',$1,0,true,false) RETURNING id
	)
	INSERT INTO talk_meetings (token,room_id,owner_id,title,starts_at,ends_at,expires_at,conference_provider,conference_connection_id)
	SELECT left(replace(gen_random_uuid()::text,'-',''),22),room.id,$1,'Review',now()+interval '1 day',
		CASE WHEN $4::boolean THEN now()+interval '25 hours' END,
		CASE WHEN $4::boolean THEN now()+interval '26 hours' END,$2,$3 FROM room
	RETURNING id,conference_revision`, b.OwnerID, string(b.Provider), b.ConnectionID, bounded).Scan(&ref.MeetingID, &ref.Revision)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func (w *world) edit(t *testing.T, ref conferences.Ref, assignments string) conferences.Ref {
	t.Helper()
	err := w.deps.Pool.QueryRow(t.Context(), "UPDATE talk_meetings SET "+assignments+" WHERE id=$1 RETURNING conference_revision", ref.MeetingID).Scan(&ref.Revision)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func (w *world) exec(t *testing.T, stmt string, args ...any) {
	t.Helper()
	tag, err := w.deps.Pool.Exec(t.Context(), stmt, args...)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("fixture write affected %d rows: %v", tag.RowsAffected(), err)
	}
}

func (w *world) due(t *testing.T, ref conferences.Ref) {
	t.Helper()
	w.exec(t, `UPDATE conference_occurrences SET due_at=now()-interval '1 second'
		WHERE meeting_id=$1 AND due_at IS NOT NULL`, ref.MeetingID)
}

func work(t *testing.T, s *conferences.Service, want int) {
	t.Helper()
	if n, err := s.Work(t.Context(), 8); err != nil || n != want {
		t.Fatalf("processed %d, want %d: %v", n, want, err)
	}
}

func state(t *testing.T, s *conferences.Service, ref conferences.Ref, want conferences.State) {
	t.Helper()
	got, err := s.Status(t.Context(), ref)
	if err != nil || got != want {
		t.Fatalf("got %s, want %s: %v", got, want, err)
	}
	link, err := s.GuestURL(t.Context(), ref)
	if want == conferences.Ready {
		if err != nil || link != meeting(ref.Binding.Provider).JoinURL {
			t.Fatal("missing or incorrect guest link")
		}
		return
	}
	refusal := conferences.ErrUnavailable
	if want == conferences.Pending {
		refusal = conferences.ErrPending
	}
	if link != "" || !errors.Is(err, refusal) {
		t.Fatalf("guest access in state %s: %v", got, err)
	}
}
