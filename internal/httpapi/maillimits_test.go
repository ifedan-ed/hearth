package httpapi_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/mailprov"
	"hearth/internal/testenv"
)

// TestMailAdminLimits: Administration, Mailboxes, Limits against a real
// Hearth Mail (the throwaway server): each limit read from the server,
// saved, and read again both through Hearth and straight from the
// server's settings objects; values out of range refused with plain
// words before anything is written; the change audited. The server's
// own values (rules included) are put back afterwards, also when the
// test fails: other tests share the server.
func TestMailAdminLimits(t *testing.T) {
	mailEnv := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN")
	url, tok := mailEnv[0], mailEnv[1]
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}, ProvisionURL: url, ProvisionToken: tok}
	})
	ctx := context.Background()
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	remote := mailprov.NewClient(url, tok, nil)

	// The server's own values, kept whole to be put back.
	type field struct{ object, property string }
	fields := []field{{"x:MtaStageRcpt", "maxRecipients"}, {"x:Email", "maxAttachmentSize"}, {"x:MtaStageData", "maxMessages"}}
	raw := func(f field) json.RawMessage {
		var r struct{ List []map[string]json.RawMessage }
		if err := remote.Call(ctx, f.object+"/get", map[string]any{"ids": []string{"singleton"}, "properties": []string{f.property}}, &r); err != nil || len(r.List) != 1 {
			t.Fatalf("%s: %v %v", f.object, r, err)
		}
		return r.List[0][f.property]
	}
	saved := map[field]json.RawMessage{}
	for _, f := range fields {
		saved[f] = raw(f)
	}
	t.Cleanup(func() {
		for f, v := range saved {
			if err := remote.Call(ctx, f.object+"/set", map[string]any{"update": map[string]any{"singleton": map[string]any{f.property: v}}}, nil); err != nil {
				t.Errorf("putting %s back: %v", f.object, err)
			}
		}
	})

	// Read: the three this server has, as plain numbers; the link
	// threshold (10 MiB) in the same decimal MB, rounded up.
	got := must(t, admin.do("GET", "/api/v1/admin/mail/limits", nil), 200)
	t.Logf("the server's limits: %s", got.raw)
	num := func(r resp, k string) float64 {
		v, ok := r.body[k].(float64)
		if !ok {
			t.Fatalf("%s unavailable: %s", k, r.raw)
		}
		return v
	}
	rcpt, attach, msgs := num(got, "recipientsPerMessage"), num(got, "attachmentMb"), num(got, "messagesPerConnection")
	if got.body["linkThresholdMb"] != 10.5 {
		t.Fatalf("link threshold: %s", got.raw)
	}
	// The daily limit: the server answers it, or (a Hearth Mail without
	// it) it is unavailable and saving one is refused in plain words.
	daily, hasDaily := got.body["dailyRecipients"].(float64)
	if hasDaily {
		dailyField := field{"x:Email", "maxDailyRecipients"}
		saved[dailyField] = raw(dailyField)
		if string(saved[dailyField]) != jsonNum(daily) {
			t.Fatalf("daily on the server: %s, through Hearth %v", saved[dailyField], daily)
		}
	} else {
		if got.body["dailyRecipients"] != nil {
			t.Fatalf("daily: %s", got.raw)
		}
		if r := must(t, admin.do("PUT", "/api/v1/admin/mail/limits", map[string]any{"dailyRecipients": 400}), 409); r.code() != "mail_no_daily_limit" {
			t.Fatal(r.raw)
		}
		t.Logf("this Hearth Mail has no daily sending limit: shown as unavailable, saving one refused")
	}

	// Out of range: refused, naming the field, and nothing written.
	for _, c := range []struct {
		body map[string]any
		says string
	}{
		{map[string]any{"recipientsPerMessage": 0}, "Recipients per message: from 1 to 10000"},
		{map[string]any{"recipientsPerMessage": 10001}, "Recipients per message: from 1 to 10000"},
		{map[string]any{"messagesPerConnection": 0}, "Messages per SMTP connection: from 1 to 10000"},
		{map[string]any{"dailyRecipients": 0}, "Recipients a day: from 1 to 1000000"},
		{map[string]any{"dailyRecipients": 1000001}, "Recipients a day: from 1 to 1000000"},
		{map[string]any{"attachmentMb": 10}, "at least 10.5 MB, the size above which files are sent as links"},
		{map[string]any{"attachmentMb": 1001}, "at most 1000 MB"},
		// One bad value refuses the whole save: the good one is not written.
		{map[string]any{"recipientsPerMessage": rcpt + 1, "attachmentMb": 5}, "at least 10.5 MB"},
	} {
		r := must(t, admin.do("PUT", "/api/v1/admin/mail/limits", c.body), 422)
		if !strings.Contains(string(r.raw), c.says) {
			t.Errorf("%v: %s", c.body, r.raw)
		}
	}
	if again := must(t, admin.do("GET", "/api/v1/admin/mail/limits", nil), 200); num(again, "recipientsPerMessage") != rcpt || num(again, "attachmentMb") != attach {
		t.Fatalf("a refused save wrote: %s", again.raw)
	}

	// Save new values (higher than the server's, so tests sharing the
	// server meanwhile are not refused) and read them back.
	want := map[string]any{"recipientsPerMessage": rcpt + 7, "attachmentMb": attach + 5, "messagesPerConnection": msgs + 3}
	if hasDaily {
		want["dailyRecipients"] = daily + 11
	}
	must(t, admin.do("PUT", "/api/v1/admin/mail/limits", want), 204)
	back := must(t, admin.do("GET", "/api/v1/admin/mail/limits", nil), 200)
	for k, v := range want {
		if back.body[k] != v {
			t.Errorf("%s: %v, want %v (%s)", k, back.body[k], v, back.raw)
		}
	}
	// On the server: the rules gone, the number the expression's value,
	// the attachment in bytes.
	var expr struct {
		Match map[string]any `json:"match"`
		Else  string         `json:"else"`
	}
	if err := json.Unmarshal(raw(fields[0]), &expr); err != nil || len(expr.Match) != 0 || expr.Else != jsonNum(rcpt+7) {
		t.Errorf("maxRecipients on the server: %+v %v", expr, err)
	}
	if b := string(raw(fields[1])); b != jsonNum((attach+5)*1_000_000) {
		t.Errorf("maxAttachmentSize on the server: %s", b)
	}
	if err := json.Unmarshal(raw(fields[2]), &expr); err != nil || expr.Else != jsonNum(msgs+3) {
		t.Errorf("maxMessages on the server: %+v %v", expr, err)
	}
	if hasDaily {
		if b := string(raw(field{"x:Email", "maxDailyRecipients"})); b != jsonNum(daily+11) {
			t.Errorf("maxDailyRecipients on the server: %s", b)
		}
	}

	// Audited, with the values written.
	var details []byte
	if err := e.app.Pool.QueryRow(ctx, `SELECT details FROM audit_log WHERE action = $1 AND details->>'op' = 'limits.set' ORDER BY id DESC LIMIT 1`,
		audit.MailAdminChanged).Scan(&details); err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	_ = json.Unmarshal(details, &d)
	if hasDaily && d["dailyRecipients"] != daily+11 {
		t.Fatalf("audited daily: %s", details)
	}
	if d["recipientsPerMessage"] != rcpt+7 || d["attachmentBytes"] != (attach+5)*1_000_000 || d["messagesPerConnection"] != msgs+3 {
		t.Fatalf("audited: %s", details)
	}
}

