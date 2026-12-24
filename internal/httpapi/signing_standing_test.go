package httpapi_test

import (
	"fmt"
	"strings"
	"testing"

	"hearth/internal/files"
)

// openRequest writes an open request of sender's for a file, with a signer
// whose turn it is and a placeholder, without the PDF engine.
func openRequest(t *testing.T, e *env, sender, file int64) (id, placeholder int64) {
	t.Helper()
	if err := e.app.Pool.QueryRow(t.Context(), `INSERT INTO sign_requests (owner_id, file_id, folder, name, status, doc, doc_sha256, original_sha256, sent_at)
		VALUES ($1, $2, '/', 'Lease', 'active', 'x', 'x', 'x', now()) RETURNING id`, sender, file).Scan(&id); err != nil {
		t.Fatal(err)
	}
	add := func(position int, name, email, status string) (signer int64) {
		if err := e.app.Pool.QueryRow(t.Context(), `INSERT INTO sign_signers (request_id, position, name, email, status, token_hash)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`, id, position, name, email, status, []byte(fmt.Sprintf("%d/%s", id, name))).Scan(&signer); err != nil {
			t.Fatal(err)
		}
		return signer
	}
	add(1, "Ann", "ann@hearth.test", "pending")
	return id, add(2, "Signer 2", "", "unassigned")
}

// Whoever loses the right to share a file sends it to nobody more, also
// through a request made before; the file's owner sees that request and
// can end it.
func TestSigningAfterShareEnds(t *testing.T) {
	e := newEnv(t)
	olga, sam := e.user("olga", false, "user"), e.user("sam", false, "user")
	e.user("eve", false, "user")
	oc, sc, ec := e.client(), e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	must(t, sc.signin("sam", pw), 200)
	must(t, ec.signin("eve", pw), 200)
	fu := files.User{ID: olga.ID, Username: "olga"}
	doc, _, err := e.app.Files.Write(t.Context(), fu, "/Lease.pdf", strings.NewReader("%PDF-1.4"), 8, files.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	share := shareTo(t, oc, map[string]any{"path": "/Lease.pdf", "type": "user", "withId": sam.ID, "permissions": 17})
	id, placeholder := openRequest(t, e, sam.ID, doc.ID)
	r := fmt.Sprintf("/api/v1/signing/requests/%d", id)
	must(t, sc.do("POST", r+"/remind", nil), 200)

	must(t, oc.do("DELETE", "/api/v1/shares/"+itoa(num(t, share.body, "id")), nil), 204)
	carol := map[string]any{"name": "Carol", "email": "carol@hearth.test", "verify": "link"}
	must(t, sc.do("POST", r+"/signers", map[string]any{"signer": carol, "fields": []any{
		map[string]any{"signer": 0, "kind": "signature", "box": map[string]any{"page": 1, "x": 60, "y": 600, "w": 180, "h": 50}}}}), 403)
	must(t, sc.do("POST", fmt.Sprintf("%s/signers/%d/assign", r, placeholder), carol), 403)
	must(t, sc.do("POST", r+"/remind", nil), 403)

	// Olga sees it, and nothing of its signers; Eve has no part in it.
	on := func(c *client) []any {
		t.Helper()
		return list(must(t, c.do("GET", "/api/v1/signing/requests", nil), 200), "onYourFiles")
	}
	if got := on(oc); len(got) != 1 || obj(got[0])["sender"] != "sam" || obj(got[0])["file"] != "Lease.pdf" {
		t.Fatalf("on Olga's files: %v", got)
	}
	if got := on(ec); len(got) != 0 {
		t.Fatalf("on Eve's files: %v", got)
	}
	must(t, oc.do("GET", r, nil), 404)
	must(t, ec.do("POST", r+"/cancel", nil), 404)
	if c := must(t, oc.do("POST", r+"/cancel", nil), 200); c.body["status"] != "cancelled" || strings.Contains(string(c.raw), "/sign/") {
		t.Fatalf("cancelled: %s", c.raw)
	}
	if got := on(oc); len(got) != 0 {
		t.Fatalf("still on Olga's files: %v", got)
	}
}
