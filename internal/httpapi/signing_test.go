package httpapi_test

import (
	"bytes"
	"context"
	"encoding/pem"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/confined/jailtest"
	"hearth/internal/files"
	hmail "hearth/internal/mail"
	"hearth/internal/pdfengine"
	"hearth/internal/pdfengine/pdftest"
)

// signingEnv is a Hearth with the PDF engine (TEST_PDF_ENGINE), its fonts
// for names in other scripts (TEST_PDF_FONTS), Typst for the records
// (TEST_TYPST and its fonts) and the test timestamp authority; the tests
// skip without the engine or Typst. tweak changes the configuration more.
func signingEnv(t *testing.T, tweak ...func(*config.Config)) (*env, *pdftest.PKI, *mailbox) {
	t.Helper()
	engine := os.Getenv("TEST_PDF_ENGINE")
	if engine == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	ty := os.Getenv("TEST_TYPST")
	if ty == "" {
		t.Skip("TEST_TYPST not set (scripts/fetch-typst.sh)")
	}
	pki := pdftest.New(t)
	e := newEnv(t, append([]func(*config.Config){func(c *config.Config) {
		c.PDF = config.PDF{Engine: engine, Limiter: jailtest.Program(t), FontsDir: os.Getenv("TEST_PDF_FONTS"), Workers: 2, Timeout: 2 * time.Minute, MemoryMB: 1536, TSA: pki.TSAURL}
		c.Typst = config.Typst{Engine: ty, Fonts: os.Getenv("TEST_TYPST_FONTS"), Jail: jailtest.Program(t), Workers: 2, Wait: 30 * time.Second, Threads: 2,
			Timeout: time.Minute, MemoryMB: 1536, MaxInputMB: 16, MaxFiles: 50, MaxOutputMB: 32}
	}}, tweak...)...)
	e.runJobs()
	mb := &mailbox{}
	e.app.Signing.SetMailer(mb)
	e.app.Signing.SetEvidence(func() [][]byte { return [][]byte{pki.CRL(t)} })
	return e, pki, mb
}

// mailbox records the mail Signing would send.
type mailbox struct {
	mu   sync.Mutex
	msgs []hmail.Message
}

func (m *mailbox) Enabled() bool { return true }
func (m *mailbox) Send(_ context.Context, msg hmail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.msgs = append(m.msgs, msg)
	return nil
}

// to waits for a mail to addr whose subject contains want.
func (m *mailbox) to(t *testing.T, addr, want string) hmail.Message {
	t.Helper()
	for i := 0; i < 200; i++ {
		m.mu.Lock()
		for _, msg := range m.msgs {
			if msg.To == addr && strings.Contains(msg.Subject, want) {
				m.mu.Unlock()
				return msg
			}
		}
		m.mu.Unlock()
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no mail to %s about %q; have %d", addr, want, len(m.msgs))
	return hmail.Message{}
}

// textPDF makes a small PDF through the engine and stores it for u.
func (e *env) textPDF(u files.User, path, text string) files.Node {
	e.t.Helper()
	j, err := e.app.PDF.NewJob()
	if err != nil {
		e.t.Fatal(err)
	}
	defer j.Close()
	if _, err := j.Run(context.Background(), []pdfengine.Step{
		{Tool: "doc_create", Args: map[string]any{"from": "text", "text": text}},
		{Tool: "doc_save", Args: map[string]any{"doc": 1, "path": "d.pdf"}},
	}); err != nil {
		e.t.Fatal(err)
	}
	data, _ := j.ReadFile("d.pdf")
	n, _, err := e.app.Files.Write(context.Background(), u, path, bytes.NewReader(data), int64(len(data)), files.WriteOptions{})
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) readFile(u files.User, path string) []byte {
	e.t.Helper()
	r, _, err := e.app.Files.Read(context.Background(), u, path, 0, -1)
	if err != nil {
		e.t.Fatal(err)
	}
	defer r.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(r)
	return b.Bytes()
}

// signaturePNG is a drawn signature: a few dark strokes.
func signaturePNG() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 300, 90))
	for x := 10; x < 290; x++ {
		y := 45 + int(20*float64((x%60)-30)/30)
		for d := -2; d <= 2; d++ {
			img.Set(x, y+d, color.NRGBA{20, 30, 90, 255})
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// hearthRoot is the instance's signing authority, as published.
func hearthRoot(t *testing.T, c *client) []byte {
	r := must(t, c.do("GET", "/api/v1/signing/ca.crt", nil), 200)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.raw})
}

