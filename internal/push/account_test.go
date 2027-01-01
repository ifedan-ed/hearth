package push

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/auth/session"
	"hearth/internal/events"
	"hearth/internal/notifications"
	"hearth/internal/testenv"
	"hearth/internal/theming"
	"hearth/internal/users"
)

// Every push to a phone says whose it is (the account's number, never a
// name), so an app signed into another account by now leaves it out.
func TestPushesSayWhose(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	kvc := testenv.Valkey(t)
	sessions := session.NewStore(kvc, time.Hour, 24*time.Hour, 180*24*time.Hour)
	a, apple := newFakeApple(t)
	f, google := fakeGoogle(t, func(string) (int, string) { return 200, `{"name":"projects/proj/messages/1"}` })
	svc := New(Deps{Pool: pool, Sessions: sessions, Theming: theming.New(pool), APNs: a, FCM: f, Log: slog.Default()})
	t.Cleanup(svc.Close)
	svc.badgeDelay = time.Hour // registering Talk queues a badge of its own
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	notes := notifications.New(pool, events.NewHub(kvc, slog.Default()), svc)
	u, err := users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, notes).
		Create(ctx, audit.Actor{}, users.NewUser{Username: "ada", Password: "long enough password"})
	if err != nil {
		t.Fatal(err)
	}
	_, phone, _ := sessions.Create(ctx, u.ID, session.Full, "password", "", "app", true)
	for _, d := range []struct{ platform, token, env, kind string }{
		{PlatformIOS, strings.Repeat("a", 64), EnvProduction, KindAlert},
		{PlatformIOS, strings.Repeat("b", 64), EnvProduction, KindVoIP},
		{PlatformIOS, strings.Repeat("c", 64), EnvProduction, KindChat},
		{PlatformAndroid, strings.Repeat("d", 40), "", KindAlert},
		{PlatformAndroid, strings.Repeat("e", 40), "", KindVoIP},
	} {
		if err := svc.Register(ctx, u.ID, phone.ID, d.platform, d.token, d.env, d.kind, false, ""); err != nil {
			t.Fatal(err)
		}
	}
	for name, send := range map[string]func() (Report, error){
		"notification": func() (Report, error) { return svc.Test(ctx, u.ID) },
		"badge":        func() (Report, error) { return svc.SendBadge(ctx, u.ID) },
		"call":         func() (Report, error) { return svc.SendCall(ctx, u.ID, ring) },
		"chat": func() (Report, error) {
			return svc.SendChat(ctx, u.ID, ChatPush{Room: 9, Title: "Standup", Body: "New message"})
		},
		"chat read": func() (Report, error) { return svc.SendChat(ctx, u.ID, ChatPush{Room: 9, Read: true}) },
	} {
		r, err := send()
		if err != nil || r.IOS.Sent != 1 || r.Android.Sent != 1 {
			t.Fatalf("%s: %+v %v", name, r, err)
		}
		apple.mu.Lock()
		got := apple.got[len(apple.got)-1]
		apple.mu.Unlock()
		if got["account"] != float64(u.ID) {
			t.Errorf("%s to an iPhone: %v", name, got)
		}
		msg := (*google)[len(*google)-1]["message"].(map[string]any)
		if msg["data"].(map[string]any)["account"] != strconv.FormatInt(u.ID, 10) {
			t.Errorf("%s to Android: %v", name, msg)
		}
	}
}
