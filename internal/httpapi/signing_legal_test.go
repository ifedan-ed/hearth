package httpapi_test

// Signing to the legal requirements (docs/signing-legal.md): the email
// code check (sent, wrong, expired, throttled, bound to the browser that
// passed it), the agreement to sign electronically and the request for
// paper, the hash-chained trail and its tamper detection (and the same
// rule in SQL), the sealed signing record with the trail attached, the
// archive timestamp and its renewal, copies to every party, retention
// and legal holds, the admins' settings, and who may reach what.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fieldrules"
	"hearth/internal/files"
	"hearth/internal/pdfengine"
	"hearth/internal/pdfengine/pdftest"
)

var codeRe = regexp.MustCompile(`(?m)^(\d{6})$`)

// codeFrom waits for the newest code mailed to addr.
func (m *mailbox) codeFrom(t *testing.T, addr string, after int) string {
	t.Helper()
	for i := 0; i < 200; i++ {
		m.mu.Lock()
		for j := len(m.msgs) - 1; j >= after; j-- {
			if m.msgs[j].To == addr {
				if c := codeRe.FindStringSubmatch(m.msgs[j].Text); c != nil {
					m.mu.Unlock()
					return c[1]
				}
			}
		}
		m.mu.Unlock()
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no code mailed to %s", addr)
	return ""
}

func (m *mailbox) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.msgs)
}

// oneSigner sends doc to one outside signer with the given check and
// returns the request id and the link's token.
func oneSigner(t *testing.T, oc *client, doc files.Node, name, email, verify string) (int64, string) {
	t.Helper()
	r := must(t, oc.do("POST", "/api/v1/signing/requests", map[string]any{"fileId": doc.ID, "ordered": true, "message": "Sign please",
		"signers": []any{map[string]any{"name": name, "email": email, "verify": verify}},
		"fields":  []any{map[string]any{"signer": 0, "kind": "signature", "box": map[string]any{"page": 1, "x": 60, "y": 600, "w": 180, "h": 50}}}}), 200)
	l := r.body["signers"].([]any)[0].(map[string]any)["link"].(string)
	return int64(r.body["id"].(float64)), l[strings.LastIndex(l, "/")+1:]
}