func TestSigningYourselfValidatesInPyHanko(t *testing.T) {
	e, pki, _ := signingEnv(t)
	ann := e.user("ann", false, "user")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	fu := files.User{ID: ann.ID, Username: "ann"}
	doc := e.textPDF(fu, "/Contract.pdf", "Contract\nThe parties agree to everything.")

	// No signature saved yet.
	r := c.do("POST", "/api/v1/signing/sign", map[string]any{"fileId": doc.ID, "certificate": "none", "box": map[string]any{"page": 1, "x": 300, "y": 600, "w": 200, "h": 60}})
	if r.status != 422 && r.status != 400 {
		t.Fatalf("signing without a signature: %d %s", r.status, r.raw)
	}
	must(t, c.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "drawn", "png": signaturePNG()}), 200)
	// Not a PNG is refused.
	must(t, c.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "image", "png": []byte("<svg/>")}), 422)

	// Own certificate (a PKCS#12 from the test authority), kept in
	// Office's store.
	must(t, c.do("PUT", "/api/v1/signing/certificates/own", map[string]any{"p12": pki.Identity(t, "Ann Owner", "ann@example.org", "pw"), "password": "pw"}), 200)
	certs := must(t, c.do("GET", "/api/v1/signing/certificates", nil), 200)
	if own, _ := certs.body["own"].(map[string]any); own == nil || !strings.Contains(own["subject"].(string), "Ann Owner") {
		t.Fatalf("own certificate not listed: %s", certs.raw)
	}
	off := must(t, c.do("GET", "/api/v1/me/office", nil), 200)
	if off.body["signing"] == nil {
		t.Fatalf("own certificate not in Office's settings: %s", off.raw)
	}
	r = must(t, c.do("POST", "/api/v1/signing/sign", map[string]any{"fileId": doc.ID, "certificate": "own", "reason": "Agreed",
		"box": map[string]any{"page": 1, "x": 300, "y": 600, "w": 200, "h": 60}}), 200)
	if r.body["level"] != "B-LT" {
		t.Fatalf("level = %v", r.body["level"])
	}
	signed := e.readFile(fu, "/Contract.pdf")
	if out, ok := pdftest.PyHanko(t, pki, signed, true); !ok {
		t.Fatalf("pyHanko refused the self-signed file:\n%s", out)
	}

	// A certificate from Hearth's authority, signing a copy.
	must(t, c.do("POST", "/api/v1/signing/certificates/hearth", nil), 200)
	doc2 := e.textPDF(fu, "/Letter.pdf", "A letter.")
	r = must(t, c.do("POST", "/api/v1/signing/sign", map[string]any{"fileId": doc2.ID, "certificate": "hearth", "copy": true,
		"box": map[string]any{"page": 1, "x": 50, "y": 50, "w": 180, "h": 50}}), 200)
	if r.body["path"] != "/Letter (signed).pdf" {
		t.Fatalf("copy saved as %v", r.body["path"])
	}
	copyPDF := e.readFile(fu, "/Letter (signed).pdf")
	if out, ok := pdftest.PyHankoTrusting(t, [][]byte{hearthRoot(t, c), pki.CAPEM()}, copyPDF, true); !ok {
		t.Fatalf("pyHanko refused the Hearth-certificate file:\n%s", out)
	}

	// Verify: Hearth's own signature is valid; the test authority is not
	// in Hearth's trust list, so that signature is intact but unknown.
	v := must(t, c.do("GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", int64(r.body["fileId"].(float64))), nil), 200)
	sigs := v.body["signatures"].([]any)
	if len(sigs) != 1 || sigs[0].(map[string]any)["status"] != "valid" || sigs[0].(map[string]any)["level"] != "B-LT" || v.body["ltv"] != true {
		t.Fatalf("verify (hearth): %s", v.raw)
	}
	v = must(t, c.do("GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", doc.ID), nil), 200)
	if s := v.body["signatures"].([]any)[0].(map[string]any); s["status"] != "unknown" || !strings.Contains(s["signer"].(string), "Ann Owner") {
		t.Fatalf("verify (own): %s", v.raw)
	}
	// A changed byte inside the signed range makes it invalid.
	tampered := append([]byte{}, copyPDF...)
	i := bytes.Index(tampered, []byte("stream")) + 30
	tampered[i] ^= 0x20
	tn, _, err := e.app.Files.Write(context.Background(), fu, "/Tampered.pdf", bytes.NewReader(tampered), int64(len(tampered)), files.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	v = must(t, c.do("GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", tn.ID), nil), 200)
	if s := v.body["signatures"].([]any)[0].(map[string]any); s["status"] != "invalid" {
		t.Fatalf("verify (tampered): %s", v.raw)
	}

	// Someone else cannot sign or verify Ann's file.
	e.user("zed", false, "user")
	z := e.client()
	must(t, z.signin("zed", pw), 200)
	must(t, z.do("GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", doc.ID), nil), 404)
	must(t, z.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "drawn", "png": signaturePNG()}), 200)
	must(t, z.do("POST", "/api/v1/signing/sign", map[string]any{"fileId": doc.ID, "certificate": "none", "box": map[string]any{"page": 1, "x": 1, "y": 1, "w": 100, "h": 40}}), 404)
}

