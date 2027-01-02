package digest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"log/slog"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	hmail "hearth/internal/mail"
	"hearth/internal/scan"
	"hearth/internal/stats"
	"hearth/internal/tally"
	"hearth/internal/testenv"
)

// The figures and checks run against a real Postgres (scripts/test.sh);
// the network checks against real TLS and HTTP servers on loopback.

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// week is the window every test measures: the seven days up to now.
func week() (since, until time.Time) {
	until = time.Now().UTC().Truncate(time.Second)
	return until.Add(-7 * 24 * time.Hour), until
}

func exec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func id(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int64 {
	t.Helper()
	var v int64
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return v
}

// addUser makes an account; quota 0 is none.
func addUser(t *testing.T, pool *pgxpool.Pool, name, email string, admin bool, quota int64) int64 {
	t.Helper()
	var e, q any
	if email != "" {
		e = email
	}
	if quota > 0 {
		q = quota
	}
	return id(t, pool, `INSERT INTO users (username, email, password_hash, webauthn_handle, is_admin, quota_bytes)
		VALUES ($1, $2, 'x', decode(md5(random()::text) || md5(random()::text), 'hex'), $3, $4) RETURNING id`, name, e, admin, q)
}

// root adds a storage's root entry holding size bytes.
func root(t *testing.T, pool *pgxpool.Pool, key string, size int64) int64 {
	t.Helper()
	return id(t, pool, `INSERT INTO fs_entries (storage_key, path, name, is_dir, size, mtime, etag) VALUES ($1, '', '', true, $2, now(), 'e') RETURNING id`, key, size)
}

// fakeMailer keeps what it was given.
type fakeMailer struct {
	mu   sync.Mutex
	sent []hmail.Message
	fail map[string]bool
}

func (m *fakeMailer) Enabled() bool { return true }
func (m *fakeMailer) Send(_ context.Context, msg hmail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail[msg.To] {
		return errors.New("refused")
	}
	m.sent = append(m.sent, msg)
	return nil
}

// healthy is a service whose outside checks all pass: engines answer, the
// disk is half free, no certificates to check.
func healthy(t *testing.T, pool *pgxpool.Pool, now time.Time) *Service {
	return New(Deps{Pool: pool, Mailer: &fakeMailer{}, Origin: "https://hearth.test", Log: quiet, Now: func() time.Time { return now },
		Checks: Checks{
			Engines:    []Engine{{Name: "Office", Check: func(context.Context) error { return nil }}},
			StorageDir: "/data", Statfs: func(string) (uint64, uint64, error) { return 1000, 500, nil },
			RetryAfter: 10 * time.Millisecond,
		}})
}

// A Hearth in good health, with ordinary use, gets no attention items and
// no notes: the most important property, since false alarms teach admins
// to ignore the mail.
func TestHealthyHasNoAttention(t *testing.T) {
	pool := testenv.Postgres(t)
	since, until := week()
	ctx := context.Background()
	ada := addUser(t, pool, "ada", "ada@example.org", true, 100<<20)
	root(t, pool, "home:"+itoa(ada), 50<<20) // half the quota
	library(t, pool, "Team", "tf:1", 1000)
	root(t, pool, "tf:1", 899) // just under 90%
	// Jobs that ran fine, a recurring one that failed once but has run
	// fine since, one retrying after a single failure, and a one-off that
	// failed before the week.
	exec(t, pool, `INSERT INTO jobs (kind, key, run_at, state, finished_at) VALUES ('files.scan', 'recurring', now(), 'done', now() - interval '1 hour')`)
	exec(t, pool, `INSERT INTO jobs (kind, key, run_at, state, finished_at, last_error) VALUES ('files.scan', 'recurring', now(), 'failed', now() - interval '2 hours', 'boom')`)
	exec(t, pool, `INSERT INTO jobs (kind, run_at, state, attempts, last_error) VALUES ('mail.send', now(), 'pending', 1, 'busy')`)
	exec(t, pool, `INSERT INTO jobs (kind, run_at, state, finished_at, last_error) VALUES ('mail.send', now(), 'failed', $1, 'old')`, since.Add(-time.Hour))
	// A virus found before the week, and a few errors logged in it.
	exec(t, pool, `INSERT INTO audit_log (at, action, actor_name, details) VALUES ($1, 'security.virus_found', 'ada', '{"virus":"Eicar"}')`, since.Add(-time.Hour))
	exec(t, pool, `INSERT INTO stats_errors (day, msg, n) VALUES ($1, 'job failed', $2)`, stats.Day(since), ErrorLines-1)

	s := healthy(t, pool, until)
	items, notes, err := s.attention(ctx, since, until)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 || len(notes) != 0 {
		t.Fatalf("a healthy Hearth got attention items %+v, notes %v", items, notes)
	}
	rep, err := s.Build(ctx, since, until, time.UTC, false)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := Render(rep)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(msg.Subject, "weekly summary: nothing needs your attention") || !strings.Contains(msg.Text, "Nothing needs your attention.") {
		t.Fatalf("subject %q\n%s", msg.Subject, msg.Text)
	}
}

func itoa(n int64) string { return big.NewInt(n).String() }

// Every figure counts what happened in the week and nothing before it.
func TestFigures(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	since, until := week()
	in, out := until.Add(-time.Hour), since.Add(-time.Hour)

	ada := addUser(t, pool, "ada", "ada@example.org", true, 0)
	bob := addUser(t, pool, "bob", "", false, 0)
	addUser(t, pool, "gone", "", false, 0)
	exec(t, pool, `UPDATE users SET disabled_at = now() WHERE username = 'gone'`)
	exec(t, pool, `INSERT INTO users (username, password_hash, webauthn_handle, kind) VALUES ('guest1', 'x', decode(md5('g') || md5('h'), 'hex'), 'guest')`)

	for _, a := range []struct {
		at     time.Time
		action string
		actor  any
		target string
	}{
		{in, "signin.ok", ada, "ada"}, {in, "signin.ok", ada, "ada"}, {in, "signin.ok", bob, "bob"}, {out, "signin.ok", bob, "bob"},
		{in, "signin.failed", nil, "ada"}, {in, "signin.second_factor_failed", nil, "bob"}, {out, "signin.failed", nil, "x"},
		{in, "signin.throttled", nil, "Ada"}, {in, "signin.throttled", nil, "ada"}, {in, "signin.throttled", nil, "bob"}, {in, "signin.throttled", nil, ""},
		// An account deleted since (a test's temporary one) is not a person;
		// ada typed as her address is still ada; a guess is no account.
		{in, "signin.ok", int64(1 << 40), "temp"}, {in, "signin.throttled", nil, "ADA@example.org"}, {in, "signin.throttled", nil, "guess@example.org"},
		{in, "security.app_password_created", ada, "ada"}, {out, "security.app_password_created", ada, "ada"},
		{in, "security.passkey_added", bob, "bob"},
	} {
		exec(t, pool, `INSERT INTO audit_log (at, action, actor_id, target_name) VALUES ($1, $2, $3, $4)`, a.at, a.action, a.actor, a.target)
	}
	exec(t, pool, `INSERT INTO push_devices (user_id, session_id, platform, token, apns_environment, created_at) VALUES ($1, 's', 'ios', 't1', 'production', $2), ($1, 's', 'ios', 't2', 'production', $3)`, ada, in, out)

	home := root(t, pool, "home:"+itoa(ada), 3000)
	root(t, pool, "tf:1", 500)
	root(t, pool, "lib:1", 200)
	root(t, pool, "ext:1", 1<<40) // external storage is not Hearth's
	file := id(t, pool, `INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, size, mtime, etag) VALUES ($1, 'a.txt', $2, 'a.txt', false, 10, now(), 'e') RETURNING id`, "home:"+itoa(ada), home)
	dir := id(t, pool, `INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, size, mtime, etag) VALUES ($1, 'd', $2, 'd', true, 0, now(), 'e') RETURNING id`, "home:"+itoa(ada), home)
	act := `INSERT INTO activities (at, actor_id, action, file_id, name, path, details, user_ids) VALUES ($1, $2, $3, $4, 'n', '/n', $5, '{}')`
	exec(t, pool, act, in, ada, "created", file, `{}`)
	exec(t, pool, act, in, ada, "created", nil, `{}`)              // a file since deleted
	exec(t, pool, act, in, ada, "created", nil, `{"folder":true}`) // a folder (marked)
	exec(t, pool, act, in, ada, "created", dir, `{}`)              // a folder from before the mark
	exec(t, pool, act, in, ada, "changed", file, `{}`)
	exec(t, pool, act, out, ada, "created", file, `{}`)

	sh := `INSERT INTO shares (owner_id, file_id, share_type, with_user_id, with_text, permissions, token, expires_at, created_at) VALUES ($1, $2, $3, $4, $5, 1, $6, $7, $8)`
	soon, later := until.Add(3*24*time.Hour), until.Add(30*24*time.Hour)
	exec(t, pool, sh, ada, file, "user", bob, "", nil, nil, in)
	exec(t, pool, sh, ada, file, "link", nil, "", "tok1", soon, in)
	exec(t, pool, sh, ada, file, "link", nil, "", "tok2", later, out)
	exec(t, pool, sh, ada, file, "link", nil, "", "tok3", until.Add(-time.Minute), out) // already expired
	exec(t, pool, sh, ada, file, "email", nil, "x@example.org", "tok4", soon, in)
	exec(t, pool, sh, ada, file, "remote", nil, "u@other", "tok5", nil, in)

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO acl_scopes (space_id) VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO spaces (kind, template, slug, title, scope_id, created_at) VALUES ('communication', 'blank', 's', 'S', 1, $1)`, in); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	pg := `INSERT INTO space_pages (space_id, kind, slug, title, published_at, created_at, modified_at) VALUES (1, 'page', $1, 'P', $2, $3, $4)`
	exec(t, pool, pg, "p1", in, out, in)
	exec(t, pool, pg, "p2", nil, in, in)
	exec(t, pool, pg, "p3", out, out, out)

	cal := id(t, pool, `INSERT INTO pim_collections (owner_id, kind, uri, name) VALUES ($1, 'calendar', 'c', 'C') RETURNING id`, ada)
	sub := id(t, pool, `INSERT INTO pim_collections (owner_id, kind, uri, name, source_url) VALUES ($1, 'subscription', 's', 'S', 'https://x') RETURNING id`, ada)
	ob := `INSERT INTO pim_objects (collection_id, uri, uid, etag, component, data, size, created_at, modified_at) VALUES ($1, $2, $2, 'e', $3, '', 0, $4, $5)`
	exec(t, pool, ob, cal, "e1", "VEVENT", in, in)
	exec(t, pool, ob, cal, "e2", "VEVENT", out, in)
	exec(t, pool, ob, cal, "e3", "VEVENT", out, out)
	exec(t, pool, ob, cal, "t1", "VTODO", in, in)
	exec(t, pool, ob, sub, "s1", "VEVENT", in, in)

	np := `INSERT INTO note_pages (id, file_id, title, etag, created_at, updated_at) VALUES ($1, $2, 'T', 'e', $3, $4)`
	f2 := id(t, pool, `INSERT INTO fs_entries (storage_key, path, name, is_dir, size, mtime, etag) VALUES ('home:9', 'n1.md', 'n1.md', false, 0, now(), 'e') RETURNING id`)
	f3 := id(t, pool, `INSERT INTO fs_entries (storage_key, path, name, is_dir, size, mtime, etag) VALUES ('home:9', 'n2.md', 'n2.md', false, 0, now(), 'e') RETURNING id`)
	exec(t, pool, np, "page-0001", f2, in, in)
	exec(t, pool, np, "page-0002", f3, out, in)

	chat := id(t, pool, `INSERT INTO copilot_chats (user_id, title, created_at) VALUES ($1, 'c', $2) RETURNING id`, ada, in)
	chat2 := id(t, pool, `INSERT INTO copilot_chats (user_id, title, created_at) VALUES ($1, 'c', $2) RETURNING id`, bob, out)
	msg := `INSERT INTO copilot_messages (chat_id, role, content, created_at) VALUES ($1, $2, 'secret words', $3)`
	exec(t, pool, msg, chat, "user", in)
	exec(t, pool, msg, chat, "assistant", in)
	exec(t, pool, msg, chat, "user", in)
	exec(t, pool, msg, chat2, "user", out)
	exec(t, pool, `INSERT INTO copilot_actions (chat_id, tool_call_id, tool, args, summary, state, decided_at) VALUES ($1, 'a', 't', '{}', 's', 'done', $2), ($1, 'b', 't', '{}', 's', 'declined', $2)`, chat, in)

	exec(t, pool, `INSERT INTO stats_instances (worker, release, started_at, seen_at) VALUES ('a', 'abc', $1, now()), ('old', 'old', $1, now() - interval '1 hour')`, until.Add(-50*time.Hour))
	b := make([]int64, len(tally.Buckets)+1)
	b[5], b[8] = 90, 10 // 90 within 250 ms, 10 within 2.5 s: the 95th percentile is in 2.5 s
	exec(t, pool, `INSERT INTO stats_routes (day, route, method, n, total_ms, buckets) VALUES ($1, '/slow', 'GET', 100, 30000, $2), ($1, '/rare', 'GET', 3, 90000, $3)`, stats.Day(since), b, []int64{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 3})

	s := healthy(t, pool, until)
	f, err := s.figures(ctx, since, until)
	if err != nil {
		t.Fatal(err)
	}
	want := People{Accounts: 3, Guests: 1, SignIns: 4, PeopleSignedIn: 2, DeletedSignedIn: 1, FailedSignIns: 2, LockedOut: 2, NamesLockedOut: 1,
		AppPasswords: 1, Passkeys: 1, Devices: 1}
	if f.People != want {
		t.Errorf("people %+v, want %+v", f.People, want)
	}
	if f.Files.StorageBytes != 3700 || f.Files.StorageChange != nil || f.Files.FilesAdded != 2 || f.Files.LinksCreated != 1 || f.Files.LinksExpiring != 2 {
		t.Errorf("files %+v", f.Files)
	}
	if (f.Sharing != Sharing{Internal: 1, ByMail: 1, Federated: 1, SpacesMade: 1, PagesPublished: 1, PagesEdited: 2}) {
		t.Errorf("sharing %+v", f.Sharing)
	}
	if (f.Calendar != Calendar{Added: 1, Changed: 1}) || (f.Notes != Notes{Created: 1, Edited: 1}) {
		t.Errorf("calendar %+v notes %+v", f.Calendar, f.Notes)
	}
	if (f.Copilot != Copilot{Questions: 2, People: 1, Chats: 1, Actions: 1}) {
		t.Errorf("copilot %+v", f.Copilot)
	}
	if len(f.System.Instances) != 1 || f.System.Instances[0].Release != "abc" || f.System.DatabaseBytes <= 0 {
		t.Errorf("system %+v", f.System)
	}
	if len(f.System.Slowest) != 1 || f.System.Slowest[0].Route != "/slow" || f.System.Slowest[0].P95MS != 2500 || f.System.Slowest[0].MeanMS != 300 {
		t.Errorf("slowest %+v", f.System.Slowest)
	}

	// Copilot is counted, never read: nothing asked appears in the mail.
	rep, err := s.Build(ctx, since, until, time.UTC, false)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := Render(rep)
	if strings.Contains(m.Text+m.HTML, "secret words") {
		t.Fatal("the summary carries Copilot content")
	}
	for _, w := range []string{"Accounts: 3 (1 guest)", "Sign-ins: 4 by 2 people and 1 account since deleted",
		"Accounts locked out: 2 (and 1 name that is no account)", "Storage used: 3.6 KB", "Links expiring in the next 7 days: 2",
		"Questions asked: 2 by 1 person", "GET /slow: 95% within 2.5 s, mean 300 ms (100 requests)", "up 2 days"} {
		if !strings.Contains(m.Text, w) {
			t.Errorf("text lacks %q:\n%s", w, m.Text)
		}
	}
}

// The week's change comes from the daily row of a week before; none so
// old, no change shown (never a guessed zero).
func TestWeekOnWeekChange(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	since, until := week()
	ada := addUser(t, pool, "ada", "", false, 0)
	root(t, pool, "home:"+itoa(ada), 5<<30)
	s := healthy(t, pool, until)

	exec(t, pool, `INSERT INTO stats_daily (day, accounts, storage_bytes) VALUES ($1, 3, 0)`, stats.Day(until.Add(-6*24*time.Hour)))
	f, err := s.figures(ctx, since, until)
	if err != nil || f.People.AccountsChange != nil {
		t.Fatalf("six days back counted as a week: %v %v", f.People.AccountsChange, err)
	}
	exec(t, pool, `INSERT INTO stats_daily (day, accounts, storage_bytes) VALUES ($1, 3, $2)`, stats.Day(until.Add(-8*24*time.Hour)), int64(4<<30))
	f, err = s.figures(ctx, since, until)
	if err != nil {
		t.Fatal(err)
	}
	if *f.People.AccountsChange != -2 || *f.Files.StorageChange != 1<<30 {
		t.Fatalf("changes %d %d", *f.People.AccountsChange, *f.Files.StorageChange)
	}
	rep, _ := s.Build(ctx, since, until, time.UTC, false)
	m, _ := Render(rep)
	if !strings.Contains(m.Text, "Accounts: 1 (−2 on the week)") || !strings.Contains(m.Text, "Storage used: 5.0 GB (+1.0 GB on the week)") {
		t.Fatalf("changes not written:\n%s", m.Text)
	}
	// RecordDay writes today's row from the live figures.
	if err := stats.RecordDay(ctx, pool, until); err != nil {
		t.Fatal(err)
	}
	r, err := store.New(pool).StatsDayOnOrBefore(ctx, stats.Day(until))
	if err != nil || r.Accounts != 1 || r.StorageBytes != 5<<30 {
		t.Fatalf("today's row %+v %v", r, err)
	}
}

// ------------------------------------------------------------- certs --

// certServer serves a certificate for host valid from notBefore to
// notAfter, signed by a CA the returned pool trusts.
func certServer(t *testing.T, host string, notBefore, notAfter time.Time) (addr string, roots *x509.CertPool) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test CA"}, NotBefore: time.Now().Add(-365 * 24 * time.Hour),
		NotAfter: time.Now().Add(365 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: notBefore, NotAfter: notAfter, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _ = c.(*tls.Conn).Handshake(); c.Close() }()
		}
	}()
	roots = x509.NewCertPool()
	roots.AddCert(caCert)
	return ln.Addr().String(), roots
}

// A certificate is listed only when it is invalid or has less left than
// an ACME client would have renewed it at; one that cannot be reached is
// a note.
func TestCertificates(t *testing.T) {
	now := time.Now()
	day := 24 * time.Hour
	for _, c := range []struct {
		name          string
		from, to      time.Time
		host          string
		item, problem string
	}{
		{"90-day, 20 days left", now.Add(-70 * day), now.Add(20 * day), "hearth.test", "", ""},
		{"90-day, 10 days left", now.Add(-80 * day), now.Add(10 * day), "hearth.test", "expires soon", "in 9 days"},
		{"6-day, 2 days left", now.Add(-4 * day), now.Add(2 * day), "hearth.test", "", ""},
		{"6-day, 1 day left", now.Add(-5 * day), now.Add(day), "hearth.test", "expires soon", "in 23 hours"},
		{"expired", now.Add(-90 * day), now.Add(-day), "hearth.test", "is not valid", "It has expired"},
		{"wrong name", now.Add(-10 * day), now.Add(60 * day), "other.test", "is not valid", "does not cover this name"},
	} {
		t.Run(c.name, func(t *testing.T) {
			addr, roots := certServer(t, "hearth.test", c.from, c.to)
			s := New(Deps{Log: quiet, Checks: Checks{Roots: roots, CertTargets: func(context.Context) []CertTarget {
				return []CertTarget{{Host: c.host, Addr: addr}}
			}}})
			items, notes := s.checkCerts(context.Background())
			if len(notes) != 0 {
				t.Fatalf("notes %v", notes)
			}
			if c.item == "" {
				if len(items) != 0 {
					t.Fatalf("a good certificate listed: %+v", items)
				}
				return
			}
			if len(items) != 1 || !strings.Contains(items[0].Title, c.item) || !strings.Contains(items[0].Detail, c.problem) {
				t.Fatalf("items %+v, want %q / %q", items, c.item, c.problem)
			}
		})
	}
	// Nothing listening: not a certificate problem, a note.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	s := New(Deps{Log: quiet, Checks: Checks{CertTargets: func(context.Context) []CertTarget { return []CertTarget{{Host: "hearth.test", Addr: addr}} }}})
	items, notes := s.checkCerts(context.Background())
	if len(items) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "was not checked") {
		t.Fatalf("unreachable: items %+v notes %v", items, notes)
	}
	// Only https addresses, each host once.
	got := CertTargetsOf("https://hearth.example.org", "http://office.local:8080", "https://hearth.example.org/", "https://office.example.org:8443")
	if len(got) != 2 || got[0].Addr != "hearth.example.org:443" || got[1].Addr != "office.example.org:8443" {
		t.Fatalf("targets %+v", got)
	}
}

// ----------------------------------------------------------- engines --

// An engine is listed only when it fails twice, RetryAfter apart: a
// single dropped request is not an outage. One not in use is not listed.
func TestEngines(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	check := func(name string, fails int) func(context.Context) error {
		return func(context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			calls[name]++
			if calls[name] <= fails {
				return errors.New(name + " refused")
			}
			return nil
		}
	}
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer down.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer up.Close()
	s := New(Deps{Log: quiet, Checks: Checks{RetryAfter: 20 * time.Millisecond, Engines: []Engine{
		{Name: "Steady", Check: check("steady", 0)},
		{Name: "Blip", Check: check("blip", 1)},
		{Name: "Office", Link: "/admin/office", Check: check("office", 99)},
		{Name: "Unused", Check: func(context.Context) error { return ErrNotInUse }},
		{Name: "LiteLLM", Check: HTTPCheck(nil, down.URL+"/health/liveliness")},
		{Name: "Qdrant", Check: HTTPCheck(nil, up.URL+"/readyz")},
	}}})
	items := s.checkEngines(context.Background())
	if len(items) != 2 || items[0].Title != "Office does not answer" || items[0].Link != "/admin/office" ||
		!strings.Contains(items[0].Detail, "Asked twice, 20 ms apart: office refused") || items[1].Title != "LiteLLM does not answer" || !strings.Contains(items[1].Detail, "HTTP 503") {
		t.Fatalf("items %+v", items)
	}
	if calls["blip"] != 2 || calls["steady"] != 1 || calls["office"] != 2 {
		t.Fatalf("calls %v", calls)
	}
}

// The virus scanner is checked as internal/app wires it (clamd's PING):
// silent at both checks, it is listed with its Administration section;
// silent at the first only (a reload, a restart), it is not.
func TestClamAVEngine(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var answered sync.Mutex
	pings := 0
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			answered.Lock()
			pings++
			first := pings == 1
			answered.Unlock()
			if first {
				c.Close() // silent, as during a restart
				continue
			}
			buf := make([]byte, 6)
			_, _ = io.ReadFull(c, buf)
			_, _ = c.Write([]byte("PONG\x00"))
			c.Close()
		}
	}()
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := dead.Addr().String()
	dead.Close()
	engine := func(addr string) Engine {
		return Engine{Name: "The virus scanner (ClamAV)", Link: "/admin/scan", Check: scan.New(addr, 2*time.Second).Ping}
	}
	s := New(Deps{Log: quiet, Checks: Checks{RetryAfter: 50 * time.Millisecond, Timeout: 2 * time.Second, Engines: []Engine{engine(ln.Addr().String())}}})
	if items := s.checkEngines(context.Background()); len(items) != 0 {
		t.Fatalf("one silent PING was listed: %+v", items)
	}
	s = New(Deps{Log: quiet, Checks: Checks{RetryAfter: 50 * time.Millisecond, Timeout: 2 * time.Second, Engines: []Engine{engine(deadAddr)}}})
	items := s.checkEngines(context.Background())
	if len(items) != 1 || items[0].Title != "The virus scanner (ClamAV) does not answer" || items[0].Link != "/admin/scan" {
		t.Fatalf("a stopped clamd: %+v", items)
	}
}

// -------------------------------------------------------------- jobs --

func TestJobs(t *testing.T) {
	pool := testenv.Postgres(t)
	since, until := week()
	in := until.Add(-time.Hour)
	j := `INSERT INTO jobs (kind, key, run_at, state, attempts, finished_at, last_error) VALUES ($1, $2, now(), $3, $4, $5, $6)`
	exec(t, pool, j, "pim.imip", nil, "failed", 5, in, "mail refused\nmore")
	exec(t, pool, j, "pim.imip", "uid-1", "failed", 5, in.Add(-time.Hour), "older")
	exec(t, pool, j, "pim.imip", nil, "failed", 5, since.Add(-time.Hour), "before the week")
	// A recurring kind failing now, and one that failed but recovered.
	exec(t, pool, j, "files.scan", "recurring", "failed", 5, in, "disk gone")
	exec(t, pool, j, "files.scan", "recurring", "done", 1, in.Add(-time.Hour), "")
	exec(t, pool, j, "pim.changes_trim", "recurring", "failed", 5, in.Add(-time.Hour), "x")
	exec(t, pool, j, "pim.changes_trim", "recurring", "done", 1, in, "")
	// Retrying: after three failures, listed; after one, not.
	exec(t, pool, j, "mail.send", "m1", "pending", 3, nil, "server busy")
	exec(t, pool, j, "mail.snooze", "m2", "pending", 1, nil, "blip")

	s := healthy(t, pool, until)
	items, err := s.checkJobs(context.Background(), since, until)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, it := range items {
		titles = append(titles, it.Title+" | "+it.Detail)
	}
	want := []string{
		"Scheduled job files.scan is failing | Its last run, " + in.UTC().Format("2 January 15:04 MST") + ", failed: disk gone",
		"2 runs of job pim.imip failed | The latest error: mail refused",
		"1 run of job mail.send keep failing | Waiting for attempt 4: server busy",
	}
	if strings.Join(titles, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(titles, "\n"), strings.Join(want, "\n"))
	}
}

// ---------------------------------------------- virus, quota, errors --

func TestVirusQuotaDiskErrors(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	since, until := week()
	in := until.Add(-time.Hour)
	v := `INSERT INTO audit_log (at, action, actor_name, details) VALUES ($1, 'security.virus_found', $2, $3)`
	exec(t, pool, v, in, "ada", `{"virus":"Eicar-Signature"}`)
	exec(t, pool, v, in, "ada", `{"virus":"Eicar-Signature"}`)
	exec(t, pool, v, in, "", `{"virus":"Win.Test"}`)
	exec(t, pool, v, since.Add(-time.Minute), "bob", `{"virus":"Old"}`)

	ada := addUser(t, pool, "ada", "", false, 1000)
	root(t, pool, "home:"+itoa(ada), 950)
	bob := addUser(t, pool, "bob", "", false, 1000)
	root(t, pool, "home:"+itoa(bob), 500)
	cyd := addUser(t, pool, "cyd", "", false, 0) // no quota
	root(t, pool, "home:"+itoa(cyd), 1<<40)
	off := addUser(t, pool, "off", "", false, 1000)
	root(t, pool, "home:"+itoa(off), 1000)
	exec(t, pool, `UPDATE users SET disabled_at = now() WHERE id = $1`, off)
	library(t, pool, "Shared", "tf:1", 2000)
	root(t, pool, "tf:1", 1800)

	s := healthy(t, pool, until)
	items, err := s.checkVirus(ctx, since, until)
	if err != nil || len(items) != 1 || items[0].Title != "The virus scan refused 3 uploads" ||
		items[0].Detail != "Eicar-Signature from ada (2); Win.Test from a link's visitor (1)" {
		t.Fatalf("virus %+v %v", items, err)
	}
	items, err = s.checkQuota(ctx)
	if err != nil || len(items) != 2 || items[0].Title != "ada's storage is 95% full" || items[1].Title != "The space Shared is 90% full" {
		t.Fatalf("quota %+v %v", items, err)
	}
	// Effective quotas (internal/quota): eli has none of her own but her
	// group's; cyd, with neither, gets the default once there is one.
	// Fullest first.
	eli := addUser(t, pool, "eli", "", false, 0)
	root(t, pool, "home:"+itoa(eli), 900)
	staff := id(t, pool, `INSERT INTO groups (name, quota_bytes) VALUES ('Staff', 1000) RETURNING id`)
	exec(t, pool, `INSERT INTO group_members (group_id, user_id) VALUES ($1, $2)`, staff, eli)
	exec(t, pool, `INSERT INTO storage_settings (default_quota_bytes) VALUES ($1) ON CONFLICT (id) DO UPDATE SET default_quota_bytes = $1`, int64(1<<40))
	items, err = s.checkQuota(ctx)
	if err != nil || len(items) != 4 || items[0].Title != "cyd's storage is 100% full" || items[1].Title != "ada's storage is 95% full" ||
		items[2].Title != "eli's storage is 90% full" || items[2].Detail != "900 B of 1000 B." || items[3].Title != "The space Shared is 90% full" {
		t.Fatalf("effective quotas %+v %v", items, err)
	}

	s.d.Checks.Statfs = func(string) (uint64, uint64, error) { return 1000 << 30, 50 << 30, nil }
	items, notes := s.checkDisk()
	if len(items) != 1 || items[0].Title != "The file store's disk is 95% full" || len(notes) != 0 {
		t.Fatalf("disk %+v %v", items, notes)
	}
	s.d.Checks.Statfs = func(string) (uint64, uint64, error) { return 0, 0, errors.New("no such dir") }
	if items, notes = s.checkDisk(); len(items) != 0 || len(notes) != 1 {
		t.Fatalf("statfs error: %+v %v", items, notes)
	}
	s.d.Checks.StorageDir = "" // S3
	if items, notes = s.checkDisk(); len(items) != 0 || len(notes) != 0 {
		t.Fatalf("S3: %+v %v", items, notes)
	}

	// Errors: below the threshold nothing; at it, the most frequent.
	exec(t, pool, `INSERT INTO stats_errors (day, msg, n) VALUES ($1, 'job failed', 10), ($1, 'mail: not sent', 8), ($2, 'way back', 100)`,
		stats.Day(since), stats.Day(since.Add(-48*time.Hour)))
	if items, err = s.checkErrors(ctx, since, until); err != nil || len(items) != 0 {
		t.Fatalf("errors below threshold: %+v %v", items, err)
	}
	exec(t, pool, `INSERT INTO stats_errors (day, msg, n) VALUES ($1, 'a', 4), ($1, 'b', 3), ($2, 'the next report', 90)`, stats.Day(until.AddDate(0, 0, -1)), stats.Day(until))
	items, err = s.checkErrors(ctx, since, until)
	if err != nil || len(items) != 1 || items[0].Title != "25 errors were logged this week" ||
		items[0].Detail != `Most often: "job failed" 10 times, "mail: not sent" 8 times, "a" 4 times.` {
		t.Fatalf("errors %+v %v", items, err)
	}
}

// ---------------------------------------------------------- schedule --

func TestNextRun(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	// Sunday 26 October 2025 is the night clocks went back in Berlin.
	sat := time.Date(2025, 10, 25, 12, 0, 0, 0, berlin)
	if got := NextRun(sat, time.Monday, 8, berlin); !got.Equal(time.Date(2025, 10, 27, 8, 0, 0, 0, berlin)) || got.UTC().Hour() != 7 {
		t.Fatalf("next %v", got)
	}
	// At the very hour, the next one is a week on; a minute before, today.
	mon := time.Date(2025, 10, 27, 8, 0, 0, 0, berlin)
	if got := NextRun(mon, time.Monday, 8, berlin); !got.Equal(mon.AddDate(0, 0, 7)) {
		t.Fatalf("at the hour: %v", got)
	}
	if got := NextRun(mon.Add(-time.Minute), time.Monday, 8, berlin); !got.Equal(mon) {
		t.Fatalf("a minute before: %v", got)
	}
	if got := lastRun(mon.Add(time.Hour), time.Monday, 8, berlin); !got.Equal(mon) {
		t.Fatalf("last %v", got)
	}
}

// The hourly job sends once for each scheduled time, catches up a few
// hours late, never sends a stale one, and stays quiet when switched off.
func TestSendIfDue(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	addUser(t, pool, "ada", "ada@example.org", true, 0)
	addUser(t, pool, "bob", "bob@example.org", true, 0)
	addUser(t, pool, "cyd", "", true, 0)                 // no address
	addUser(t, pool, "dan", "dan@example.org", false, 0) // not an admin
	utc := time.UTC
	slot := NextRun(time.Now(), time.Monday, 8, utc)
	m := &fakeMailer{}
	now := slot.Add(-time.Minute)
	s := New(Deps{Pool: pool, Mailer: m, Origin: "https://hearth.test", Log: quiet, Now: func() time.Time { return now },
		Checks: Checks{Statfs: func(string) (uint64, uint64, error) { return 1, 1, nil }}})

	run := func() int {
		t.Helper()
		before := len(m.sent)
		if err := s.SendIfDue(ctx); err != nil {
			t.Fatal(err)
		}
		return len(m.sent) - before
	}
	if n := run(); n != 0 {
		t.Fatalf("sent %d a minute early", n)
	}
	now = slot.Add(3 * time.Hour) // Hearth was down at 08:00
	if n := run(); n != 2 {
		t.Fatalf("catch-up sent %d, want the two admins with addresses", n)
	}
	if m.sent[0].To != "ada@example.org" || m.sent[1].To != "bob@example.org" || strings.HasPrefix(m.sent[0].Subject, "Preview") {
		t.Fatalf("sent %+v", m.sent)
	}
	if n := run(); n != 0 {
		t.Fatalf("sent again: %d", n)
	}
	// The next week, too late (seven hours on): not sent.
	now = slot.AddDate(0, 0, 7).Add(7 * time.Hour)
	if n := run(); n != 0 {
		t.Fatalf("a stale summary went out: %d", n)
	}
	// To a list of addresses; one refused, the other still gets it.
	if _, err := s.SetAdmin(ctx, SummarySettings{Enabled: true, Weekday: int(time.Monday), Hour: 8, TimeZone: "UTC", SendTo: SendToAddresses,
		Addresses: []string{" Ops@Example.org", "bad@example.org", "ops@example.org"}}); err != nil {
		t.Fatal(err)
	}
	m.fail = map[string]bool{"bad@example.org": true}
	now = slot.AddDate(0, 0, 14)
	if n := run(); n != 1 || m.sent[len(m.sent)-1].To != "ops@example.org" {
		t.Fatalf("to addresses: %d %+v", n, m.sent)
	}
	// Everyone refused: an error, retried by the job runner, not marked.
	m.fail["ops@example.org"] = true
	now = slot.AddDate(0, 0, 21)
	if err := s.SendIfDue(ctx); err == nil {
		t.Fatal("no error when nobody got it")
	}
	m.fail = nil
	if n := run(); n != 2 {
		t.Fatalf("retry sent %d", n)
	}
	// Switched off: nothing.
	if _, err := s.SetAdmin(ctx, SummarySettings{Enabled: false, Weekday: 1, Hour: 8, TimeZone: "UTC", SendTo: SendToAdmins}); err != nil {
		t.Fatal(err)
	}
	now = slot.AddDate(0, 0, 28)
	if n := run(); n != 0 {
		t.Fatalf("sent while off: %d", n)
	}
	// A preview goes to one address at once, marked, whatever the switch.
	if err := s.Preview(ctx, "ada@example.org"); err != nil {
		t.Fatal(err)
	}
	if last := m.sent[len(m.sent)-1]; last.To != "ada@example.org" || !strings.HasPrefix(last.Subject, "Preview: Hearth Suite weekly summary") {
		t.Fatalf("preview %+v", last)
	}
}

func TestSettings(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	addUser(t, pool, "ada", "ada@example.org", true, 0)
	addUser(t, pool, "cyd", "", true, 0)
	now := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC) // a Tuesday
	s := New(Deps{Pool: pool, Mailer: &fakeMailer{}, Log: quiet, Now: func() time.Time { return now }})
	v, err := s.Admin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The defaults the migration wrote: on, Monday 08:00 UTC, every admin.
	if !v.Settings.Enabled || v.Settings.Weekday != 1 || v.Settings.Hour != 8 || v.Settings.TimeZone != "UTC" || v.Settings.SendTo != SendToAdmins ||
		len(v.Recipients) != 1 || v.AdminsWithoutEmail != 1 || !v.NextRun.Equal(time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("defaults %+v next %v", v, v.NextRun)
	}
	for _, bad := range []SummarySettings{
		{Enabled: true, Weekday: 1, Hour: 8, TimeZone: "Mars/Olympus", SendTo: SendToAdmins},
		{Enabled: true, Weekday: 1, Hour: 8, TimeZone: "Local", SendTo: SendToAdmins},
		{Enabled: true, Weekday: 7, Hour: 8, TimeZone: "UTC", SendTo: SendToAdmins},
		{Enabled: true, Weekday: 1, Hour: 24, TimeZone: "UTC", SendTo: SendToAdmins},
		{Enabled: true, Weekday: 1, Hour: 8, TimeZone: "UTC", SendTo: SendToAddresses},
		{Enabled: true, Weekday: 1, Hour: 8, TimeZone: "UTC", SendTo: SendToAddresses, Addresses: []string{"Ada <ada@example.org>"}},
		{Enabled: true, Weekday: 1, Hour: 8, TimeZone: "UTC", SendTo: SendToAddresses, Addresses: []string{"not an address"}},
		{Enabled: true, Weekday: 1, Hour: 8, TimeZone: "UTC", SendTo: "everyone"},
	} {
		if _, err := s.SetAdmin(ctx, bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	v, err = s.SetAdmin(ctx, SummarySettings{Enabled: true, Weekday: 5, Hour: 18, TimeZone: "Africa/Lagos", SendTo: SendToAddresses, Addresses: []string{"ops@example.org"}})
	if err != nil || v.Recipients[0] != "ops@example.org" || !v.NextRun.Equal(time.Date(2026, 11, 27, 17, 0, 0, 0, time.UTC)) {
		t.Fatalf("saved %+v %v", v, err)
	}
	v, _ = s.SetAdmin(ctx, SummarySettings{Enabled: false, Weekday: 5, Hour: 18, TimeZone: "UTC", SendTo: SendToAdmins})
	if v.NextRun != nil {
		t.Fatalf("next run while off: %v", v.NextRun)
	}
	if err := New(Deps{Pool: pool, Log: quiet}).Preview(ctx, "x@example.org"); !errors.Is(err, ErrNoMail) {
		t.Fatalf("preview without mail: %v", err)
	}
	if err := s.Preview(ctx, ""); !errors.Is(err, ErrNoAddress) {
		t.Fatalf("preview without an address: %v", err)
	}
}

// ------------------------------------------------------------- stats --

// The tally reaches Postgres, adds up across flushes bucket by bucket,
// and a failed flush keeps its counts for the next.
func TestStatsFlush(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	tally.Take()
	rec := stats.New(pool, quiet, "rel-1")
	tally.Request("/a", "GET", 3*time.Millisecond)
	tally.Request("/a", "GET", 300*time.Millisecond)
	tally.Handler(slog.NewTextHandler(io.Discard, nil)).Handle(ctx, slog.NewRecord(time.Now(), slog.LevelError, "boom", 0))
	if err := rec.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	tally.Request("/a", "GET", 20*time.Second)
	if err := rec.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	tally.Request("/a", "GET", 3*time.Millisecond)
	if err := rec.Flush(cctx); err == nil {
		t.Fatal("a flush on a cancelled context worked")
	}
	if err := rec.Flush(ctx); err != nil { // carries the put-back request
		t.Fatal(err)
	}
	rows, err := store.New(pool).StatsRoutes(ctx, store.StatsRoutesParams{Since: stats.Day(time.Now()), Until: stats.Day(time.Now().AddDate(0, 0, 1))})
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %+v %v", rows, err)
	}
	r := rows[0]
	if r.N != 4 || r.Buckets[0] != 2 || r.Buckets[6] != 1 || r.Buckets[len(tally.Buckets)] != 1 || math.Abs(r.TotalMs-20306) > 1 {
		t.Fatalf("route %+v", r)
	}
	if p := p95(r.Buckets, r.N); !math.IsInf(p, 1) {
		t.Fatalf("p95 %v", p)
	}
	errs, _ := store.New(pool).StatsErrors(ctx, store.StatsErrorsParams{Since: stats.Day(time.Now()), Until: stats.Day(time.Now().AddDate(0, 0, 1))})
	if len(errs) != 1 || errs[0].Msg != "boom" || errs[0].N != 1 {
		t.Fatalf("errors %+v", errs)
	}
	ins, _ := store.New(pool).StatsInstances(ctx, time.Now().Add(-time.Minute))
	if len(ins) != 1 || ins[0].Release != "rel-1" {
		t.Fatalf("instances %+v", ins)
	}
}

// library makes a space with one library on storage key, with a quota (a
// team folder became one in sharing step S5).
func library(t *testing.T, pool *pgxpool.Pool, title, key string, quota int64) {
	t.Helper()
	scope := id(t, pool, `INSERT INTO acl_scopes (space_id) VALUES (NULL) RETURNING id`)
	space := id(t, pool, `INSERT INTO spaces (kind, template, slug, title, scope_id) VALUES ('communication', 'blank', lower($1), $1, $2) RETURNING id`, title, scope)
	exec(t, pool, `UPDATE acl_scopes SET space_id = $1 WHERE id = $2`, space, scope)
	exec(t, pool, `INSERT INTO space_libraries (space_id, title, storage_key, quota_bytes) VALUES ($1, 'Documents', $2, $3)`, space, key, quota)
}
