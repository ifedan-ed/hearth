package push

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/auth/session"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/notifications"
	"hearth/internal/testenv"
	"hearth/internal/theming"
	"hearth/internal/users"
)

type noSessions struct{}

func (noSessions) EndSessions(context.Context, int64, string) error { return nil }
func (noSessions) EndSyncDevices(context.Context, int64) error      { return nil }

// A notification reaches a signed-in phone through the real database,
// Valkey sessions and a fake Apple; a phone whose session ended, or whose
// token Apple calls dead, is forgotten.
func TestNotificationsReachPhones(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	kvc := testenv.Valkey(t)
	sessions := session.NewStore(kvc, time.Hour, 24*time.Hour, 180*24*time.Hour)
	a, apple := newFakeApple(t)
	got := make(chan string, 10)
	apple.answer = func(d string) (int, string) {
		got <- d
		if strings.HasPrefix(d, "dead") {
			return 410, "Unregistered"
		}
		return 200, ""
	}
	svc := New(Deps{Pool: pool, Sessions: sessions, Theming: theming.New(pool), APNs: a, Log: slog.Default()})
	t.Cleanup(svc.Close)
	notes := notifications.New(pool, events.NewHub(kvc, slog.Default()), svc)
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	us := users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, notes)
	u, err := us.Create(ctx, audit.Actor{}, users.NewUser{Username: "ada", Password: "long enough password"})
	if err != nil {
		t.Fatal(err)
	}

	_, live, _ := sessions.Create(ctx, u.ID, session.Full, "password", "", "app", true)
	_, ended, _ := sessions.Create(ctx, u.ID, session.Full, "password", "", "app", true)
	hex := func(c string) string { return strings.Repeat(c, 64) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(svc.Register(ctx, u.ID, live.ID, PlatformIOS, hex("a"), EnvProduction, KindAlert))
	must(svc.Register(ctx, u.ID, ended.ID, PlatformIOS, hex("b"), EnvProduction, KindAlert))
	must(sessions.Delete(ctx, ended))

	announce, err := notes.Notify(ctx, nil, u.ID, notifications.KindShare, "Ada shared Plans", "/files")
	must(err)
	announce()
	select {
	case d := <-got:
		if d != hex("a") {
			t.Fatalf("pushed to %s", d)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no push arrived")
	}
	// The ended session's phone was dropped, not pushed to.
	time.Sleep(200 * time.Millisecond)
	devs, _ := store.New(pool).ListPushDevices(ctx, store.ListPushDevicesParams{UserID: u.ID, Kind: KindAlert})
	if len(devs) != 1 || devs[0].Token != hex("a") {
		t.Fatalf("devices: %+v", devs)
	}
	body := apple.got[0]["aps"].(map[string]any)
	if body["badge"] != 1.0 || body["alert"].(map[string]any)["body"] != "Ada shared Plans" {
		t.Fatalf("payload: %v", apple.got[0])
	}

	// A dead token is forgotten when Apple says so.
	must(svc.Register(ctx, u.ID, live.ID, PlatformIOS, "dead"+hex("c")[4:], EnvProduction, KindAlert))
	r, err := svc.Test(ctx, u.ID)
	must(err)
	if r.IOS.Sent != 1 || r.IOS.Failed != 1 {
		t.Fatalf("report: %+v", r)
	}
	devs, _ = store.New(pool).ListPushDevices(ctx, store.ListPushDevicesParams{UserID: u.ID, Kind: KindAlert})
	if len(devs) != 1 {
		t.Fatalf("dead token kept: %+v", devs)
	}
	// A token registered by another account moves to it.
	v, _ := us.Create(ctx, audit.Actor{}, users.NewUser{Username: "bob", Password: "long enough password"})
	_, bobs, _ := sessions.Create(ctx, v.ID, session.Full, "password", "", "app", true)
	must(svc.Register(ctx, v.ID, bobs.ID, PlatformIOS, hex("a"), EnvProduction, KindAlert))
	if devs, _ = store.New(pool).ListPushDevices(ctx, store.ListPushDevicesParams{UserID: u.ID, Kind: KindAlert}); len(devs) != 0 {
		t.Fatalf("token still Ada's: %+v", devs)
	}
}
