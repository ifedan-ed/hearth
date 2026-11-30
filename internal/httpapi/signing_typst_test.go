package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/files"
	"hearth/internal/pdfengine/pdftest"
	"hearth/internal/users"
)

// The signing record and the production statement set by Typst
// (internal/signing typeset.go): names in any script and names that are
// Typst code come out as the exact text, the record is PDF/A-3 with the
// audit trail attached byte for byte, and its seal and trail still check.
// And the closing work, failing after the last signature, is finished by
// its job: the signer is not told of the failure and the request gets
// its record and copies.
func TestSigningRecordTypstHostileNamesAndRetry(t *testing.T) {
	e, pki, _ := signingEnv(t)
	// The sender's name is in Arabic, Chinese, Yoruba and Typst markup: it
	// is in the record (sent by, the trail's actor) and the statement.
	// The signers' names stay Latin: the PDF engine's visible signature
	// draws only Western European letters so far (docs/todo.md).
	ownerName := `张伟 أحمد Adébáyọ̀ #set text(red) [x]`
	owner, err := e.app.Users.Create(context.Background(), audit.Actor{Name: "test"}, users.NewUser{Username: "olga", Password: pw,
		DisplayName: ownerName, Kind: "user"})
	if err != nil {
		t.Fatal(err)
	}
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	fu := files.User{ID: owner.ID, Username: "olga"}
	// The file name is Typst markup and Arabic; so are the signers' names.
	docName := `عقد #set page(width: 1pt) [x] "q"`
	doc := e.textPDF(fu, "/"+docName+".pdf", "Agreement\n\nSigned below.")
	names := []string{
		`Ann #import "x": * ] [ $x$ <l> @r #panic("y")`,
		"Verylong " + strings.Repeat("Verylongname", 12),
	}
	req := map[string]any{"fileId": doc.ID, "ordered": false,
		"signers": []any{
			map[string]any{"name": names[0], "email": "a@example.org", "verify": "link"},
			map[string]any{"name": names[1], "email": "b@example.org", "verify": "link"},
		},
		"fields": []any{
			map[string]any{"signer": 0, "kind": "signature", "box": map[string]any{"page": 1, "x": 60, "y": 600, "w": 180, "h": 50}},
			map[string]any{"signer": 1, "kind": "signature", "box": map[string]any{"page": 1, "x": 320, "y": 600, "w": 180, "h": 50}},
		}}
	r := must(t, oc.do("POST", "/api/v1/signing/requests", req), 200)
	id := int64(r.body["id"].(float64))
	tok := func(i int) string {
		l := r.body["signers"].([]any)[i].(map[string]any)["link"].(string)
		return l[strings.LastIndex(l, "/")+1:]
	}
	sign := func(i int) resp {
		must(t, anon.do("POST", "/api/v1/sign/"+tok(i)+"/consent", nil), 200)
		return must(t, anon.do("POST", "/api/v1/sign/"+tok(i)+"/sign", map[string]any{"source": "typed", "signature": signaturePNG()}), 200)
	}
	sign(0)

	// Typst goes away: the last signature is still made and kept, and the
	// signer sees no error; the record and copies wait for the job.
	ty := e.app.Signing.Typst()
	e.app.Signing.SetTypst(nil)
	sign(1)
	un, err := e.app.Signing.Unfinished(context.Background())
	if err != nil || len(un) != 1 || un[0].ID != id || un[0].Missing != "record and copies" {
		t.Fatalf("unfinished after the failure: %+v %v", un, err)
	}
	var queued int
	if err := e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM jobs WHERE kind = 'signing.finish' AND state IN ('pending', 'running')").Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("finish jobs queued: %d %v", queued, err)
	}
	// Typst back: the job finishes the request by itself.
	e.app.Signing.SetTypst(ty)
	var full resp
	for deadline := time.Now().Add(90 * time.Second); ; time.Sleep(time.Second) {
		full = must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d", id), nil), 200)
		if full.body["certificatePath"] != "" && full.body["certificatePath"] != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the job did not finish the request: %s", full.raw)
		}
	}
	if un, _ := e.app.Signing.Unfinished(context.Background()); len(un) != 0 {
		t.Fatalf("still unfinished: %+v", un)
	}
	if tr := full.body["trail"].(map[string]any); tr["intact"] != true {
		t.Errorf("trail not intact: %v", tr)
	}

	// The record: PDF/A-3, every name as typed, the trail attached.
	rec := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d/record", id), nil), 200).raw
	if !bytes.Contains(rec, []byte("<pdfaid:part>3</pdfaid:part>")) || !bytes.Contains(rec, []byte("/AFRelationship /Data")) {
		t.Error("the record is not PDF/A-3 with the trail as associated data")
	}
	st := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/requests/%d/statement", id), nil), 200).raw
	if out := os.Getenv("RECORD_OUT"); out != "" {
		// For a look and for veraPDF: the sealed record and the statement.
		_ = os.WriteFile(out+"/sealed-record.pdf", rec, 0o644)
		_ = os.WriteFile(out+"/statement.pdf", st, 0o644)
	}
	if !bytes.Contains(st, []byte("<pdfaid:part>3</pdfaid:part>")) {
		t.Error("the statement is not PDF/A-3")
	}
	if _, err := exec.LookPath("pdftotext"); err == nil {
		for what, pdf := range map[string][]byte{"record": rec, "statement": st} {
			cmd := exec.Command("pdftotext", "-raw", "-", "-")
			cmd.Stdin = bytes.NewReader(pdf)
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			text := strings.Join(strings.Fields(string(out)), " ")
			want := []string{docName, ownerName}
			if what == "record" {
				want = append(want, names...)
			}
			for _, w := range want {
				// Right-to-left runs come out of pdftotext in display order;
				// the Latin, CJK and markup parts must be exact.
				// Spaces out: a long name wraps over lines.
				flat := strings.ReplaceAll(text, " ", "")
				for _, part := range strings.Fields(w) {
					if isLTR(part) && !strings.Contains(flat, part) {
						t.Errorf("%s lacks %q", what, part)
					}
				}
			}
		}
	}
	// Hearth's own check of the sealed copy saved for the sender: its
	// signatures valid and the attached trail intact.
	n, err := e.app.Files.Stat(context.Background(), fu, full.body["certificatePath"].(string))
	if err != nil {
		t.Fatal(err)
	}
	v := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", n.ID), nil), 200)
	tr, _ := v.body["trail"].(map[string]any)
	if tr == nil || tr["intact"] != true {
		t.Fatalf("verify of the record: %s", v.raw)
	}
	sigs := v.body["signatures"].([]any)
	if len(sigs) == 0 {
		t.Fatal("the record has no seal")
	}
	for _, sg := range sigs {
		// Intact; "unknown" only because the test timestamp authority's
		// root is not in Verify's trust list. pyHanko, trusting both test
		// roots, judges the whole record below.
		if m := sg.(map[string]any); m["status"] == "invalid" {
			t.Errorf("record's seal invalid: %v", m)
		}
	}
	if out, ok := pdftest.PyHankoTrusting(t, [][]byte{hearthRoot(t, oc), pki.CAPEM()}, rec, true); !ok {
		t.Fatalf("pyHanko on the Typst record:\n%s", out)
	}
}

// isLTR says whether s has no right-to-left letters (Arabic, Hebrew).
func isLTR(s string) bool {
	for _, r := range s {
		if (r >= 0x0590 && r <= 0x08FF) || (r >= 0xFB1D && r <= 0xFEFF) {
			return false
		}
	}
	return true
}