func TestSigningRequestTwoSigners(t *testing.T) {
	e, pki, mb := signingEnv(t)
	owner := e.user("olga", false, "user")
	bob := e.user("bob", false, "user")
	eve := e.user("eve", false, "user")
	oc, bc, ec, anon := e.client(), e.client(), e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	must(t, bc.signin("bob", pw), 200)
	must(t, ec.signin("eve", pw), 200)
	fu := files.User{ID: owner.ID, Username: "olga"}
	if _, err := e.app.Files.Mkdir(context.Background(), fu, "/Deals"); err != nil {
		t.Fatal(err)
	}
	doc := e.textPDF(fu, "/Deals/Lease.pdf", "Lease agreement\n\nTenant: ______\nLandlord: ______")
	_ = bob

	req := map[string]any{"fileId": doc.ID, "message": "Please sign by Friday.", "ordered": true, "remindDays": 2, "expiresDays": 30,
		"signers": []any{map[string]any{"username": "bob", "verify": "account"}, map[string]any{"name": "Carol Outside", "email": "carol@example.org", "verify": "link"}},
		"fields": []any{
			map[string]any{"signer": 0, "kind": "signature", "box": map[string]any{"page": 1, "x": 60, "y": 600, "w": 180, "h": 50}},
			map[string]any{"signer": 0, "kind": "date", "box": map[string]any{"page": 1, "x": 60, "y": 660, "w": 120, "h": 20}},
			map[string]any{"signer": 1, "kind": "signature", "box": map[string]any{"page": 1, "x": 320, "y": 600, "w": 180, "h": 50}},
			map[string]any{"signer": 1, "kind": "text", "label": "Job title", "box": map[string]any{"page": 1, "x": 320, "y": 660, "w": 160, "h": 20}},
			map[string]any{"signer": 1, "kind": "initials", "box": map[string]any{"page": 1, "x": 320, "y": 690, "w": 60, "h": 20}},
		}}
	// Eve may only read the document: she cannot send it to others, nor
	// keep a draft of doing so.
	shareTo(t, oc, map[string]any{"path": "/Deals/Lease.pdf", "type": "user", "withId": eve.ID, "permissions": 1})
	draft := map[string]any{"fileId": doc.ID, "draft": map[string]any{"ordered": true, "message": "", "expiresDays": 30, "remindDays": 3, "signers": []any{}, "fields": []any{}}}
	must(t, ec.do("POST", "/api/v1/signing/requests", req), 403)
	must(t, ec.do("POST", "/api/v1/signing/drafts", draft), 403)
	if f := must(t, ec.do("GET", fmt.Sprintf("/api/v1/signing/file?id=%d", doc.ID), nil), 200); f.body["canShare"] != false {
		t.Fatalf("eve may share: %s", f.raw)
	}

	// A signer without a signature field is refused.
	bad := map[string]any{"fileId": doc.ID, "signers": req["signers"], "fields": req["fields"].([]any)[:2]}
	must(t, oc.do("POST", "/api/v1/signing/requests", bad), 422)
	r := must(t, oc.do("POST", "/api/v1/signing/requests", req), 200)
	id := int64(r.body["id"].(float64))
	signers := r.body["signers"].([]any)
	bobLink := signers[0].(map[string]any)["link"].(string)
	carolLink := signers[1].(map[string]any)["link"].(string)
	tok := func(l string) string { return l[strings.LastIndex(l, "/")+1:] }

	// Carol's turn comes after Bob's; her mail comes only then.
	v := must(t, anon.do("GET", "/api/v1/sign/"+tok(carolLink), nil), 200)
	if v.body["step"] != "waiting" {
		t.Fatalf("carol can sign before bob: %s", v.raw)
	}
	must(t, anon.do("POST", "/api/v1/sign/"+tok(carolLink)+"/sign", map[string]any{"source": "drawn", "signature": signaturePNG(), "values": map[string]string{}}), 409)
	// Unknown and forged links are not found.
	must(t, anon.do("GET", "/api/v1/sign/"+strings.Repeat("A", 43), nil), 404)
	// Others cannot see the request.
	must(t, ec.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 404)
	must(t, bc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 404)

	// Bob finds it in his inbox and signs (consent is required).
	inbox := must(t, bc.do("GET", "/api/v1/signing/inbox", nil), 200)
	items := inbox.body["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["mine"] != "pending" {
		t.Fatalf("bob's inbox: %s", inbox.raw)
	}
	// His check is his Hearth sign-in: the link alone, signed out or as
	// someone else, does not open it.
	must(t, anon.do("GET", "/api/v1/sign/"+tok(bobLink)+"/document", nil), 403)
	must(t, ec.do("POST", "/api/v1/sign/"+tok(bobLink)+"/consent", nil), 403)
	if v := must(t, ec.do("GET", "/api/v1/sign/"+tok(bobLink), nil), 200); v.body["step"] != "verify" || v.body["fields"] == nil || len(v.body["fields"].([]any)) != 0 {
		t.Fatalf("another account's view of bob's link: %s", v.raw)
	}
	must(t, bc.do("POST", "/api/v1/sign/"+tok(bobLink)+"/sign", map[string]any{"source": "drawn", "signature": signaturePNG()}), 422)
	must(t, bc.do("POST", "/api/v1/sign/"+tok(bobLink)+"/consent", nil), 200)
	must(t, bc.do("POST", "/api/v1/sign/"+tok(bobLink)+"/sign", map[string]any{"source": "drawn", "signature": signaturePNG()}), 200)
	must(t, bc.do("POST", "/api/v1/sign/"+tok(bobLink)+"/sign", map[string]any{"source": "drawn", "signature": signaturePNG()}), 409)

	// Now Carol: mailed her link, which is the one the owner sees.
	mail := mb.to(t, "carol@example.org", "to sign")
	if !strings.Contains(mail.Text, tok(carolLink)) || !strings.Contains(mail.Text, "Please sign by Friday.") {
		t.Fatalf("carol's mail: %s", mail.Text)
	}
	// The HTML part too: the button to her link, the sender's message.
	if !strings.Contains(mail.HTML, tok(carolLink)) || !strings.Contains(mail.HTML, "Please sign by Friday.") || !strings.Contains(mail.HTML, "Review and sign") {
		t.Fatalf("carol's mail, HTML: %s", mail.HTML)
	}
	v = must(t, anon.do("GET", "/api/v1/sign/"+tok(carolLink), nil), 200)
	fields := v.body["fields"].([]any)
	var textID string
	for _, f := range fields {
		if f.(map[string]any)["kind"] == "text" {
			textID = fmt.Sprint(int64(f.(map[string]any)["id"].(float64)))
		}
	}
	must(t, anon.do("POST", "/api/v1/sign/"+tok(carolLink)+"/consent", nil), 200)
	must(t, anon.do("POST", "/api/v1/sign/"+tok(carolLink)+"/sign", map[string]any{"source": "typed", "signature": signaturePNG()}), 422)
	done := must(t, anon.do("POST", "/api/v1/sign/"+tok(carolLink)+"/sign", map[string]any{"source": "typed", "signature": signaturePNG(),
		"values": map[string]string{textID: "Head of Leasing"}}), 200)
	if done.body["status"] != "completed" {
		t.Fatalf("after the last signature: %s", done.raw)
	}

	full := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	if full.body["resultPath"] != "/Deals/Lease (signed).pdf" || full.body["certificatePath"] != "/Deals/Lease (signing certificate).pdf" {
		t.Fatalf("result: %s", full.raw)
	}
	kinds := []string{}
	for _, ev := range full.body["events"].([]any) {
		m := ev.(map[string]any)
		kinds = append(kinds, m["kind"].(string))
		// Every signer gets this trail with the record: the file's name,
		// never the sender's folders.
		if d, _ := m["detail"].(string); m["kind"] == "created" && (strings.Contains(d, "Deals") || !strings.HasSuffix(d, "from Lease.pdf")) {
			t.Errorf("created event: %s", d)
		}
		if m["kind"] == "signed" && (m["sha256Before"] == "" || m["sha256After"] == "" || m["ip"] == "") {
			t.Errorf("signed event without hashes or address: %v", m)
		}
	}
	// In this order, with other events between.
	want := []string{"created", "sent", "verified", "consented", "signed", "consented", "signed", "completed", "sealed", "copy_saved", "copy_saved"}
	for i, k := 0, 0; i < len(want); k++ {
		if k == len(kinds) {
			t.Errorf("audit trail %v lacks %s (in order %v)", kinds, want[i], want)
			break
		}
		if kinds[k] == want[i] {
			i++
		}
	}
	if tr := full.body["trail"].(map[string]any); tr["intact"] != true {
		t.Errorf("trail not intact: %v", tr)
	}
	final := e.readFile(fu, "/Deals/Lease (signed).pdf")
	roots := [][]byte{hearthRoot(t, oc), pki.CAPEM()}
	out, ok := pdftest.PyHankoTrusting(t, roots, final, true)
	if !ok || strings.Count(out, "judged VALID") != 2 {
		t.Fatalf("pyHanko on the two-signer file:\n%s", out)
	}
	if !strings.Contains(out, "Bob") && !strings.Contains(out, "bob") || !strings.Contains(out, "Carol Outside") {
		t.Errorf("pyHanko's report does not name both signers:\n%s", out)
	}
	cert := e.readFile(fu, "/Deals/Lease (signing certificate).pdf")
	if out, ok := pdftest.PyHankoTrusting(t, roots, cert, true); !ok {
		t.Fatalf("pyHanko on the completion certificate:\n%s", out)
	}
	// Both files read cleanly after every incremental update (signatures,
	// the seal, validation data, the archive timestamp): no reader has to
	// rebuild a cross-reference table, as Acrobat would call that damaged.
	for name, data := range map[string][]byte{"signed document": final, "signing certificate": cert} {
		if out, ok := pdftest.StrictParse(t, data); !ok {
			t.Errorf("the %s does not parse cleanly:\n%s", name, out)
		}
	}
	// Bob got a copy; Carol's link now gives the final file.
	e.readFile(files.User{ID: bob.ID, Username: "bob"}, "/Lease (signed).pdf")
	got := must(t, anon.do("GET", "/api/v1/sign/"+tok(carolLink)+"/document", nil), 200)
	if !bytes.Equal(got.raw, final) {
		t.Error("the link's document is not the final file")
	}
	mb.to(t, "carol@example.org", "Completed: ")
	// The signers' one-time certificates keep no key once used.
	var keys int
	if err := e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM signing_certs WHERE kind = 'signer' AND length(key_sealed) > 0").Scan(&keys); err != nil || keys != 0 {
		t.Errorf("signer keys kept: %d, %v", keys, err)
	}
	// A finished request cannot be signed again, and can be deleted.
	must(t, anon.do("POST", "/api/v1/sign/"+tok(carolLink)+"/decline", map[string]any{"reason": "late"}), 409)
	must(t, oc.do("DELETE", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 204)
}

