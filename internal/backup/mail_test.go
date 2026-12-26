package backup_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/smtp"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/backup"
	"hearth/internal/config"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// restoreMail puts the mail's newest backup into address, over one
// connection, as `hearth backup restore-mail` does without a kit file.
func restoreMail(t *testing.T, b *backup.Service, address string) (backup.MailReport, error) {
	t.Helper()
	pc, err := pgxpool.ParseConfig(address)
	if err != nil {
		t.Fatal(err)
	}
	pc.MaxConns = 1
	p, err := pgxpool.NewWithConfig(context.Background(), pc)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	kit, err := b.Kit(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return b.RestoreMail(context.Background(), kit.Places[0], "", p)
}

// The mail's backup beside Hearth's own: a run and history of its own, in
// the same repository, neither thinning the other out; its failure is not
// Hearth's; the weekly test reads it; it works where Hearth's own never
// ran.
func TestMailBackupBesideHearths(t *testing.T) {
	needRestic(t)
	src, address := testenv.FreshDatabase(t)
	ctx := context.Background()
	if _, err := src.Exec(ctx, `CREATE TABLE s_email (id bigint PRIMARY KEY, body tsvector);
		CREATE TABLE t (k bytea PRIMARY KEY, v bytea);
		INSERT INTO s_email SELECT i, to_tsvector('simple', 'mail ' || i) FROM generate_series(1, 50) i;
		INSERT INTO t SELECT int8send(i), sha256(int8send(i)) FROM generate_series(1, 50) i`); err != nil {
		t.Fatal(err)
	}
	w := newWorld(t, func(c *config.Config) { c.Backup.MailDatabaseURL = address })
	b := w.a.Backup
	st, err := b.Status(ctx)
	if err != nil || st.Mail == nil || !st.Mail.Ready || !st.Mail.Plan.On || st.Mail.Plan.Apart || st.Mail.Next != nil {
		t.Fatalf("at first: %+v, %v", st.Mail, err)
	}
	if err := b.SetMail(ctx, backup.MailPlan{On: true, Apart: true, Hour: 3, Minute: 10}); err != nil {
		t.Fatal(err)
	}

	// The mail alone, with Hearth's own backup never made and off.
	first, err := b.RunMail(ctx, nil)
	if err != nil || len(first.Places) != 1 || len(first.Places[0].Parts) != 1 || first.Places[0].Parts[0].Bytes == 0 {
		t.Fatalf("mail: %+v, %v", first, err)
	}
	rep, err := b.Test(ctx, nil)
	if err != nil || rep.Mail == nil || rep.Mail.Run != first.Run || rep.Mail.Tables != 2 || rep.Mail.Rows != 100 {
		t.Fatalf("test of the mail alone: %+v, %v", rep, err)
	}
	if runs, err := b.Runs(ctx, 0); err != nil || len(runs) != 0 {
		t.Fatalf("the mail's run is listed as Hearth's: %v, %v", runs, err)
	}

	// Hearth's own twice and the mail again, keeping one day each: the
	// newest of either stays, whichever ran last.
	set, err := b.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set.KeepDaily, set.KeepWeekly, set.KeepMonthly, set.KeepYearly = 1, 0, 0, 0
	if _, err := b.SetSchedule(ctx, set); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second) // a run is named to the second
	if _, err := b.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	second, err := b.RunMail(ctx, nil)
	if err != nil || second.Places[0].Kept != 1 || second.Places[0].Forgotten != 2 {
		t.Fatalf("the mail's second run: %+v, %v", second, err)
	}
	time.Sleep(time.Second)
	own, err := b.Run(ctx, nil)
	if err != nil || own.Places[0].Kept != 1 {
		t.Fatalf("Hearth's second run: %+v, %v", own, err)
	}
	if rep, err = b.Test(ctx, nil); err != nil || rep.Run != own.Run || rep.Mail == nil || rep.Mail.Run != second.Run {
		t.Fatalf("test of both: %+v, %v", rep, err)
	}
	st, err = b.Status(ctx)
	if err != nil || st.Mail.Next == nil || st.Mail.Last == nil || st.Mail.Last.Run != second.Run || st.Mail.Last.State != "done" {
		t.Fatalf("status: %+v, %v", st.Mail, err)
	}

	// Back: refused over mail and before the server made its tables, then
	// whole.
	if _, err := restoreMail(t, b, address); err == nil || !strings.Contains(err.Error(), "holds mail") {
		t.Fatalf("over mail: %v", err)
	}
	dst, empty := testenv.FreshDatabase(t)
	if _, err := restoreMail(t, b, empty); err == nil || !strings.Contains(err.Error(), "start the mail server once") {
		t.Fatalf("without tables: %v", err)
	}
	if _, err := dst.Exec(ctx, `CREATE TABLE s_email (id bigint PRIMARY KEY, body tsvector); CREATE TABLE t (k bytea PRIMARY KEY, v bytea)`); err != nil {
		t.Fatal(err)
	}
	if _, err := restoreMail(t, b, empty); err == nil || !strings.Contains(err.Error(), "stop it first") {
		t.Fatalf("in use: %v", err)
	}
	dst.Close()
	back, err := restoreMail(t, b, empty)
	if err != nil || back.Run != second.Run || back.Rows != 100 {
		t.Fatalf("restored: %+v, %v", back, err)
	}

	// The mail database gone: its run fails and says so, Hearth's goes on.
	if _, err := src.Exec(ctx, `ALTER TABLE t RENAME COLUMN v TO w; DROP TABLE s_email`); err != nil {
		t.Fatal(err)
	}
	src.Close()
	admin, err := pgx.Connect(ctx, os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	u, _ := url.Parse(address)
	if _, err := admin.Exec(ctx, "DROP DATABASE "+strings.TrimPrefix(u.Path, "/")+" WITH (FORCE)"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if _, err := b.RunMail(ctx, nil); err == nil {
		t.Fatal("backed up a database that is gone")
	}
	if _, err := b.Run(ctx, nil); err != nil {
		t.Fatalf("Hearth's own after the mail's failure: %v", err)
	}
	rows, err := store.New(w.a.Pool).BackupRuns(ctx, store.BackupRunsParams{Kinds: []string{"mail"}, Lim: 5})
	if err != nil || len(rows) != 3 || rows[0].State != "failed" || rows[0].Error == "" {
		t.Fatalf("the mail's rows: %+v, %v", rows, err)
	}
	// What failed is never the newest backup.
	if rep, err = b.Test(ctx, nil); err != nil || rep.Mail.Run != second.Run {
		t.Fatalf("test after a failed run: %+v, %v", rep, err)
	}
}

// mailbox is one test mailbox on a mail server, over JMAP.
type mailbox struct {
	t       *testing.T
	base    string
	login   string
	secret  string
	account string
}

func (m *mailbox) do(method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(method, m.base+path, body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(m.login, m.secret)
	req.Header.Set("Content-Type", "application/json")
	return http.DefaultClient.Do(req)
}

func (m *mailbox) call(name string, args map[string]any) map[string]any {
	m.t.Helper()
	if m.account == "" {
		res, err := m.do("GET", "/jmap/session", nil)
		if err != nil {
			m.t.Fatal(err)
		}
		defer res.Body.Close()
		var s struct {
			Primary map[string]string `json:"primaryAccounts"`
		}
		if err := json.NewDecoder(res.Body).Decode(&s); err != nil || s.Primary["urn:ietf:params:jmap:mail"] == "" {
			m.t.Fatalf("%s does not sign in: %s %v", m.login, res.Status, err)
		}
		m.account = s.Primary["urn:ietf:params:jmap:mail"]
	}
	args["accountId"] = m.account
	b, _ := json.Marshal(map[string]any{"using": []string{"urn:ietf:params:jmap:core", "urn:ietf:params:jmap:mail"},
		"methodCalls": []any{[]any{name, args, "0"}}})
	res, err := m.do("POST", "/jmap/", bytes.NewReader(b))
	if err != nil {
		m.t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct {
		Responses [][]any `json:"methodResponses"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || len(out.Responses) != 1 || out.Responses[0][0] == "error" {
		m.t.Fatalf("%s: %s %v %v", name, res.Status, out.Responses, err)
	}
	return out.Responses[0][1].(map[string]any)
}

// ids is every message's id, page by page.
func (m *mailbox) ids() []any {
	m.t.Helper()
	var out []any
	for {
		page := m.call("Email/query", map[string]any{"position": len(out), "limit": 200,
			"sort": []any{map[string]any{"property": "receivedAt", "isAscending": true}}})["ids"].([]any)
		if len(page) == 0 {
			return out
		}
		out = append(out, page...)
	}
}

// all is every message by its id, as what a person would miss: the folders
// it is in, its flags and its contents' hash.
func (m *mailbox) all() map[string]string {
	m.t.Helper()
	ids := m.ids()
	out := map[string]string{}
	var list []any
	for i := 0; i < len(ids); i += 200 {
		list = append(list, m.call("Email/get", map[string]any{"ids": ids[i:min(i+200, len(ids))],
			"properties": []string{"id", "blobId", "mailboxIds", "keywords"}})["list"].([]any)...)
	}
	for _, x := range list {
		e := x.(map[string]any)
		res, err := m.do("GET", "/jmap/download/"+m.account+"/"+e["blobId"].(string)+"/m?accept=message/rfc822", nil)
		if err != nil {
			m.t.Fatal(err)
		}
		h := sha256.New()
		n, err := io.Copy(h, res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || n == 0 {
			m.t.Fatalf("a message's contents: %s, %d bytes, %v", res.Status, n, err)
		}
		folders, _ := json.Marshal(e["mailboxIds"])
		flags, _ := json.Marshal(e["keywords"])
		out[e["id"].(string)] = fmt.Sprintf("%s %s %x", folders, flags, h.Sum(nil))
	}
	return out
}

func (m *mailbox) folders() []string {
	m.t.Helper()
	var out []string
	for _, x := range m.call("Mailbox/get", map[string]any{"ids": nil})["list"].([]any) {
		b := x.(map[string]any)
		out = append(out, fmt.Sprint(b["id"], " ", b["name"], " ", b["role"]))
	}
	sort.Strings(out)
	return out
}

func (m *mailbox) search(word string) int {
	m.t.Helper()
	return len(m.call("Email/query", map[string]any{"filter": map[string]any{"text": word}})["ids"].([]any))
}

// TestMailBackupWhole: a real Hearth Mail of its own, filled with mail;
// its database is dumped as a role that may only read, while mail keeps
// arriving; the copy goes into an empty database the server started on
// once. Then the server starts on it, and people sign in with what they
// had and find every message, flag, folder and search as it was, nothing
// half there, and new mail takes no old one's place.
func TestMailBackupWhole(t *testing.T) {
	needRestic(t)
	// Hearth Mail alone keeps everything in PostgreSQL; the other test
	// servers have no mail-server.sh database to read.
	v := testenv.Mail(t, "MAIL_TEST_HEARTH_MAIL", "MAIL_TEST_HEARTH_URL", "MAIL_TEST_HEARTH_KEY")
	ctx := context.Background()
	env := ownMailServer(t, v[0], v[1], v[2])
	server := strings.Fields(env["MAIL_TEST_CONTAINER"])[0]
	docker := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
			t.Fatalf("docker %v: %v: %s", args, err, out)
		}
	}
	live := func() {
		t.Helper()
		for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
			if res, err := http.Get(env["MAIL_TEST_JMAP_URL"] + "/healthz/live"); err == nil {
				res.Body.Close()
				if res.StatusCode == 200 {
					return
				}
			}
		}
		out, _ := exec.Command("docker", "logs", "--tail", "30", server).CombinedOutput()
		t.Fatalf("the mail server did not come up: %s", out)
	}
	var boxes []*mailbox
	for _, f := range strings.Fields(env["MAIL_TEST_USERS"]) {
		login, secret, _ := strings.Cut(f, ":")
		boxes = append(boxes, &mailbox{t: t, base: env["MAIL_TEST_JMAP_URL"], login: login, secret: secret})
	}
	ann, ben := boxes[0], boxes[1]
	send := func(to, subject, words string, size int) error {
		body := make([]byte, size)
		_, _ = rand.Read(body)
		msg := fmt.Sprintf("From: priya@example.net\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <%x@example.net>\r\n\r\n%s\r\n", to, subject, body[:8], words)
		for h := hex.EncodeToString(body); h != ""; h = h[min(76, len(h)):] {
			msg += h[:min(76, len(h))] + "\r\n"
		}
		c, err := smtp.Dial(env["MAIL_TEST_MX"])
		if err != nil {
			return err
		}
		defer c.Close()
		if err := c.Hello("client.example.net"); err != nil {
			return err
		}
		if err := c.Mail("priya@example.net"); err != nil {
			return err
		}
		if err := c.Rcpt(to); err != nil {
			return err
		}
		w, err := c.Data()
		if err != nil {
			return err
		}
		if _, err := io.WriteString(w, msg); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
		return c.Quit()
	}
	arrived := func(m *mailbox, n int) {
		t.Helper()
		for end := time.Now().Add(time.Minute); ; time.Sleep(500 * time.Millisecond) {
			got := len(m.ids())
			if got >= n {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("%s has %d of %d messages", m.login, got, n)
			}
		}
	}
	for i := range 30 {
		for _, m := range []*mailbox{ann, ben} {
			// Small ones and some of several hundred KB.
			if err := send(m.login, fmt.Sprintf("Letter %d", i), fmt.Sprintf("The %dth word is marigold%d.", i, i), 16+(i%5)*60_000); err != nil {
				t.Fatal(err)
			}
		}
	}
	arrived(ann, 30)
	arrived(ben, 30)
	// A folder of her own with a flagged message in it.
	made := ann.call("Mailbox/set", map[string]any{"create": map[string]any{"k": map[string]any{"name": "Kept"}}})["created"].(map[string]any)
	folder := made["k"].(map[string]any)["id"].(string)
	id := ann.call("Email/query", map[string]any{"filter": map[string]any{"text": "marigold7"}})["ids"].([]any)[0].(string)
	if got := ann.call("Email/set", map[string]any{"update": map[string]any{id: map[string]any{"mailboxIds": map[string]bool{folder: true},
		"keywords": map[string]bool{"$flagged": true, "$seen": true}}}}); got["notUpdated"] != nil {
		t.Fatal(got)
	}
	before := []map[string]string{ann.all(), ben.all()}
	folders := ann.folders()

	// The role the manual makes: it reads everything and writes nothing.
	owner := env["MAIL_TEST_DATABASE_URL"]
	at, err := url.Parse(owner)
	if err != nil {
		t.Fatal(err)
	}
	sql := func(database, q string) {
		t.Helper()
		u := *at
		u.Path = "/" + database
		c, err := pgx.Connect(ctx, u.String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close(ctx)
		if _, err := c.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	sql("hearth_mail", `CREATE ROLE hearth_backup LOGIN PASSWORD 'only-reads'`)
	sql("hearth_mail", `GRANT pg_read_all_data TO hearth_backup`)
	reader := *at
	reader.User = url.UserPassword("hearth_backup", "only-reads")
	w := newWorld(t, func(c *config.Config) { c.Backup.MailDatabaseURL = reader.String() })
	if c, err := pgx.Connect(ctx, reader.String()); err != nil {
		t.Fatal(err)
	} else {
		if _, err := c.Exec(ctx, `DELETE FROM s_email`); err == nil {
			t.Fatal("the backup's role can write")
		}
		c.Close(ctx)
	}

	// The backup, with mail arriving before, during and after it.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var sent int
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := send(ann.login, fmt.Sprintf("Meanwhile %d", sent), "meanwhile", 20_000); err != nil {
				t.Errorf("mail during the backup: %v", err)
				return
			}
			sent++
		}
	}()
	time.Sleep(time.Second)
	rep, err := w.a.Backup.RunMail(ctx, nil)
	time.Sleep(500 * time.Millisecond)
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if test, err := w.a.Backup.Test(ctx, nil); err != nil || test.Mail == nil {
		t.Fatalf("the weekly test: %+v, %v", test, err)
	}
	arrived(ann, 30+sent)
	after := ann.all()

	// The server is lost: an empty database, which it starts on once.
	if _, err := restoreMail(t, w.a.Backup, owner); err == nil {
		t.Fatal("restored over the mail")
	}
	docker("stop", server)
	sql("postgres", `DROP DATABASE hearth_mail WITH (FORCE)`)
	sql("postgres", `CREATE DATABASE hearth_mail`)
	docker("start", server)
	live()
	if _, err := restoreMail(t, w.a.Backup, owner); err == nil || !strings.Contains(err.Error(), "stop it first") {
		t.Fatalf("while the server runs: %v", err)
	}
	docker("stop", server)
	back, err := restoreMail(t, w.a.Backup, owner)
	if err != nil || back.Run != rep.Run {
		t.Fatalf("restore: %+v, %v", back, err)
	}
	docker("start", server)
	live()

	// The server reads every message once, as the manual has it.
	if out, err := exec.Command("docker", "exec", server, "hearth-mail", "--config", "/etc/hearth-mail/config.json", "--store-check", "full").CombinedOutput(); err != nil || !strings.Contains(string(out), "Nothing wrong.") {
		t.Errorf("the server's own check: %v: %s", err, out)
	}

	// Everything from before is there as it was; of what came meanwhile,
	// each message is whole or not there.
	for i, m := range []*mailbox{ann, ben} {
		got := m.all()
		for id, want := range before[i] {
			if got[id] != want {
				t.Errorf("%s, message %s: %q, was %q", m.login, id, got[id], want)
			}
		}
		if m == ben && len(got) != len(before[i]) {
			t.Errorf("%s has %d messages, had %d", m.login, len(got), len(before[i]))
		}
		if m == ann {
			for id, g := range got {
				if after[id] != g {
					t.Errorf("%s, message %s that came meanwhile: %q, was %q", m.login, id, g, after[id])
				}
			}
			t.Logf("%d messages before, %d sent during, %d in the backup; %d tables, %d rows, %d bytes in %.1fs", len(before[i]), sent, len(got), back.Tables, back.Rows, rep.Places[0].Parts[0].Bytes, rep.Places[0].Parts[0].Seconds)
			before[i] = got
		}
	}
	if got := ann.folders(); strings.Join(got, "\n") != strings.Join(folders, "\n") {
		t.Errorf("folders: %v, were %v", got, folders)
	}
	if n := ann.search("marigold7"); n != 1 {
		t.Errorf("the search finds %d", n)
	}
	// New mail takes a number of its own.
	n := len(before[0])
	for i := range 10 {
		if err := send(ann.login, fmt.Sprintf("Afterwards %d", i), "afterwards", 100); err != nil {
			t.Fatal(err)
		}
	}
	arrived(ann, n+10)
	got := ann.all()
	for id, want := range before[0] {
		if got[id] != want {
			t.Errorf("after new mail, message %s: %q, was %q", id, got[id], want)
		}
	}
	if len(got) != n+10 {
		t.Errorf("%d messages after ten more, want %d", len(got), n+10)
	}
	if n := ann.search("afterwards"); n != 10 {
		t.Errorf("the search finds %d of the ten new", n)
	}
}

// ownMailServer starts a mail server for this test alone, which stops and
// empties it, and gives its settings; it goes with the test.
func ownMailServer(t *testing.T, image, channel, key string) map[string]string {
	t.Helper()
	cmd := exec.Command("bash", "-c", `out=$(scripts/mail-server.sh) || exit 1; set -a; eval "$out"; env -0 | grep -z '^MAIL_TEST_'`)
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), "MAIL_TEST_IMAGE="+image, "MAIL_TEST_HEARTH_URL="+channel, "MAIL_TEST_HEARTH_KEY="+key, "MAIL_TEST_DOVECOT=", "MAIL_TEST_QDRANT=")
	var said bytes.Buffer
	cmd.Stderr = &said
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("scripts/mail-server.sh: %v: %s", err, said.String())
	}
	env := map[string]string{}
	for _, kv := range strings.Split(string(out), "\x00") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	if env["MAIL_TEST_CONTAINER"] == "" || env["MAIL_TEST_CONTAINER"] == os.Getenv("MAIL_TEST_CONTAINER") {
		t.Fatalf("no mail server of its own: %s", said.String())
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", append([]string{"rm", "-f"}, strings.Fields(env["MAIL_TEST_CONTAINER"])...)...).Run()
		_ = os.RemoveAll(env["MAIL_TEST_DIR"])
	})
	return env
}
