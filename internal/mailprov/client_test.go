package mailprov_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"hearth/internal/mailprov"
)

// testClient is the management API of the throwaway mail server
// (scripts/mail-server.sh); the test skips without one.
func testClient(t *testing.T) *mailprov.Client {
	t.Helper()
	url, tok := os.Getenv("MAIL_TEST_JMAP_URL"), os.Getenv("MAIL_TEST_ADMIN_TOKEN")
	if url == "" || tok == "" {
		t.Skip("needs the throwaway mail server (scripts/mail-server.sh) with its API key")
	}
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
		ExternalID: "hearth:999001", Description: "Prov Test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Destroy(context.Background(), id) })
	_, err = c.Create(ctx, mailprov.Account{Name: "prov.test", DomainID: dom, Password: "Aa1!another-password", ExternalID: "hearth:999002"})
	var se *mailprov.SetError
	if !errors.As(err, &se) {
		t.Fatalf("a taken name: %v", err)
	}
	t.Logf("a taken name is refused as %s", se.Type)
	if got, err := c.ByExternalID(ctx, "hearth:999001"); err != nil || got != id {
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
	if got, err := c.ByExternalID(ctx, "hearth:999001"); err != nil || got != "" {
		t.Fatalf("after destroy: %q %v", got, err)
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
		ExternalID: "hearth:999101", Description: "Hold Test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Destroy(context.Background(), id) })
	ref := "hearth:hold:999101"
	h, err := c.Hold(ctx, id, "Hearth legal hold", ref, "Case 1")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c.HoldByReference(ctx, ref); err != nil || got != h {
		t.Fatalf("by reference: %q %v", got, err)
	}
	if err := c.Release(ctx, h, "Released in Hearth"); err != nil {
		t.Fatal(err)
	}
	if got, err := c.HoldByReference(ctx, ref); err != nil || got != "" {
		t.Fatalf("after the release: %q %v", got, err)
	}
	if err := c.Destroy(ctx, id); err != nil {
		t.Fatalf("destroyed after the release: %v", err)
	}
}
