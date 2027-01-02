package shares_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/auth/tries"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/files"
	hmail "hearth/internal/mail"
	"hearth/internal/notifications"
	"hearth/internal/ocm"
	"hearth/internal/secretbox"
	"hearth/internal/shares"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

type fakeMail struct{ sent []hmail.Message }

func (f *fakeMail) Enabled() bool { return f != nil }
func (f *fakeMail) Send(_ context.Context, m hmail.Message) error {
	f.sent = append(f.sent, m)
	return nil
}

type noSessions struct{}

func (noSessions) EndSessions(context.Context, int64, string) error { return nil }
func (noSessions) EndSyncDevices(context.Context, int64) error      { return nil }

type env struct {
	t     *testing.T
	ctx   context.Context
	files *files.Service
	sh    *shares.Service
	us    *users.Service
	q     *store.Queries
	mail  *fakeMail
	pool  *pgxpool.Pool
	hub   *events.Hub
}

// byHand has u add received shares to their files by hand (Settings,
// Files): each waits under Shared until Add to My files.
func (e *env) byHand(u files.User) {
	e.t.Helper()
	if _, err := e.sh.SetSettings(e.ctx, u, shares.ShareSettings{AddManually: true}); err != nil {
		e.t.Fatal(err)
	}
}

func newEnv(t *testing.T, mailOn bool) *env {
	pool := testenv.Postgres(t)
	kv := testenv.Valkey(t)
	b, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hub := events.NewHub(kv, slog.Default())
	fs := files.New(files.Deps{Pool: pool, Primary: b, Hub: hub, Log: slog.Default(), Locks: files.NewLocks(kv)})
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	hasher := password.NewHasher(fast, 2, "")
	notes := notifications.New(pool, hub, nil)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, _ := secretbox.New(key)
	var m *fakeMail
	var mailer shares.Mailer = (*fakeMail)(nil)
	if mailOn {
		m = &fakeMail{}
		mailer = m
	}
	us := users.New(pool, hasher, noSessions{}, notes)
	sh := shares.New(shares.Deps{Pool: pool, Files: fs, Notes: notes, Hasher: hasher, Tries: tries.New(kv, 30, time.Minute),
		Box: box, Mailer: mailer, Log: slog.Default(), Origin: "https://hearth.test", MasterKey: key,
		Federation: shares.Federation{OCM: ocm.New(ocm.Config{Pool: pool, Log: slog.Default(), Origin: "https://hearth.test", MasterKey: key,
			Enabled: true, AllowInsecure: true})}, Guests: us})
	return &env{t: t, ctx: context.Background(), files: fs, sh: sh, us: us, q: store.New(pool), mail: m, pool: pool, hub: hub}
}

func (e *env) user(name, kind string) files.User {
	u, err := e.us.Create(e.ctx, audit.Actor{}, users.NewUser{Username: name, Password: "long enough password", Kind: kind})
	if err != nil {
		e.t.Fatal(err)
	}
	return files.User{ID: u.ID, Username: name, Guest: kind == "guest"}
}

func (e *env) write(u files.User, p, body string) {
	e.t.Helper()
	if _, _, err := e.files.Write(e.ctx, u, p, strings.NewReader(body), int64(len(body)), files.WriteOptions{}); err != nil {
		e.t.Fatalf("write %s: %v", p, err)
	}
}

func (e *env) read(u files.User, p string) (string, error) {
	r, _, err := e.files.Read(e.ctx, u, p, 0, -1)
	if err != nil {
		return "", err
	}
	defer r.Close()
	b, _ := io.ReadAll(r)
	return string(b), nil
}

func perm(p files.Perm) *files.Perm { return &p }

// place is the recipient's Add to My files: for a share placed at once
// it answers where the share already is, for one waiting (byHand) it
// adds it.
func (e *env) place(u files.User, shareID int64) {
	e.t.Helper()
	if _, err := e.files.PlaceShare(e.ctx, u, shareID); err != nil {
		e.t.Fatalf("place share %d for %s: %v", shareID, u.Username, err)
	}
}
func str(s string) *string { return &s }

