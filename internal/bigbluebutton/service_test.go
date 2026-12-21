package bigbluebutton

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/testenv"
)

// Keep the fake provider independent from Hearth's database. It may
// accept a delayed create even after Hearth cancelled the invitation.
type incarnation struct {
	id      string
	created int64
}

func (i *incarnation) xml() string {
	return fmt.Sprintf("<meetingID>%s</meetingID><internalMeetingID>%s</internalMeetingID><createTime>%d</createTime>", roomID, i.id, i.created)
}

type meetingWorld struct {
	pool     *pgxpool.Pool
	s        *Service
	owner    Visit
	member   int64
	remote   atomic.Pointer[incarnation]
	replace  atomic.Pointer[incarnation]
	requests atomic.Int32
	creates  atomic.Int32
	joins    atomic.Int32
	ends     atomic.Int32
	refuse   atomic.Bool
	people   chan url.Values
}

func newMeetingWorld(t *testing.T, before func(string)) *meetingWorld {
	t.Helper()
	ctx := t.Context()
	w := &meetingWorld{pool: testenv.Postgres(t), people: make(chan url.Values, 32)}
	client := provider(t, func(out http.ResponseWriter, r *http.Request, action string, query url.Values) {
		w.requests.Add(1)
		if action == "create" {
			// A second connection must already see a short opening lease.
			var reserved bool
			err := w.pool.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM bigbluebutton_cleanup
				WHERE room_id=$1 AND NOT issued AND due_at BETWEEN now() AND now()+interval '2 minutes')`, roomID).Scan(&reserved)
			if err != nil || !reserved || query.Get("maxParticipants") != "25" {
				t.Error("create without a visible opening lease or the authorised capacity", err)
			}
		}
		if before != nil {
			before(action)
		}
		current := w.remote.Load()
		switch action {
		case "getMeetingInfo":
			if current == nil {
				respond(out, missing)
			} else {
				respond(out, success+current.xml()+"<running>true</running>")
			}
		case "create":
			n := w.creates.Add(1)
			next := &incarnation{fmt.Sprintf("internal-%d", n), 1715261728000 + int64(n)}
			w.remote.CompareAndSwap(nil, next)
			respond(out, success+w.remote.Load().xml())
		case "join":
			if current == nil || query.Get("createTime") != strconv.FormatInt(current.created, 10) {
				t.Error("join did not identify this session")
				respond(out, missing)
				return
			}
			w.people <- query
			token := fmt.Sprintf("browser%d", w.joins.Add(1))
			if next := w.replace.Swap(nil); next != nil {
				w.remote.Store(next)
			}
			respond(out, joinReply(current.id, token, "https://"+r.Host+"/html5client/join?sessionToken="+token))
		case "end":
			w.ends.Add(1)
			if w.refuse.Load() {
				out.WriteHeader(http.StatusForbidden)
				return
			}
			if w.remote.Swap(nil) == nil {
				respond(out, missing)
				return
			}
			respond(out, success)
		default:
			t.Error("unexpected provider operation")
			http.NotFound(out, r)
		}
	})
	w.s = Connect(client, w.pool)
	account := func(name string) int64 {
		t.Helper()
		var id int64
		if err := w.pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle)
			VALUES ($1::text,'x',sha256(convert_to($1::text,'UTF8'))) RETURNING id`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	owner := account("organiser")
	w.member = account("participant")
	o := Occurrence{RoomID: roomID, ConnectionID: w.s.ConnectionID(), OwnerID: owner,
		Title: "Check in", Limit: 25, ExpiresAt: time.Now().Add(2 * time.Hour).UTC().Truncate(time.Microsecond)}
	w.owner = Visit{Occurrence: o, UserID: owner}
	room, err := w.s.q.TalkCreateMeetingRoom(ctx, store.TalkCreateMeetingRoomParams{Name: o.Title, CreatedBy: &owner})
	if err != nil {
		t.Fatal(err)
	}
	token := NewRoomID()[:22]
	w.exec(t, `INSERT INTO talk_meetings
		(token,room_id,owner_id,title,starts_at,ends_at,expires_at,bigbluebutton_connection_id,bigbluebutton_room_id)
		VALUES ($1,$2,$3,$4,now(),$5::timestamptz-interval '1 hour',$5,$6,$7)`,
		token, room, owner, o.Title, o.ExpiresAt, o.ConnectionID, o.RoomID)
	// Deliberately collide with the active owner's name and number.
	w.exec(t, `INSERT INTO talk_guests (id,room_id,name,token_hash,link)
		VALUES ($1,$2,'organiser',sha256('visitor'),$3)`, owner, room, token)
	return w
}

func (w *meetingWorld) exec(t *testing.T, statement string, args ...any) {
	t.Helper()
	tag, err := w.pool.Exec(t.Context(), statement, args...)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatal("expected to change one row", err)
	}
}

func grant(v Visit) Authorize {
	return func(context.Context) (Visit, error) { return v, nil }
}

func (w *meetingWorld) denied(t *testing.T, check Authorize) {
	t.Helper()
	if link, err := w.s.Join(t.Context(), check); link != "" || err == nil {
		t.Fatal("an unauthorised or stale browser session escaped")
	}
}

func (w *meetingWorld) join(t *testing.T, v Visit) url.Values {
	t.Helper()
	link, err := w.s.Join(t.Context(), grant(v))
	if err != nil || !strings.HasPrefix(link, w.s.client.origin+"/html5client/join?sessionToken=browser") {
		t.Fatal("missing temporary browser session", err)
	}
	select {
	case p := <-w.people:
		return p
	default:
		t.Fatal("reused another visitor's browser session")
		return nil
	}
}

func TestBigBlueButtonJoin(t *testing.T) {
	w := newMeetingWorld(t, nil)
	w.denied(t, nil)
	w.denied(t, func(context.Context) (Visit, error) { return Visit{}, fault.Forbidden })
	for _, change := range []func(*Visit){
		func(v *Visit) { v.UserID = 0 },
		func(v *Visit) { v.GuestID = v.UserID },
		func(v *Visit) { v.UserID = 9999 },
		func(v *Visit) { v.UserID = 0; v.GuestID = 9999; v.GuestName = "organiser" },
		func(v *Visit) { v.GuestID, v.UserID = v.UserID, 0; v.GuestName = "wrong" },
		func(v *Visit) { v.Occurrence.OwnerID = w.member },
		func(v *Visit) { v.Occurrence.Title = "obsolete" },
		func(v *Visit) { v.Occurrence.RoomID = NewRoomID() },
		func(v *Visit) { v.Occurrence.ConnectionID = "another server" },
		func(v *Visit) { v.Occurrence.ExpiresAt = time.Now().Add(-time.Hour) },
		func(v *Visit) { v.Occurrence.Limit = 0 },
	} {
		v := w.owner
		change(&v)
		w.denied(t, grant(v))
	}
	if w.requests.Load() != 0 {
		t.Fatal("an invalid visit reached the provider")
	}
	seen := map[string]bool{}
	for _, tt := range []struct {
		user, guest int64
		name, role  string
	}{
		{w.owner.UserID, 0, "organiser", "MODERATOR"},
		{w.member, 0, "participant", "VIEWER"},
		{0, w.owner.UserID, "organiser", "VIEWER"},
	} {
		v := w.owner
		v.UserID, v.GuestID, v.GuestName = tt.user, tt.guest, "organiser"
		p := w.join(t, v)
		id := p.Get("userID")
		if p.Get("role") != tt.role || p.Get("fullName") != tt.name || (p.Get("guest") == "true") != (tt.role == "VIEWER") ||
			len(id) != 32 || seen[id] {
			t.Fatal("wrong role, display name or participant identity")
		}
		seen[id] = true
	}
	if w.creates.Load() != 1 || w.joins.Load() != 3 {
		t.Fatal("expected one creation and a fresh admission per visitor")
	}
	before := w.requests.Load()
	resized := w.owner
	resized.Occurrence.Limit++
	w.denied(t, grant(resized))
	w.exec(t, "UPDATE users SET disabled_at=now() WHERE id=$1", w.member)
	member := w.owner
	member.UserID = w.member
	w.denied(t, grant(member))
	w.exec(t, "UPDATE users SET disabled_at=now() WHERE id=$1", w.owner.UserID)
	w.denied(t, grant(w.owner))
	if w.requests.Load() != before {
		t.Fatal("changed capacity or a disabled account reached the provider")
	}
}

func TestBigBlueButtonExclusiveBinding(t *testing.T) {
	w := newMeetingWorld(t, nil)
	for _, conflict := range []string{
		"bigbluebutton_room_id=NULL",
		"bigbluebutton_connection_id=NULL",
		"bigbluebutton_room_id='invitation'",
		"plugnmeet_connection_id=repeat('a',64),plugnmeet_room_id=repeat('b',32)",
		"conference_provider='zoom',conference_connection_id=repeat('z',43)",
	} {
		_, err := w.pool.Exec(t.Context(), "UPDATE talk_meetings SET "+conflict)
		var failure *pgconn.PgError
		if !errors.As(err, &failure) || failure.Code != "23514" {
			t.Fatal("expected invalid provider combination to fail its check", err)
		}
	}
}

func TestBigBlueButtonRechecksAccess(t *testing.T) {
	w := newMeetingWorld(t, nil)
	w.join(t, w.owner)
	for _, changedAt := range []int{2, 3} {
		checks := 0
		w.denied(t, func(context.Context) (Visit, error) {
			checks++
			v := w.owner
			if checks == changedAt {
				v.UserID = w.member
			}
			return v, nil
		})
		if checks != changedAt || int(w.joins.Load()) != changedAt-1 {
			t.Fatal("access not rechecked before and after the provider exchange")
		}
	}
	var live bool
	if err := w.pool.QueryRow(t.Context(), `SELECT issued AND due_at=$1 FROM bigbluebutton_cleanup`,
		w.owner.Occurrence.ExpiresAt).Scan(&live); err != nil || !live {
		t.Fatal("an aborted visitor shortened the active session", err)
	}
}

func TestBigBlueButtonSessionBinding(t *testing.T) {
	ctx := t.Context()
	w := newMeetingWorld(t, nil)
	w.join(t, w.owner)
	first := w.remote.Load()
	for _, next := range []*incarnation{{first.id, first.created + 1}, {"different", first.created}} {
		w.replace.Store(next)
		w.denied(t, grant(w.owner))
		joins := w.joins.Load()
		w.denied(t, grant(w.owner))
		if w.joins.Load() != joins {
			t.Fatal("admitted a visitor to an inconsistent provider session")
		}
		w.remote.Store(first)
	}
	// Only absence permits reopening. Even a failed replacement attempt
	// must be recoverable on a short lease.
	w.remote.Store(nil)
	checks := 0
	w.denied(t, func(context.Context) (Visit, error) {
		checks++
		if checks > 1 {
			return Visit{}, fault.Forbidden
		}
		return w.owner, nil
	})
	if w.creates.Load() != 2 || w.remote.Load() == nil {
		t.Fatal("did not safely reopen the missing session")
	}
	w.exec(t, `UPDATE bigbluebutton_cleanup SET due_at=now(),verify_after=now()
		WHERE NOT issued AND due_at < now()+interval '3 minutes'`)
	if err := w.s.Cleanup(ctx); err != nil || w.remote.Load() != nil {
		t.Fatal("abandoned replacement was not closed", err)
	}
}

// Pause a signed request while the scheduler retires the invitation.
// The provider and the cleanup worker must both be free to progress.
func TestBigBlueButtonRetirement(t *testing.T) {
	for _, tc := range []struct{ name, pause, retire string }{
		{"reschedule", "create", `UPDATE talk_meetings SET starts_at=starts_at+interval '1 minute',bigbluebutton_room_id=$1`},
		{"end", "join", `UPDATE talk_meetings SET ended_at=now(),room_id=NULL`},
		{"delete", "join", `DELETE FROM talk_meetings`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			entered, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			w := newMeetingWorld(t, func(action string) {
				if action == tc.pause {
					close(entered)
					<-resume
				}
			})
			defer release()
			result := make(chan error, 1)
			go func() {
				link, err := w.s.Join(ctx, grant(w.owner))
				if link != "" {
					t.Error("redirected after retirement")
				}
				result <- err
			}()
			select {
			case err := <-result:
				t.Fatal("join returned before provider pause", err)
			case <-entered:
			}
			if tc.pause == "create" {
				w.exec(t, tc.retire, NewRoomID())
				// First cleanup finds no room. A late successful create
				// still needs the durable second check.
				if err := w.s.Cleanup(ctx); err != nil || w.ends.Load() != 1 {
					t.Fatal("missing initial retirement", err)
				}
			} else {
				w.exec(t, tc.retire)
			}
			release()
			if err := <-result; err == nil || w.remote.Load() == nil {
				t.Fatal("expected an abandoned provider session")
			}
			w.denied(t, grant(w.owner))
			w.exec(t, "UPDATE bigbluebutton_cleanup SET due_at=now(),verify_after=now() WHERE retired AND due_at IS NOT NULL")
			w.refuse.Store(true)
			if err := w.s.Cleanup(ctx); err == nil || w.remote.Load() == nil {
				t.Fatal("forgot a refused teardown")
			}
			w.refuse.Store(false)
			w.exec(t, "UPDATE bigbluebutton_cleanup SET due_at=now() WHERE closing AND due_at>now()")
			if err := Connect(w.s.client, w.pool).Cleanup(ctx); err != nil || w.remote.Load() != nil {
				t.Fatal("another worker could not finish the teardown", err)
			}
			w.exec(t, "UPDATE bigbluebutton_cleanup SET completed_at=now()-interval '31 days' WHERE completed_at IS NOT NULL AND due_at IS NULL")
			if err := w.s.Cleanup(ctx); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := w.pool.QueryRow(ctx, "SELECT count(*) FROM bigbluebutton_cleanup").Scan(&count); err != nil || count != 0 {
				t.Fatal("completed receipt was not purged", err)
			}
		})
	}
}

