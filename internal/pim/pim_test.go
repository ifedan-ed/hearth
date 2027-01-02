package pim_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/db/store"
	"hearth/internal/notifications"
	"hearth/internal/pim"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

type env struct {
	t   *testing.T
	ctx context.Context
	p   *pim.Service
	us  *users.Service
	q   *store.Queries
	// pool is the test database, for a transaction of a test's own.
	pool *pgxpool.Pool
}

type noSessions struct{}

func (noSessions) EndSessions(context.Context, int64, string) error { return nil }
func (noSessions) EndSyncDevices(context.Context, int64) error      { return nil }

func newEnv(t *testing.T) *env { return newEnvAt(t, nil) }

// newEnvAt is newEnv with the service's clock set (nil: the real one),
// for tests whose answer depends on the date.
func newEnvAt(t *testing.T, now func() time.Time) *env {
	pool := testenv.Postgres(t)
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	hasher := password.NewHasher(fast, 2, "")
	return &env{t: t, ctx: context.Background(), p: pim.New(pim.Deps{Pool: pool, Log: slog.Default(), Now: now}),
		us: users.New(pool, hasher, noSessions{}, notifications.New(pool, nil, nil)), q: store.New(pool), pool: pool}
}

func (e *env) user(name string) pim.User {
	u, err := e.us.Create(e.ctx, audit.Actor{}, users.NewUser{Username: name, Password: "long enough password", Email: name + "@example.org"})
	if err != nil {
		e.t.Fatal(err)
	}
	return pim.User{ID: u.ID, Username: name, Email: name + "@example.org"}
}

func (e *env) cal(u pim.User, uri string) pim.Collection {
	e.t.Helper()
	all, err := e.p.Collections(e.ctx, u, pim.KindCalendar)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, c := range all {
		if c.URI == uri {
			return c
		}
	}
	e.t.Fatalf("no calendar %s", uri)
	return pim.Collection{}
}

func event(uid, start, end, summary string) []byte {
	return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:" + start +
		"\r\nDTEND:" + end + "\r\nSUMMARY:" + summary + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
}

func card(uid, fn, mail string) []byte {
	return []byte("BEGIN:VCARD\r\nVERSION:4.0\r\nUID:" + uid + "\r\nFN:" + fn + "\r\nEMAIL:" + mail + "\r\nTEL:+49 151 2345\r\nEND:VCARD\r\n")
}

// Every account starts with a calendar and an address book at the usual
// addresses; the last of each cannot be deleted.
func TestDefaults(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	all, err := e.p.Collections(e.ctx, a, "")
	if err != nil || len(all) != 3 { // Personal, Contacts and the Inbox
		t.Fatalf("%v %v", all, err)
	}
	c := e.cal(a, pim.DefaultCalendar)
	if !c.Has(pim.CompEvent) || !c.Has(pim.CompTodo) || !c.Owned {
		t.Fatalf("%+v", c)
	}
	if err := e.p.DeleteCollection(e.ctx, a, c.ID); !errors.Is(err, pim.ErrLastOne) {
		t.Fatalf("deleting the last calendar: %v", err)
	}
	// Names become addresses, numbered when taken.
	w1, _ := e.p.CreateCollection(e.ctx, a, pim.NewCollection{Kind: pim.KindCalendar, Name: "Work"})
	w2, _ := e.p.CreateCollection(e.ctx, a, pim.NewCollection{Kind: pim.KindCalendar, Name: "Work"})
	if w1.URI != "work" || w2.URI != "work-2" {
		t.Fatalf("%s %s", w1.URI, w2.URI)
	}
	if _, err := e.p.CreateCollection(e.ctx, a, pim.NewCollection{Kind: pim.KindSubscription, Name: "Holidays", URI: "work", SourceURL: "https://example.org/h.ics"}); !errors.Is(err, pim.ErrExists) {
		t.Fatalf("a subscription on a calendar's address: %v", err)
	}
}