func TestPermissionsCapsAndGuests(t *testing.T) {
	e := newEnv(t, false)
	dan, eve, cy := e.user("dan", "user"), e.user("eve", "user"), e.user("cy", "user")
	gus := e.user("gus", "guest")
	e.files.Mkdir(e.ctx, dan, "/Box")
	e.write(dan, "/Box/a.txt", "a")

	// Read and share, no writing.
	s1, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Box", Type: shares.TypeUser, WithID: eve.ID, Permissions: perm(files.PermRead | files.PermShare)})
	if err != nil || s1.WithName == "" || !s1.Mine {
		t.Fatalf("create: %+v %v", s1, err)
	}
	e.place(eve, s1.ID)
	if got, err := e.read(eve, "/Box/a.txt"); err != nil || got != "a" {
		t.Fatalf("eve reads: %q %v", got, err)
	}
	if _, _, err := e.files.Write(e.ctx, eve, "/Box/b.txt", strings.NewReader("b"), 1, files.WriteOptions{}); !errors.Is(err, files.ErrForbidden) {
		t.Fatalf("eve wrote: %v", err)
	}
	// Eve may pass it on, but never with more than she has.
	if _, err := e.sh.Create(e.ctx, eve, shares.Request{Path: "/Box", Type: shares.TypeUser, WithID: cy.ID, Permissions: perm(files.PermRead | files.PermUpdate)}); !errors.Is(err, shares.ErrNoShare) {
		t.Fatalf("reshare with more: %v", err)
	}
	s2, err := e.sh.Create(e.ctx, eve, shares.Request{Path: "/Box", Type: shares.TypeUser, WithID: cy.ID})
	if err != nil {
		t.Fatalf("reshare: %v", err)
	}
	e.place(cy, s2.ID)
	if got, _ := e.read(cy, "/Box/a.txt"); got != "a" {
		t.Fatal("cy cannot read the reshare")
	}
	// Without the share bit, cy cannot pass it on.
	if _, err := e.sh.Create(e.ctx, cy, shares.Request{Path: "/Box", Type: shares.TypeLink}); !errors.Is(err, shares.ErrNoShare) {
		t.Fatalf("cy shared on: %v", err)
	}
	// Self, twice, guests, no root.
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Box", Type: shares.TypeUser, WithID: dan.ID}); !errors.Is(err, shares.ErrSelf) {
		t.Fatalf("self: %v", err)
	}
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Box", Type: shares.TypeUser, WithID: eve.ID}); !errors.Is(err, shares.ErrDuplicate) {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/", Type: shares.TypeLink}); !errors.Is(err, shares.ErrNoShare) {
		t.Fatalf("shared the root: %v", err)
	}
	// A guest receives, but cannot share.
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Box/a.txt", Type: shares.TypeUser, WithID: gus.ID}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.read(gus, "/a.txt"); got != "a" {
		t.Fatal("guest cannot read")
	}
	if _, err := e.sh.Create(e.ctx, gus, shares.Request{Path: "/a.txt", Type: shares.TypeLink}); !errors.Is(err, shares.ErrGuest) {
		t.Fatalf("guest shared: %v", err)
	}
	// Eve cannot change dan's share; dan can; deleting removes it for eve.
	if _, err := e.sh.Update(e.ctx, eve, s1.ID, shares.Request{Permissions: perm(files.PermAll)}); !errors.Is(err, shares.ErrNoManage) {
		t.Fatalf("eve changed dan's share: %v", err)
	}
	if _, err := e.sh.Update(e.ctx, dan, s1.ID, shares.Request{Permissions: perm(files.PermRead | files.PermUpdate | files.PermCreate)}); err != nil {
		t.Fatal(err)
	}
	e.write(eve, "/Box/from-eve.txt", "hi")
	if got, _ := e.read(dan, "/Box/from-eve.txt"); got != "hi" {
		t.Fatal("eve's write did not reach dan")
	}
	if err := e.sh.Delete(e.ctx, dan, s1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.read(eve, "/Box/a.txt"); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("eve still sees it: %v", err)
	}
	// The share reached eve under the bell.
	if n, _ := e.q.CountUnreadNotifications(e.ctx, store.CountUnreadNotificationsParams{UserID: eve.ID, Without: []string{}}); n == 0 {
		t.Fatal("no notification for eve")
	}
}