func kindsOf(r resp) []string {
	var out []string
	for _, ev := range r.body["events"].([]any) {
		out = append(out, ev.(map[string]any)["kind"].(string))
	}
	return out
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestSigningEmailCodeConsentRecord(t *testing.T) {
	e, pki, mb := signingEnv(t)
	owner := e.user("olga", false, "user")
	ownerEmail := "olga@example.org"
	if _, err := e.app.Pool.Exec(context.Background(), "UPDATE users SET email = $1 WHERE id = $2", ownerEmail, owner.ID); err != nil {
		t.Fatal(err)
	}
	e.user("eve", false, "user")
	oc, dan, other, ec := e.client(), e.client(), e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	must(t, ec.signin("eve", pw), 200)
	fu := files.User{ID: owner.ID, Username: "olga"}
	doc := e.textPDF(fu, "/NDA.pdf", "Non-disclosure agreement\n\nSigned: ______")
	id, tk := oneSigner(t, oc, doc, "Dan Outside", "dan@example.org", "email_code")
	base := "/api/v1/sign/" + tk

	// Before the check: no message, no fields, no document.
	v := must(t, dan.do("GET", base, nil), 200)
	if v.body["step"] != "verify" || v.body["message"] != nil || len(v.body["fields"].([]any)) != 0 ||
		v.body["verify"].(map[string]any)["destination"] != "d***@example.org" || strings.Contains(string(v.raw), "dan@example.org") {
		t.Fatalf("before the check: %s", v.raw)
	}
	must(t, dan.do("GET", base+"/document", nil), 403)
	must(t, dan.do("POST", base+"/consent", nil), 403)
	must(t, dan.do("POST", base+"/decline", map[string]any{"reason": "x"}), 403)

	// The code: mailed, not again at once, a wrong one refused.
	n0 := mb.count()
	must(t, dan.do("POST", base+"/code", nil), 204)
	code := mb.codeFrom(t, "dan@example.org", n0)
	must(t, dan.do("POST", base+"/code", nil), 429)
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	must(t, dan.do("POST", base+"/verify", map[string]any{"code": wrong}), 422)
	ok := must(t, dan.do("POST", base+"/verify", map[string]any{"code": code}), 200)
	if ok.body["step"] != "consent" || !strings.Contains(ok.body["disclosure"].(string), "paper") || ok.body["message"] != "Sign please" {
		t.Fatalf("after the check: %s", ok.raw)
	}
	// The code works once; the check holds for this browser only.
	must(t, other.do("POST", base+"/verify", map[string]any{"code": code}), 422)
	if v := must(t, other.do("GET", base, nil), 200); v.body["step"] != "verify" {
		t.Fatalf("a forwarded link opened without the code: %s", v.raw)
	}
	must(t, other.do("GET", base+"/document", nil), 403)

	// Paper: recorded, the sender told by mail; the request stays open.
	must(t, dan.do("POST", base+"/paper", map[string]any{"note": "I prefer ink"}), 200)
	if m := mb.to(t, ownerEmail, "on paper"); !strings.Contains(m.Text, "Dan Outside") {
		t.Errorf("paper mail: %s", m.Text)
	}
	// Agree, then sign (drawn); one signer, so it completes.
	must(t, dan.do("POST", base+"/sign", map[string]any{"source": "drawn", "signature": signaturePNG()}), 422)
	must(t, dan.do("POST", base+"/consent", nil), 200)
	must(t, dan.do("GET", base+"/document", nil), 200)
	done := must(t, dan.do("POST", base+"/sign", map[string]any{"source": "drawn", "signature": signaturePNG()}), 200)
	if done.body["step"] != "done" || done.body["record"] != true {
		t.Fatalf("after signing: %s", done.raw)
	}

	full := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	kinds := kindsOf(full)
	for _, k := range []string{"code_sent", "verify_failed", "verified", "paper_requested", "consented", "document_viewed", "signed", "completed", "sealed", "copy_saved"} {
		if !has(kinds, k) {
			t.Errorf("trail lacks %s: %v", k, kinds)
		}
	}
	signer := full.body["signers"].([]any)[0].(map[string]any)
	if signer["verify"] != "email_code" || signer["verified"] != "Email code to d***@example.org" || signer["consentedAt"] == nil || signer["paperRequestedAt"] == nil {
		t.Errorf("signer record: %v", signer)
	}
	for _, ev := range full.body["events"].([]any) {
		m := ev.(map[string]any)
		if m["kind"] == "signed" && (!strings.Contains(m["detail"].(string), "Pressed Sign: signature drawn") || m["ip"] == "" || m["userAgent"] == "") {
			t.Errorf("the signed event does not record the act: %v", m)
		}
	}
	if tr := full.body["trail"].(map[string]any); tr["intact"] != true || tr["head"] == "" {
		t.Fatalf("trail: %v", tr)
	}

	// Copies: mailed to the signer and the sender with both files attached
	// (and Hearth's mark)
	// (recorded once delivered), and saved in the sender's folder.
	for _, to := range []string{"dan@example.org", ownerEmail} {
		m := mb.to(t, to, "Completed: ")
		if len(m.Attachments) != 3 || m.Attachments[2].ContentID == "" || !bytes.HasPrefix(m.Attachments[0].Data, []byte("%PDF-")) || !strings.HasSuffix(m.Attachments[1].Name, "(signing certificate).pdf") {
			t.Errorf("copy to %s: %d attachments", to, len(m.Attachments))
		}
	}
	waitUntil(t, func() bool {
		r := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
		n := 0
		for _, k := range kindsOf(r) {
			if k == "copy_sent" {
				n++
			}
		}
		return n == 2
	}, "two copy_sent events")

	// The signed document: B-LTA (the instance archives by default),
	// valid in pyHanko under its PAdES profile.
	roots := [][]byte{hearthRoot(t, oc), pki.CAPEM()}
	final := e.readFile(fu, "/NDA (signed).pdf")
	if out, ok := pdftest.PyHankoTrusting(t, roots, final, true); !ok {
		t.Fatalf("pyHanko on the signed document:\n%s", out)
	}
	signedNode, _ := e.app.Files.Stat(context.Background(), fu, "/NDA (signed).pdf")
	vr := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", signedNode.ID), nil), 200)
	levels := []string{}
	for _, sg := range vr.body["signatures"].([]any) {
		levels = append(levels, sg.(map[string]any)["level"].(string))
	}
	if strings.Join(levels, ",") != "B-LTA,document timestamp" {
		t.Errorf("levels %v", levels)
	}
	// The document's analysis (the workspace's bar, Fill & Sign) lists
	// the one person's signature: the archive timestamp is no signature
	// field (it was listed as a second signed one).
	needs := must(t, oc.do("GET", fmt.Sprintf("/api/v1/pdf/%d/needs", signedNode.ID), nil), 200)
	signed := []string{}
	for _, sg := range needs.body["signatures"].([]any) {
		if m := sg.(map[string]any); m["signed"] == true {
			signed = append(signed, fmt.Sprint(m["field"]))
		}
	}
	if len(signed) != 1 {
		t.Errorf("signed fields in the analysis %v: %s", signed, needs.raw)
	}

	// The record: sealed, valid in pyHanko, its attached trail checked by
	// Verify and matching the document.
	rec := must(t, dan.do("GET", base+"/record", nil), 200)
	if out, ok := pdftest.PyHankoTrusting(t, roots, rec.raw, true); !ok {
		t.Fatalf("pyHanko on the record:\n%s", out)
	}
	recNode, _ := e.app.Files.Stat(context.Background(), fu, "/NDA (signing certificate).pdf")
	vr = must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", recNode.ID), nil), 200)
	tc, _ := vr.body["trail"].(map[string]any)
	if tc == nil || tc["intact"] != true || tc["request"] != float64(id) || tc["signedSha256"] != sha256hex(final) {
		t.Fatalf("the record's trail: %s", vr.raw)
	}
	// Retaken by the owner and the link, the same record.
	ownRec := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d/record", id), nil), 200)
	if !bytes.Equal(ownRec.raw, rec.raw) {
		t.Error("the owner's record differs from the signer's")
	}
	st := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d/statement", id), nil), 200)
	if txt := pdftest.Text(t, st.raw); !strings.Contains(txt, "section 84(4)") || !strings.Contains(txt, "intact") {
		t.Errorf("statement: %s", txt)
	}

	// Others reach none of it.
	for _, p := range []string{"", "/record", "/statement"} {
		must(t, ec.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d%s", id, p), nil), 404)
	}
	must(t, ec.do("PUT", fmt.Sprintf("/api/v1/signing/requests/%d/hold", id), map[string]any{"hold": true}), 404)
	must(t, other.do("GET", base+"/record", nil), 403)

	// The SQL rule gives every stored hash; a changed event breaks the
	// chain from there on, and the owner's screen says so.
	q := store.New(e.app.Pool)
	rows, err := q.ListSignEvents(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		h, err := q.SignEventHashSQL(context.Background(), store.SignEventHashSQLParams{Prev: r.PrevHash, Request: r.RequestID, Seq: r.Seq, At: r.At,
			Kind: r.Kind, Actor: r.Actor, Signer: r.SignerID, Ip: r.Ip, UserAgent: r.UserAgent, Sha256Before: r.Sha256Before, Sha256After: r.Sha256After, Detail: r.Detail})
		if err != nil || h != r.Hash {
			t.Fatalf("event %d: SQL hash %s, stored %s (%v)", r.Seq, h, r.Hash, err)
		}
	}
	if _, err := e.app.Pool.Exec(context.Background(), "UPDATE sign_events SET ip = '198.51.100.7' WHERE request_id = $1 AND kind = 'signed'", id); err != nil {
		t.Fatal(err)
	}
	broken := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	if tr := broken.body["trail"].(map[string]any); tr["intact"] != false || !strings.Contains(tr["broken"].(string), "changed after it was recorded") {
		t.Fatalf("tampering not seen: %v", tr)
	}
}

func sha256hex(b []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// waitUntil polls cond for up to ten seconds.
func waitUntil(t *testing.T, cond func() bool, what string) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestSigningCodeExpiryAndThrottle(t *testing.T) {
	e, _, mb := signingEnv(t)
	owner := e.user("olga", false, "user")
	oc, c := e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	doc := e.textPDF(files.User{ID: owner.ID, Username: "olga"}, "/A.pdf", "A")
	_, tk := oneSigner(t, oc, doc, "Pat", "pat@example.org", "email_code")
	base := "/api/v1/sign/" + tk

	// Without a code sent, nothing passes.
	must(t, c.do("POST", base+"/verify", map[string]any{"code": "123456"}), 422)
	n0 := mb.count()
	must(t, c.do("POST", base+"/code", nil), 204)
	code := mb.codeFrom(t, "pat@example.org", n0)
	// Eleven minutes on, the code has expired.
	e.app.Signing.SetClock(func() time.Time { return time.Now().Add(11 * time.Minute) })
	if r := c.do("POST", base+"/verify", map[string]any{"code": code}); r.status != 422 || r.body["code"] != "code_expired" {
		t.Fatalf("an expired code: %d %s", r.status, r.raw)
	}
	e.app.Signing.SetClock(time.Now)
	// Wrong codes are counted (Hearth's one count of wrong tries: two
	// free, then a wait): then even the right one waits.
	time.Sleep(10 * time.Millisecond)
	e.app.Signing.SetClock(func() time.Time { return time.Now().Add(time.Minute) })
	n1 := mb.count()
	must(t, c.do("POST", base+"/code", nil), 204)
	code = mb.codeFrom(t, "pat@example.org", n1)
	wrong := "999999"
	if code == wrong {
		wrong = "888888"
	}
	limited := false
	for i := 0; i < 12; i++ {
		r := c.do("POST", base+"/verify", map[string]any{"code": wrong})
		if r.status == 429 {
			limited = true
			break
		}
		if r.status != 422 {
			t.Fatalf("wrong code %d: %d %s", i, r.status, r.raw)
		}
	}
	if !limited {
		t.Fatal("wrong codes were never held back")
	}
	must(t, c.do("POST", base+"/verify", map[string]any{"code": code}), 429)
}

func TestSigningArchiveRenewalRetentionHold(t *testing.T) {
	e, pki, _ := signingEnv(t)
	owner := e.user("olga", false, "user")
	e.user("root", true, "user")
	oc, ac, dc, uc := e.client(), e.client(), e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	must(t, ac.signin("root", pw), 200)
	fu := files.User{ID: owner.ID, Username: "olga"}
	doc := e.textPDF(fu, "/Lease.pdf", "Lease")
	id, tk := oneSigner(t, oc, doc, "Lee", "lee@example.org", "link")
	base := "/api/v1/sign/" + tk
	must(t, dc.do("POST", base+"/consent", nil), 200)
	must(t, dc.do("POST", base+"/sign", map[string]any{"source": "image", "signature": signaturePNG()}), 200)
	r := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	if r.body["archive"] != true || r.body["archiveDue"] == nil {
		t.Fatalf("not archived: %s", r.raw)
	}
	due, _ := time.Parse(time.RFC3339Nano, r.body["archiveDue"].(string))
	// The test authority's key is RSA-2048 and its certificate runs a
	// year: already inside the renewal margin, so it is looked at again in
	// 30 days rather than every day.
	if d := time.Until(due); d < 29*24*time.Hour || d > 31*24*time.Hour {
		t.Errorf("renewal due in %v", d)
	}
	before := e.readFile(fu, "/Lease (signed).pdf")

	// Past the due date, the daily job renews: a second document
	// timestamp, the sender's copy updated, still valid.
	e.app.Signing.SetClock(func() time.Time { return due.Add(24 * time.Hour) })
	if err := e.app.Signing.RenewArchives(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.app.Signing.SetClock(time.Now)
	after := e.readFile(fu, "/Lease (signed).pdf")
	if len(after) <= len(before) || !bytes.Equal(after[:len(before)], before) {
		t.Fatal("the renewed copy does not extend the old file")
	}
	if n := bytes.Count(after, []byte("/ETSI.RFC3161")); n != 2 {
		t.Errorf("%d document timestamps after renewal, want 2", n)
	}
	roots := [][]byte{hearthRoot(t, oc), pki.CAPEM()}
	if out, ok := pdftest.PyHankoTrusting(t, roots, after, true); !ok {
		t.Fatalf("pyHanko after renewal:\n%s", out)
	}
	r = must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	if !has(kindsOf(r), "archive_renewed") || r.body["trail"].(map[string]any)["intact"] != true {
		t.Errorf("after renewal: %v", kindsOf(r))
	}

	// Settings: admins only, changes need a recent password.
	must(t, uc.do("GET", "/api/v1/admin/signing", nil), 401)
	must(t, oc.do("GET", "/api/v1/admin/signing", nil), 403)
	set := must(t, ac.do("GET", "/api/v1/admin/signing", nil), 200)
	s := set.body["settings"].(map[string]any)
	if s["archive"] != "all" || s["keepCompletedDays"] != float64(3650) || set.body["timestamps"] != true {
		t.Fatalf("defaults: %s", set.raw)
	}
	s["keepCompletedDays"] = 1
	s["qtspUrl"] = "http://insecure.example"
	must(t, ac.do("PUT", "/api/v1/admin/signing", map[string]any{"settings": s}), 422)
	s["qtspUrl"] = ""
	must(t, ac.do("PUT", "/api/v1/admin/signing", map[string]any{"settings": s}), 200)

	// The mails' wording: placeholders from the list only, previewed with
	// sample values, kept as set; admins only.
	s["mailWording"] = map[string]any{"invite": map[string]any{"subject": "{secret} for you"}}
	must(t, ac.do("PUT", "/api/v1/admin/signing", map[string]any{"settings": s}), 422)
	s["mailWording"] = map[string]any{"invite": map[string]any{"subject": "Please sign {document} for {sender}", "heading": ""}}
	set = must(t, ac.do("PUT", "/api/v1/admin/signing", map[string]any{"settings": s}), 200)
	if w := set.body["settings"].(map[string]any)["mailWording"].(map[string]any)["invite"].(map[string]any); w["subject"] != "Please sign {document} for {sender}" {
		t.Fatalf("wording: %s", set.raw)
	}
	if mails := set.body["mails"].([]any); len(mails) != 9 {
		t.Fatalf("mails: %s", set.raw)
	}
	p := must(t, ac.do("POST", "/api/v1/admin/signing/mail-preview", map[string]any{"kind": "invite", "wording": map[string]any{"subject": "Please sign {document} for {sender}", "heading": ""}}), 200)
	if p.body["subject"] != "Please sign Service agreement for Alex Morgan" || !strings.Contains(p.body["html"].(string), "Review and sign") || !strings.Contains(p.body["text"].(string), "Sign by:") {
		t.Fatalf("preview: %s", p.raw)
	}
	must(t, oc.do("POST", "/api/v1/admin/signing/mail-preview", map[string]any{"kind": "invite", "wording": map[string]any{"subject": "", "heading": ""}}), 403)
	// The preview's page: the mail's HTML under a policy of its own.
	res, body := ac.raw("GET", "/api/v1/admin/signing/mail-preview?kind=invite&heading="+q("{sender} needs you"), nil, nil)
	if res.StatusCode != 200 || !strings.Contains(string(body), "Alex Morgan needs you") || !strings.Contains(res.Header.Get("Content-Security-Policy"), "default-src 'none'") ||
		!strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("preview page: %d %s %s", res.StatusCode, res.Header, body)
	}
	// The page is to be read, not pressed: the button is there but links
	// nowhere, and the frame may open no window; the mail itself (the
	// POST's html) keeps its button's link.
	if !strings.Contains(string(body), "Review and sign") || strings.Contains(string(body), "href=") ||
		strings.Contains(res.Header.Get("Content-Security-Policy"), "allow-") || strings.Count(p.body["html"].(string), `href="`) != 1 {
		t.Fatalf("preview page's links: %s %s", res.Header.Get("Content-Security-Policy"), body)
	}
	if res, _ := oc.raw("GET", "/api/v1/admin/signing/mail-preview?kind=invite", nil, nil); res.StatusCode != 403 {
		t.Fatalf("preview page for a non-admin: %d", res.StatusCode)
	}

	// A legal hold keeps it past its time and from deletion.
	must(t, oc.do("PUT", fmt.Sprintf("/api/v1/signing/requests/%d/hold", id), map[string]any{"hold": true}), 200)
	must(t, oc.do("DELETE", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 409)
	e.app.Signing.SetClock(func() time.Time { return time.Now().Add(3 * 24 * time.Hour) })
	if err := e.app.Signing.ApplyRetention(context.Background()); err != nil {
		t.Fatal(err)
	}
	must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	e.app.Signing.SetClock(time.Now)
	must(t, oc.do("PUT", fmt.Sprintf("/api/v1/signing/requests/%d/hold", id), map[string]any{"hold": false}), 200)
	e.app.Signing.SetClock(func() time.Time { return time.Now().Add(3 * 24 * time.Hour) })
	if err := e.app.Signing.ApplyRetention(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.app.Signing.SetClock(time.Now)
	must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 404)
	must(t, dc.do("GET", base, nil), 404)
	// The person's own copies stay; the removal is in the audit log.
	e.readFile(fu, "/Lease (signed).pdf")
	var n int
	if err := e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM audit_log WHERE action = 'signing.request_removed'").Scan(&n); err != nil || n != 1 {
		t.Errorf("audit entries: %d %v", n, err)
	}
}

func TestSigningQTSPCheck(t *testing.T) {
	e, _, _ := signingEnv(t)
	e.user("root", true, "user")
	ac := e.client()
	must(t, ac.signin("root", pw), 200)
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/csc/v2/info":
			_ = json.NewEncoder(w).Encode(map[string]any{"specs": "2.0.0.2", "name": "Test QTSP", "oauth2": srv.URL, "authType": []string{"oauth2client"}})
		case "/oauth2/token":
			_ = r.ParseForm()
			if r.Form.Get("client_secret") != "s3cret" {
				w.WriteHeader(400)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_client"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "t", "token_type": "Bearer"})
		case "/csc/v2/credentials/list":
			_ = json.NewEncoder(w).Encode(map[string]any{"credentialIDs": []string{}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	e.app.Signing.SetQTSPClient(&http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}}})
	must(t, ac.do("POST", "/api/v1/admin/signing/qtsp-check", nil), 422)
	set := must(t, ac.do("GET", "/api/v1/admin/signing", nil), 200)
	s := set.body["settings"].(map[string]any)
	s["qtspUrl"], s["qtspClientId"] = srv.URL+"/csc/v2", "hearth"
	secret := "wrong"
	must(t, ac.do("PUT", "/api/v1/admin/signing", map[string]any{"settings": s, "qtspSecret": secret}), 200)
	if r := ac.do("POST", "/api/v1/admin/signing/qtsp-check", nil); r.status != 502 || !strings.Contains(string(r.raw), "invalid_client") {
		t.Fatalf("wrong secret: %d %s", r.status, r.raw)
	}
	secret = "s3cret"
	got := must(t, ac.do("PUT", "/api/v1/admin/signing", map[string]any{"settings": s, "qtspSecret": secret}), 200)
	if got.body["qtspSecretSet"] != true || strings.Contains(string(got.raw), "s3cret") {
		t.Fatalf("the secret: %s", got.raw)
	}
	c := must(t, ac.do("POST", "/api/v1/admin/signing/qtsp-check", nil), 200)
	if c.body["name"] != "Test QTSP" {
		t.Fatalf("check: %s", c.raw)
	}
}

// TestSigningLegalArtefacts writes signed documents for the outside
// validators (scripts/test-signing-legal.sh runs pyHanko and the EU's DSS
// on them): one signer and several in order, each identity check, at
// B-T, B-LT and B-LTA, with their records and the trust anchors. Only
// with SIGNING_LEGAL_OUT set (a folder).
func TestSigningLegalArtefacts(t *testing.T) {
	out := os.Getenv("SIGNING_LEGAL_OUT")
	if out == "" {
		t.Skip("SIGNING_LEGAL_OUT not set (scripts/test-signing-legal.sh)")
	}
	e, pki, mb := signingEnv(t)
	owner := e.user("olga", false, "user")
	e.user("bob", false, "user")
	e.user("root", true, "user")
	oc, bc, ac := e.client(), e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	must(t, bc.signin("bob", pw), 200)
	must(t, ac.signin("root", pw), 200)
	fu := files.User{ID: owner.ID, Username: "olga"}
	write := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(out, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("anchor-hearth.pem", hearthRoot(t, oc))
	write("anchor-tsa.pem", pki.CAPEM())
	sig := map[string]any{"source": "drawn", "signature": signaturePNG()}
	box := func(x float64) map[string]any { return map[string]any{"page": 1, "x": x, "y": 600, "w": 180, "h": 50} }
	tokOf := func(r resp, i int) string {
		l := r.body["signers"].([]any)[i].(map[string]any)["link"].(string)
		return l[strings.LastIndex(l, "/")+1:]
	}
	passCode := func(c *client, tk, addr string) {
		n := mb.count()
		must(t, c.do("POST", "/api/v1/sign/"+tk+"/code", nil), 204)
		must(t, c.do("POST", "/api/v1/sign/"+tk+"/verify", map[string]any{"code": mb.codeFrom(t, addr, n)}), 200)
	}
	setArchive := func(mode string) {
		s := must(t, ac.do("GET", "/api/v1/admin/signing", nil), 200).body["settings"].(map[string]any)
		s["archive"] = mode
		must(t, ac.do("PUT", "/api/v1/admin/signing", map[string]any{"settings": s}), 200)
	}
	save := func(id int64, name string) {
		write(name+".pdf", must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d/document", id), nil), 200).raw)
		write(name+"-record.pdf", must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d/record", id), nil), 200).raw)
	}

	// 1. One signer, link check, B-LTA.
	doc := e.textPDF(fu, "/one.pdf", "One signer")
	id, tk := oneSigner(t, oc, doc, "Lina Link", "lina@example.org", "link")
	lc := e.client()
	must(t, lc.do("POST", "/api/v1/sign/"+tk+"/consent", nil), 200)
	t0 := time.Now()
	must(t, lc.do("POST", "/api/v1/sign/"+tk+"/sign", sig), 200)
	// The time the last signer waits: their signature, then completion
	// (validation data, archive timestamp, the sealed record, copies).
	t.Logf("last signature with completion, B-LTA: %v", time.Since(t0))
	save(id, "one-link-blta")

	// 2. Two in order: an email code, then a Hearth sign-in; B-T after the
	// first (no validation data yet), B-LTA at the end.
	doc = e.textPDF(fu, "/two.pdf", "Two signers in order")
	r := must(t, oc.do("POST", "/api/v1/signing/requests", map[string]any{"fileId": doc.ID, "ordered": true,
		"signers": []any{map[string]any{"name": "Cody Code", "email": "cody@example.org", "verify": "email_code"}, map[string]any{"username": "bob", "verify": "account"}},
		"fields":  []any{map[string]any{"signer": 0, "kind": "signature", "box": box(60)}, map[string]any{"signer": 1, "kind": "signature", "box": box(320)}}}), 200)
	id = int64(r.body["id"].(float64))
	cc := e.client()
	passCode(cc, tokOf(r, 0), "cody@example.org")
	must(t, cc.do("POST", "/api/v1/sign/"+tokOf(r, 0)+"/consent", nil), 200)
	must(t, cc.do("POST", "/api/v1/sign/"+tokOf(r, 0)+"/sign", sig), 200)
	write("two-after-first-bt.pdf", must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d/document", id), nil), 200).raw)
	must(t, bc.do("POST", "/api/v1/sign/"+tokOf(r, 1)+"/consent", nil), 200)
	must(t, bc.do("POST", "/api/v1/sign/"+tokOf(r, 1)+"/sign", sig), 200)
	save(id, "two-code-account-blta")

	// 3. One signer, email code, archive off: B-LT.
	setArchive("none")
	doc = e.textPDF(fu, "/three.pdf", "Archive off")
	id, tk = oneSigner(t, oc, doc, "Cara Code", "cara@example.org", "email_code")
	c3 := e.client()
	passCode(c3, tk, "cara@example.org")
	must(t, c3.do("POST", "/api/v1/sign/"+tk+"/consent", nil), 200)
	t0 = time.Now()
	must(t, c3.do("POST", "/api/v1/sign/"+tk+"/sign", sig), 200)
	t.Logf("last signature with completion, B-LT: %v", time.Since(t0))
	save(id, "one-code-blt")
	setArchive("all")

	// 4. The first document's archive timestamp renewed once.
	id1 := int64(1)
	e.app.Signing.SetClock(func() time.Time { return time.Now().Add(40 * 24 * time.Hour) })
	if err := e.app.Signing.RenewArchives(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.app.Signing.SetClock(time.Now)
	save(id1, "one-link-blta-renewed")

	// 5. One's own PDF signed in a box, and then in another: B-LT each time.
	must(t, oc.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "drawn", "png": signaturePNG()}), 200)
	must(t, oc.do("POST", "/api/v1/signing/certificates/hearth", nil), 200)
	doc = e.textPDF(fu, "/five.pdf", "Signed twice in boxes")
	for _, x := range []float64{60, 320} {
		must(t, oc.do("POST", "/api/v1/signing/sign", map[string]any{"fileId": doc.ID, "certificate": "hearth", "box": box(x)}), 200)
	}
	write("own-two-boxes-blt.pdf", download(t, oc, "/five.pdf"))
}

// TestSigningFieldRules: a request's text field with rules (an email
// address, at most 40 characters): refused for any other field kind and
// for rules that cannot be written; shown to the signer; written into the
// signed PDF where the engine reads them back; a wrong answer refused
// with the rule's words, a right one signed.
func TestSigningFieldRules(t *testing.T) {
	e, _, _ := signingEnv(t)
	owner := e.user("olga", false, "user")
	oc, dc := e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	fu := files.User{ID: owner.ID, Username: "olga"}
	doc := e.textPDF(fu, "/Form.pdf", "Form")
	req := func(field map[string]any) resp {
		return oc.do("POST", "/api/v1/signing/requests", map[string]any{"fileId": doc.ID, "ordered": true, "message": "", "signers": []any{map[string]any{"name": "Lee", "email": "lee@example.org", "verify": "link"}},
			"fields": []any{map[string]any{"signer": 0, "kind": "signature", "box": map[string]any{"page": 1, "x": 60, "y": 600, "w": 180, "h": 50}}, field}})
	}
	box := map[string]any{"page": 1, "x": 60, "y": 500, "w": 200, "h": 22}
	must(t, req(map[string]any{"signer": 0, "kind": "date", "box": box, "rules": map[string]any{"kind": "email"}}), 422)
	must(t, req(map[string]any{"signer": 0, "kind": "text", "box": box, "rules": map[string]any{"kind": "pattern", "pattern": "(?i)x"}}), 422)
	r := must(t, req(map[string]any{"signer": 0, "kind": "text", "box": box, "label": "Email", "rules": map[string]any{"kind": "email", "maxChars": 40}}), 200)
	l := r.body["signers"].([]any)[0].(map[string]any)["link"].(string)
	base := "/api/v1/sign/" + l[strings.LastIndex(l, "/")+1:]
	must(t, dc.do("POST", base+"/consent", nil), 200)
	v := must(t, dc.do("GET", base, nil), 200)
	var textID string
	for _, f := range v.body["fields"].([]any) {
		f := f.(map[string]any)
		if f["kind"] == "text" {
			textID = fmt.Sprint(int64(f["id"].(float64)))
			if rr, _ := f["rules"].(map[string]any); rr["kind"] != "email" || rr["required"] != true {
				t.Fatalf("the signer's field rules: %v", f)
			}
		}
	}
	sign := func(value string) resp {
		return dc.do("POST", base+"/sign", map[string]any{"source": "image", "signature": signaturePNG(), "values": map[string]string{textID: value}})
	}
	if bad := sign("not an address"); bad.status != 422 || !strings.Contains(string(bad.raw), "Email: Enter an email address") {
		t.Fatalf("a wrong answer: %d %s", bad.status, bad.raw)
	}
	must(t, sign("lee@example.org"), 200)
	// In the signed PDF: the field keeps its rules (script, MaxLen, flag).
	id := int64(r.body["id"].(float64))
	got := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	if got.body["status"] != "completed" {
		t.Fatalf("status: %s", got.raw)
	}
	pdf := download(t, oc, got.body["resultPath"].(string))
	j, err := e.app.PDF.NewJob()
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	_ = j.PutBytes("in.pdf", pdf)
	rep, err := j.Run(context.Background(), []pdfengine.Step{{Tool: "doc_open", Args: map[string]any{"path": "in.pdf"}}, {Tool: "form_fields", Args: map[string]any{"doc": 1}}})
	if err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Fields []struct {
			fieldrules.Listed
			Name string `json:"name"`
		} `json:"fields"`
	}
	if err := rep.First(1, &listed); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range listed.Fields {
		if r := fieldrules.Of(f.Listed); r != nil && r.Kind == "email" && r.MaxChars == 40 && r.Required {
			found = true
		}
	}
	if !found {
		t.Fatalf("no field with the rules in the signed PDF: %+v", listed.Fields)
	}
}

// What a signer types is signed whole or refused, never cut: 500
// characters (not bytes) without a rule, the rule's own limit with one.
func TestSigningTextIsNeverCut(t *testing.T) {
	e, _, _ := signingEnv(t)
	owner := e.user("olga", false, "user")
	oc, dc := e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	doc := e.textPDF(files.User{ID: owner.ID, Username: "olga"}, "/Form.pdf", "Form")
	box := func(y int) map[string]any { return map[string]any{"page": 1, "x": 60, "y": y, "w": 400, "h": 40} }
	r := must(t, oc.do("POST", "/api/v1/signing/requests", map[string]any{"fileId": doc.ID, "ordered": true,
		"signers": []any{map[string]any{"name": "Lee", "email": "lee@example.org", "verify": "link"}},
		"fields": []any{map[string]any{"signer": 0, "kind": "signature", "box": box(600)},
			map[string]any{"signer": 0, "kind": "text", "label": "Short", "box": box(400)},
			map[string]any{"signer": 0, "kind": "text", "label": "Long", "box": box(500), "rules": map[string]any{"kind": "text", "maxChars": 2000}}}}), 200)
	ids := map[string]string{}
	for _, f := range r.body["fields"].([]any) {
		f := f.(map[string]any)
		if l, _ := f["label"].(string); l != "" {
			ids[l] = fmt.Sprint(int64(f["id"].(float64)))
		}
	}
	l := r.body["signers"].([]any)[0].(map[string]any)["link"].(string)
	base := "/api/v1/sign/" + l[strings.LastIndex(l, "/")+1:]
	must(t, dc.do("POST", base+"/consent", nil), 200)
	sign := func(short, long string) resp {
		return dc.do("POST", base+"/sign", map[string]any{"source": "image", "signature": signaturePNG(), "values": map[string]string{ids["Short"]: short, ids["Long"]: long}})
	}
	if bad := sign(strings.Repeat("a", 501), "x"); bad.status != 422 || !strings.Contains(string(bad.raw), "Short: Use at most 500 characters") {
		t.Fatalf("501 characters: %d %s", bad.status, bad.raw)
	}
	want := map[string]string{"Short": strings.Repeat("é", 300), "Long": strings.Repeat("long ", 159) + "value"}
	must(t, sign(want["Short"], want["Long"]), 200)
	got := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", int64(r.body["id"].(float64))), nil), 200)
	for _, f := range got.body["fields"].([]any) {
		f := f.(map[string]any)
		if l, _ := f["label"].(string); l != "" && f["value"] != want[l] {
			t.Errorf("%s signed as %q", l, f["value"])
		}
	}
}
