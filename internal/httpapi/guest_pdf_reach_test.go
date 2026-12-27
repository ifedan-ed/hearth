package httpapi_test

import (
	"fmt"
	"strings"
	"testing"

	"hearth/internal/files"
)

// A guest given one PDF reaches nothing else of its owner's: not another
// file by its id or path in the PDF tools, the versions or the signing
// pages, nor the owner's signature pictures and requests. After the share
// is withdrawn, not that PDF either.
func TestGuestPDFReachesNothingElse(t *testing.T) {
	e, _, _ := signingEnv(t)
	olga := e.user("olga", false, "user")
	gast := e.user("gast", false, "guest")
	oc, gc := e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	must(t, gc.signin("gast", pw), 200)
	fu := files.User{ID: olga.ID, Username: "olga"}
	shared := e.textPDF(fu, "/Lease.pdf", "Lease agreement").ID
	secret := e.textPDF(fu, "/Secret.pdf", "Quarterly zebra").ID
	note := func(c *client, id int64) resp {
		return c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": info(t, oc, id).body["etag"],
			"ops": []any{map[string]any{"op": "note", "page": 1, "point": []int{100, 100}, "text": "zebra"}}})
	}
	must(t, note(oc, secret), 200)
	version := func(p string) int64 {
		v := must(t, oc.do("GET", "/api/v1/files/versions?path="+q(p), nil), 200).body["versions"].([]any)
		return pnum(v[0].(map[string]any)["id"])
	}
	hidden := version("/Secret.pdf")
	mark := pnum(must(t, oc.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "drawn", "png": signaturePNG()}), 200).body["id"])
	req := pnum(must(t, oc.do("POST", "/api/v1/signing/requests", map[string]any{"fileId": secret, "ordered": false, "remindDays": 0, "expiresDays": 30,
		"signers": []any{map[string]any{"name": "Carol", "email": "carol@example.org", "verify": "link"}},
		"fields":  []any{map[string]any{"signer": 0, "kind": "signature", "box": map[string]any{"page": 1, "x": 60, "y": 600, "w": 180, "h": 50}}}}), 200).body["id"])
	// Not shareTo: it reads the person's files as a member's.
	sh := must(t, oc.do("POST", "/api/v1/shares", map[string]any{"path": "/Lease.pdf", "type": "user", "withId": gast.ID, "permissions": 3}), 201)
	must(t, note(gc, shared), 200) // The shared one is theirs to change.

	type call struct {
		method, path string
		body         any
	}
	etag := func(id int64) any { return info(t, oc, id).body["etag"] }
	box := map[string]any{"page": 1, "x": 60, "y": 600, "w": 180, "h": 50}
	// all is every way in to one PDF by its id.
	all := func(id int64) []call {
		p := fmt.Sprintf("/api/v1/pdf/%d", id)
		tag := etag(id)
		return []call{
			{"GET", p, nil}, {"GET", p + "/fields", nil}, {"GET", p + "/needs", nil}, {"GET", p + "/paragraphs?page=1", nil},
			{"GET", p + "/images?page=1", nil}, {"GET", p + "/background?page=1&paragraph=1&dpi=72", nil}, {"GET", p + "/properties", nil}, {"GET", p + "/blank", nil},
			{"POST", p + "/copy", map[string]any{"etag": tag}},
			{"POST", p + "/edit", map[string]any{"etag": tag, "ops": []any{map[string]any{"op": "rotate", "pages": []int{1}, "degrees": 90}}}},
			{"POST", p + "/extract", map[string]any{"pages": []int{1}}},
			{"POST", p + "/export", map[string]any{"format": "txt"}},
			{"POST", p + "/compress", map[string]any{"etag": tag}},
			{"POST", p + "/repair", map[string]any{"etag": tag}},
			{"POST", p + "/compare", map[string]any{"version": hidden}},
			{"GET", fmt.Sprintf("/api/v1/signing/file?id=%d", id), nil},
			{"GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", id), nil},
			{"POST", "/api/v1/signing/sign", map[string]any{"fileId": id, "box": box, "certificate": "none"}},
			{"GET", fmt.Sprintf("/api/v1/files/by-id/%d", id), nil},
		}
	}
	refused := func(what string, cs []call) {
		t.Helper()
		for _, c := range cs {
			res := gc.do(c.method, c.path, c.body)
			if res.status != 403 && res.status != 404 {
				t.Errorf("%s: %s %s answered %d: %.200s", what, c.method, c.path, res.status, res.raw)
			}
			if strings.Contains(string(res.raw), "zebra") || strings.Contains(string(res.raw), "Secret") {
				t.Errorf("%s: %s %s tells of the hidden file: %.200s", what, c.method, c.path, res.raw)
			}
		}
	}
	p := fmt.Sprintf("/api/v1/pdf/%d", shared)
	refused("another file of the owner", append(all(secret),
		// Drawn in through the PDF they may change.
		call{"POST", p + "/edit", map[string]any{"etag": etag(shared), "ops": []any{map[string]any{"op": "insert", "file": secret, "at": 1}}}},
		call{"POST", p + "/edit", map[string]any{"etag": etag(shared), "ops": []any{map[string]any{"op": "attach", "file": secret, "name": "Notes.pdf"}}}},
		call{"POST", p + "/compare", map[string]any{"other": secret}},
		call{"POST", p + "/compare", map[string]any{"version": hidden}},
		call{"POST", "/api/v1/pdf/merge", map[string]any{"files": []int64{shared, secret}, "folder": "/", "name": "Both"}},
		// Versions and contents, by path and by a version's number.
		call{"GET", "/api/v1/files/versions?path=" + q("/Secret.pdf"), nil},
		call{"GET", "/api/v1/files/content?path=" + q("/Secret.pdf"), nil},
		call{"GET", fmt.Sprintf("/api/v1/files/versions/%d/content?path=%s", hidden, q("/Secret.pdf")), nil},
		call{"GET", fmt.Sprintf("/api/v1/files/versions/%d/content?path=%s", hidden, q(fmt.Sprintf("/:shared/%d", pnum(sh.body["id"])))), nil},
		// Signing: the owner's request, and their signature.
		call{"GET", fmt.Sprintf("/api/v1/signing/requests/%d", req), nil},
		call{"GET", fmt.Sprintf("/api/v1/signing/requests/%d/document", req), nil},
		call{"GET", fmt.Sprintf("/api/v1/signing/requests/%d/record", req), nil},
		call{"POST", fmt.Sprintf("/api/v1/signing/requests/%d/cancel", req), nil},
		call{"POST", fmt.Sprintf("/api/v1/signing/requests/%d/remind", req), nil},
		call{"GET", fmt.Sprintf("/api/v1/signing/marks/%d/png", mark), nil},
		call{"POST", "/api/v1/signing/sign", map[string]any{"fileId": shared, "box": box, "certificate": "none", "markId": mark}},
		// No request of one's own on a file that is not theirs to share.
		call{"POST", "/api/v1/signing/requests", map[string]any{"fileId": shared, "ordered": false, "remindDays": 0, "expiresDays": 30,
			"signers": []any{map[string]any{"name": "Carol", "email": "carol@example.org", "verify": "link"}},
			"fields":  []any{map[string]any{"signer": 0, "kind": "signature", "box": box}}}},
	))
	for _, path := range []string{"/api/v1/pdf/recent", "/api/v1/pdf/recent?q=Secret", "/api/v1/signing/requests", "/api/v1/signing/inbox", "/api/v1/signing/marks"} {
		if r := gc.do("GET", path, nil); strings.Contains(string(r.raw), "Secret") || strings.Contains(string(r.raw), fmt.Sprintf(`"id":%d,`, mark)) && strings.HasSuffix(path, "marks") {
			t.Errorf("%s lists what is the owner's: %.300s", path, r.raw)
		}
	}

	must(t, oc.do("DELETE", fmt.Sprintf("/api/v1/shares/%d", pnum(sh.body["id"])), nil), 204)
	hidden = version("/Lease.pdf")
	refused("the PDF once withdrawn", all(shared))
}
