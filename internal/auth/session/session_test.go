package session

import (
	"context"
	"testing"
	"time"

	"hearth/internal/fault"
	"hearth/internal/testenv"
)

func TestLifecycle(t *testing.T) {
	ctx := context.Background()
	st := NewStore(testenv.Valkey(t), time.Hour, 24*time.Hour, 48*time.Hour)
	tok, sess, err := st.Create(ctx, 7, Full, "password", "203.0.113.1", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	if sess.ID == tok || len(sess.CSRF) < 40 || sess.ConfirmedAt.IsZero() {
		t.Fatalf("bad session %+v", sess)
	}
	got, err := st.Get(ctx, tok)
	if err != nil || got == nil || got.UserID != 7 || got.CSRF != sess.CSRF {
		t.Fatalf("get: %+v %v", got, err)
	}
	if got, _ := st.Get(ctx, tok+"x"); got != nil {
		t.Fatal("wrong token found a session")
	}
	tok2, s2, _ := st.Create(ctx, 7, Full, "password", "", "", false)
	_, other, _ := st.Create(ctx, 8, Full, "password", "", "", false)
	list, _ := st.List(ctx, 7)
	if len(list) != 2 {
		t.Fatalf("list: %d", len(list))
	}
	if f, _ := st.Find(ctx, 7, other.ID); f != nil {
		t.Fatal("found another person's session")
	}
	ended, err := st.EndAll(ctx, 7, s2.ID)
	if err != nil || len(ended) != 1 {
		t.Fatalf("end all: %v %v", ended, err)
	}
	if got, _ := st.Get(ctx, tok); got != nil {
		t.Fatal("ended session still works")
	}
	if got, _ := st.Get(ctx, tok2); got == nil {
		t.Fatal("kept session ended")
	}
}

func TestLimits(t *testing.T) {
	ctx := context.Background()
	st := NewStore(testenv.Valkey(t), time.Hour, 24*time.Hour, 48*time.Hour)
	now := time.Now()
	st.now = func() time.Time { return now }
	tok, _, _ := st.Create(ctx, 1, Full, "password", "", "", false)
	pend, _, _ := st.Create(ctx, 1, Pending, "password", "", "", false)
	// Past the overall limit even a session in use ends.
	st.now = func() time.Time { return now.Add(25 * time.Hour) }
	if got, _ := st.Get(ctx, tok); got != nil {
		t.Fatal("session outlived its maximum")
	}
	// A pending session lasts minutes.
	st.now = func() time.Time { return now.Add(6 * time.Minute) }
	if got, _ := st.Get(ctx, pend); got != nil {
		t.Fatal("pending session outlived five minutes")
	}
}

// An app session has no overall limit: used now and then it lives on past
// any browser's maximum, unused for AppIdle it ends; and the per-person
// index keeps it listed all that time.
func TestAppLifetime(t *testing.T) {
	ctx := context.Background()
	kvc := testenv.Valkey(t)
	st := NewStore(kvc, time.Hour, 24*time.Hour, 10*24*time.Hour)
	now := time.Now()
	st.now = func() time.Time { return now }
	tok, sess, err := st.Create(ctx, 3, Full, "password", "", "app", true)
	if err != nil || !sess.App {
		t.Fatalf("create: %+v %v", sess, err)
	}
	// A browser session made later must not cut the index short.
	if _, _, err := st.Create(ctx, 3, Full, "password", "", "browser", false); err != nil {
		t.Fatal(err)
	}
	// Used every 9 days for 90 days: still signed in.
	for day := 9; day <= 90; day += 9 {
		st.now = func() time.Time { return now.Add(time.Duration(day) * 24 * time.Hour) }
		got, err := st.Get(ctx, tok)
		if err != nil || got == nil || !got.App {
			t.Fatalf("day %d: app session ended (%v)", day, err)
		}
	}
	pttl, err := kvc.Do(ctx, kvc.B().Pttl().Key(userKey(3)).Build()).AsInt64()
	if err != nil || pttl < (9*24*time.Hour).Milliseconds() {
		t.Fatalf("index expires too soon: %d ms %v", pttl, err)
	}
	list, _ := st.List(ctx, 3)
	listed := false
	for _, x := range list {
		listed = listed || x.ID == sess.ID
	}
	if !listed {
		t.Fatalf("app session missing from the list: %+v", list)
	}
	// Then unused for longer than AppIdle: ended.
	st.now = func() time.Time { return now.Add(101 * 24 * time.Hour) }
	if got, _ := st.Get(ctx, tok); got != nil {
		t.Fatal("app session outlived its idle limit")
	}
}

// TestSecondFactor: every sign-in that went past the password counts, the
// password alone (and anything unknown) does not.
func TestSecondFactor(t *testing.T) {
	for method, want := range map[string]bool{
		SigninPassword: false, SigninPasswordTOTP: true, SigninPasswordBackupCode: true,
		SigninPasswordPasskey: true, SigninPasskey: true, "": false, "password+something": false,
		// A mailed code proves the mailbox only (organisations, O2).
		SigninPasswordEmailCode: false,
		// A Kerberos ticket is the password step; its second step counts,
		// and so does a ticket the admins count as both factors.
		SigninKerberos: false, "kerberos+totp": true, "kerberos+backup_code": true, "kerberos+passkey": true,
		"kerberos+email_code": false, SigninKerberosStrong: true,
	} {
		if got := (&Session{Method: method}).SecondFactor(); got != want {
			t.Errorf("%q: %v", method, got)
		}
	}
}

// TestKerberosMethods: a pending Kerberos sign-in names its second step
// after the ticket, and every Kerberos session says it is one.
func TestKerberosMethods(t *testing.T) {
	k := &Session{Method: SigninKerberos}
	if got := k.WithSecond("totp"); got != "kerberos+totp" {
		t.Fatal(got)
	}
	if got := k.WithSecond("email_code"); got != "kerberos+email_code" {
		t.Fatal(got)
	}
	if got := (&Session{Method: SigninPassword}).WithSecond("email_code"); got != SigninPasswordEmailCode {
		t.Fatal(got)
	}
	for method, want := range map[string]bool{SigninKerberos: true, "kerberos+totp": true, SigninKerberosStrong: true,
		SigninPassword: false, SigninSSO: false, "kerberosx": false} {
		if got := (&Session{Method: method}).ViaKerberos(); got != want {
			t.Errorf("%q: %v", method, got)
		}
	}
}

// A web view's session is a browser session that ends with the app
// session it came from, however it ends: signed out, expired unused, or
// gone in "sign out everywhere" (which keeps the app when asked from its
// own web view).
func TestChildSession(t *testing.T) {
	ctx := context.Background()
	st := NewStore(testenv.Valkey(t), time.Hour, 24*time.Hour, 48*time.Hour)
	now := time.Now()
	st.now = func() time.Time { return now }

	_, app, _ := st.Create(ctx, 3, Full, SigninPasswordTOTP, "", "app", true)
	tok, child, err := st.CreateChild(ctx, app, "203.0.113.9", "webview")
	if err != nil {
		t.Fatal(err)
	}
	if child.App || child.Parent != app.ID || child.Method != SigninPasswordTOTP || !child.ConfirmedAt.IsZero() || child.CSRF == app.CSRF {
		t.Fatalf("child: %+v", child)
	}
	if got, _ := st.GetBrowser(ctx, tok); got == nil {
		t.Fatal("child is no browser session")
	}
	if got, _ := st.GetApp(ctx, tok); got != nil {
		t.Fatal("child works as an app token")
	}
	// Its lifetime is a browser's: past SESSION_MAX it ends although the
	// app session lives on.
	st.now = func() time.Time { return now.Add(25 * time.Hour) }
	if got, _ := st.Get(ctx, tok); got != nil {
		t.Fatal("child outlived a browser session's maximum")
	}

	// The app signs out: the child ends at once.
	st.now = func() time.Time { return now }
	tok, _, _ = st.CreateChild(ctx, app, "", "webview")
	if err := st.Delete(ctx, app); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Get(ctx, tok); got != nil {
		t.Fatal("child outlived its app session")
	}

	// The app session expires unused: the child goes with it, also from
	// the list.
	_, app2, _ := st.Create(ctx, 3, Full, SigninPassword, "", "app", true)
	tok2, _, _ := st.CreateChild(ctx, app2, "", "webview")
	st.now = func() time.Time { return now.Add(30 * time.Minute) }
	if got, _ := st.Get(ctx, tok2); got == nil {
		t.Fatal("child ended early")
	}
	st.now = func() time.Time { return now.Add(49 * time.Hour) }
	list, _ := st.List(ctx, 3)
	for _, x := range list {
		if x.Parent != "" {
			t.Fatalf("orphaned child listed: %+v", x)
		}
	}

	// "Sign out everywhere" from the web view keeps it and its app.
	st.now = func() time.Time { return now.Add(50 * time.Hour) }
	_, app3, _ := st.Create(ctx, 3, Full, SigninPassword, "", "app", true)
	tok3, child3, _ := st.CreateChild(ctx, app3, "", "webview")
	other, _, _ := st.Create(ctx, 3, Full, SigninPassword, "", "laptop", false)
	ended, err := st.EndAll(ctx, 3, child3.ID)
	if err != nil {
		t.Fatal(err)
	}
	// (The app session left from above is still in Valkey, its expiry
	// being the store's clock's, so it may be in ended too.)
	for _, id := range ended {
		if id == child3.ID || id == app3.ID {
			t.Fatalf("ended the web view or its app: %v", ended)
		}
	}
	if got, _ := st.Get(ctx, tok3); got == nil {
		t.Fatal("the web view's own session ended")
	}
	if got, _ := st.Get(ctx, other); got != nil {
		t.Fatal("the other browser stayed signed in")
	}

	// The same from a page of an app that another app signed in: the whole
	// line it hangs from stays.
	st.now = func() time.Time { return now.Add(51 * time.Hour) }
	_, talk, err := st.CreateAppChild(ctx, app3, "talk", "Phone", "", "talk")
	if err != nil {
		t.Fatal(err)
	}
	tok4, view4, _ := st.CreateChild(ctx, talk, "", "webview")
	if _, err := st.EndAll(ctx, 3, view4.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Get(ctx, tok4); got == nil {
		t.Fatal("the page was signed out with the app its app came from")
	}
}

// TestPolicyLimits: an organisation's limits (O3) end a browser's
// session sooner, unused or by age, and never an app's or a web view's;
// a raised policy version gives a live session its new limits on its
// next use.
func TestPolicyLimits(t *testing.T) {
	ctx := context.Background()
	st := NewStore(testenv.Valkey(t), time.Hour*24, 30*24*time.Hour, 180*24*time.Hour)
	now := time.Now()
	st.now = func() time.Time { return now }
	lim := Limits{IdleMinutes: 10, MaxHours: 2}
	at := func(d time.Duration) { st.now = func() time.Time { return now.Add(d) } }
	browser, _, _ := st.CreateWith(ctx, 1, Full, "password", "", "", false, Extra{Limits: lim})
	aged, _, _ := st.CreateWith(ctx, 1, Full, "password", "", "", false, Extra{Limits: lim})
	app, appSess, _ := st.CreateWith(ctx, 1, Full, "password", "", "", true, Extra{Limits: lim})
	view, _, _ := st.CreateChild(ctx, appSess, "", "")

	// Used every 9 minutes, the browser lives on; the app and its web
	// view too.
	for i := 1; i <= 3; i++ {
		at(time.Duration(i*9) * time.Minute)
		for name, tok := range map[string]string{"browser": browser, "aged": aged, "app": app, "view": view} {
			if got, _ := st.Get(ctx, tok); got == nil {
				t.Fatalf("%s ended at %d minutes", name, i*9)
			}
		}
	}
	// The second browser in use at 36 minutes; at 38 the first has been
	// unused for 11 and ends, the app does not.
	at(36 * time.Minute)
	if got, _ := st.Get(ctx, aged); got == nil {
		t.Fatal("the second browser ended early")
	}
	at(27*time.Minute + 11*time.Minute)
	if got, _ := st.Get(ctx, browser); got != nil {
		t.Fatal("the browser outlived its idle limit")
	}
	if got, _ := st.Get(ctx, app); got == nil {
		t.Fatal("the app was signed out by an idle limit")
	}
	// Used throughout, the second browser still ends at two hours.
	for m := 44; m < 120; m += 8 {
		at(time.Duration(m) * time.Minute)
		if got, _ := st.Get(ctx, aged); got == nil {
			t.Fatalf("the second browser ended at %d minutes in use", m)
		}
		_, _ = st.Get(ctx, app)
	}
	at(121 * time.Minute)
	if got, _ := st.Get(ctx, aged); got != nil {
		t.Fatal("the browser outlived its longest session")
	}
	if got, _ := st.Get(ctx, app); got == nil {
		t.Fatal("the app was ended by the longest session")
	}

	// A policy changed: a session made without limits takes them on its
	// next use, through the limiter, once.
	at(0)
	calls := 0
	st.SetLimiter(func(context.Context, int64) (Limits, error) { calls++; return Limits{IdleMinutes: 5}, nil })
	free, _, _ := st.Create(ctx, 2, Full, "password", "", "", false)
	if err := st.BumpPolicy(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get(ctx, free)
	if err != nil || got == nil || got.IdleMinutes != 5 {
		t.Fatalf("after a policy change: %+v %v", got, err)
	}
	_, _ = st.Get(ctx, free)
	if calls != 1 {
		t.Fatalf("the limiter ran %d times", calls)
	}
	at(6 * time.Minute)
	if got, _ := st.Get(ctx, free); got != nil {
		t.Fatal("the new idle limit did not hold")
	}
}

// BenchmarkGet: a request's session read, alone and with the policy
// version read beside it in the same round trip (O3; docs/performance.md,
// "Organisations").
func BenchmarkGet(b *testing.B) {
	ctx := context.Background()
	for _, limited := range []bool{false, true} {
		st := NewStore(testenv.Valkey(b), time.Hour, 24*time.Hour, 48*time.Hour)
		if limited {
			st.SetLimiter(func(context.Context, int64) (Limits, error) { return Limits{}, nil })
		}
		tok, _, _ := st.Create(ctx, 1, Full, "password", "", "", false)
		name := "alone"
		if limited {
			name = "with-policy-version"
		}
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				if s, err := st.Get(ctx, tok); err != nil || s == nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// A session ended while a request of its own was being answered stays
// ended: the write that notes the visit, or a fresh confirmation, never
// brings it back (it would be in no list, so "sign out everywhere" could
// not find it again).
func TestEndedSessionStaysEnded(t *testing.T) {
	ctx := context.Background()
	st := NewStore(testenv.Valkey(t), time.Hour, 24*time.Hour, 48*time.Hour)
	for _, app := range []bool{false, true} {
		tok, _, err := st.Create(ctx, 7, Full, "password", "", "", app)
		if err != nil {
			t.Fatal(err)
		}
		// What a request holds after reading its session.
		held, err := st.Get(ctx, tok)
		if err != nil || held == nil {
			t.Fatalf("get: %+v %v", held, err)
		}
		if _, err := st.EndAll(ctx, 7, ""); err != nil {
			t.Fatal(err)
		}
		if err := st.save(ctx, held, false); err != errEnded {
			t.Fatalf("app %v: noting the visit answered %v", app, err)
		}
		if err := st.Confirm(ctx, held); err != fault.Unauthorized {
			t.Fatalf("app %v: confirming answered %v", app, err)
		}
		if got, _ := st.Get(ctx, tok); got != nil {
			t.Fatalf("app %v: the ended session works again", app)
		}
	}
}