func TestBigBlueButtonCleanupIsolation(t *testing.T) {
	ctx := t.Context()
	w := newMeetingWorld(t, nil)
	w.join(t, w.owner)
	w.exec(t, "DELETE FROM talk_meetings")
	other := Connect(provider(t, func(http.ResponseWriter, *http.Request, string, url.Values) {
		t.Error("old invitation moved to another provider")
	}), w.pool)
	if _, err := other.Join(ctx, grant(w.owner)); !errors.Is(err, fault.Forbidden) {
		t.Fatal("old connection accepted", err)
	}
	if err := other.Cleanup(ctx); err != nil || w.remote.Load() == nil {
		t.Fatal("unrelated connection claimed the teardown", err)
	}
	if err := w.s.Cleanup(ctx); err != nil || w.remote.Load() != nil {
		t.Fatal("original connection could not clean up", err)
	}
	w.remote.Store(&incarnation{"replacement", 1715261728999})
	w.exec(t, "UPDATE bigbluebutton_cleanup SET due_at=now(),verify_after=now() WHERE due_at IS NOT NULL")
	if err := w.s.Cleanup(ctx); !errors.Is(err, errChanged) || w.ends.Load() != 1 {
		t.Fatal("late cleanup targeted an inconsistent replacement", err)
	}
}