// Writing: conditions, UID rules, and the sync report.
func TestObjectsAndSync(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	o, created, err := e.p.PutObject(e.ctx, a, c, "m.ics", event("m1", "20261201T090000Z", "20261201T100000Z", "Meeting"), pim.Put{IfNoneMatch: true})
	if err != nil || !created {
		t.Fatal(err)
	}
	c = e.cal(a, pim.DefaultCalendar)
	tok := c.SyncToken
	if _, _, err := e.p.PutObject(e.ctx, a, c, "m.ics", event("m1", "20261201T090000Z", "20261201T100000Z", "Again"), pim.Put{IfNoneMatch: true}); !errors.Is(err, pim.ErrPrecondition) {
		t.Fatalf("If-None-Match on an existing one: %v", err)
	}
	if _, _, err := e.p.PutObject(e.ctx, a, c, "m.ics", event("m1", "20261201T090000Z", "20261201T100000Z", "Again"), pim.Put{IfMatch: `"stale"`}); !errors.Is(err, pim.ErrPrecondition) {
		t.Fatalf("a stale If-Match: %v", err)
	}
	if _, _, err := e.p.PutObject(e.ctx, a, c, "other.ics", event("m1", "20261201T090000Z", "20261201T100000Z", "Dup"), pim.Put{}); !errors.Is(err, pim.ErrUIDConflict) {
		t.Fatalf("a second resource with the same UID: %v", err)
	}
	if _, _, err := e.p.PutObject(e.ctx, a, c, "m.ics", event("m2", "20261201T090000Z", "20261201T100000Z", "New uid"), pim.Put{}); err == nil {
		t.Fatal("changing a resource's UID")
	}
	o2, _, err := e.p.PutObject(e.ctx, a, c, "m.ics", event("m1", "20261201T110000Z", "20261201T120000Z", "Moved"), pim.Put{IfMatch: `"` + o.ETag + `"`})
	if err != nil || o2.ETag == o.ETag {
		t.Fatalf("update: %v", err)
	}
	if _, _, err := e.p.PutObject(e.ctx, a, c, "n.ics", event("n1", "20261202T090000Z", "20261202T100000Z", "Two"), pim.Put{}); err != nil {
		t.Fatal(err)
	}
	if err := e.p.DeleteObject(e.ctx, a, c, "n.ics", pim.Put{}); err != nil {
		t.Fatal(err)
	}
	ch, now, err := e.p.Changes(e.ctx, a, c, tok)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, x := range ch {
		got[x.URI] = x.Deleted
	}
	if len(got) != 2 || got["m.ics"] || !got["n.ics"] || now <= tok {
		t.Fatalf("changes %v at %d", got, now)
	}
	if _, _, err := e.p.Changes(e.ctx, a, c, now+5); !errors.Is(err, pim.ErrSyncTokenGone) {
		t.Fatalf("a token from the future: %v", err)
	}
	// The time-range index finds it at its new time only.
	f, err := e.p.InRange(e.ctx, a, c, pim.CompEvent, time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC), time.Date(2026, 12, 1, 11, 30, 0, 0, time.UTC))
	if err != nil || len(f) != 1 {
		t.Fatalf("%v %v", f, err)
	}
	f, _ = e.p.InRange(e.ctx, a, c, pim.CompEvent, time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	if len(f) != 0 {
		t.Fatal("found at its old time")
	}
}

