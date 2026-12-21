package conferenceauth_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/auth/session"
	api "hearth/internal/conferenceapi"
	"hearth/internal/conferenceauth"
	"hearth/internal/kv"
)

func TestSignInBoundToLiveBrowserMemberAndProvider(t *testing.T) {
	w := setup(t)
	ctx := t.Context()
	state := w.begin(t, api.Teams)
	k := w.d.KV
	keys, err := k.Do(ctx, k.B().Keys().Pattern(kv.Prefix+"conference:signin:*").Build()).AsStrSlice()
	if err != nil || len(keys) != 1 {
		t.Fatal("missing pending sign-in")
	}
	ttl, err := k.Do(ctx, k.B().Pttl().Key(keys[0]).Build()).AsInt64()
	if err != nil || ttl <= 0 || ttl > (10*time.Minute).Milliseconds() {
		t.Fatal("unbounded pending sign-in")
	}
	raw, err := k.Do(ctx, k.B().Get().Key(keys[0]).Build()).ToString()
	if err != nil || strings.Contains(raw+keys[0], state) || strings.Contains(raw+keys[0], w.owner.ID) ||
		strings.Contains(raw, "Verifier") || json.Valid([]byte(raw)) {
		t.Fatal("unsealed or unhashed state")
	}
	for _, trial := range []struct {
		sess *session.Session
		p    api.Provider
	}{
		{nil, api.Teams}, {w.other, api.Teams}, {w.browser(t, w.owner.UserID), api.Teams},
		{w.owner, api.Zoom}, {w.owner, "unknown"},
	} {
		if _, err := w.s.Finish(ctx, trial.sess, trial.p, state, "first"); !errors.Is(err, conferenceauth.ErrState) {
			t.Fatal("accepted sign-in in another browser, account or provider")
		}
	}
	changed := w.d
	changed.Registrations = append([]api.OAuthConfig{}, changed.Registrations...)
	changed.Registrations[2].ClientID = "another-client"
	if _, err := service(t, changed).Finish(ctx, w.owner, api.Teams, state, "first"); !errors.Is(err, conferenceauth.ErrState) {
		t.Fatal("accepted another client registration")
	}
	if w.p.exchanges.Load() != 0 {
		t.Fatal("wrong callback reached provider")
	}
	// Only one server can redeem this state, even in a race.
	done := make(chan error, 2)
	for _, s := range []*conferenceauth.Service{w.s, service(t, w.d)} {
		go func() {
			_, err := s.Finish(ctx, w.owner, api.Teams, state, "first")
			done <- err
		}()
	}
	first, second := <-done, <-done
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, conferenceauth.ErrState) || w.p.exchanges.Load() != 1 {
		t.Fatal("a sign-in must be redeemed exactly once")
	}
	if _, err := w.s.Finish(ctx, w.owner, api.Teams, state, "replay"); !errors.Is(err, conferenceauth.ErrState) {
		t.Fatal("accepted replay")
	}
	denied := w.begin(t, api.Zoom)
	for _, code := range []string{"", "later"} {
		if _, err := w.s.Finish(ctx, w.owner, api.Zoom, denied, code); !errors.Is(err, conferenceauth.ErrState) {
			t.Fatal("reused a declined sign-in")
		}
	}
	loggedOut := w.begin(t, api.Zoom)
	if err := w.d.Sessions.Delete(ctx, w.owner); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.Finish(ctx, w.owner, api.Zoom, loggedOut, "first"); !errors.Is(err, conferenceauth.ErrState) {
		t.Fatal("accepted a signed-out browser")
	}
	if w.p.exchanges.Load() != 1 {
		t.Fatal("replay, declined or expired callback reached the provider")
	}
}