func TestSigningDeclineExpireRemind(t *testing.T) {
	e, _, mb := signingEnv(t)
	owner := e.user("olga", false, "user")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	fu := files.User{ID: owner.ID, Username: "olga"}
	doc := e.textPDF(fu, "/A.pdf", "A")
	mk := func(ordered bool) (int64, []string) {
		r := must(t, oc.do("POST", "/api/v1/signing/requests", map[string]any{"fileId": doc.ID, "ordered": ordered, "expiresDays": 3, "remindDays": 1,
			"signers": []any{map[string]any{"name": "P One", "email": "p1@example.org", "verify": "link"}, map[string]any{"name": "P Two", "email": "p2@example.org", "verify": "link"}},
			"fields": []any{
				map[string]any{"signer": 0, "kind": "signature", "box": map[string]any{"page": 1, "x": 60, "y": 600, "w": 180, "h": 50}},
				map[string]any{"signer": 1, "kind": "signature", "box": map[string]any{"page": 1, "x": 320, "y": 600, "w": 180, "h": 50}},
			}}), 200)
		var toks []string
		for _, s := range r.body["signers"].([]any) {
			l := s.(map[string]any)["link"].(string)
			toks = append(toks, l[strings.LastIndex(l, "/")+1:])
		}
		return int64(r.body["id"].(float64)), toks
	}

	// Parallel: both may sign; one declines, which closes it for both.
	id, toks := mk(false)
	for _, tk := range toks {
		if v := must(t, anon.do("GET", "/api/v1/sign/"+tk, nil), 200); v.body["step"] != "consent" {
			t.Fatalf("parallel signer cannot sign: %s", v.raw)
		}
	}
	must(t, anon.do("POST", "/api/v1/sign/"+toks[0]+"/decline", map[string]any{"reason": "Wrong amount"}), 200)
	must(t, anon.do("POST", "/api/v1/sign/"+toks[1]+"/sign", map[string]any{"source": "drawn", "signature": signaturePNG()}), 410)
	r := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	if r.body["status"] != "declined" {
		t.Fatalf("after decline: %s", r.raw)
	}
	mb.to(t, "p2@example.org", "Declined")

	// Reminders: the owner's, and the scheduler's.
	id, toks = mk(true)
	must(t, oc.do("POST", fmt.Sprintf("/api/v1/signing/requests/%d/remind", id), nil), 200)
	mb.to(t, "p1@example.org", "Reminder")
	var remind, expire func(context.Context, []byte) error
	for _, k := range e.app.Signing.JobKinds() {
		k := k
		switch k.Name {
		case "signing.remind":
			remind = func(ctx context.Context, b []byte) error { return k.Handler(ctx, b) }
		case "signing.expire":
			expire = func(ctx context.Context, b []byte) error { return k.Handler(ctx, b) }
		}
	}
	// A database that does not answer is tried again, not the end of the
	// request's reminders.
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if err := remind(gone, []byte(fmt.Sprintf(`{"request":%d}`, id))); err == nil {
		t.Error("the reminder job ended well without reading the request")
	}
	before := len(mb.msgs)
	if err := remind(context.Background(), []byte(fmt.Sprintf(`{"request":%d}`, id))); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	mb.mu.Lock()
	after := len(mb.msgs)
	mb.mu.Unlock()
	if after <= before {
		t.Error("the scheduled reminder sent nothing")
	}
	// Expiry: four days on, the sweep closes it and the link refuses.
	e.app.Signing.SetClock(func() time.Time { return time.Now().Add(4 * 24 * time.Hour) })
	e.app.Pool.Exec(context.Background(), "UPDATE sign_requests SET expires_at = now() - interval '1 minute' WHERE id = $1", id)
	if err := expire(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	must(t, anon.do("POST", "/api/v1/sign/"+toks[0]+"/sign", map[string]any{"source": "drawn", "signature": signaturePNG()}), 410)
	must(t, anon.do("GET", "/api/v1/sign/"+toks[0]+"/document", nil), 410)
	mb.to(t, "p1@example.org", "Expired")
	// Cancel needs an open request.
	must(t, oc.do("POST", fmt.Sprintf("/api/v1/signing/requests/%d/cancel", id), nil), 410)
}

// TestSigningOneSignerListsAreEmpty: a request with one signer shows its
// link with "others" as an empty list, not null (the link's page failed on
// null and drew nothing).
func TestSigningOneSignerListsAreEmpty(t *testing.T) {
	e, _, _ := signingEnv(t)
	owner := e.user("onno", false, "user")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("onno", pw), 200)
	doc := e.textPDF(files.User{ID: owner.ID, Username: "onno"}, "/One.pdf", "One")
	r := must(t, oc.do("POST", "/api/v1/signing/requests", map[string]any{"fileId": doc.ID, "ordered": false,
		"signers": []any{map[string]any{"name": "Solo Signer", "email": "solo@example.org", "verify": "link"}},
		"fields":  []any{map[string]any{"signer": 0, "kind": "signature", "box": map[string]any{"page": 1, "x": 60, "y": 600, "w": 180, "h": 50}}}}), 200)
	l := r.body["signers"].([]any)[0].(map[string]any)["link"].(string)
	v := must(t, anon.do("GET", "/api/v1/sign/"+l[strings.LastIndex(l, "/")+1:], nil), 200)
	if others, ok := v.body["others"].([]any); !ok || len(others) != 0 {
		t.Fatalf("others = %#v, want []: %s", v.body["others"], v.raw)
	}
}

