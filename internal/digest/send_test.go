package digest

import (
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	hmail "hearth/internal/mail"
	"hearth/internal/stats"
	"hearth/internal/testenv"
)

// A real send through Hearth's mailer to a throwaway Dovecot
// (scripts/mailtest/dovecot.sh; DOVECOT_SMTP and DOVECOT_IMAP), read back
// over IMAP as a mail client would: the message arrives whole, with both
// parts. DIGEST_MAIL_OUT, when set, is a folder the received message and
// its HTML part are written to, for screenshots.
func TestSendToDovecot(t *testing.T) {
	smtpAddr, imapAddr := os.Getenv("DOVECOT_SMTP"), os.Getenv("DOVECOT_IMAP")
	if smtpAddr == "" || imapAddr == "" {
		t.Skip("DOVECOT_SMTP and DOVECOT_IMAP not set; start scripts/mailtest/dovecot.sh")
	}
	pool := testenv.Postgres(t)
	ctx := context.Background()
	since, until := week()
	in := until.Add(-2 * time.Hour)

	// A week with some use and two real problems: a full storage and a
	// failing job.
	ada := addUser(t, pool, "ada", "ada@example.org", true, 10<<30)
	root(t, pool, "home:"+itoa(ada), 9800<<20)
	bob := addUser(t, pool, "bob", "", false, 0)
	root(t, pool, "home:"+itoa(bob), 2<<30)
	for i := 0; i < 14; i++ {
		exec(t, pool, `INSERT INTO audit_log (at, action, actor_id) VALUES ($1, 'signin.ok', $2)`, in, []int64{ada, bob}[i%2])
	}
	exec(t, pool, `INSERT INTO audit_log (at, action) VALUES ($1, 'signin.failed'), ($1, 'signin.failed'), ($1, 'signin.failed')`, in)
	exec(t, pool, `INSERT INTO jobs (kind, run_at, state, attempts, finished_at, last_error) VALUES ('pim.imip', now(), 'failed', 5, $1, 'mail: rcpt: 550 mailbox unavailable')`, in)
	exec(t, pool, `INSERT INTO stats_daily (day, accounts, storage_bytes) VALUES ($1, 1, $2)`, stats.Day(since.Add(-24*time.Hour)), int64(10<<30))
	exec(t, pool, `INSERT INTO stats_instances (worker, release, started_at, seen_at) VALUES ('a', '0123456789abcdef0123456789abcdef01234567', $1, now())`, until.Add(-75*time.Hour))
	b := make([]int64, 12)
	b[3], b[4], b[5] = 700, 280, 20
	exec(t, pool, `INSERT INTO stats_routes (day, route, method, n, total_ms, buckets) VALUES ($1, '/api/v1/files/{path...}', 'GET', 1000, 61000, $2)`, stats.Day(since), b)

	host, portText, _ := net.SplitHostPort(smtpAddr)
	port, _ := strconv.Atoi(portText)
	mailer := hmail.New(hmail.Config{Host: host, Port: port, TLS: hmail.TLSNone, From: "noreply@hearth.test", FromName: "Hearth"})
	to := "admin-" + strconv.FormatInt(time.Now().UnixNano(), 36) + "@hearth.test"
	s := New(Deps{Pool: pool, Mailer: mailer, Origin: "https://hearth.example.org", Log: quiet, Now: func() time.Time { return until },
		Instance: func(context.Context) string { return "Hearth" },
		Checks:   Checks{StorageDir: "/data", Statfs: func(string) (uint64, uint64, error) { return 2 << 40, 1 << 40, nil }}})
	if err := s.Preview(ctx, to); err != nil {
		t.Fatal(err)
	}

	// Read it back as a mail client.
	c, err := imapclient.DialInsecure(imapAddr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Login(to, "pass").Wait(); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	for i := 0; i < 50 && raw == nil; i++ {
		if _, err := c.Select("INBOX", nil).Wait(); err != nil {
			t.Fatal(err)
		}
		msgs, err := c.Fetch(imap.SeqSetNum(1), &imap.FetchOptions{BodySection: []*imap.FetchItemBodySection{{}}}).Collect()
		if err == nil && len(msgs) == 1 && len(msgs[0].BodySection) == 1 {
			raw = msgs[0].BodySection[0].Bytes
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if raw == nil {
		t.Fatal("the summary never arrived in the mailbox")
	}
	m, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	subject, _ := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if subject != "Preview: Hearth Suite weekly summary: 2 things need your attention" {
		t.Fatalf("subject %q", subject)
	}
	if !strings.Contains(m.Header.Get("From"), "noreply@hearth.test") || m.Header.Get("Auto-Submitted") != "auto-generated" {
		t.Fatalf("headers %v", m.Header)
	}
	_, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]string{}
	mr := multipart.NewReader(m.Body, params["boundary"])
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		ct, cp, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		if ct == "multipart/related" {
			// The HTML comes first, with the mark beside it.
			if p, err = multipart.NewReader(p, cp["boundary"]).NextPart(); err != nil {
				t.Fatal(err)
			}
			ct, _, _ = mime.ParseMediaType(p.Header.Get("Content-Type"))
		}
		body, _ := io.ReadAll(p) // NextPart decodes quoted-printable
		parts[ct] = string(body)
	}
	text, html := parts["text/plain"], parts["text/html"]
	for _, w := range []string{"ada's storage is 95% full", "1 run of job pim.imip failed", "Sign-ins: 14 by 2 people", "Failed sign-ins: 3",
		"Storage used: 11.6 GB", "+1.6 GB", "Version: 0123456789ab, up 3 days", "https://hearth.example.org/admin/users"} {
		if !strings.Contains(text, w) {
			t.Errorf("text part lacks %q", w)
		}
		// In HTML a figure's label and value are cells of their own.
		for _, piece := range strings.SplitN(w, ": ", 2) {
			if !strings.Contains(html, htmlEscape(piece)) {
				t.Errorf("HTML part lacks %q", piece)
			}
		}
	}
	if dir := os.Getenv("DIGEST_MAIL_OUT"); dir != "" {
		_ = os.WriteFile(filepath.Join(dir, "summary.eml"), raw, 0o644)
		_ = os.WriteFile(filepath.Join(dir, "summary.html"), []byte(html), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "summary.txt"), []byte(text), 0o644)
	}
}

// htmlEscape escapes as html/template writes text ("'" and "+" too).
func htmlEscape(s string) string {
	return strings.NewReplacer("'", "&#39;", "+", "&#43;", "&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}
