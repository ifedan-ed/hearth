package httpapi_test

import (
	"context"
	"fmt"
	"testing"

	"hearth/internal/files"
)

// draftBody is a request screen's state as a draft keeps it: a Hearth
// signer, a second whose address is half typed, a field for each, and an
// unassigned box the analysis found.
func draftBody(message string) map[string]any {
	box := func(x float64) map[string]any { return map[string]any{"page": 1, "x": x, "y": 500, "w": 150, "h": 40} }
	return map[string]any{"ordered": true, "message": message, "expiresDays": 30, "remindDays": 3,
		"signers": []any{
			map[string]any{"placeholder": false, "hearth": true, "username": "bruno", "name": "", "email": "", "verify": "account"},
			map[string]any{"placeholder": false, "hearth": false, "username": "", "name": "Cleo", "email": "cleo@exa", "verify": "link"},
		},
		"fields": []any{
			map[string]any{"signer": 0, "kind": "signature", "box": box(40)},
			map[string]any{"signer": 1, "kind": "date", "box": box(220), "auto": true, "role": "Tenant"},
			map[string]any{"signer": -1, "kind": "signature", "box": box(400), "auto": true},
		}}
}

// TestSigningDrafts: a request saved as a draft comes back exactly as
// left, takes changes, is listed with its document's name, and is sent
// or deleted. A draft reaches nobody: the Hearth person it names sees
// nothing in To sign, cannot read, change or delete it, no mail goes
// out, and no request exists until it is sent; sending removes it.
func TestSigningDrafts(t *testing.T) {
	e, _, mb := signingEnv(t)
	owner := e.user("dana", false, "user")
	e.user("bruno", false, "user")
	oc, bc, anon := e.client(), e.client(), e.client()
	must(t, oc.signin("dana", pw), 200)
	must(t, bc.signin("bruno", pw), 200)
	fu := files.User{ID: owner.ID, Username: "dana"}
	doc := e.textPDF(fu, "/Lease.pdf", "A lease")

	// Save, then read it back as it was left.
	d := must(t, oc.do("POST", "/api/v1/signing/drafts", map[string]any{"fileId": doc.ID, "draft": draftBody("Please sign")}), 200).body
	id := int64(d["id"].(float64))
	url := fmt.Sprintf("/api/v1/signing/drafts/%d", id)
	got := must(t, oc.do("GET", url, nil), 200).body
	if got["name"] != "Lease.pdf" || got["fileId"] != float64(doc.ID) {
		t.Fatalf("draft = %v", got)
	}
	body := got["draft"].(map[string]any)
	fields := body["fields"].([]any)
	signers := body["signers"].([]any)
	if body["message"] != "Please sign" || len(fields) != 3 || len(signers) != 2 ||
		signers[1].(map[string]any)["email"] != "cleo@exa" || signers[0].(map[string]any)["username"] != "bruno" {
		t.Fatalf("draft body = %v", body)
	}
	if f := fields[2].(map[string]any); f["signer"] != float64(-1) || f["auto"] != true {
		t.Fatalf("unassigned box = %v", f)
	}
	if f := fields[1].(map[string]any); f["role"] != "Tenant" || f["kind"] != "date" {
		t.Fatalf("date field = %v", f)
	}

	// A change is saved; a field naming a signer not on the list is not.
	changed := draftBody("Please sign by Friday")
	changed["fields"].([]any)[0].(map[string]any)["box"].(map[string]any)["x"] = 60
	must(t, oc.do("PUT", url, changed), 200)
	got = must(t, oc.do("GET", url, nil), 200).body
	body = got["draft"].(map[string]any)
	if body["message"] != "Please sign by Friday" || body["fields"].([]any)[0].(map[string]any)["box"].(map[string]any)["x"] != float64(60) {
		t.Fatalf("after the change: %v", body)
	}
	bad := draftBody("x")
	bad["fields"].([]any)[0].(map[string]any)["signer"] = 2
	must(t, oc.do("PUT", url, bad), 422)

	// Listed for its owner, without its state.
	list := must(t, oc.do("GET", "/api/v1/signing/drafts", nil), 200).body["drafts"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["name"] != "Lease.pdf" || list[0].(map[string]any)["draft"] != nil || list[0].(map[string]any)["updatedAt"] == nil {
		t.Fatalf("drafts = %v", list)
	}

	// Nobody else reaches it: not the person it names, not a visitor.
	if items := must(t, bc.do("GET", "/api/v1/signing/inbox", nil), 200).body["items"].([]any); len(items) != 0 {
		t.Fatalf("bruno's inbox holds a draft: %v", items)
	}
	if l := must(t, bc.do("GET", "/api/v1/signing/drafts", nil), 200).body["drafts"].([]any); len(l) != 0 {
		t.Fatalf("bruno's drafts = %v", l)
	}
	must(t, bc.do("GET", url, nil), 404)
	must(t, bc.do("PUT", url, changed), 404)
	must(t, bc.do("DELETE", url, nil), 404)
	if r := anon.do("GET", url, nil); r.status != 401 {
		t.Fatalf("a visitor read a draft: %d %s", r.status, r.raw)
	}
	// Another's document cannot be drafted.
	must(t, bc.do("POST", "/api/v1/signing/drafts", map[string]any{"fileId": doc.ID, "draft": draftBody("")}), 404)
	if sent := must(t, oc.do("GET", "/api/v1/signing/requests", nil), 200).body["requests"].([]any); len(sent) != 0 {
		t.Fatalf("a draft made a request: %v", sent)
	}
	var signerRows int
	if err := e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM sign_signers`).Scan(&signerRows); err != nil {
		t.Fatal(err)
	}
	mb.mu.Lock()
	mails := len(mb.msgs)
	mb.mu.Unlock()
	if signerRows != 0 || mails != 0 {
		t.Fatalf("a draft made %d signer rows and %d mails", signerRows, mails)
	}

	// Sent: the request goes out as any other, and the draft is gone.
	sending := map[string]any{"fileId": doc.ID, "ordered": true, "draftId": id,
		"signers": []any{map[string]any{"username": "bruno", "verify": "account"}},
		"fields":  []any{map[string]any{"signer": 0, "kind": "signature", "box": map[string]any{"page": 1, "x": 60, "y": 500, "w": 150, "h": 40}}}}
	r := must(t, oc.do("POST", "/api/v1/signing/requests", sending), 200)
	// Send pressed again after a lost answer: refused, not sent twice.
	must(t, oc.do("POST", "/api/v1/signing/requests", sending), 409)
	if r.body["status"] != "active" {
		t.Fatalf("sent request = %v", r.body)
	}
	must(t, oc.do("GET", url, nil), 404)
	if l := must(t, oc.do("GET", "/api/v1/signing/drafts", nil), 200).body["drafts"].([]any); len(l) != 0 {
		t.Fatalf("drafts after sending = %v", l)
	}
	if items := must(t, bc.do("GET", "/api/v1/signing/inbox", nil), 200).body["items"].([]any); len(items) != 1 {
		t.Fatalf("bruno's inbox after sending = %v", items)
	}

	// Deleted: gone, and a second delete finds nothing.
	d2 := must(t, oc.do("POST", "/api/v1/signing/drafts", map[string]any{"fileId": doc.ID, "draft": draftBody("")}), 200).body
	url2 := fmt.Sprintf("/api/v1/signing/drafts/%d", int64(d2["id"].(float64)))
	must(t, oc.do("DELETE", url2, nil), 204)
	must(t, oc.do("GET", url2, nil), 404)
	must(t, oc.do("DELETE", url2, nil), 404)
}