func TestGroupTeamAndExpiry(t *testing.T) {
	e := newEnv(t, false)
	dan, eve := e.user("dan", "user"), e.user("eve", "user")
	gus := e.user("gus", "guest")
	e.files.Mkdir(e.ctx, dan, "/G")
	g, _ := e.q.CreateGroup(e.ctx, "Kin")
	_ = e.q.AddGroupMember(e.ctx, store.AddGroupMemberParams{GroupID: g.ID, UserID: eve.ID})
	gs, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/G", Type: shares.TypeGroup, WithID: g.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.place(eve, gs.ID)
	if _, err := e.files.Stat(e.ctx, eve, "/G"); err != nil {
		t.Fatalf("group member: %v", err)
	}
	_ = e.q.RemoveGroupMember(e.ctx, store.RemoveGroupMemberParams{GroupID: g.ID, UserID: eve.ID})
	e.files.Invalidate(eve.ID)
	if _, err := e.files.Stat(e.ctx, eve, "/G"); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("left the group but still sees it: %v", err)
	}
	// A team one is not in cannot be shared with; one's own can, guests
	// included.
	team, _ := e.q.CreateTeam(e.ctx, store.CreateTeamParams{Name: "T", CreatedBy: &eve.ID})
	_ = e.q.UpsertTeamMember(e.ctx, store.UpsertTeamMemberParams{TeamID: team.ID, UserID: eve.ID, Role: "owner"})
	_ = e.q.UpsertTeamMember(e.ctx, store.UpsertTeamMemberParams{TeamID: team.ID, UserID: gus.ID, Role: "member"})
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/G", Type: shares.TypeTeam, WithID: team.ID}); !errors.Is(err, shares.ErrRecipient) {
		t.Fatalf("shared with a team dan is not in: %v", err)
	}
	_ = e.q.UpsertTeamMember(e.ctx, store.UpsertTeamMemberParams{TeamID: team.ID, UserID: dan.ID, Role: "member"})
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/G", Type: shares.TypeTeam, WithID: team.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.files.Stat(e.ctx, gus, "/G"); err != nil {
		t.Fatalf("guest in the team: %v", err)
	}
	// Expiry: refused in the past; once it passes, gone everywhere.
	past := time.Now().Add(-time.Hour)
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/G", Type: shares.TypeLink, Expires: &past}); !errors.Is(err, shares.ErrExpiry) {
		t.Fatalf("past expiry: %v", err)
	}
	soon := time.Now().Add(time.Hour)
	l, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/G", Type: shares.TypeLink, Expires: &soon})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.sh.OpenLink(e.ctx, l.Token, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.UpdateShare(e.ctx, store.UpdateShareParams{ID: l.ID, Permissions: 1, ExpiresAt: &past}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sh.OpenLink(e.ctx, l.Token, ""); !errors.Is(err, shares.ErrLinkGone) {
		t.Fatalf("expired link opened: %v", err)
	}
}