// TestSigningAddSigner: a signer added to a request already sent (a
// co-author who joins late). Only the owner may, only while it is open,
// at most 20 signers, nobody twice, never before a signer whose turn has
// come; any field before anyone signs, only signature fields after. The
// late fields go in as an update after the first signature, which stays
// valid: pyHanko judges every signature of the final file valid.
func TestSigningAddSigner(t *testing.T) {
	e, pki, mb := signingEnv(t)
	owner := e.user("olga", false, "user")
	e.user("bob", false, "user")
	e.user("dora", false, "user")
	e.setProfile("dora", "Dora Coauthor", "dora@example.org")
	oc, bc, dc, anon := e.client(), e.client(), e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	must(t, bc.signin("bob", pw), 200)
	must(t, dc.signin("dora", pw), 200)
	fu := files.User{ID: owner.ID, Username: "olga"}
	doc := e.textPDF(fu, "/Paper.pdf", "A paper by several authors")
	box := func(x, y float64) map[string]any { return map[string]any{"page": 1, "x": x, "y": y, "w": 150, "h": 40} }
	sig := func(x, y float64) map[string]any {
		return map[string]any{"signer": 0, "kind": "signature", "box": box(x, y)}
	}
	r := must(t, oc.do("POST", "/api/v1/signing/requests", map[string]any{"fileId": doc.ID, "ordered": true,
		"signers": []any{map[string]any{"name": "Ann First", "email": "ann@example.org", "verify": "link"}, map[string]any{"name": "Ben Second", "email": "ben@example.org", "verify": "link"}},
		"fields":  []any{sig(40, 500), map[string]any{"signer": 1, "kind": "signature", "box": box(220, 500)}}}), 200)
	id := int64(r.body["id"].(float64))
	url := fmt.Sprintf("/api/v1/signing/requests/%d/signers", id)
	link := func(body map[string]any, name string) string {
		for _, s := range body["signers"].([]any) {
			m := s.(map[string]any)
			if m["name"] == name {
				l := m["link"].(string)
				return l[strings.LastIndex(l, "/")+1:]
			}
		}
		t.Fatalf("no signer %s in %v", name, body["signers"])
		return ""
	}
	sign := func(tok string) map[string]any {
		must(t, anon.do("POST", "/api/v1/sign/"+tok+"/consent", nil), 200)
		return must(t, anon.do("POST", "/api/v1/sign/"+tok+"/sign", map[string]any{"source": "drawn", "signature": signaturePNG()}), 200).body
	}
	late := func(signer map[string]any, pos int, fields ...map[string]any) map[string]any {
		f := make([]any, len(fields))
		for i, x := range fields {
			f[i] = x
		}
		return map[string]any{"signer": signer, "position": pos, "fields": f}
	}
	carol := map[string]any{"name": "Carol Late", "email": "carol@example.org", "verify": "link"}

	// Only the owner: others (signed in or not) do not find it.
	must(t, bc.do("POST", url, late(carol, 0, sig(40, 600))), 404)
	if st := anon.do("POST", url, late(carol, 0, sig(40, 600))).status; st != 401 && st != 403 {
		t.Fatalf("signed out, adding a signer: %d", st)
	}
	// A signature field is required, the fields must be the new signer's,
	// and nobody already on the list is added again.
	must(t, oc.do("POST", url, late(carol, 0, map[string]any{"signer": 0, "kind": "date", "box": box(40, 600)})), 422)
	must(t, oc.do("POST", url, late(carol, 0, map[string]any{"signer": 1, "kind": "signature", "box": box(40, 600)})), 422)
	must(t, oc.do("POST", url, late(map[string]any{"name": "Ann Again", "email": "ANN@example.org", "verify": "link"}, 0, sig(40, 600))), 422)

	// Before anyone signs, any field: Carol goes second, before Ben, with a
	// signature and a date. Ben moves to third; Ann's turn is unchanged.
	r = must(t, oc.do("POST", url, late(carol, 2, sig(40, 600), map[string]any{"signer": 0, "kind": "date", "box": map[string]any{"page": 1, "x": 220, "y": 600, "w": 110, "h": 22}})), 200)
	order := []string{}
	for _, s := range r.body["signers"].([]any) {
		m := s.(map[string]any)
		order = append(order, fmt.Sprintf("%v %v %v", m["position"], m["name"], m["status"]))
	}
	if strings.Join(order, "; ") != "1 Ann First pending; 2 Carol Late waiting; 3 Ben Second waiting" {
		t.Fatalf("order after adding Carol: %v", order)
	}
	// Ann signs; Carol's turn comes, and her mail with it.
	sign(link(r.body, "Ann First"))
	mb.to(t, "carol@example.org", "to sign")

	// After a signature, only signature fields, and never before a signer
	// whose turn has come (Carol's is now).
	dora := map[string]any{"username": "dora", "verify": "account"}
	must(t, oc.do("POST", url, late(dora, 0, sig(220, 650), map[string]any{"signer": 0, "kind": "name", "box": box(40, 700)})), 422)
	must(t, oc.do("POST", url, late(dora, 2, sig(220, 650))), 422)
	// Nor is a field of the document taken out for theirs.
	instead := sig(220, 650)
	instead["field"] = "hearth_sig_1"
	if r := oc.do("POST", url, late(dora, 0, instead)); r.status != 422 || r.code() != "signed_already" {
		t.Fatalf("a late signer in place of a field of the signed document: %d %s", r.status, r.raw)
	}
	before := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d/document", id), nil), 200).raw
	r = must(t, oc.do("POST", url, late(dora, 0, sig(220, 650))), 200)
	after := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d/document", id), nil), 200).raw
	if !bytes.HasPrefix(after, before) || len(after) <= len(before) {
		t.Fatal("the late field was not added as an update after Ann's signature")
	}
	// What Ann signed is still valid in the document as it now stands:
	// Hearth's own check (the engine's), then pyHanko's change analysis.
	hearthValid(t, e, oc, fu, "/after-dora.pdf", after, 1)
	roots := [][]byte{hearthRoot(t, oc), pki.CAPEM()}
	pyhanko := exec.Command("docker", "image", "inspect", pdftest.PyHankoImage).Run() == nil
	if !pyhanko {
		t.Logf("the %s image is missing: pyHanko's checks are left out", pdftest.PyHankoImage)
	} else if out, _ := pdftest.PyHankoTrusting(t, roots, after, false); !strings.Contains(out, "The signature is cryptographically sound.") ||
		!strings.Contains(out, "All modifications relate to signing and form filling operations, and they appear to be compatible") {
		// Not "judged VALID": a file mid-request has no revocation data
		// yet (it is added on completion, checked below), so pyHanko
		// cannot trust the signer; what matters here is the change analysis.
		t.Fatalf("pyHanko after adding Dora:\n%s", out)
	}
	// The trail says who added whom; Ann is not asked again.
	var added []string
	for _, ev := range r.body["events"].([]any) {
		m := ev.(map[string]any)
		if m["kind"] == "signer_added" {
			added = append(added, fmt.Sprintf("%v: %v", m["actor"], m["detail"]))
			if m["sha256Before"] == "" || m["sha256After"] == "" || m["at"] == "" {
				t.Errorf("signer_added without hashes or time: %v", m)
			}
		}
	}
	if len(added) != 2 || !strings.Contains(added[0], "2. Carol Late <carol@example.org>: link; fields: signature, date") || !strings.Contains(added[1], "4. ") {
		t.Fatalf("signer_added events: %v", added)
	}

	// Everyone else signs in turn; Dora with her Hearth sign-in.
	sign(link(r.body, "Carol Late"))
	sign(link(r.body, "Ben Second"))
	dl := link(r.body, "Dora Coauthor")
	must(t, dc.do("POST", "/api/v1/sign/"+dl+"/consent", nil), 200)
	done := must(t, dc.do("POST", "/api/v1/sign/"+dl+"/sign", map[string]any{"source": "drawn", "signature": signaturePNG()}), 200)
	if done.body["status"] != "completed" {
		t.Fatalf("after the last signature: %s", done.raw)
	}
	final := e.readFile(fu, "/Paper (signed).pdf")
	hearthValid(t, e, oc, fu, "/final-copy.pdf", final, 4)
	if pyhanko {
		if out, ok := pdftest.PyHankoTrusting(t, roots, final, true); !ok || strings.Count(out, "judged VALID") != 4 {
			t.Fatalf("pyHanko on the four-signer file:\n%s", out)
		}
	}
	if out, ok := pdftest.StrictParse(t, final); !ok {
		t.Errorf("the signed document does not parse cleanly:\n%s", out)
	}
	// Closed: no more signers.
	must(t, oc.do("POST", url, late(map[string]any{"name": "Too Late", "email": "late@example.org", "verify": "link"}, 0, sig(40, 700))), 410)
}

