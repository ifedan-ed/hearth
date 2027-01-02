package push

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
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

// A chat's new messages reach an iPhone's Talk as an alert on Talk's own
// topic, grouped and collapsed by the chat, with the room for the tap and
// never the words; its reading as a background push with no alert.
func TestAPNsSendsChats(t *testing.T) {
	a, f := newFakeApple(t)
	if err := a.SendChat(t.Context(), EnvProduction, "abcd", ChatPush{Room: 9, Title: "Standup", Body: "New message from Bob"}); err != nil {
		t.Fatal(err)
	}
	got, h := f.got[0], f.header[0]
	aps := got["aps"].(map[string]any)
	alert := aps["alert"].(map[string]any)
	if alert["title"] != "Standup" || alert["body"] != "New message from Bob" || aps["thread-id"] != "talk-9" || got["room"] != 9.0 {
		t.Fatalf("payload: %v", got)
	}
	if h.Get("apns-topic") != "com.example.talk" || h.Get("apns-push-type") != "alert" || h.Get("apns-collapse-id") != "talk-9" {
		t.Fatalf("headers: %v", h)
	}
	if err := a.SendChat(t.Context(), EnvProduction, "abcd", ChatPush{Room: 9, Read: true}); err != nil {
		t.Fatal(err)
	}
	got, h = f.got[1], f.header[1]
	aps = got["aps"].(map[string]any)
	if _, ok := aps["alert"]; ok || aps["content-available"] != 1.0 || got["read"] != true || got["room"] != 9.0 {
		t.Fatalf("read payload: %v", got)
	}
	if h.Get("apns-push-type") != "background" || h.Get("apns-priority") != "5" {
		t.Fatalf("read headers: %v", h)
	}
	// Without Talk's VoIP topic, Talk's own topic is unknown: nothing sent.
	a.voipTopic = ""
	if err := a.SendChat(t.Context(), EnvProduction, "abcd", ChatPush{Room: 9}); err == nil {
		t.Fatal("sent with no Talk topic")
	}
}

// On Android a chat's new messages and their reading are data messages
// (Talk shows the notification), one collapse key per chat.
func TestFCMSendsChats(t *testing.T) {
	f, got := fakeGoogle(t, func(string) (int, string) { return 200, `{"name":"projects/proj/messages/1"}` })
	if err := f.SendChat(t.Context(), "phone", ChatPush{Room: 9, Title: "Cy", Body: "2 new messages"}); err != nil {
		t.Fatal(err)
	}
	if err := f.SendChat(t.Context(), "phone", ChatPush{Room: 9, Read: true}); err != nil {
		t.Fatal(err)
	}
	msg := (*got)[0]["message"].(map[string]any)
	if _, ok := msg["notification"]; ok {
		t.Fatalf("a chat message shows a notification of its own: %v", msg)
	}
	data, android := msg["data"].(map[string]any), msg["android"].(map[string]any)
	if data["kind"] != "chat" || data["room"] != "9" || data["title"] != "Cy" || data["body"] != "2 new messages" ||
		android["priority"] != "high" || android["collapse_key"] != "talk-9" {
		t.Fatalf("message: %v", msg)
	}
	msg = (*got)[1]["message"].(map[string]any)
	data, android = msg["data"].(map[string]any), msg["android"].(map[string]any)
	if data["kind"] != "chat-read" || data["room"] != "9" || android["priority"] != "normal" {
		t.Fatalf("read: %v", msg)
	}
}