func TestLinksPasswordsLimitsAndDrops(t *testing.T) {
	e := newEnv(t, false)
	dan := e.user("dan", "user")
	e.files.Mkdir(e.ctx, dan, "/Pub")
	e.write(dan, "/Pub/a.txt", "abc")
	l, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Pub", Type: shares.TypeLink, Password: str("open sesame"), DownloadLimit: ptr32(2)})
	if err != nil || l.URL != "https://hearth.test/s/"+l.Token || !l.HasPassword {
		t.Fatalf("link: %+v %v", l, err)
	}
	if _, err := e.sh.OpenLink(e.ctx, l.Token, ""); !errors.Is(err, shares.ErrPasswordNeeded) {
		t.Fatalf("no password: %v", err)
	}
	ip := netip.MustParseAddr("203.0.113.7")
	if _, err := e.sh.Unlock(e.ctx, ip, l.Token, "wrong"); !errors.Is(err, shares.ErrWrongPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	cookie, err := e.sh.Unlock(e.ctx, ip, l.Token, "open sesame")
	if err != nil {
		t.Fatal(err)
	}
	// Guessing: the link's count per network (two free, then a wait)
	// holds back the guesser, even with the right password; the people
	// the link was sent to, elsewhere, are not locked out by it.
	g, _ := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Pub/a.txt", Type: shares.TypeLink, Password: str("pw")})
	guesser := netip.MustParseAddr("198.51.100.4")
	for i := 0; i < 3; i++ {
		_, _ = e.sh.Unlock(e.ctx, guesser, g.Token, "guess")
	}
	if _, err := e.sh.Unlock(e.ctx, guesser, g.Token, "pw"); err == nil || !strings.Contains(err.Error(), "too_many_tries") {
		t.Fatalf("the guesser is not throttled: %v", err)
	}
	if _, err := e.sh.Unlock(e.ctx, netip.MustParseAddr("192.0.2.9"), g.Token, "pw"); err != nil {
		t.Fatalf("a visitor elsewhere is locked out by a stranger's guesses: %v", err)
	}
	link, err := e.sh.OpenLink(e.ctx, l.Token, cookie)
	if err != nil {
		t.Fatal(err)
	}
	_, list, err := e.files.List(e.ctx, link.User, "/")
	if err != nil || len(list) != 1 {
		t.Fatalf("visitor lists: %+v %v", list, err)
	}
	// Changing the password makes old cookies worthless.
	if _, err := e.sh.Update(e.ctx, dan, l.ID, shares.Request{Password: str("new one")}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sh.OpenLink(e.ctx, l.Token, cookie); !errors.Is(err, shares.ErrPasswordNeeded) {
		t.Fatalf("old cookie still works: %v", err)
	}
}

func ptr32(v int32) *int32 { return &v }

func TestDownloadLimitAndDropFolder(t *testing.T) {
	e := newEnv(t, false)
	dan := e.user("dan", "user")
	e.files.Mkdir(e.ctx, dan, "/In")
	e.write(dan, "/In/secret.txt", "s")
	e.write(dan, "/f.txt", "f")
	l, _ := e.sh.Create(e.ctx, dan, shares.Request{Path: "/f.txt", Type: shares.TypeLink, DownloadLimit: ptr32(2)})
	for i := 0; i < 2; i++ {
		link, err := e.sh.OpenLink(e.ctx, l.Token, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := e.sh.CountDownload(e.ctx, link); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.sh.OpenLink(e.ctx, l.Token, ""); !errors.Is(err, shares.ErrLinkUsedUp) {
		t.Fatalf("past the limit: %v", err)
	}

	// Upload-only: only on folders, only for links; visitors cannot look.
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/f.txt", Type: shares.TypeLink, Permissions: perm(files.PermCreate)}); !errors.Is(err, shares.ErrPerm) {
		t.Fatalf("drop on a file: %v", err)
	}
	d, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/In", Type: shares.TypeLink, Permissions: perm(files.PermCreate)})
	if err != nil {
		t.Fatal(err)
	}
	link, err := e.sh.OpenLink(e.ctx, d.Token, "")
	if err != nil || !link.DropOnly() {
		t.Fatalf("drop: %v", err)
	}
	if _, _, err := e.files.List(e.ctx, link.User, "/"); !errors.Is(err, files.ErrForbidden) {
		t.Fatalf("drop listed: %v", err)
	}
	if _, _, err := e.files.Read(e.ctx, link.User, "/secret.txt", 0, -1); !errors.Is(err, files.ErrForbidden) {
		t.Fatalf("drop read: %v", err)
	}
	name, err := e.sh.DropName(e.ctx, link, "/", "secret.txt")
	if err != nil || name != "/secret (2).txt" {
		t.Fatalf("drop name %q %v", name, err)
	}
	if _, _, err := e.files.Write(e.ctx, link.User, name, bytes.NewReader([]byte("up")), 2, files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.read(dan, "/In/secret (2).txt"); got != "up" {
		t.Fatalf("drop upload landed as %q", got)
	}
	if got, _ := e.read(dan, "/In/secret.txt"); got != "s" {
		t.Fatal("drop overwrote")
	}
}

func TestMailShares(t *testing.T) {
	off := newEnv(t, false)
	dan := off.user("dan", "user")
	off.write(dan, "/m.txt", "m")
	if _, err := off.sh.Create(off.ctx, dan, shares.Request{Path: "/m.txt", Type: shares.TypeEmail, WithText: "a@hospital.org"}); !errors.Is(err, shares.ErrMailOff) {
		t.Fatalf("mail off: %v", err)
	}
	on := newEnv(t, true)
	dan = on.user("dan", "user")
	on.write(dan, "/m.txt", "m")
	// The password is long and odd enough that the link's random token
	// cannot hold it: with "pw" a token that happened to contain it
	// failed the check below (GitHub run 46977921720).
	s, err := on.sh.Create(on.ctx, dan, shares.Request{Path: "/m.txt", Type: shares.TypeEmail, WithText: "Ann <Ann@Hospital.org>", Password: str("Quartz-Lantern-58")})
	if err != nil || s.With != "ann@hospital.org" {
		t.Fatalf("mail share: %+v %v", s, err)
	}
	if len(on.mail.sent) != 1 || !strings.Contains(on.mail.sent[0].Text, s.URL) || strings.Contains(on.mail.sent[0].Text, "Quartz-Lantern-58") {
		t.Fatalf("mail: %+v", on.mail.sent)
	}
	if _, err := on.sh.Create(on.ctx, dan, shares.Request{Path: "/m.txt", Type: shares.TypeEmail, WithText: "not an address"}); err == nil {
		t.Fatal("bad address accepted")
	}
}

func TestFederationRules(t *testing.T) {
	e := newEnv(t, false)
	dan := e.user("dan", "user")
	if _, err := ocm.ParseCloudID("nobody"); err == nil {
		t.Fatal("bad cloud id accepted")
	}
	id, err := ocm.ParseCloudID("ann@corp.example@cloud.example.org:8443")
	if err != nil || id.User != "ann@corp.example" || id.BaseURL() != "https://cloud.example.org:8443" {
		t.Fatalf("cloud id %+v %v", id, err)
	}
	// Sharing to a private address is refused without insecure mode.
	e.write(dan, "/x.txt", "x")
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/x.txt", Type: shares.TypeRemote, WithText: "bob@http://127.0.0.1:9"}); err == nil {
		t.Fatal("shared to a private, insecure server")
	}
	in := shares.IncomingShare{ShareWith: "dan@hearth.test", Name: "Report.pdf", ProviderID: "77", Owner: "ann@" + olderServer(t),
		OwnerDisplayName: "Ann", ShareType: "user", ResourceType: "file"}
	in.Protocol.Name = "webdav"
	if _, err := e.sh.Receive(e.ctx, ocm.Request{}, in); err == nil {
		t.Fatal("share without a secret accepted")
	}
	in.Protocol.Options = &shares.OCMOptions{SharedSecret: "s3cr3t"}
	name, err := e.sh.Receive(e.ctx, ocm.Request{}, in)
	if err != nil || name != "dan" {
		t.Fatalf("receive: %q %v", name, err)
	}
	wrong := in
	wrong.ShareWith = "dan@elsewhere.org"
	if _, err := e.sh.Receive(e.ctx, ocm.Request{}, wrong); err == nil {
		t.Fatal("share for another server accepted")
	}
	list, _ := e.sh.RemoteShares(e.ctx, dan)
	if len(list) != 1 || list[0].Accepted {
		t.Fatalf("pending: %+v", list)
	}
	// Withdrawal needs the right secret.
	bad := shares.IncomingNotification{NotificationType: "SHARE_UNSHARED", ResourceType: "file", ProviderID: "77", Notification: shares.NotificationDetails{SharedSecret: "nope"}}
	if err := e.sh.Notified(e.ctx, ocm.Request{}, bad); err == nil {
		t.Fatal("unshare with a wrong secret accepted")
	}
	bad.Notification.SharedSecret = "s3cr3t"
	if err := e.sh.Notified(e.ctx, ocm.Request{}, bad); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.sh.RemoteShares(e.ctx, dan); len(list) != 0 {
		t.Fatal("withdrawn share still listed")
	}
}

func TestExpireDue(t *testing.T) {
	e := newEnv(t, false)
	dan, eve := e.user("dan", "user"), e.user("eve", "user")
	e.write(dan, "/e.txt", "e")
	soon := time.Now().Add(time.Hour)
	s, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/e.txt", Type: shares.TypeUser, WithID: eve.ID, Expires: &soon})
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := e.sh.ExpireDue(e.ctx); n != 0 {
		t.Fatal("expired too early")
	}
	past := time.Now().Add(-time.Minute)
	if _, err := e.q.UpdateShare(e.ctx, store.UpdateShareParams{ID: s.ID, Permissions: 1, ExpiresAt: &past}); err != nil {
		t.Fatal(err)
	}
	if n, err := e.sh.ExpireDue(e.ctx); err != nil || n != 1 {
		t.Fatalf("expire: %d %v", n, err)
	}
	if _, err := e.q.GetShare(e.ctx, s.ID); err == nil {
		t.Fatal("expired share kept")
	}
}

// Whoever a share was for hears that it changed and that it ended, and
// whoever they shared it on to as well: their open folder is read again.
func TestRecipientsHearOfTheEnd(t *testing.T) {
	e := newEnv(t, false)
	dan, eve, fay := e.user("dan", "user"), e.user("eve", "user"), e.user("fay", "user")
	e.write(dan, "/e.txt", "e")
	s, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/e.txt", Type: shares.TypeUser, WithID: eve.ID, Permissions: perm(files.PermRead | files.PermShare)})
	if err != nil {
		t.Fatal(err)
	}
	e.place(eve, s.ID)
	if _, err := e.sh.Create(e.ctx, eve, shares.Request{Path: "/e.txt", Type: shares.TypeUser, WithID: fay.ID, Permissions: perm(files.PermRead)}); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(e.ctx)
	defer stop()
	go e.hub.Run(ctx)
	for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		if n, _ := e.hub.Subscribers(e.ctx); n > 0 {
			break
		}
		if time.Since(start) > 10*time.Second {
			t.Fatal("the hub did not start")
		}
	}
	hers, fays := e.hub.Subscribe(eve.ID, "eve"), e.hub.Subscribe(fay.ID, "fay")
	hear := func(sub *events.Sub, action string) {
		t.Helper()
		until := time.After(5 * time.Second)
		for {
			select {
			case ev := <-sub.C:
				if ev.Type == events.Files && strings.Contains(string(ev.Data), `"action":"`+action+`"`) {
					return
				}
			case <-until:
				t.Fatalf("no %q heard", action)
			}
		}
	}
	if _, err := e.sh.Update(e.ctx, dan, s.ID, shares.Request{Permissions: perm(files.PermRead | files.PermShare | files.PermUpdate)}); err != nil {
		t.Fatal(err)
	}
	hear(hers, "shared")
	if err := e.sh.Delete(e.ctx, dan, s.ID); err != nil {
		t.Fatal(err)
	}
	hear(hers, "unshared")
	hear(fays, "unshared")
}