// hearthValid stores data at path for fu and checks it with Signing's
// Verify (the engine's validation): want people's signatures, every one
// valid and none followed by a change it does not allow.
func hearthValid(t *testing.T, e *env, c *client, fu files.User, path string, data []byte, want int) {
	t.Helper()
	n, _, err := e.app.Files.Write(context.Background(), fu, path, bytes.NewReader(data), int64(len(data)), files.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	v := must(t, c.do("GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", n.ID), nil), 200)
	got := 0
	for _, x := range v.body["signatures"].([]any) {
		sg := x.(map[string]any)
		if sg["docTimestamp"] == true {
			continue
		}
		got++
		if sg["status"] != "valid" || sg["modification"] == "disallowed" {
			t.Errorf("%s: signature %v is %v, modification %v: %v", path, sg["signer"], sg["status"], sg["modification"], sg["details"])
		}
	}
	if got != want {
		t.Fatalf("%s: %d signatures, want %d: %s", path, got, want, v.raw)
	}
}

// TestSigningAddSignerLimitAndParallel: at most 20 signers in all; when
// everyone signs at once, the late signer may sign at once and is mailed.
func TestSigningAddSignerLimitAndParallel(t *testing.T) {
	e, _, mb := signingEnv(t)
	owner := e.user("olga", false, "user")
	oc := e.client()
	must(t, oc.signin("olga", pw), 200)
	doc := e.textPDF(files.User{ID: owner.ID, Username: "olga"}, "/Many.pdf", "Many")
	var signers, fields []any
	for i := 0; i < 19; i++ {
		signers = append(signers, map[string]any{"name": fmt.Sprintf("Signer %d", i), "email": fmt.Sprintf("s%d@example.org", i), "verify": "link"})
		fields = append(fields, map[string]any{"signer": i, "kind": "signature", "box": map[string]any{"page": 1, "x": 20, "y": 20 + 30*i, "w": 100, "h": 20}})
	}
	r := must(t, oc.do("POST", "/api/v1/signing/requests", map[string]any{"fileId": doc.ID, "ordered": false, "signers": signers, "fields": fields}), 200)
	url := fmt.Sprintf("/api/v1/signing/requests/%d/signers", int64(r.body["id"].(float64)))
	add := func(n int) resp {
		return oc.do("POST", url, map[string]any{"signer": map[string]any{"name": fmt.Sprintf("Late %d", n), "email": fmt.Sprintf("late%d@example.org", n), "verify": "link"},
			"position": 1, "fields": []any{map[string]any{"signer": 0, "kind": "signature", "box": map[string]any{"page": 1, "x": 300, "y": 20 + 30*n, "w": 100, "h": 20}}}})
	}
	r = must(t, add(1), 200)
	// All at once: the position is ignored; the late signer is last and may sign now.
	got := r.body["signers"].([]any)
	if lastS := got[len(got)-1].(map[string]any); lastS["name"] != "Late 1" || lastS["status"] != "pending" || lastS["position"] != float64(20) {
		t.Fatalf("late signer in a parallel request: %v", lastS)
	}
	mb.to(t, "late1@example.org", "to sign")
	must(t, add(2), 422)
}

