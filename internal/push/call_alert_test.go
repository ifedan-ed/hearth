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
	"hearth/internal/events"
	"hearth/internal/notifications"
	"hearth/internal/testenv"
	"hearth/internal/theming"
	"hearth/internal/users"
)

// Talk's notifications are Hearth Talk's: a person with Talk on any phone
// gets none of them in the Hearth phone apps, as a push or in the icon's
// count, while everything else goes on. Another person signed in to Hearth
// on the same phone has no Talk and keeps theirs. Once Talk is signed out,
// its session over or its token dead, the Hearth apps have them again. A
// thread's replies and a chat's reminder go to Talk; a call rings there by
// itself.
func TestTalksNotificationsAreTalksAlone(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	kvc := testenv.Valkey(t)
	sessions := session.NewStore(kvc, time.Hour, 24*time.Hour, 180*24*time.Hour)
	a, apple := newFakeApple(t)
	svc := New(Deps{Pool: pool, Sessions: sessions, Theming: theming.New(pool), APNs: a, Log: slog.Default()})
	t.Cleanup(svc.Close)
	svc.badgeDelay = time.Hour // counts are asked for here, not waited for
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	notes := notifications.New(pool, events.NewHub(kvc, slog.Default()), nil)
	people := users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, notes)
	hex := func(c string) string { return strings.Repeat(c, 64) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	person := func(name string) int64 {
		t.Helper()
		u, err := people.Create(ctx, audit.Actor{}, users.NewUser{Username: name, Password: "long enough password"})
		must(err)
		return u.ID
	}
	app := func(uid int64) *session.Session {
		t.Helper()
		_, s, err := sessions.Create(ctx, uid, session.Full, "password", "", "app", true)
		must(err)
		return s
	}
	uid, other := person("ada"), person("ben")
	// Ada's Hearth on an iPhone and an iPad; Talk on the iPhone alone, signed
	// in by itself. Ben's Hearth, on Ada's iPhone too.
	talk := app(uid)
	must(svc.Register(ctx, uid, app(uid).ID, PlatformIOS, hex("a"), EnvProduction, KindAlert, false, ""))
	must(svc.Register(ctx, uid, app(uid).ID, PlatformIOS, hex("b"), EnvProduction, KindAlert, false, ""))
	must(svc.Register(ctx, uid, talk.ID, PlatformIOS, hex("c"), EnvProduction, KindVoIP, false, ""))
	must(svc.Register(ctx, uid, talk.ID, PlatformIOS, hex("d"), EnvProduction, KindChat, false, ""))
	must(svc.Register(ctx, other, app(other).ID, PlatformIOS, hex("e"), EnvProduction, KindAlert, false, ""))

	const thread = "New replies in a thread in Trip"
	told := []notifications.Notification{
		{Kind: "talk", Subject: VideoCallFrom + "Ben", Link: "/talk/r/7"},
		{Kind: "talk", Subject: thread, Link: "/talk/r/7?thread=3"},
		{Kind: "talk", Subject: "Reminder: bins", Link: "/talk/r/8"},
		{Kind: "share", Subject: "Ben shared a folder", Link: "/files"},
	}
	for _, u := range []int64{uid, other} {
		for _, n := range told {
			_, err := notes.Notify(ctx, nil, u, n.Kind, n.Subject, n.Link)
			must(err)
		}
	}
	// sent pushes each to a person's Hearth apps: how many phones had it.
	sent := func(u int64) (out []int) {
		t.Helper()
		for _, n := range told {
			m, err := svc.message(ctx, u, n)
			must(err)
			r, err := svc.Send(ctx, u, m)
			must(err)
			out = append(out, r.IOS.Sent, int(m.Badge))
		}
		return out
	}
	equal := func(what string, got []int, want ...int) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %v, want %v", what, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: %v, want %v (phones, count)", what, got, want)
			}
		}
	}
	equal("with Talk", sent(uid), 0, 1, 0, 1, 0, 1, 2, 1)
	equal("another account, no Talk", sent(other), 1, 4, 1, 4, 1, 4, 1, 4)

	// Talk is told what is no call, as its chat's notification.
	apple.mu.Lock()
	before := len(apple.paths)
	apple.mu.Unlock()
	for _, n := range told {
		must(svc.tellTalk(ctx, uid, n))
	}
	apple.mu.Lock()
	paths, bodies := apple.paths[before:], apple.got[before:]
	apple.mu.Unlock()
	if len(paths) != 2 || paths[0] != hex("d") || paths[1] != hex("d") {
		t.Fatalf("Talk told at %v", paths)
	}
	if room, words := bodies[0]["room"], bodies[0]["aps"].(map[string]any)["alert"].(map[string]any)["body"]; room != 7.0 || words != thread {
		t.Fatalf("the thread's: room %v, %v", room, words)
	}

	// The token dead (Apple says so at the next call), then Talk back and
	// signed out: each time Hearth's apps take over.
	all := []int{2, 4, 2, 4, 2, 4, 2, 4}
	must(svc.Unregister(ctx, uid, hex("c")))
	equal("Talk's token gone", sent(uid), all...)
	must(svc.Register(ctx, uid, talk.ID, PlatformIOS, hex("c"), EnvProduction, KindVoIP, false, ""))
	equal("Talk back", sent(uid), 0, 1, 0, 1, 0, 1, 2, 1)
	must(sessions.Delete(ctx, talk))
	equal("Talk's session over", sent(uid), all...)
	// Talk signed in by Hearth, on the same phone or another: the same.
	parent := app(uid)
	_, child, err := sessions.CreateAppChild(ctx, parent, "talk", "iPhone", "", "app")
	must(err)
	must(svc.Register(ctx, uid, child.ID, PlatformIOS, hex("f"), EnvProduction, KindVoIP, false, ""))
	equal("Talk signed in by Hearth", sent(uid), 0, 1, 0, 1, 0, 1, 2, 1)

	// An answered call is read, that chat's alone.
	must(notes.ReadAt(ctx, uid, "talk", "/talk/r/7", CallFrom, VideoCallFrom))
	if n, err := notes.Unread(ctx, uid); err != nil || n != 3 {
		t.Fatalf("unread after the answer: %d %v", n, err)
	}
	// The app's own Mark all read and Clear touch only what it shows.
	must(notes.MarkRead(ctx, uid, 0, notifications.KindTalk))
	must(notes.Clear(ctx, uid, 0, notifications.KindTalk))
	list, unread, err := notes.List(ctx, uid, 50)
	must(err)
	if len(list) != 3 || unread != 2 {
		t.Fatalf("left for the web: %d listed, %d unread", len(list), unread)
	}
	if list, unread, err = notes.List(ctx, uid, 50, notifications.KindTalk); err != nil || len(list) != 0 || unread != 0 {
		t.Fatalf("left for the app: %v, %d unread, %v", list, unread, err)
	}
}
