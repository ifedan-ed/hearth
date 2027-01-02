package conferenceauth_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	api "hearth/internal/conferenceapi"
	"hearth/internal/conferenceauth"
)

func TestOneRotationAcrossServers(t *testing.T) {
	w := setup(t)
	second := service(t, w.d)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	b := w.connect(t, api.Teams, "first")
	w.expire(t, b)
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	w.p.onRefresh = func(old string) (api.Tokens, error) {
		if old != "refresh-first" || w.p.refreshes.Load() != 1 {
			return api.Tokens{}, api.ErrAuth
		}
		close(started)
		<-release
		return pair("second"), nil
	}
	done := make(chan error, 1)
	go func() {
		_, err := w.s.Create(ctx, b, api.Schedule{})
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("no refresh: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := second.Create(ctx, b, api.Schedule{}); !errors.Is(err, conferenceauth.ErrBusy) {
		t.Fatal("second server did not respect the claim")
	}
	if _, err := second.Begin(ctx, w.owner, api.Teams); !errors.Is(err, conferenceauth.ErrBusy) {
		t.Fatal("started consent while a rotation was outstanding")
	}
	unblock()
	if err := <-done; err != nil || w.p.refreshes.Load() != 1 || w.p.dispatches.Load() != 1 || w.p.access.Load() != "access-second" {
		t.Fatalf("claimed refresh did not complete once: %v", err)
	}
	w.expire(t, b)
	w.p.onRefresh = func(old string) (api.Tokens, error) {
		if old != "refresh-second" {
			t.Fatal("second server did not use the rotated refresh token")
		}
		return pair("third"), nil
	}
	if _, err := second.Create(ctx, b, api.Schedule{}); err != nil || w.p.access.Load() != "access-third" {
		t.Fatal("second rotation failed")
	}
}

func TestPersistRotationBeforeProfileReadOrCancellation(t *testing.T) {
	w := setup(t)
	b := w.connect(t, api.Zoom, "first")
	w.expire(t, b)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w.p.onRefresh = func(string) (api.Tokens, error) {
		cancel()
		return pair("replacement"), nil
	}
	if _, err := w.s.Create(ctx, b, api.Schedule{}); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	ctx = t.Context()
	rows, err := w.s.List(ctx, b.OwnerID)
	if err != nil || len(rows) != 1 || rows[0].Status != "checking" || w.p.lookups.Load() != 1 {
		t.Fatal("replacement pair was lost or used after cancellation")
	}
	second := service(t, w.d)
	w.p.identityErr = api.ErrAmbiguous
	if _, err := second.Create(ctx, b, api.Schedule{}); !errors.Is(err, conferenceauth.ErrBusy) || w.p.dispatches.Load() != 0 {
		t.Fatal("unverified replacement reached a meeting")
	}
	w.p.identityErr = nil
	if _, err := second.Create(ctx, b, api.Schedule{}); err != nil || w.p.refreshes.Load() != 1 ||
		w.p.dispatches.Load() != 1 || w.p.access.Load() != "access-replacement" {
		t.Fatal("trusted profile recovery did not use the saved replacement")
	}
}

func TestChangedTenantAndUnknownRotationRequireFreshConsent(t *testing.T) {
	w := setup(t)
	ctx := t.Context()
	b := w.connect(t, api.Teams, "first")
	w.expire(t, b)
	w.p.org = "another-tenant"
	if _, err := w.s.Create(ctx, b, api.Schedule{}); !errors.Is(err, conferenceauth.ErrHost) {
		t.Fatal("used rotated credential from another tenant")
	}
	var cleared bool
	if err := w.d.Pool.QueryRow(ctx, `SELECT status = 'reconnect' AND access_sealed IS NULL AND refresh_sealed IS NULL
		FROM conference_connections WHERE id = $1`, b.ConnectionID).Scan(&cleared); err != nil || !cleared {
		t.Fatal("kept a rejected credential")
	}
	w.p.org = "original-org"
	if next := w.connect(t, api.Teams, "again"); next != b {
		t.Fatal("reconnecting the original host displaced the connection")
	}
	w.expire(t, b)
	w.p.onRefresh = func(string) (api.Tokens, error) { return api.Tokens{}, api.ErrAmbiguous }
	for range 2 {
		if _, err := w.s.Create(ctx, b, api.Schedule{}); !errors.Is(err, conferenceauth.ErrReconnect) {
			t.Fatal("unconfirmed rotation was not stopped")
		}
	}
	if w.p.refreshes.Load() != 2 || w.p.dispatches.Load() != 0 {
		t.Fatal("uncertain refresh was repeated or a meeting was created")
	}
}

// A refresh that never reached the provider cannot have replaced the
// token: the account stays connected and the next try uses it.
func TestRefreshNeverSentKeepsTheAccount(t *testing.T) {
	w := setup(t)
	ctx := t.Context()
	b := w.connect(t, api.Zoom, "first")
	w.expire(t, b)
	w.p.onRefresh = func(string) (api.Tokens, error) { return api.Tokens{}, api.ErrNotDispatched }
	if _, err := w.s.Create(ctx, b, api.Schedule{}); !errors.Is(err, api.ErrNotDispatched) || errors.Is(err, conferenceauth.ErrReconnect) {
		t.Fatalf("a refresh that was not sent: %v", err)
	}
	w.p.onRefresh = func(old string) (api.Tokens, error) {
		if old != "refresh-first" {
			t.Error("the kept token was not used")
		}
		return pair("second"), nil
	}
	if _, err := w.s.Create(ctx, b, api.Schedule{}); err != nil || w.p.dispatches.Load() != 1 || w.p.access.Load() != "access-second" {
		t.Fatalf("the account did not recover by itself: %v", err)
	}
}

func TestLateRefreshCannotOverwriteNewConsentOrResurrectDisconnect(t *testing.T) {
	w := setup(t)
	ctx := t.Context()
	second := service(t, w.d)
	b := w.connect(t, api.Zoom, "first")
	w.expire(t, b)
	w.p.onRefresh = func(string) (api.Tokens, error) {
		// Model an abandoned server. No lease permits replaying its
		// refresh token. The user can authorize a replacement explicitly.
		w.change(t, `UPDATE conference_connections SET updated_at = now() - interval '2 minutes' WHERE id = $1`, b.ConnectionID)
		if _, err := second.Create(ctx, b, api.Schedule{}); !errors.Is(err, conferenceauth.ErrReconnect) {
			t.Fatal("replayed an abandoned claim")
		}
		if again := w.connect(t, api.Zoom, "new-consent"); again != b {
			t.Fatal("renewal should retain binding")
		}
		return pair("late"), nil
	}
	if _, err := w.s.Create(ctx, b, api.Schedule{}); !errors.Is(err, conferenceauth.ErrBusy) || w.p.dispatches.Load() != 0 {
		t.Fatal("late rotation used or replaced credentials")
	}
	if _, err := second.Create(ctx, b, api.Schedule{}); err != nil || w.p.access.Load() != "access-new-consent" {
		t.Fatal("a late result overwrote current credentials")
	}
	w.expire(t, b)
	w.p.onRefresh = func(string) (api.Tokens, error) {
		if err := second.Disconnect(ctx, b.OwnerID, b.Provider, b.ConnectionID); err != nil {
			t.Fatal(err)
		}
		return pair("late"), nil
	}
	if _, err := w.s.Create(ctx, b, api.Schedule{}); !errors.Is(err, conferenceauth.ErrBusy) {
		t.Fatal("late refresh restored a disconnected grant")
	}
	if rows, err := w.s.List(ctx, b.OwnerID); err != nil || len(rows) != 0 || w.p.dispatches.Load() != 1 {
		t.Fatal("a disconnected grant remained usable")
	}
}

func TestMeetingDispatchOnceAndOnlyForOriginalProvider(t *testing.T) {
	w := setup(t)
	ctx := t.Context()
	zoom := w.connect(t, api.Zoom, "zoom")
	meet := w.connect(t, api.GoogleMeet, "google")
	w.p.createErr = api.ErrAmbiguous
	m, err := w.s.Create(ctx, zoom, api.Schedule{})
	if !errors.Is(err, api.ErrAmbiguous) || m.ID != "occurrence" || w.p.dispatches.Load() != 1 {
		t.Fatal("uncertain meeting was retried or lost its provider ID")
	}
	if err := w.s.Delete(ctx, meet, m.ID); !errors.Is(err, api.ErrUnsupported) {
		t.Fatal("tried to delete a Google space")
	}
	if err := w.s.EndActiveConference(ctx, zoom, m.ID); !errors.Is(err, api.ErrUnsupported) {
		t.Fatal("tried to end Zoom as Google Meet")
	}
	if _, err := w.s.Update(ctx, zoom, m.ID, api.Schedule{}); err != nil || w.p.access.Load() != "access-zoom" {
		t.Fatal("wrong grant for update")
	}
	if err := w.s.Delete(ctx, zoom, m.ID); err != nil || w.p.access.Load() != "access-zoom" {
		t.Fatal("wrong grant for delete")
	}
	if err := w.s.EndActiveConference(ctx, meet, "spaces/example"); err != nil || w.p.access.Load() != "access-google" {
		t.Fatal("wrong grant for end")
	}
	if w.p.dispatches.Load() != 4 || w.p.refreshes.Load() != 0 || w.p.lookups.Load() != 2 {
		t.Fatal("unexpected service retries or profile traffic")
	}
}