// TestSigningPlaceholders: a signer not known when the request is sent.
// Their fields of every kind go into the document with everyone's; the
// request waits at them in the order; the owner (only) names the person
// after the first signature, who fills their text fields and signs on top
// of it, and every signature stays valid (Hearth's check, pyHanko's change
// analysis, four VALID at the end).
func TestSigningPlaceholders(t *testing.T) {
	e, pki, mb := signingEnv(t)
	owner := e.user("olga", false, "user")
	e.user("bob", false, "user")
	oc, bc, anon := e.client(), e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	must(t, bc.signin("bob", pw), 200)
	fu := files.User{ID: owner.ID, Username: "olga"}
	doc := e.textPDF(fu, "/Joint.pdf", "A joint paper")
	box := func(x, y, w, h float64) map[string]any {
		return map[string]any{"page": 1, "x": x, "y": y, "w": w, "h": h}
	}
	field := func(signer int, kind string, x, y float64) map[string]any {
		return map[string]any{"signer": signer, "kind": kind, "box": box(x, y, 140, 30), "label": "Affiliation"}
	}
	signers := []any{
		map[string]any{"name": "Ann First", "email": "ann@example.org", "verify": "link"},
		map[string]any{"placeholder": true, "name": "Co-author"},
		map[string]any{"name": "Ben Third", "email": "ben@example.org", "verify": "link"},
	}
	fields := []any{field(0, "signature", 40, 450),
		field(1, "signature", 40, 520), field(1, "text", 200, 520), field(1, "date", 360, 520), field(1, "initials", 40, 570), field(1, "name", 200, 570),
		field(2, "signature", 40, 640)}
	// Somebody must be named.
	must(t, oc.do("POST", "/api/v1/signing/requests", map[string]any{"fileId": doc.ID, "ordered": true,
		"signers": []any{map[string]any{"placeholder": true}}, "fields": []any{field(0, "signature", 40, 450)}}), 422)
	r := must(t, oc.do("POST", "/api/v1/signing/requests", map[string]any{"fileId": doc.ID, "ordered": true, "signers": signers, "fields": fields}), 200)
	id := int64(r.body["id"].(float64))
	byName := func(body map[string]any, name string) map[string]any {
		for _, s := range body["signers"].([]any) {
			if m := s.(map[string]any); m["name"] == name {
				return m
			}
		}
		t.Fatalf("no signer %s: %v", name, body["signers"])
		return nil
	}
	tok := func(m map[string]any) string { l := m["link"].(string); return l[strings.LastIndex(l, "/")+1:] }
	ph := byName(r.body, "Co-author")
	if ph["status"] != "unassigned" || ph["link"] != nil {
		t.Fatalf("the placeholder: %v", ph)
	}
	if byName(r.body, "Ann First")["status"] != "pending" || byName(r.body, "Ben Third")["status"] != "waiting" {
		t.Fatalf("turns at sending: %s", r.raw)
	}
	phID := int64(ph["id"].(float64))
	assignURL := fmt.Sprintf("/api/v1/signing/requests/%d/signers/%d/assign", id, phID)
	carol := map[string]any{"name": "Carol Coauthor", "email": "carol@example.org", "verify": "link"}

	// Ann signs; the request then waits at the placeholder.
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly) // still today west of here
	sign := func(c *client, tk string, values map[string]string) resp {
		must(t, c.do("POST", "/api/v1/sign/"+tk+"/consent", nil), 200)
		body := map[string]any{"source": "drawn", "signature": signaturePNG(), "today": yesterday}
		if values != nil {
			body["values"] = values
		}
		return must(t, c.do("POST", "/api/v1/sign/"+tk+"/sign", body), 200)
	}
	annTok := tok(byName(r.body, "Ann First"))
	sign(anon, annTok, nil)
	r = must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	if byName(r.body, "Ben Third")["status"] != "waiting" || r.body["status"] != "active" {
		t.Fatalf("after Ann, with the placeholder unnamed: %s", r.raw)
	}

	// Only the owner names; only a placeholder; nobody twice.
	must(t, bc.do("POST", assignURL, carol), 404)
	must(t, oc.do("POST", fmt.Sprintf("/api/v1/signing/requests/%d/signers/%d/assign", id, int64(byName(r.body, "Ben Third")["id"].(float64))), carol), 409)
	must(t, oc.do("POST", assignURL, map[string]any{"name": "Ann Again", "email": "ann@example.org", "verify": "link"}), 422)
	r = must(t, oc.do("POST", assignURL, carol), 200)
	c := byName(r.body, "Carol Coauthor")
	if c["status"] != "pending" || int64(c["id"].(float64)) != phID {
		t.Fatalf("Carol after naming: %v", c)
	}
	mb.to(t, "carol@example.org", "to sign")
	var assigned string
	for _, ev := range r.body["events"].([]any) {
		if m := ev.(map[string]any); m["kind"] == "signer_assigned" {
			assigned = fmt.Sprintf("%v: %v", m["actor"], m["detail"])
		}
	}
	if !strings.Contains(assigned, `2. Carol Coauthor <carol@example.org>, was "Co-author": link`) {
		t.Fatalf("signer_assigned: %q", assigned)
	}

	// Carol fills her text field and signs on top of Ann's signature.
	v := must(t, anon.do("GET", "/api/v1/sign/"+tok(c), nil), 200)
	var textID string
	n := 0
	for _, f := range v.body["fields"].([]any) {
		m := f.(map[string]any)
		n++
		if m["kind"] == "text" {
			textID = fmt.Sprint(int64(m["id"].(float64)))
		}
	}
	if n != 5 || textID == "" {
		t.Fatalf("Carol's fields: %s", v.raw)
	}
	sign(anon, tok(c), map[string]string{textID: "University of Ibadan"})
	mid := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d/document", id), nil), 200).raw
	hearthValid(t, e, oc, fu, "/mid.pdf", mid, 2)
	roots := [][]byte{hearthRoot(t, oc), pki.CAPEM()}
	pyhanko := exec.Command("docker", "image", "inspect", pdftest.PyHankoImage).Run() == nil
	if pyhanko {
		out, _ := pdftest.PyHankoTrusting(t, roots, mid, false)
		if strings.Count(out, "The signature is cryptographically sound.") != 2 ||
			strings.Count(out, "All modifications relate to signing and form filling operations, and they appear to be compatible") < 1 {
			t.Fatalf("pyHanko after Carol:\n%s", out)
		}
	} else {
		t.Logf("the %s image is missing: pyHanko's checks are left out", pdftest.PyHankoImage)
	}

	// Ben last: completed, three signatures valid, Carol's answer kept.
	r = must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	if done := sign(anon, tok(byName(r.body, "Ben Third")), nil); done.body["status"] != "completed" {
		t.Fatalf("after Ben: %s", done.raw)
	}
	final := e.readFile(fu, "/Joint (signed).pdf")
	hearthValid(t, e, oc, fu, "/joint-copy.pdf", final, 3)
	if pyhanko {
		if out, ok := pdftest.PyHankoTrusting(t, roots, final, true); !ok || strings.Count(out, "judged VALID") != 3 {
			t.Fatalf("pyHanko on the final file:\n%s", out)
		}
	}
	r = must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
	if !strings.Contains(string(r.raw), `"value":"University of Ibadan"`) {
		t.Error("Carol's answer was not kept")
	}
	if !strings.Contains(string(r.raw), `"value":"`+yesterday+`"`) {
		t.Error("the date field has not the day where Carol is")
	}
}

