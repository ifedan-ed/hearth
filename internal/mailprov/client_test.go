package mailprov_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/mailprov"
	"hearth/internal/testenv"
)

// testClient is the management API of the throwaway mail server
// (scripts/mail-server.sh); the test skips without one.
func testClient(t *testing.T) *mailprov.Client {
	t.Helper()
	mailEnv := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN")
	url, tok := mailEnv[0], mailEnv[1]
	return mailprov.NewClient(url, tok, nil)
}

// TestClient: the management API calls Hearth makes, against the real
// server: the domain, an account made with its externalId and quota, a
// taken name refused, found again by externalId, its password replaced,
// deleted.
func TestClient(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	dom, err := c.DomainID(ctx, "example.org")
	if err != nil || dom == "" {
		t.Fatalf("domain: %q %v", dom, err)
	}
	if none, err := c.DomainID(ctx, "nowhere.example"); err != nil || none != "" {
		t.Fatalf("unknown domain: %q %v", none, err)
	}
	id, err := c.Create(ctx, mailprov.Account{Name: "prov.test", DomainID: dom, Password: "Aa1!" + "a-long-password", QuotaBytes: 50 << 20,
		ExternalID: mailprov.MarkOf("clienttest", 999001), Description: "Prov Test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Destroy(context.Background(), id) })
	_, err = c.Create(ctx, mailprov.Account{Name: "prov.test", DomainID: dom, Password: "Aa1!another-password", ExternalID: mailprov.MarkOf("clienttest", 999002)})
	var se *mailprov.SetError
	if !errors.As(err, &se) {
		t.Fatalf("a taken name: %v", err)
	}
	t.Logf("a taken name is refused as %s", se.Type)
	if got, err := c.ByExternalID(ctx, mailprov.MarkOf("clienttest", 999001)); err != nil || got != id {
		t.Fatalf("by externalId: %q %v", got, err)
	}
	if name, err := c.Name(ctx, id); err != nil || name != "prov.test" {
		t.Fatalf("name: %q %v", name, err)
	}
	if err := c.SetPassword(ctx, id, "Aa1!a-new-long-password"); err != nil {
		t.Fatal(err)
	}
	if err := c.Destroy(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got, err := c.ByExternalID(ctx, mailprov.MarkOf("clienttest", 999001)); err != nil || got != "" {
		t.Fatalf("after destroy: %q %v", got, err)
	}
}

// TestAppPasswords: a device's own password on an account, made by the
// management key, signs in to IMAP while the account's password stays;
// revoked, it no longer does, and revoking it again is fine.
// Hearth Mail makes none any more: Hearth's own are its mailboxes' only
// passwords (the channel), so this is for the other JMAP servers.
func TestAppPasswords(t *testing.T) {
	if image := os.Getenv("MAIL_TEST_HEARTH_MAIL"); image != "" {
		t.Skipf("%s makes no app passwords of its own", image)
	}
	c := testClient(t)
	ctx := context.Background()
	dom, err := c.DomainID(ctx, "example.org")
	if err != nil || dom == "" {
		t.Fatalf("domain: %q %v", dom, err)
	}
	id, err := c.Create(ctx, mailprov.Account{Name: "prov.apppw", DomainID: dom, Password: "Aa1!a-long-password-here",
		ExternalID: mailprov.MarkOf("clienttest", 999011), Description: "App Password Test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Destroy(context.Background(), id) })
	ap, err := c.CreateAppPassword(ctx, id, "Dan's iPhone")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("app password %s, secret of %d characters", ap.ID, len(ap.Secret))
	if !imapLogin(t, "prov.apppw@example.org", "Aa1!a-long-password-here") {
		t.Fatal("the account's password does not sign in")
	}
	if !imapLogin(t, "prov.apppw@example.org", ap.Secret) {
		t.Fatal("the app password does not sign in")
	}
	if err := c.RevokeAppPassword(ctx, id, ap.ID); err != nil {
		t.Fatal(err)
	}
	if imapLogin(t, "prov.apppw@example.org", ap.Secret) {
		t.Fatal("a revoked app password still signs in")
	}
	if err := c.RevokeAppPassword(ctx, id, ap.ID); err != nil {
		t.Fatalf("revoking again: %v", err)
	}
}

func TestLocalPart(t *testing.T) {
	for _, c := range []struct{ pattern, name, user, want string }{
		{"first.last", "Ada Lovelace", "ada", "ada.lovelace"},
		{"first.last", "Ọlá Adébáyọ̀", "ola", "ola.adebayo"},
		{"firstlast", "Ada King Lovelace", "ada", "adalovelace"},
		{"flast", "Ada Lovelace", "ada", "alovelace"},
		{"flast", "Ada", "ada", "ada"},
		{"first", "Ada Lovelace", "ada", "ada"},
		{"username", "Ada Lovelace", "a.love", "a.love"},
		{"first.last", "", "a.love", "a.love"},
		{"first.last", "علي", "ali2", "ali2"},
		{"first.last", "", "", "member"},
	} {
		if got := mailprov.LocalPart(c.pattern, c.name, c.user); got != c.want {
			t.Errorf("%s %q %q: %q, want %q", c.pattern, c.name, c.user, got, c.want)
		}
	}
}

// TestHolds: a legal hold of the mail server's own on an account, placed,
// found again by its reference, released (no longer found), and the
// account destroyed after.
func TestHolds(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	dom, err := c.DomainID(ctx, "example.org")
	if err != nil || dom == "" {
		t.Fatalf("domain: %q %v", dom, err)
	}
	id, err := c.Create(ctx, mailprov.Account{Name: "hold.test", DomainID: dom, Password: "Aa1!a-long-hold-password", QuotaBytes: 50 << 20,
		ExternalID: mailprov.MarkOf("clienttest", 999101), Description: "Hold Test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Destroy(context.Background(), id) })
	if key, err := c.KeyAccount(ctx); err != nil || key == "" {
		t.Fatalf("the key's own account: %q %v", key, err)
	}
	ref := "hearth:hold:999101"
	h, err := c.Hold(ctx, []string{id}, "Hearth legal hold", ref, "Case 1")
	if err != nil {
		t.Fatal(err)
	}
	if got, covers, err := c.HoldByReference(ctx, ref); err != nil || got != h || len(covers) != 1 || covers[0] != id {
		t.Fatalf("by reference: %q %v", got, err)
	}
	if err := c.Release(ctx, h, "Released in Hearth"); err != nil {
		t.Fatal(err)
	}
	if got, _, err := c.HoldByReference(ctx, ref); err != nil || got != "" {
		t.Fatalf("after the release: %q %v", got, err)
	}
	if err := c.Destroy(ctx, id); err != nil {
		t.Fatalf("destroyed after the release: %v", err)
	}
}

// imapLogin says whether the throwaway server's IMAP takes the user and
// password (LOGIN over its plain test port).
func imapLogin(t *testing.T, user, password string) bool {
	t.Helper()
	addr := testenv.Mail(t, "MAIL_TEST_IMAP")[0]
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	r := bufio.NewReader(conn)
	if _, err := r.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	// The server takes no LOGIN in the clear: STARTTLS first, as a phone
	// does (the test server's certificate is its own).
	fmt.Fprintf(conn, "a0 STARTTLS\r\n")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "a0 ") {
			if !strings.HasPrefix(line, "a0 OK") {
				t.Fatalf("STARTTLS: %s", line)
			}
			break
		}
	}
	tc := tls.Client(conn, &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // the throwaway server's own certificate
	conn = tc
	r = bufio.NewReader(tc)
	quote := func(s string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"` }
	fmt.Fprintf(conn, "a1 LOGIN %s %s\r\n", quote(user), quote(password))
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "a1 ") {
			t.Logf("IMAP LOGIN %s: %s", user, strings.TrimSpace(line))
			return strings.HasPrefix(line, "a1 OK")
		}
	}
}