// jsonNum is a whole number as JSON and the server's expressions write it.
func jsonNum(v float64) string {
	b, _ := json.Marshal(int64(v))
	return string(b)
}

// TestMailAdminLimitsAccess: the limits are an admin's alone, Save needs
// a fresh confirmation, and without Hearth Mail connected both say so.
// No mail server is needed: every refusal comes before one is asked.
func TestMailAdminLimitsAccess(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Sessions.Confirm = time.Second })
	e.user("boss", true, "")
	e.user("pat", false, "")
	admin, pat := e.client(), e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, pat.signin("pat", pw), 200)
	body := map[string]any{"recipientsPerMessage": 50}
	must(t, pat.do("GET", "/api/v1/admin/mail/limits", nil), 403)
	must(t, pat.do("PUT", "/api/v1/admin/mail/limits", body), 403)
	if r := must(t, admin.do("GET", "/api/v1/admin/mail/limits", nil), 409); r.code() != "mail_not_connected" {
		t.Fatal(r.raw)
	}
	if r := must(t, admin.do("PUT", "/api/v1/admin/mail/limits", body), 409); r.code() != "mail_not_connected" {
		t.Fatal(r.raw)
	}
	time.Sleep(1100 * time.Millisecond)
	if r := must(t, admin.do("PUT", "/api/v1/admin/mail/limits", body), 403); r.code() != "confirm_required" {
		t.Fatalf("with an old confirmation: %s", r.raw)
	}
}
