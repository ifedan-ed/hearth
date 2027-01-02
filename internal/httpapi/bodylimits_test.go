package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/config"
	"hearth/internal/httpapi"
	"hearth/internal/jmap"
)

// largestText is the most characters one text in a request body may have
// by its schema, and which it is.
func largestText(reg huma.Registry, s *huma.Schema, at string, seen map[string]bool) (int, string) {
	if s == nil {
		return 0, ""
	}
	if s.Ref != "" {
		if seen[s.Ref] {
			return 0, ""
		}
		seen[s.Ref] = true
		return largestText(reg, reg.SchemaFromRef(s.Ref), at, seen)
	}
	most, name := 0, at
	if s.MaxLength != nil {
		most = *s.MaxLength
	}
	if n, k := largestText(reg, s.Items, at, seen); n > most {
		most, name = n, k
	}
	for p, sub := range s.Properties {
		if n, k := largestText(reg, sub, at+"."+p, seen); n > most {
			most, name = n, k
		}
	}
	return most, name
}

// TestBodyLimitsFitTheirFields: a request that its own fields allow is not
// refused for its size. Huma takes 1 MB unless an operation says
// otherwise, so a field that allows more needs the operation's
// MaxBodyBytes, or a large paste, folder or drawing answers 413. A body
// that may be that large also has longer than Huma's five seconds to
// arrive.
func TestBodyLimitsFitTheirFields(t *testing.T) {
	doc := httpapi.Document()
	ops := operations(doc)
	byID := map[string]*huma.Operation{}
	for k, op := range ops {
		byID[op.OperationID] = op
		// 0: the handler reads the body itself.
		if op.RequestBody == nil || op.MaxBodyBytes == 0 {
			continue
		}
		if op.MaxBodyBytes > 1<<20 && op.BodyReadTimeout < time.Minute {
			t.Errorf("%s takes %d bytes in %s", k, op.MaxBodyBytes, op.BodyReadTimeout)
		}
		for _, m := range op.RequestBody.Content {
			if n, field := largestText(doc.Components.Schemas, m.Schema, "", map[string]bool{}); int64(n) > max(op.MaxBodyBytes, 1<<20) {
				t.Errorf("%s: %s may have %d characters, the whole body %d bytes", k, field, n, op.MaxBodyBytes)
			}
		}
	}
	// Large by how many things they carry, or by texts whose length the
	// service judges.
	for id, least := range map[string]int64{
		"talk-send": 5000 * 1700, "talk-schedule": 5000 * 1700, "talk-schedule-edit": 5000 * 1700,
		"talk-add-members": 30 << 20, "talk-answer-keys": 30 << 20,
		"typst-live-push": 5 << 20, "typst-live-rejoin": 17 << 20,
		"pdf-edit": 20 << 20, "table-rows-add": 10 << 20, "table-rows-change": 10 << 20,
		"notes-page-create": 20 << 20, "archive-extract": 4 << 20,
	} {
		if op := byID[id]; op == nil || op.MaxBodyBytes < least {
			t.Errorf("%s: the body limit is under %d bytes", id, least)
		}
	}
}

// zeros is a body without end.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// TestMailTransfers: an upload to a mailbox is refused past its limit
// though it does not say how long it is, and a download the mail server
// breaks off is a broken one in the browser too, not a shorter file.
func TestMailTransfers(t *testing.T) {
	f := newPushJMAP(t)
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20}
	})
	e.user("pat", false, "user")
	c := e.client()
	must(t, c.signin("pat", pw), 200)
	acct := num(t, must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": f.srv.URL, "username": "pat@example.org", "secret": "secret", "auth": "password"}), 201).body, "account.id")
	base := "/api/v1/mail/accounts/" + itoa(acct)
	up := func(n int64) (int, map[string]any) {
		// A reader net/http cannot measure: sent in chunks, no length.
		res, b := c.raw("POST", base+"/upload/A", io.LimitReader(zeros{}, n), map[string]string{"Content-Type": "application/zip"})
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		return res.StatusCode, body
	}
	if status, body := up(3 << 20); status != 200 || body["size"] != float64(3<<20) {
		t.Fatalf("an upload: %d %v", status, body)
	}
	if status, body := up(jmap.MaxUpload + 1); status != 413 || body["code"] != "too_large" {
		t.Fatalf("an upload over the limit: %d %v", status, body)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "hearth-mail-upload-*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
	c.broken(base + "/download/A/cut")
}

// TestClientIPReadsEveryLine: a proxy that adds a line of its own under
// the client's X-Forwarded-For is believed, not the client.
func TestClientIPReadsEveryLine(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	r.Header.Add("X-Forwarded-For", "203.0.113.9")
	r.Header.Add("X-Forwarded-For", "198.51.100.7")
	if ip := httpapi.ClientIP(r, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}); ip.String() != "198.51.100.7" {
		t.Fatalf("the client's address: %s", ip)
	}
}