// Sharing: through a group, read-only then writable; a stranger sees
// nothing; a sharee's own colour does not change the owner's.
func TestSharing(t *testing.T) {
	e := newEnv(t)
	a, b, s := e.user("ada"), e.user("bob"), e.user("sam")
	g, err := e.q.CreateGroup(e.ctx, "staff")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.q.AddGroupMember(e.ctx, store.AddGroupMemberParams{GroupID: g.ID, UserID: b.ID}); err != nil {
		t.Fatal(err)
	}
	c := e.cal(a, pim.DefaultCalendar)
	if _, err := e.p.ShareWith(e.ctx, a, c.ID, "group", g.ID, false); err != nil {
		t.Fatal(err)
	}
	bc, err := e.p.Collection(e.ctx, b, c.ID)
	if err != nil || bc.Access != pim.AccessRead || bc.OwnerName != "ada" {
		t.Fatalf("%+v %v", bc, err)
	}
	if _, _, err := e.p.PutObject(e.ctx, b, bc, "x.ics", event("x", "20261201T090000Z", "20261201T100000Z", "X"), pim.Put{}); !errors.Is(err, pim.ErrForbidden) {
		t.Fatalf("writing read-only: %v", err)
	}
	if _, err := e.p.Collection(e.ctx, s, c.ID); !errors.Is(err, pim.ErrNotFound) {
		t.Fatalf("a stranger: %v", err)
	}
	if _, err := e.p.ShareWith(e.ctx, a, c.ID, "group", g.ID, true); err != nil {
		t.Fatal(err)
	}
	bc, _ = e.p.Collection(e.ctx, b, c.ID)
	if _, _, err := e.p.PutObject(e.ctx, b, bc, "x.ics", event("x", "20261201T090000Z", "20261201T100000Z", "X"), pim.Put{}); err != nil {
		t.Fatalf("writing writable: %v", err)
	}
	if _, err := e.p.UpdateCollection(e.ctx, b, c.ID, pim.NewCollection{Name: "Ada's", Color: "#ff0000"}, false); err != nil {
		t.Fatal(err)
	}
	bc, _ = e.p.Collection(e.ctx, b, c.ID)
	ac, _ := e.p.Collection(e.ctx, a, c.ID)
	if bc.Color != "#ff0000" || bc.Name != "Ada's" || ac.Color == "#ff0000" || ac.Name != "Personal" {
		t.Fatalf("bob sees %s %s, ada %s %s", bc.Name, bc.Color, ac.Name, ac.Color)
	}
	if err := e.p.DeleteCollection(e.ctx, b, c.ID); err != nil {
		t.Fatal(err) // a group share stays: nothing to leave, no error
	}
}

