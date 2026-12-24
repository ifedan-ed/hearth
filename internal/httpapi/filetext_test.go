package httpapi_test

import (
	"os"
	"strings"
	"testing"
)

// The words of a Word document, for a viewer without Office: only the
// person's own files, only office documents, and an unreadable one is
// "no text", not a fault.
func TestFileText(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	e.user("ann", false, "user")
	c, other := e.client(), e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, other.signin("ann", pw), 200)
	docx, err := os.ReadFile("../../web/e2e/fixtures/office/picture.docx")
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"Letter.docx": string(docx), "Broken.docx": "not a zip", "note.txt": "words"} {
		if r := c.put("/"+name, body); r.status != 200 {
			t.Fatalf("put %s: %d %s", name, r.status, r.raw)
		}
	}
	const text = "/api/v1/files/text?path=/"
	if got, _ := must(t, c.do("GET", text+"Letter.docx", nil), 200).body["text"].(string); !strings.Contains(got, "A picture to edit.") {
		t.Errorf("text: %q", got)
	}
	for _, name := range []string{"Broken.docx", "note.txt", "missing.docx", ""} {
		must(t, c.do("GET", text+name, nil), 404)
	}
	must(t, other.do("GET", text+"Letter.docx", nil), 404)

	// The test server has no Office, and says so.
	office := must(t, c.do("GET", "/api/v1/office/capabilities", nil), 200).body
	if office["enabled"] != false || office["setUp"] != false {
		t.Errorf("office: %v", office)
	}
}
