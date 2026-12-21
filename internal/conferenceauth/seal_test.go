package conferenceauth_test

import (
	"bytes"
	"errors"
	"testing"

	api "hearth/internal/conferenceapi"
	"hearth/internal/conferenceauth"
	"hearth/internal/reseal"
)

func TestCredentialSeparationAndMasterKeyRotation(t *testing.T) {
	w := setup(t)
	ctx := t.Context()
	b := w.connect(t, api.Teams, "first")
	var access, refresh []byte
	err := w.d.Pool.QueryRow(ctx, `SELECT access_sealed, refresh_sealed FROM conference_connections WHERE id=$1`,
		b.ConnectionID).Scan(&access, &refresh)
	if err != nil || len(access) == 0 || len(refresh) == 0 || bytes.Contains(access, []byte("access-first")) ||
		bytes.Contains(refresh, []byte("refresh-first")) {
		t.Fatal("expected encrypted provider credentials")
	}
	swap := func(query string) {
		t.Helper()
		w.change(t, query, b.ConnectionID)
		if _, err := w.s.Create(ctx, b, api.Schedule{}); !errors.Is(err, conferenceauth.ErrReconnect) {
			t.Fatal("opened ciphertext outside its original context")
		}
	}
	const exchange = `UPDATE conference_connections SET access_sealed=refresh_sealed, refresh_sealed=access_sealed WHERE id=$1`
	swap(exchange)
	w.change(t, exchange, b.ConnectionID)
	swap(`UPDATE conference_connections SET org_id='wrong' WHERE id=$1`)
	w.change(t, `UPDATE conference_connections SET org_id='original-org' WHERE id=$1`, b.ConnectionID)
	swap(`UPDATE conference_connections SET generation=generation+1 WHERE id=$1`)
	w.change(t, `UPDATE conference_connections SET generation=generation-1 WHERE id=$1`, b.ConnectionID)
	if w.p.dispatches.Load() != 0 {
		t.Fatal("untrusted credential reached provider")
	}
	next := w.d
	next.MasterKey = bytes.Repeat([]byte{9}, 32)
	moved, err := reseal.Run(ctx, w.d.Pool, reseal.Columns(), w.d.MasterKey, next.MasterKey)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, column := range moved {
		if column.Table == "conference_connections" {
			if column.Moved != 1 || column.Lost != 0 {
				t.Fatal("connection column failed key rotation")
			}
			count++
		}
	}
	if count != 2 {
		t.Fatal("master key rotation missed a credential")
	}
	if _, err := w.s.Create(ctx, b, api.Schedule{}); !errors.Is(err, conferenceauth.ErrReconnect) {
		t.Fatal("old master key still works")
	}
	rotated := service(t, next)
	if _, err := rotated.Create(ctx, b, api.Schedule{}); err != nil || w.p.access.Load() != "access-first" {
		t.Fatal("new master key cannot open access token")
	}
	w.expire(t, b)
	w.p.onRefresh = func(old string) (api.Tokens, error) {
		if old != "refresh-first" {
			t.Fatal("new master key opened the wrong refresh token")
		}
		return pair("next"), nil
	}
	if _, err := rotated.Create(ctx, b, api.Schedule{}); err != nil || w.p.access.Load() != "access-next" {
		t.Fatal("new master key cannot renew original connection")
	}
}

func TestRegistrationIsolationAndExplicitRemoval(t *testing.T) {
	w := setup(t)
	ctx := t.Context()
	b := w.connect(t, api.GoogleMeet, "first")
	d := w.d
	d.MasterKey = nil
	if _, err := conferenceauth.New(d); err == nil {
		t.Fatal("derived credentials from an empty master key")
	}
	d = w.d
	d.Registrations = append([]api.OAuthConfig{}, d.Registrations...)
	d.Registrations[1].RedirectURL = d.Registrations[0].RedirectURL
	if _, err := conferenceauth.New(d); err == nil {
		t.Fatal("accepted shared provider callbacks")
	}
	d.Registrations = d.Registrations[:1]
	d.Registrations[0].ClientSecret = "rotated-app-secret"
	if _, err := service(t, d).Create(ctx, b, api.Schedule{}); err != nil {
		t.Fatal("rotating a client secret invalidated the same registration")
	}
	d.Registrations[0].ClientID = "another-client"
	replacement := service(t, d)
	if _, err := replacement.Create(ctx, b, api.Schedule{}); !errors.Is(err, conferenceauth.ErrDisconnected) {
		t.Fatal("another registration could read a credential")
	}
	if _, err := replacement.Begin(ctx, w.owner, b.Provider); !errors.Is(err, conferenceauth.ErrHost) {
		t.Fatal("another registration could renew a credential")
	}
	d.Registrations = nil
	disabled := service(t, d)
	if _, err := disabled.Create(ctx, b, api.Schedule{}); !errors.Is(err, conferenceauth.ErrUnavailable) {
		t.Fatal("unconfigured provider was usable")
	}
	if err := disabled.Disconnect(ctx, b.OwnerID, b.Provider, b.ConnectionID); err != nil {
		t.Fatal("could not remove disabled provider")
	}
}