// Free/busy tells only busy periods, merged, and skips what does not
// block time.
func TestFreeBusy(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	put := func(uri string, data []byte) {
		if _, _, err := e.p.PutObject(e.ctx, a, c, uri, data, pim.Put{}); err != nil {
			t.Fatal(err)
		}
	}
	put("1.ics", event("1", "20261201T090000Z", "20261201T100000Z", "A"))
	put("2.ics", event("2", "20261201T093000Z", "20261201T110000Z", "B"))
	free := strings.Replace(string(event("3", "20261201T120000Z", "20261201T130000Z", "Lunch")), "SUMMARY", "TRANSP:TRANSPARENT\r\nSUMMARY", 1)
	put("3.ics", []byte(free))
	busy, err := e.p.FreeBusy(e.ctx, a, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	if err != nil || len(busy) != 1 || busy[0].Start.Hour() != 9 || busy[0].End.Hour() != 11 {
		t.Fatalf("%+v %v", busy, err)
	}
}

// A booking transaction holds the only pool connection. Its own calendar
// grant must be visible to the access check, all event reads must finish,
// and the grant must be gone for the next request after rollback.
func TestFreeBusyInUsesBookingTransaction(t *testing.T) {
	e := newEnv(t)
	ada, bob, sam := e.user("ada"), e.user("bob"), e.user("sam")
	put := func(u pim.User, uid, start, end string) int64 {
		t.Helper()
		c := e.cal(u, pim.DefaultCalendar)
		if _, _, err := e.p.PutObject(e.ctx, u, c, uid+".ics", event(uid, start, end, uid), pim.Put{}); err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	own := put(ada, "moving", "20261201T090000Z", "20261201T100000Z")
	shared := put(bob, "shared", "20261201T100000Z", "20261201T110000Z")
	private := put(sam, "private", "20261201T110000Z", "20261201T120000Z")
	ids := []int64{own, shared, private, -1}
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)

	cfg := e.pool.Config()
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(e.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	p := pim.New(pim.Deps{Pool: pool, Log: slog.Default()})
	tx, err := pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(e.ctx) }()
	q := store.New(tx)
	if _, err := q.CreatePimShare(e.ctx, store.CreatePimShareParams{CollectionID: shared, ShareType: "user", WithUserID: &ada.ID}); err != nil {
		t.Fatal(err)
	}
	// A second acquisition would wait forever without a deadline.
	ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
	defer cancel()
	got, err := p.FreeBusyIn(ctx, q, ada, ids, from, to, "moving")
	if err != nil || len(got) != 1 || !got[0].Start.Equal(from.Add(10*time.Hour)) || !got[0].End.Equal(from.Add(11*time.Hour)) {
		t.Fatalf("only the shared event blocks this move: %+v, %v", got, err)
	}
	if err := tx.Rollback(e.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Collection(ctx, ada, shared); !errors.Is(err, pim.ErrNotFound) {
		t.Fatalf("the shared service retained the grant or the closed transaction: %v", err)
	}
	got, err = p.FreeBusyIn(ctx, store.New(pool), ada, ids, from, to, "")
	if err != nil || len(got) != 1 || !got[0].Start.Equal(from.Add(9*time.Hour)) || !got[0].End.Equal(from.Add(10*time.Hour)) {
		t.Fatalf("only the owner's event remains visible: %+v, %v", got, err)
	}
}

// Contacts: checked, indexed for search by name, mail and phone digits.
func TestContacts(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	books, _ := e.p.Collections(e.ctx, a, pim.KindAddressBook)
	if len(books) != 1 {
		t.Fatal(books)
	}
	b := books[0]
	if _, _, err := e.p.PutObject(e.ctx, a, b, "c1.vcf", card("c1", "Grace Hopper", "grace@example.org"), pim.Put{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.p.PutObject(e.ctx, a, b, "bad.vcf", []byte("BEGIN:VCARD\r\nVERSION:4.0\r\nFN:No uid\r\nEND:VCARD\r\n"), pim.Put{}); err == nil {
		t.Fatal("a card without UID")
	}
	if _, _, err := e.p.PutObject(e.ctx, a, b, "ev.ics", event("e", "20261201T090000Z", "20261201T100000Z", "X"), pim.Put{}); err == nil {
		t.Fatal("an event in an address book")
	}
	for _, q := range []string{"hopper", "GRACE@", "1512345"} {
		got, err := e.p.Search(e.ctx, a, pim.KindAddressBook, "", q, nil, 10)
		if err != nil || len(got) != 1 || got[0].Title != "Grace Hopper" {
			t.Fatalf("%q: %v %v", q, got, err)
		}
	}
}

// A subscription is read-only, for its owner too.
func TestSubscriptionReadOnly(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	s, err := e.p.CreateCollection(e.ctx, a, pim.NewCollection{Kind: pim.KindSubscription, Name: "Holidays", SourceURL: "webcal://example.org/h.ics"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Writable {
		t.Fatal("writable subscription")
	}
	if _, _, err := e.p.PutObject(e.ctx, a, s, "x.ics", event("x", "20261201T090000Z", "20261201T100000Z", "X"), pim.Put{}); !errors.Is(err, pim.ErrForbidden) {
		t.Fatalf("%v", err)
	}
	if _, _, err := e.p.PutObject(e.ctx, a, s, "x.ics", event("x", "20261201T090000Z", "20261201T100000Z", "X"), pim.Put{Origin: "subscription"}); err != nil {
		t.Fatalf("the refresh writes: %v", err)
	}
}

// Two deletions at once never take both of the last two calendars.
func TestLastTwoCalendarsDeletedAtOnce(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	e.cal(a, pim.DefaultCalendar)
	for round := range 20 {
		if _, err := e.p.CreateCollection(e.ctx, a, pim.NewCollection{Kind: pim.KindCalendar, Name: "Work", Components: []string{pim.CompEvent}}); err != nil {
			t.Fatal(err)
		}
		all, err := e.p.Collections(e.ctx, a, pim.KindCalendar)
		if err != nil {
			t.Fatal(err)
		}
		errs, start, n := make(chan error), make(chan struct{}), 0
		for _, c := range all {
			if !c.Has(pim.CompEvent) {
				continue // the Inbox
			}
			n++
			go func() {
				<-start
				errs <- e.p.DeleteCollection(e.ctx, a, c.ID)
			}()
		}
		close(start)
		refused := 0
		for range n {
			if err := <-errs; errors.Is(err, pim.ErrLastOne) {
				refused++
			} else if err != nil {
				t.Fatal(err)
			}
		}
		if n != 2 || refused != 1 {
			t.Fatalf("round %d: %d calendars, %d refused", round, n, refused)
		}
	}
}
