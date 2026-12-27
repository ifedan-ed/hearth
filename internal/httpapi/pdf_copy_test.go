package httpapi_test

import (
	"bytes"
	"fmt"
	"testing"
)

// The PDF editor's Save as a copy: a new file next to the PDF, the version
// named and no other, for whoever may read the PDF and add to its folder;
// and what the signing page is told of both rights beforehand.
func TestPDFCopy(t *testing.T) {
	e := pdfEnv(t)
	e.user("olga", false, "user")
	bob := e.user("bob", false, "user")
	gast := e.user("gast", false, "guest")
	oc, bc, gc := e.client(), e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	must(t, bc.signin("bob", pw), 200)
	must(t, gc.signin("gast", pw), 200)
	must(t, oc.do("POST", "/api/v1/files/folder", map[string]any{"path": "/Forms"}), 201)
	id := newPDF(t, oc, "/Forms", "Lease", "Lease agreement")
	first := info(t, oc, id).body["etag"].(string)
	was := download(t, oc, "/Forms/Lease.pdf")
	at := fmt.Sprintf("/api/v1/pdf/%d/copy", id)
	copyOf := func(c *client, etag string, want int) resp {
		t.Helper()
		return must(t, c.do("POST", at, map[string]any{"etag": etag}), want)
	}
	rights := func(c *client, update, create bool) {
		t.Helper()
		f := must(t, c.do("GET", fmt.Sprintf("/api/v1/signing/file?id=%d", id), nil), 200)
		if f.body["canUpdate"] != update || f.body["canCreate"] != create {
			t.Errorf("signing: %s; want canUpdate %v, canCreate %v", f.raw, update, create)
		}
		if d := info(t, c, id); d.body["canEdit"] != update || d.body["canCreate"] != create {
			t.Errorf("pdf: canEdit %v, canCreate %v; want %v, %v", d.body["canEdit"], d.body["canCreate"], update, create)
		}
	}

	rights(oc, true, true)
	for _, name := range []string{"Lease (copy).pdf", "Lease (copy) (2).pdf"} {
		r := copyOf(oc, first, 200)
		if r.body["name"] != name || pnum(r.body["id"]) == id {
			t.Fatalf("copied as %s", r.raw)
		}
		if !bytes.Equal(download(t, oc, "/Forms/"+name), was) {
			t.Errorf("%s is not the PDF's bytes", name)
		}
	}
	if info(t, oc, id).body["etag"] != first || !bytes.Equal(download(t, oc, "/Forms/Lease.pdf"), was) {
		t.Error("the original changed")
	}

	// Changed meanwhile: what is on the screen is not that version.
	must(t, oc.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": first,
		"ops": []any{map[string]any{"op": "note", "page": 1, "point": []int{100, 100}, "text": "changed"}}}), 200)
	copyOf(oc, first, 412)
	now := info(t, oc, id).body["etag"].(string)

	// The one file, to a guest who may change it: nothing beside it.
	// (Not shareTo: it reads the person's files as a member's.)
	must(t, oc.do("POST", "/api/v1/shares", map[string]any{"path": "/Forms/Lease.pdf", "type": "user", "withId": gast.ID, "permissions": 3}), 201)
	rights(gc, true, false)
	copyOf(gc, now, 403)
	// The folder, to read and add to: a signed copy, but none to go on in,
	// as no file there is theirs to change.
	sh := shareTo(t, oc, map[string]any{"path": "/Forms", "type": "user", "withId": bob.ID, "permissions": 5})
	rights(bc, false, true)
	copyOf(bc, now, 403)
	// To read alone: neither.
	must(t, oc.do("PATCH", fmt.Sprintf("/api/v1/shares/%d", pnum(sh.body["id"])), map[string]any{"permissions": 1}), 200)
	rights(bc, false, false)
	copyOf(bc, now, 403)
	// The one file to read, in one's own Files: a copy there.
	letter := newPDF(t, oc, "/", "Letter", "Dear Bob")
	shareTo(t, oc, map[string]any{"path": "/Letter.pdf", "type": "user", "withId": bob.ID, "permissions": 1})
	d := info(t, bc, letter)
	if d.body["canEdit"] != false || d.body["canCopy"] != true {
		t.Errorf("letter: %s", d.raw)
	}
	c := must(t, bc.do("POST", fmt.Sprintf("/api/v1/pdf/%d/copy", letter), map[string]any{"etag": d.body["etag"]}), 200)
	if c.body["path"] != "/Letter (copy).pdf" || c.body["canEdit"] != true {
		t.Errorf("copy: %s", c.raw)
	}
	// Not one's own to see at all.
	must(t, bc.do("POST", "/api/v1/pdf/999999/copy", map[string]any{"etag": now}), 404)
}
