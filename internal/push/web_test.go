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

// webEnv is a push Service with browsers' Web Push aimed at a stand-in
// push service, on the real database and Valkey sessions, with one person.
type webEnv struct {
	svc      *Service
	svcPush  *pushService
	notes    *notifications.Service
	sessions *session.Store
	q        *store.Queries
	userID   int64
	us       *users.Service
}

func newWebEnv(t *testing.T) webEnv {
	t.Helper()
	ctx := context.Background()
	pool := testenv.Postgres(t)
	kvc := testenv.Valkey(t)
	sessions := session.NewStore(kvc, time.Hour, 24*time.Hour, 180*24*time.Hour)
	w, stand, _, _ := standIn(t)
	svc := New(Deps{Pool: pool, Sessions: sessions, Theming: theming.New(pool), Web: w, Log: slog.Default()})
	t.Cleanup(svc.Close)
	notes := notifications.New(pool, events.NewHub(kvc, slog.Default()), svc)
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	us := users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, notes)
	u, err := us.Create(ctx, audit.Actor{}, users.NewUser{Username: "ada", Password: "long enough password"})
	if err != nil {
		t.Fatal(err)
	}
	return webEnv{svc: svc, svcPush: stand, notes: notes, sessions: sessions, q: store.New(pool), userID: u.ID, us: us}
}