func TestHostAndConnectionCannotBeSwitchedByRenewal(t *testing.T) {
	w := setup(t)
	ctx := t.Context()
	b := w.connect(t, api.Zoom, "first")
	for _, change := range []string{"host", "org"} {
		if change == "host" {
			w.p.host = "other-host"
		} else {
			w.p.org = "other-org"
		}
		if _, err := w.s.Finish(ctx, w.owner, api.Zoom, w.begin(t, api.Zoom), "wrong"); !errors.Is(err, conferenceauth.ErrHost) {
			t.Fatal("attached another provider identity with the same email")
		}
		w.p.host, w.p.org = "original-host", "original-org"
	}
	if _, err := w.s.Create(ctx, b, api.Schedule{}); err != nil || w.p.access.Load() != "access-first" {
		t.Fatal("a refused renewal replaced the original credentials")
	}
	stale := w.begin(t, api.Zoom)
	w.p.email = "changed@example.org"
	if again := w.connect(t, api.Zoom, "renewed"); again != b {
		t.Fatal("same host received a different connection")
	}
	if _, err := w.s.Finish(ctx, w.owner, api.Zoom, stale, "stale"); !errors.Is(err, conferenceauth.ErrState) {
		t.Fatal("overwrote a newer credential generation")
	}
	if _, err := w.s.Create(ctx, b, api.Schedule{}); err != nil || w.p.access.Load() != "access-renewed" {
		t.Fatal("a valid renewal failed to switch tokens")
	}
	rows, err := w.s.List(ctx, w.owner.UserID)
	if err != nil || len(rows) != 1 || rows[0].Email != w.p.email || rows[0].Status != "ready" {
		t.Fatal("wrong connected account")
	}
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	rendered := string(data) + fmt.Sprintf("%+v %#v", w.d, w.d)
	for _, secret := range []string{"access-renewed", "refresh-renewed", "private-app-key", w.p.host, w.p.org} {
		if strings.Contains(rendered, secret) {
			t.Fatal("settings exposed a private value")
		}
	}
	other, err := w.s.List(ctx, w.other.UserID)
	if err != nil || len(other) != 0 {
		t.Fatal("another user can see the grant")
	}
	for _, bad := range []conferenceauth.Binding{
		{OwnerID: w.other.UserID, ConnectionID: b.ConnectionID, Provider: api.Zoom},
		{OwnerID: b.OwnerID, ConnectionID: b.ConnectionID, Provider: api.Teams},
		{OwnerID: b.OwnerID, ConnectionID: strings.Repeat("x", 42) + "\x00", Provider: api.Zoom},
	} {
		if _, err := w.s.Create(ctx, bad, api.Schedule{}); !errors.Is(err, conferenceauth.ErrDisconnected) {
			t.Fatal("wrong organizer or provider used a grant")
		}
		if err := w.s.Disconnect(ctx, bad.OwnerID, bad.Provider, bad.ConnectionID); !errors.Is(err, conferenceauth.ErrDisconnected) {
			t.Fatal("wrong organizer or provider removed a grant")
		}
	}
	waiting := w.begin(t, api.Zoom)
	if err := w.s.Disconnect(ctx, b.OwnerID, api.Zoom, b.ConnectionID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.Finish(ctx, w.owner, api.Zoom, waiting, "late"); !errors.Is(err, conferenceauth.ErrState) {
		t.Fatal("a pending renewal resurrected a disconnected grant")
	}
	w.p.host = "new-host"
	if replacement := w.connect(t, api.Zoom, "new"); replacement == b {
		t.Fatal("reused disconnected ID")
	}
	if _, err := w.s.Create(ctx, b, api.Schedule{}); !errors.Is(err, conferenceauth.ErrDisconnected) || w.p.dispatches.Load() != 2 {
		t.Fatal("old meeting reached replacement host")
	}
}

func TestInitialSignInCannotUndoDisconnect(t *testing.T) {
	for _, tc := range []struct {
		name           string
		duringIdentity bool
		want           error
		exchanges      int32
	}{
		{"before exchange", false, conferenceauth.ErrState, 1},
		{"during identity check", true, conferenceauth.ErrBusy, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := setup(t)
			ctx := t.Context()
			second := service(t, w.d)
			teams := w.begin(t, api.Teams)
			// Two tabs saw no connection. In one tab the member finishes
			// consent and removes the account before the other can save.
			late := w.begin(t, api.Zoom)
			var removed string
			connectAndRemove := func() {
				w.p.onIdentity = nil
				b := w.connect(t, api.Zoom, "newer")
				removed = b.ConnectionID
				if err := conferenceauth.DisabledSettings(w.d.Pool).Disconnect(ctx, b.OwnerID, api.Zoom, removed); err != nil {
					t.Fatal(err)
				}
			}
			if tc.duringIdentity {
				w.p.onIdentity = connectAndRemove
			} else {
				connectAndRemove()
			}
			if _, err := second.Finish(ctx, w.owner, api.Zoom, late, "older"); !errors.Is(err, tc.want) ||
				w.p.exchanges.Load() != tc.exchanges {
				t.Fatalf("late sign-in after removal: %v, exchanges %d", err, w.p.exchanges.Load())
			}
			if rows, err := w.s.List(ctx, w.owner.UserID); err != nil || len(rows) != 0 {
				t.Fatal("late consent restored a removed connection", err)
			}
			if replacement := w.connect(t, api.Zoom, "fresh"); replacement.ConnectionID == removed {
				t.Fatal("a fresh sign-in reused the removed connection")
			}
			if _, err := second.Finish(ctx, w.owner, api.Teams, teams, "separate"); err != nil {
				t.Fatal("disconnect invalidated an unrelated provider", err)
			}
		})
	}
}

func TestSessionAndMemberMustRemainEnabled(t *testing.T) {
	w := setup(t)
	ctx := t.Context()
	if _, err := w.s.Begin(ctx, w.account(t, "visitor", "guest"), api.Zoom); !errors.Is(err, conferenceauth.ErrDisconnected) {
		t.Fatal("guest could attach a meeting account")
	}
	pending := *w.owner
	pending.State = session.Pending
	if _, err := w.s.Begin(ctx, &pending, api.Zoom); !errors.Is(err, conferenceauth.ErrState) {
		t.Fatal("pending browser reached provider")
	}
	b := w.connect(t, api.Zoom, "first")
	state := w.begin(t, api.Teams)
	w.p.onIdentity = func() {
		if err := w.d.Sessions.Delete(ctx, w.owner); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.s.Finish(ctx, w.owner, api.Teams, state, "late"); !errors.Is(err, conferenceauth.ErrState) {
		t.Fatal("saved grant after a sign-out during exchange")
	}
	w.change(t, `UPDATE users SET disabled_at = now() WHERE id = $1`, w.owner.UserID)
	if _, err := w.s.Create(ctx, b, api.Schedule{}); !errors.Is(err, conferenceauth.ErrDisconnected) || w.p.dispatches.Load() != 0 {
		t.Fatal("inactive account used a connection")
	}
	if rows, err := w.s.List(ctx, w.owner.UserID); err != nil || len(rows) != 0 {
		t.Fatal("inactive account listed a connection")
	}
}