// A chat's new messages go to a person's Talk phones only: an iPhone's
// chat token (never its VoIP token, never the Hearth app's alert token)
// and Talk's Android token; a burst is one push; reading the chat clears
// it there once, and a chat never pushed is read with no push. A chat
// token is an iPhone's alone.
func TestChatsReachTalkPhones(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	kvc := testenv.Valkey(t)
	sessions := session.NewStore(kvc, time.Hour, 24*time.Hour, 180*24*time.Hour)
	a, apple := newFakeApple(t)
	// Android's sends counted as they come (the fake's list is not for
	// reading while the queue's workers send).
	var android atomic.Int32
	f, _ := fakeGoogle(t, func(string) (int, string) {
		android.Add(1)
		return 200, `{"name":"projects/proj/messages/1"}`
	})
	svc := New(Deps{Pool: pool, Sessions: sessions, Theming: theming.New(pool), APNs: a, FCM: f, Log: slog.Default()})
	t.Cleanup(svc.Close)
	svc.chatDelay = 200 * time.Millisecond
	svc.badgeDelay = time.Hour // registering a device queues a badge of its own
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
	_, droid, _ := sessions.Create(ctx, uid, session.Full, "password", "", "app", true)
	hex := func(c string) string { return strings.Repeat(c, 64) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(svc.Register(ctx, uid, app.ID, PlatformIOS, hex("a"), EnvProduction, KindAlert, false, ""))
	must(svc.Register(ctx, uid, talk.ID, PlatformIOS, hex("b"), EnvProduction, KindVoIP, false, ""))
	must(svc.Register(ctx, uid, talk.ID, PlatformIOS, hex("c"), EnvProduction, KindChat, false, ""))
	must(svc.Register(ctx, uid, droid.ID, PlatformAndroid, strings.Repeat("t", 40), "", KindVoIP, false, ""))
	if err := svc.Register(ctx, uid, droid.ID, PlatformAndroid, strings.Repeat("u", 40), "", KindChat, false, ""); err == nil {
		t.Fatal("an Android chat token was kept")
	}
	// seen waits for n pushes in all, then a moment for any extra: the
	// iPhones' paths, what Apple got, and Android's count.
	seen := func(n int) ([]string, []map[string]any, int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		count := func() int {
			apple.mu.Lock()
			defer apple.mu.Unlock()
			return len(apple.paths) + int(android.Load())
		}
		for count() < n && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(300 * time.Millisecond)
		apple.mu.Lock()
		defer apple.mu.Unlock()
		return append([]string(nil), apple.paths...), append([]map[string]any(nil), apple.got...), int(android.Load())
	}
	for range 3 {
		svc.ChatMessages([]int64{uid}, ChatMessage{Room: 9, Name: "Standup", From: "Bob"})
	}
	p, got, g := seen(2)
	if len(p) != 1 || p[0] != hex("c") || g != 1 {
		t.Fatalf("new messages pushed to %v and %d Android", p, g)
	}
	if body := got[0]["aps"].(map[string]any)["alert"].(map[string]any)["body"]; body != "3 new messages" {
		t.Fatalf("folded: %v", body)
	}
	svc.ChatRead(uid, 9, 3)
	svc.ChatRead(uid, 9, 3)
	svc.ChatRead(uid, 10, 3)
	p, got, g = seen(4)
	if len(p) != 2 || p[1] != hex("c") || g != 2 {
		t.Fatalf("reads pushed to %v and %d Android", p, g)
	}
	// The icon's number comes with both (nothing unread in this store).
	if n := got[0]["aps"].(map[string]any)["badge"]; n != 0.0 {
		t.Fatalf("the badge with new messages: %v", n)
	}
	if n := got[1]["aps"].(map[string]any)["badge"]; n != 0.0 {
		t.Fatalf("the badge with a read chat: %v", n)
	}
	if got[1]["read"] != true {
		t.Fatalf("read push: %v", got[1])
	}
	// Read on another device within the moment it waits: nothing is pushed;
	// read up to an earlier message only, it is.
	svc.ChatMessages([]int64{uid}, ChatMessage{Room: 12, Seq: 5, From: "Ana"})
	svc.ChatRead(uid, 12, 5)
	if p, _, g = seen(4); len(p) != 2 || g != 2 {
		t.Fatalf("a chat already read pushed to %v and %d Android", p, g)
	}
	svc.ChatMessages([]int64{uid}, ChatMessage{Room: 12, Seq: 6, From: "Ana"})
	svc.ChatRead(uid, 12, 5)
	if p, _, g = seen(6); len(p) != 3 || g != 3 {
		t.Fatalf("a message not read pushed to %v and %d Android", p, g)
	}
	// An Encrypted chat between servers: only to an app that reads them.
	between := ChatMessage{Room: 11, From: "Ana", Between: true}
	svc.ChatMessages([]int64{uid}, between)
	if p, _, g = seen(6); len(p) != 3 || g != 3 {
		t.Fatalf("a chat the apps cannot read pushed to %v and %d Android", p, g)
	}
	must(svc.Register(ctx, uid, talk.ID, PlatformIOS, hex("c"), EnvProduction, KindChat, true, ""))
	must(svc.Register(ctx, uid, droid.ID, PlatformAndroid, strings.Repeat("t", 40), "", KindVoIP, true, ""))
	svc.ChatMessages([]int64{uid}, between)
	if p, _, g = seen(8); len(p) != 4 || p[3] != hex("c") || g != 4 {
		t.Fatalf("and to apps that read it: %v and %d Android", p, g)
	}
}