// browserSession is a signed-in browser's session.
func (e webEnv) browserSession(t *testing.T, userID int64) *session.Session {
	t.Helper()
	_, s, err := e.sessions.Create(context.Background(), userID, session.Full, "password", "", "browser", false)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (e webEnv) endpoints(t *testing.T, userID int64) []string {
	t.Helper()
	subs, err := e.q.ListWebPushSubscriptions(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range subs {
		out = append(out, s.Endpoint[strings.LastIndex(s.Endpoint, "/")+1:])
	}
	return out
}

// Subscribing keeps a browser bound to its session; a bad subscription,
// or another account's while its session lives, is refused; turning off
// and signing out forget it.
func TestBrowserSubscriptions(t *testing.T) {
	ctx := context.Background()
	e := newWebEnv(t)
	b := newBrowser(t)
	s := e.browserSession(t, e.userID)
	ep := e.svcPush.URL + "/sub/one"
	if err := e.svc.RegisterWeb(ctx, e.userID, s.ID, ep, b.p256dh, b.secret); err != nil {
		t.Fatal(err)
	}
	// Again (each page load sends it): still one.
	if err := e.svc.RegisterWeb(ctx, e.userID, s.ID, ep, b.p256dh, b.secret); err != nil {
		t.Fatal(err)
	}
	if got := e.endpoints(t, e.userID); len(got) != 1 || got[0] != "one" {
		t.Fatalf("subscriptions: %v", got)
	}
	for name, sub := range map[string][3]string{
		"no push service": {"https://10.0.0.1/x", b.p256dh, b.secret},
		"a short key":     {ep, "BAAA", b.secret},
		"a short secret":  {ep, b.p256dh, "AAAA"},
	} {
		if err := e.svc.RegisterWeb(ctx, e.userID, s.ID, sub[0], sub[1], sub[2]); err != errWebSub {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Another account cannot take it while Ada's session lives.
	bob, err := e.us.Create(ctx, audit.Actor{}, users.NewUser{Username: "bob", Password: "long enough password"})
	if err != nil {
		t.Fatal(err)
	}
	bs := e.browserSession(t, bob.ID)
	if err := e.svc.RegisterWeb(ctx, bob.ID, bs.ID, ep, b.p256dh, b.secret); err != errTokenTaken {
		t.Fatalf("a live session's subscription taken over: %v", err)
	}
	// Turning off forgets it; signing out forgets the session's.
	if err := e.svc.UnregisterWeb(ctx, e.userID, ep); err != nil {
		t.Fatal(err)
	}
	if got := e.endpoints(t, e.userID); len(got) != 0 {
		t.Fatalf("after turning off: %v", got)
	}
	if err := e.svc.RegisterWeb(ctx, e.userID, s.ID, ep, b.p256dh, b.secret); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ForgetSession(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.endpoints(t, e.userID); len(got) != 0 {
		t.Fatalf("after signing out: %v", got)
	}
}

// A bell notification reaches a subscribed browser, encrypted for it; a
// subscription the push service calls gone (410) is deleted, and one whose
// session ended is dropped without a send.
func TestBellNotificationsReachBrowsers(t *testing.T) {
	ctx := context.Background()
	e := newWebEnv(t)
	live, ended := e.browserSession(t, e.userID), e.browserSession(t, e.userID)
	b, gone, old := newBrowser(t), newBrowser(t), newBrowser(t)
	for _, r := range []struct {
		s  *session.Session
		ep string
		b  browser
	}{{live, "/sub/live", b}, {live, "/sub/gone", gone}, {ended, "/sub/old", old}} {
		if err := e.svc.RegisterWeb(ctx, e.userID, r.s.ID, e.svcPush.URL+r.ep, r.b.p256dh, r.b.secret); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.sessions.Delete(ctx, ended); err != nil {
		t.Fatal(err)
	}
	announce, err := e.notes.Notify(ctx, nil, e.userID, notifications.KindShare, "Ada shared Plans", "/files/Plans")
	if err != nil {
		t.Fatal(err)
	}
	announce()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, _ := e.svcPush.sent()
		if len(got) >= 2 && len(e.endpoints(t, e.userID)) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("sent %d, subscriptions %v", len(got), e.endpoints(t, e.userID))
		}
		time.Sleep(50 * time.Millisecond)
	}
	got, bodies := e.svcPush.sent()
	if len(got) != 2 {
		t.Fatalf("%d sends: the ended session's browser was sent to", len(got))
	}
	if left := e.endpoints(t, e.userID); left[0] != "live" {
		t.Fatalf("left: %v", left)
	}
	var m WebMessage
	for i, r := range got {
		if strings.HasSuffix(r.URL.Path, "/live") {
			if err := json.Unmarshal(decrypt(t, bodies[i], b.key, b.auth), &m); err != nil {
				t.Fatal(err)
			}
		}
	}
	if m.Kind != "bell" || m.Body != "Ada shared Plans" || m.URL != "/files/Plans" || !strings.HasPrefix(m.Tag, "hearth-n:") || m.Title == "" {
		t.Fatalf("message: %+v", m)
	}
}

// New mail: one notification each up to three, one for them all beyond;
// a call rings with a high urgency and a topic its end replaces.
func TestMailAndCallMessages(t *testing.T) {
	two := mailMessages(4, []MailItem{{ID: "e1", From: "Ada", Subject: "Plans", Preview: "Ready", Mailbox: "in"}, {ID: "e 2", Mailbox: "in"}})
	if len(two) != 2 || two[0].Title != "Ada" || two[0].Body != "Plans\nReady" || two[0].URL != "/mail?open=4:e1" ||
		two[0].Tag != "hearth-mail:4:e1" || two[0].Account != 4 || two[0].Mailbox != "in" {
		t.Fatalf("one by one: %+v", two[0])
	}
	if two[1].Title != "New message" || two[1].Body != "(no subject)" || two[1].URL != "/mail?open=4:e+2" {
		t.Fatalf("no sender or subject: %+v", two[1])
	}
	many := mailMessages(4, []MailItem{{From: "Ada"}, {From: "Bob"}, {From: "Ada"}, {From: "Cy"}, {From: "Di"}, {From: "Ed"}})
	if len(many) != 1 || many[0].Title != "6 new messages" || many[0].Body != "Ada, Bob, Cy, Di" || many[0].URL != "/mail" {
		t.Fatalf("grouped: %+v", many)
	}
	ring, o := callMessage(Call{Room: 7, Call: 9, Caller: "ada", Video: true, State: CallRing})
	if ring.Title != "ada" || ring.Body != "Video call" || ring.Tag != "hearth-call:7" || ring.URL != "/talk/r/7" ||
		o.urgency != "high" || o.topic != "call7" || o.ttl != ttlRing {
		t.Fatalf("ring: %+v %+v", ring, o)
	}
	// The call's bell notification is the same notification as its ring.
	bell := bellMessage("Hearth", notifications.Notification{ID: 3, Kind: "talk", Subject: VideoCallFrom + "Ada", Link: "/talk/r/7"})
	if bell.Tag != ring.Tag || bell.Kind != "bell" {
		t.Fatalf("a call's bell: %+v", bell)
	}
	if b := bellMessage("Hearth", notifications.Notification{ID: 3, Kind: "talk", Subject: "New replies in a thread", Link: "/talk/r/7?thread=2"}); b.Tag != "hearth-n:3" {
		t.Fatalf("a thread's bell: %+v", b)
	}
	end, o := callMessage(Call{Room: 7, Call: 9, State: CallEnd})
	if end.State != CallEnd || end.Tag != ring.Tag || o.topic != "call7" || o.ttl != ttlCallEnd {
		t.Fatalf("end: %+v %+v", end, o)
	}
}

// A chat's new messages: one notification per chat and person, a burst
// folded into it ("3 new messages"); a group named, a direct chat after
// who wrote; never the words (Talk gives none).
func TestChatMessagesFold(t *testing.T) {
	ctx := context.Background()
	e := newWebEnv(t)
	e.svc.chatDelay = 300 * time.Millisecond
	b := newBrowser(t)
	s := e.browserSession(t, e.userID)
	if err := e.svc.RegisterWeb(ctx, e.userID, s.ID, e.svcPush.URL+"/sub/chat", b.p256dh, b.secret); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		e.svc.ChatMessages([]int64{e.userID}, ChatMessage{Room: 9, Name: "Standup", From: "Bob"})
	}
	e.svc.ChatMessages([]int64{e.userID}, ChatMessage{Room: 10, From: "Cy"})
	deadline := time.Now().Add(10 * time.Second)
	for {
		if got, _ := e.svcPush.sent(); len(got) >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond)
	_, bodies := e.svcPush.sent()
	if len(bodies) != 2 {
		t.Fatalf("%d sends, want one per chat", len(bodies))
	}
	got := map[string]WebMessage{}
	for _, body := range bodies {
		var m WebMessage
		if err := json.Unmarshal(decrypt(t, body, b.key, b.auth), &m); err != nil {
			t.Fatal(err)
		}
		got[m.Tag] = m
	}
	if m := got["hearth-talk:9"]; m.Kind != "talk" || m.Title != "Standup" || m.Body != "3 new messages" || m.URL != "/talk/r/9" || m.Room != 9 {
		t.Fatalf("the group's: %+v", m)
	}
	if m := got["hearth-talk:10"]; m.Title != "Cy" || m.Body != "New message" {
		t.Fatalf("the direct chat's: %+v", m)
	}
	if one := chatMessage(ChatMessage{Room: 9, Name: "Standup", From: "Bob"}, 1); one.Body != "New message from Bob" {
		t.Fatalf("one in a group: %+v", one)
	}
}