// TestSigningPlaceholderRemoveFinish: a placeholder removed, and a request
// finished without the rest once everyone named has signed; the empty
// fields stay in the document and the signature stays valid.
func TestSigningPlaceholderRemoveFinish(t *testing.T) {
	e, pki, _ := signingEnv(t)
	owner := e.user("olga", false, "user")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	fu := files.User{ID: owner.ID, Username: "olga"}
	doc := e.textPDF(fu, "/Rest.pdf", "Rest")
	sigAt := func(signer int, y float64) map[string]any {
		return map[string]any{"signer": signer, "kind": "signature", "box": map[string]any{"page": 1, "x": 40, "y": y, "w": 150, "h": 40}}
	}
	r := must(t, oc.do("POST", "/api/v1/signing/requests", map[string]any{"fileId": doc.ID, "ordered": false,
		"signers": []any{map[string]any{"name": "Ann First", "email": "ann@example.org", "verify": "link"}, map[string]any{"placeholder": true}, map[string]any{"placeholder": true}},
		"fields":  []any{sigAt(0, 400), sigAt(1, 460), sigAt(2, 520), map[string]any{"signer": 2, "kind": "text", "box": map[string]any{"page": 1, "x": 220, "y": 520, "w": 150, "h": 30}}}}), 200)
	id := int64(r.body["id"].(float64))
	var ann string
	var phs []int64
	for _, s := range r.body["signers"].([]any) {
		m := s.(map[string]any)
		if m["status"] == "unassigned" {
			phs = append(phs, int64(m["id"].(float64)))
		} else {
			l := m["link"].(string)
			ann = l[strings.LastIndex(l, "/")+1:]
		}
	}
	if len(phs) != 2 || byLabel(r.body, "Signer 2") == nil || byLabel(r.body, "Signer 3") == nil {
		t.Fatalf("placeholders: %s", r.raw)
	}
	finish := fmt.Sprintf("/api/v1/signing/requests/%d/finish", id)
	// Not while someone named still has to sign.
	must(t, oc.do("POST", finish, nil), 409)
	r = must(t, oc.do("DELETE", fmt.Sprintf("/api/v1/signing/requests/%d/signers/%d", id, phs[0]), nil), 200)
	if len(r.body["signers"].([]any)) != 2 {
		t.Fatalf("after removing one: %s", r.raw)
	}
	must(t, oc.do("DELETE", fmt.Sprintf("/api/v1/signing/requests/%d/signers/%d", id, phs[0]), nil), 404)
	must(t, anon.do("POST", "/api/v1/sign/"+ann+"/consent", nil), 200)
	done := must(t, anon.do("POST", "/api/v1/sign/"+ann+"/sign", map[string]any{"source": "drawn", "signature": signaturePNG()}), 200)
	if done.body["status"] != "active" {
		t.Fatalf("completed with a placeholder left: %s", done.raw)
	}
	r = must(t, oc.do("POST", finish, nil), 200)
	if r.body["status"] != "completed" {
		t.Fatalf("after Finish without the rest: %s", r.raw)
	}
	kinds := 0
	for _, ev := range r.body["events"].([]any) {
		if m := ev.(map[string]any); m["kind"] == "placeholder_removed" && strings.Contains(m["detail"].(string), "stay in the document, empty") {
			kinds++
		}
	}
	if kinds != 2 {
		t.Errorf("placeholder_removed events: %d", kinds)
	}
	final := e.readFile(fu, "/Rest (signed).pdf")
	hearthValid(t, e, oc, fu, "/rest-copy.pdf", final, 1)
	if exec.Command("docker", "image", "inspect", pdftest.PyHankoImage).Run() == nil {
		if out, ok := pdftest.PyHankoTrusting(t, [][]byte{hearthRoot(t, oc), pki.CAPEM()}, final, true); !ok || strings.Count(out, "judged VALID") != 1 {
			t.Fatalf("pyHanko on the finished file:\n%s", out)
		}
	}
	must(t, oc.do("POST", finish, nil), 410)
}

// byLabel is the signer named name in a request's body, or nil.
func byLabel(body map[string]any, name string) map[string]any {
	for _, s := range body["signers"].([]any) {
		if m := s.(map[string]any); m["name"] == name {
			return m
		}
	}
	return nil
}
