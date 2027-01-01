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
	must(svc.Register(ctx, u.ID, live.ID, PlatformIOS, hex("a"), EnvProduction, KindAlert, false, ""))
	must(svc.Register(ctx, u.ID, ended.ID, PlatformIOS, hex("b"), EnvProduction, KindAlert, false, ""))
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
	must(svc.Register(ctx, u.ID, live.ID, PlatformIOS, "dead"+hex("c")[4:], EnvProduction, KindAlert, false, ""))
	r, err := svc.Test(ctx, u.ID)
	must(err)
	if r.IOS.Sent != 1 || r.IOS.Failed != 1 {
		t.Fatalf("report: %+v", r)
	}
	devs, _ = store.New(pool).ListPushDevices(ctx, store.ListPushDevicesParams{UserID: u.ID, Kind: KindAlert})
	if len(devs) != 1 {
		t.Fatalf("dead token kept: %+v", devs)
	}
	// A token registered by another account is refused while the session
	// that registered it lives, and moves once it has ended.
	v, _ := us.Create(ctx, audit.Actor{}, users.NewUser{Username: "bob", Password: "long enough password"})
	_, bobs, _ := sessions.Create(ctx, v.ID, session.Full, "password", "", "app", true)
	if err := svc.Register(ctx, v.ID, bobs.ID, PlatformIOS, hex("a"), EnvProduction, KindAlert, false, ""); err != errTokenTaken {
		t.Fatalf("a live session's token taken over: %v", err)
	}
	must(sessions.Delete(ctx, live))
	must(svc.Register(ctx, v.ID, bobs.ID, PlatformIOS, hex("a"), EnvProduction, KindAlert, false, ""))
	if devs, _ = store.New(pool).ListPushDevices(ctx, store.ListPushDevicesParams{UserID: u.ID, Kind: KindAlert}); len(devs) != 0 {
		t.Fatalf("token still Ada's: %+v", devs)
	}
}

// Reading or removing notifications tells the person's phones the unread
// count left, silently (a badge and a wake: no alert or sound on an
// iPhone, a data message on Android), once for a run of changes; reading
// what was read, or removing what is gone, sends nothing.
func TestBadgeAfterReads(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	kvc := testenv.Valkey(t)
	sessions := session.NewStore(kvc, time.Hour, 24*time.Hour, 180*24*time.Hour)
	a, apple := newFakeApple(t)
	pushed := make(chan struct{}, 10)
	apple.answer = func(string) (int, string) { pushed <- struct{}{}; return 200, "" }
	f, google := fakeGoogle(t, func(string) (int, string) { pushed <- struct{}{}; return 200, `{"name":"projects/proj/messages/1"}` })
	svc := New(Deps{Pool: pool, Sessions: sessions, Theming: theming.New(pool), APNs: a, FCM: f, Log: slog.Default()})
	svc.badgeDelay = 300 * time.Millisecond
	t.Cleanup(svc.Close)
	notes := notifications.New(pool, events.NewHub(kvc, slog.Default()), svc)
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	us := users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, notes)
	u, err := us.Create(ctx, audit.Actor{}, users.NewUser{Username: "ada", Password: "long enough password"})
	if err != nil {
		t.Fatal(err)
	}
	_, phone, _ := sessions.Create(ctx, u.ID, session.Full, "password", "", "app", true)
	if err := svc.Register(ctx, u.ID, phone.ID, PlatformIOS, strings.Repeat("a", 64), EnvProduction, KindAlert, false, ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.Register(ctx, u.ID, phone.ID, PlatformAndroid, strings.Repeat("b", 40), "", KindAlert, false, ""); err != nil {
		t.Fatal(err)
	}
	// Five unread, stored without a push of their own.
	var ids []int64
	for _, s := range []string{"one", "two", "three", "four", "five"} {
		n, err := store.New(pool).CreateNotification(ctx, store.CreateNotificationParams{UserID: u.ID, Kind: notifications.KindShare, Subject: s, Link: "/files"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, n.ID)
	}
	// wait takes the pushes of one badge (the iPhone's and the Android's)
	// and checks no third comes.
	wait := func() {
		t.Helper()
		for range 2 {
			select {
			case <-pushed:
			case <-time.After(10 * time.Second):
				t.Fatal("no badge push arrived")
			}
		}
		select {
		case <-pushed:
			t.Fatal("a run of reads sent more than one badge push")
		case <-time.After(3 * svc.badgeDelay):
		}
	}
	check := func(i int, want int64) {
		t.Helper()
		apple.mu.Lock()
		body, h := apple.got[i], apple.header[i]
		apple.mu.Unlock()
		aps := body["aps"].(map[string]any)
		// The badge, the wake and whose it is, nothing shown or sounded.
		if len(aps) != 2 || aps["badge"] != float64(want) || aps["content-available"] != 1.0 || body["account"] != float64(u.ID) || len(body) != 2 {
			t.Fatalf("iPhone badge push: %v", body)
		}
		if h.Get("apns-push-type") != "alert" || h.Get("apns-priority") != "5" || h.Get("apns-collapse-id") != "badge" {
			t.Fatalf("iPhone badge headers: %v", h)
		}
		msg := (*google)[i]["message"].(map[string]any)
		data := msg["data"].(map[string]any)
		if msg["notification"] != nil || data["kind"] != "badge" || data["badge"] != strconv.FormatInt(want, 10) ||
			msg["android"].(map[string]any)["priority"] != "normal" {
			t.Fatalf("Android badge push: %v", msg)
		}
	}

	// Two read in a row: one push, with the count left after both.
	for _, id := range ids[:2] {
		if err := notes.MarkRead(ctx, u.ID, id); err != nil {
			t.Fatal(err)
		}
	}
	wait()
	check(0, 3)
	// One dismissed (on the web, say): the phones are told, so the app
	// withdraws what it showed of it; dismissing it again tells nothing.
	if err := notes.Delete(ctx, u.ID, ids[2]); err != nil {
		t.Fatal(err)
	}
	wait()
	check(1, 2)
	if err := notes.Delete(ctx, u.ID, ids[2]); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pushed:
		t.Fatal("dismissing a notification that is gone sent a badge")
	case <-time.After(3 * svc.badgeDelay):
	}
	// Clear all up to the fourth: the fifth, newer than the list that
	// was cleared, stays unread.
	if err := notes.Clear(ctx, u.ID, ids[3]); err != nil {
		t.Fatal(err)
	}
	wait()
	check(2, 1)
	if left, _, err := notes.List(ctx, u.ID, 50); err != nil || len(left) != 1 || left[0].ID != ids[4] {
		t.Fatalf("after clear: %v %v", left, err)
	}
	// Read again: the count did not drop, nothing is sent.
	if err := notes.MarkRead(ctx, u.ID, ids[0]); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pushed:
		t.Fatal("a read of a read notification sent a badge")
	case <-time.After(3 * svc.badgeDelay):
	}
	// Mark all read: zero.
	if err := notes.MarkRead(ctx, u.ID, 0); err != nil {
		t.Fatal(err)
	}
	wait()
	check(3, 0)
	if err := notes.MarkRead(ctx, u.ID, 0); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pushed:
		t.Fatal("mark all read with none unread sent a badge")
	case <-time.After(3 * svc.badgeDelay):
	}
}
