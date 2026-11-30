package httpapi_test

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestOfficeRepair: "Repair a copy" through the API. A cut-short .docx
// gets a copy beside it named "(repaired)" with what it lacks listed, the
// original's bytes stay as they were, a second repair takes the next free
// name, an intact file makes no copy, a file that is no document is
// refused plainly, and nobody repairs a file they cannot see.
func TestOfficeRepair(t *testing.T) {
	o := newOfficeEnv(t, false)
	o.user("alice", false, "user")
	o.user("bob", false, "user")
	al, bob := o.client(), o.client()
	must(t, al.signin("alice", pw), 200)
	must(t, bob.signin("bob", pw), 200)

	orig, err := os.ReadFile("../officerepair/testdata/originals/pylib-document.docx")
	if err != nil {
		t.Fatal(err)
	}
	cut := orig[:len(orig)*9/10]
	put := func(name string, b []byte) int64 {
		t.Helper()
		res, body := al.raw("PUT", "/api/v1/files/content?path="+q("/"+name), bytes.NewReader(b), nil)
		if res.StatusCode >= 300 {
			t.Fatalf("upload %s: %d %s", name, res.StatusCode, body)
		}
		st := must(t, al.do("GET", "/api/v1/files/stat?path="+q("/"+name), nil), 200)
		return int64(st.body["id"].(float64))
	}
	report := put("Report.docx", cut)

	r := must(t, al.do("POST", "/api/v1/office/repair", map[string]any{"file": report}), 201)
	file := r.body["file"].(map[string]any)
	if file["name"] != "Report (repaired).docx" || r.body["intact"] != false {
		t.Fatalf("repair: %v", r.body)
	}
	lost := fmt.Sprint(r.body["lost"])
	if !strings.Contains(lost, "1 picture missing") || !strings.Contains(lost, "List numbering missing") {
		t.Fatalf("lost: %v", lost)
	}
	if res, b := al.raw("GET", "/api/v1/files/content?path="+q("/Report.docx"), nil, nil); res.StatusCode != 200 || !bytes.Equal(b, cut) {
		t.Fatalf("the original changed")
	}
	if res, b := al.raw("GET", "/api/v1/files/content?path="+q("/Report (repaired).docx"), nil, nil); res.StatusCode != 200 || !bytes.HasPrefix(b, []byte("PK\x03\x04")) {
		t.Fatalf("the copy: %d", res.StatusCode)
	}
	// Again: the next free name, never over the first copy.
	r = must(t, al.do("POST", "/api/v1/office/repair", map[string]any{"file": report}), 201)
	if name := r.body["file"].(map[string]any)["name"]; name == "Report (repaired).docx" {
		t.Fatalf("second repair wrote over the first: %v", name)
	}

	// Intact: no copy.
	intact := put("Intact.docx", orig)
	r = must(t, al.do("POST", "/api/v1/office/repair", map[string]any{"file": intact}), 201)
	if r.body["intact"] != true || r.body["file"] != nil {
		t.Fatalf("intact: %v", r.body)
	}
	if res, _ := al.raw("GET", "/api/v1/files/content?path="+q("/Intact (repaired).docx"), nil, nil); res.StatusCode != 404 {
		t.Fatalf("an intact file got a copy: %d", res.StatusCode)
	}

	// Not a document at all, and not a kind repaired.
	noise := put("Noise.docx", []byte(strings.Repeat("only words ", 100)))
	if r := must(t, al.do("POST", "/api/v1/office/repair", map[string]any{"file": noise}), 422); r.body["code"] != "repair_nothing" {
		t.Fatalf("noise: %v", r.body)
	}
	text := put("Notes.txt", []byte("hello"))
	must(t, al.do("POST", "/api/v1/office/repair", map[string]any{"file": text}), 422)

	// Someone else's file is not there for bob.
	must(t, bob.do("POST", "/api/v1/office/repair", map[string]any{"file": report}), 404)
}
