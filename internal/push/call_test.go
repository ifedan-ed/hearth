package push

import (
	"context"
	"encoding/json"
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

// ring is the call push the tests send: no key of any kind may be in it.
var ring = Call{Room: 7, Call: 3, Caller: "Ben Okafor", Video: true, State: CallRing}

// A call reaches Apple as a VoIP push on the Talk app's VoIP topic, with
// the room, the call and the caller and nothing else (no alert, no key).
func TestAPNsSendsCalls(t *testing.T) {
	a, f := newFakeApple(t)
	if err := a.SendCall(t.Context(), EnvProduction, "abcd", ring); err != nil {
		t.Fatal(err)
	}
	got := f.got[0]
	call := got["call"].(map[string]any)
	if call["room"] != 7.0 || call["call"] != 3.0 || call["caller"] != "Ben Okafor" || call["video"] != true || call["state"] != "ring" {
		t.Fatalf("payload: %v", got)
	}
	if _, ok := got["aps"].(map[string]any)["alert"]; ok {
		t.Fatalf("a call push carries an alert: %v", got)
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(strings.ToLower(string(raw)), "key") {
		t.Fatalf("a key in a call push: %s", raw)
	}
	// No VoIP topic set: calls are off on Apple, never sent to the alert
	// topic instead.
	a.voipTopic = ""
	if err := a.SendCall(t.Context(), EnvProduction, "abcd", ring); err == nil {
		t.Fatal("sent with no VoIP topic")
	}
}

// A call reaches Android as a data-only, high-priority FCM message that
// lives no longer than a ring.
func TestFCMSendsCalls(t *testing.T) {
	f, got := fakeGoogle(t, func(string) (int, string) { return 200, `{"name":"projects/proj/messages/1"}` })
	if err := f.SendCall(t.Context(), "phone", ring); err != nil {
		t.Fatal(err)
	}
	msg := (*got)[0]["message"].(map[string]any)
	if _, ok := msg["notification"]; ok {
		t.Fatalf("a call message shows a notification of its own: %v", msg)
	}
	data := msg["data"].(map[string]any)
	if data["kind"] != "call" || data["room"] != "7" || data["call"] != "3" || data["caller"] != "Ben Okafor" ||
		data["video"] != "true" || data["state"] != "ring" {
		t.Fatalf("data: %v", data)
	}
	android := msg["android"].(map[string]any)
	if android["priority"] != "high" || android["ttl"] != "30s" {
		t.Fatalf("android: %v", android)
	}
}

// Calls go only to a person's VoIP tokens of live sessions, and
// notifications only to their alert tokens; registering checks the kind.
func TestCallsRingOnlyVoIPTokens(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	kvc := testenv.Valkey(t)
	sessions := session.NewStore(kvc, time.Hour, 24*time.Hour, 180*24*time.Hour)
	a, apple := newFakeApple(t)
	f, google := fakeGoogle(t, func(string) (int, string) { return 200, `{"name":"projects/proj/messages/1"}` })
	svc := New(Deps{Pool: pool, Sessions: sessions, Theming: theming.New(pool), APNs: a, FCM: f, Log: slog.Default()})
	t.Cleanup(svc.Close)
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	notes := notifications.New(pool, events.NewHub(kvc, slog.Default()), svc)
	u, err := users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, notes).
		Create(ctx, audit.Actor{}, users.NewUser{Username: "ada", Password: "long enough password"})
	if err != nil {
		t.Fatal(err)
	}
	uid := u.ID
	_, app, _ := sessions.Create(ctx, uid, session.Full, "password", "", "app", true)
	_, talk, _ := sessions.Create(ctx, uid, session.Full, "password", "", "app", true)
	hex := func(c string) string { return strings.Repeat(c, 64) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(svc.Register(ctx, uid, app.ID, PlatformIOS, hex("a"), EnvProduction, KindAlert, false, ""))
	must(svc.Register(ctx, uid, talk.ID, PlatformIOS, hex("b"), EnvProduction, KindVoIP, false, ""))
	must(svc.Register(ctx, uid, talk.ID, PlatformAndroid, strings.Repeat("t", 40), "", KindVoIP, false, ""))
	if err := svc.Register(ctx, uid, talk.ID, PlatformIOS, hex("c"), EnvProduction, "pager", false, ""); err == nil {
		t.Fatal("an unknown kind was kept")
	}

	paths := func() []string {
		apple.mu.Lock()
		defer apple.mu.Unlock()
		return append([]string(nil), apple.paths...)
	}
	r, err := svc.SendCall(ctx, uid, ring)
	must(err)
	if r.IOS.Sent != 1 || r.Android.Sent != 1 {
		t.Fatalf("report: %+v", r)
	}
	if p := paths(); len(p) != 1 || p[0] != hex("b") || len(*google) != 1 {
		t.Fatalf("pushed to %v and %d Android", p, len(*google))
	}
	// Answered on the phone of a session: that phone is told nothing, and
	// its device is neither counted nor touched; the person's others are.
	_, tablet, _ := sessions.Create(ctx, uid, session.Full, "password", "", "app", true)
	must(svc.Register(ctx, uid, tablet.ID, PlatformIOS, hex("d"), EnvProduction, KindVoIP, false, ""))
	r, err = svc.SendCall(ctx, uid, Call{Room: 7, Call: 3, State: CallAnswered, But: talk.ID})
	must(err)
	if p := paths(); r.IOS.Sent != 1 || r.IOS.Failed != 0 || r.Android.Sent != 0 || len(p) != 2 || p[1] != hex("d") || len(*google) != 1 {
		t.Fatalf("answered on a phone: %+v, pushed to %v and %d Android", r, p, len(*google))
	}
	must(svc.Unregister(ctx, uid, hex("d")))
	apple.mu.Lock()
	apple.paths = apple.paths[:1]
	apple.mu.Unlock()
	// A notification goes to the alert token only.
	_, err = svc.Test(ctx, uid)
	must(err)
	if p := paths(); len(p) != 2 || p[1] != hex("a") {
		t.Fatalf("notification pushed to %v", p)
	}
	// Ringing a crowd goes through the queue and never waits.
	svc.Call([]int64{uid}, Call{Room: 7, Call: 3, State: CallEnd})
	deadline := time.Now().Add(10 * time.Second)
	for len(paths()) < 3 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if p := paths(); len(p) != 3 || p[2] != hex("b") {
		t.Fatalf("the end of the call pushed to %v", p)
	}
	devs, _ := store.New(pool).ListPushDevices(ctx, store.ListPushDevicesParams{UserID: uid, Kind: KindVoIP})
	if len(devs) != 2 {
		t.Fatalf("voip devices: %+v", devs)
	}
}
