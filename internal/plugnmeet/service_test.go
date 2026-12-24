package plugnmeet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/fault"
	"hearth/internal/testenv"
)

// participant is what the provider actually saw, independent of the
// scheduler's request. Keep neither the returned token nor a guest link.
type participant struct {
	User string `json:"user_id"`
	Name string `json:"name"`
	Host bool   `json:"is_admin"`
}

// TestPlugNmeetJoin exercises the TLS connector, the current user rows,
// the signed end and a second service sharing the same Postgres store.
func TestPlugNmeetJoin(t *testing.T) {
	ctx := t.Context()
	pool := testenv.Postgres(t)
	account := func(name, kind string) int64 {
		t.Helper()
		var id int64
		err := pool.QueryRow(ctx, `INSERT INTO users (username, kind, password_hash, webauthn_handle)
            VALUES ($1::text,$2,'x',sha256(convert_to($1::text,'UTF8'))) RETURNING id`, name, kind).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	owner, delegate, member, guest := account("owner", "user"), account("delegate", "user"), account("member", "user"), account("visitor", "guest")
	room := NewRoomID()
	var requests, creates, tokens atomic.Int64
	var sid atomic.Value
	sid.Store("")
	people := make(chan participant, 32)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		var r struct {
			Room string      `json:"room_id"`
			User participant `json:"user_info"`
		}
		if json.NewDecoder(req.Body).Decode(&r) != nil || r.Room != room {
			t.Error("provider received the wrong room")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch req.URL.Path {
		case "/auth/room/isRoomActive":
			if sid.Load().(string) == "" {
				io.WriteString(w, `{"status":true,"status_code":14}`)
			} else {
				io.WriteString(w, `{"status":true,"is_active":true}`)
			}
		case "/auth/room/create":
			creates.Add(1)
			sid.Store("first")
			io.WriteString(w, `{"status":true,"status_code":1}`)
		case "/auth/room/getActiveRoomInfo":
			fmt.Fprintf(w, `{"status":true,"room":{"room_info":{"room_id":%q,"sid":%q,"is_running":1}}}`, room, sid.Load().(string))
		case "/auth/room/getJoinToken":
			people <- r.User
			fmt.Fprintf(w, `{"status":true,"token":"fresh-%d"}`, tokens.Add(1))
		default:
			t.Error("unexpected provider operation")
			http.NotFound(w, req)
		}
	}))
	defer srv.Close()
	c, err := New(srv.URL, "key", "secret")
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = srv.Client().Transport
	s := Connect(c, pool)
	second := Connect(c, pool)
	occurrence := Occurrence{RoomID: room, ConnectionID: s.ConnectionID(), OwnerID: owner, ExpiresAt: time.Now().Add(time.Hour), Title: "Review", Preset: Meeting, Limit: 15}
	visit := Visit{Occurrence: occurrence, UserID: owner, DelegatedHosts: []int64{delegate, guest}, GuestName: "spoofed"}
	grant := func(v Visit) Authorize {
		return func(context.Context) (Visit, error) { return v, nil }
	}
	deny := func(f Authorize) {
		t.Helper()
		if link, err := s.Join(ctx, f); err == nil || link != "" {
			t.Fatal("issued a link after access changed")
		}
	}
	deny(nil)
	deny(func(context.Context) (Visit, error) { return Visit{}, fault.Forbidden })
	for _, change := range []func(*Visit){
		func(v *Visit) { v.Occurrence.ExpiresAt = time.Now().Add(-time.Hour) },
		func(v *Visit) { v.Occurrence.ConnectionID = "other" },
		func(v *Visit) { v.Occurrence.RoomID = "an-invitation-token" },
		func(v *Visit) { v.Occurrence.OwnerID = guest },
		func(v *Visit) { v.GuestID = owner },
		func(v *Visit) { v.UserID = 0 },
		func(v *Visit) { v.UserID = 0; v.GuestID = owner; v.GuestName = " " },
		func(v *Visit) { v.UserID = 99999 },
		func(v *Visit) { v.Occurrence.Preset = Private; v.Occurrence.Recorder = true },
	} {
		v := visit
		change(&v)
		deny(grant(v))
	}
	if requests.Load() != 0 {
		t.Fatal("contacted the provider for an unauthorised visit")
	}

	seen := map[string]bool{}
	for _, test := range []struct {
		user, guest int64
		name        string
		host        bool
	}{
		{owner, 0, "owner", true}, {delegate, 0, "delegate", true}, {member, 0, "member", false},
		{guest, 0, "visitor", false}, {0, owner, "owner (guest)", false},
	} {
		v := visit
		v.UserID, v.GuestID = test.user, test.guest
		if test.guest != 0 {
			v.GuestName = " owner "
		}
		link, err := s.Join(ctx, grant(v))
		if err != nil || !strings.HasPrefix(link, srv.URL+"/?access_token=fresh-") {
			t.Fatal("join failed", err)
		}
		select {
		case p := <-people:
			if len(p.User) != 32 || seen[p.User] || p.Host != test.host || p.Name != test.name {
				t.Fatal("wrong role, name or participant identity", test.name)
			}
			seen[p.User] = true
		default:
			t.Fatal("reused a token")
		}
	}
	if creates.Load() != 1 || tokens.Load() != 5 {
		t.Fatal("wrong number of room creations or distinct visits")
	}
	before := requests.Load()
	changed := visit
	changed.Occurrence.Preset = Private
	deny(grant(changed))
	changed = visit
	changed.Occurrence.OwnerID = delegate
	deny(grant(changed))
	changed = visit
	changed.Occurrence.ExpiresAt = occurrence.ExpiresAt.Add(time.Hour)
	deny(grant(changed))
	if _, err := pool.Exec(ctx, `UPDATE users SET disabled_at=now() WHERE id=$1`, member); err != nil {
		t.Fatal(err)
	}
	changed = visit
	changed.UserID = member
	deny(grant(changed))
	if requests.Load() != before {
		t.Fatal("a different policy, owner, expiry or disabled visitor reached the provider")
	}

	// Revocation during room setup must stop token issuance.
	checks := 0
	deny(func(context.Context) (Visit, error) {
		checks++
		v := visit
		v.UserID = delegate
		if checks > 1 {
			v.DelegatedHosts = nil
		}
		return v, nil
	})
	if checks != 2 || tokens.Load() != 5 {
		t.Fatal("did not recheck host rights before issuance")
	}

	// Two web instances receive the same signed end concurrently.
	end := func(event, session string) (http.Header, []byte) {
		b := []byte(fmt.Sprintf(`{"id":%q,"event":"session_ended","room":{"room_id":%q,"sid":%q}}`, event, room, session))
		return http.Header{"Hash-Token": {signature(t, b, "key", "secret", time.Minute)}}, b
	}
	h, b := end("event-one", "first")
	var wg sync.WaitGroup
	for i := range 10 {
		receiver := []*Service{s, second}[i%2]
		wg.Go(func() {
			if err := receiver.Notify(ctx, h, b); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	receipts := func(want int) {
		t.Helper()
		var count int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM plugnmeet_ends`).Scan(&count); err != nil || count != want {
			t.Fatalf("got %d end receipts, want %d: %v", count, want, err)
		}
	}
	receipts(1)
	deny(grant(visit))
	if tokens.Load() != 5 {
		t.Fatal("issued a token for the ended session")
	}

	// The permanent invitation may start a new temporary session, but
	// neither a belated callback nor an old lookup can end or revive it.
	sid.Store("second")
	if _, err := second.Join(ctx, grant(visit)); err != nil {
		t.Fatal(err)
	}
	h, b = end("delayed", "first")
	if err := s.Notify(ctx, h, b); err != nil {
		t.Fatal(err)
	}
	receipts(1)
	sid.Store("first")
	deny(grant(visit))
	sid.Store("second")
	if _, err := s.Join(ctx, grant(visit)); err != nil {
		t.Fatal(err)
	}

	// An end delivered during token issuance stops the redirect.
	h, b = end("event-two", "second")
	checks = 0
	link, err := s.Join(ctx, func(context.Context) (Visit, error) {
		checks++
		if checks == 3 {
			if err := second.Notify(ctx, h, b); err != nil {
				return Visit{}, err
			}
		}
		return visit, nil
	})
	if link != "" || !errors.Is(err, errChanged) || checks != 3 {
		t.Fatal("in-flight token escaped a session end", err)
	}
	receipts(2)
}
