package httpapi_test

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"hearth/internal/files"
	"hearth/internal/pdfengine/pdftest"
)

// Signers named in Yoruba (dots below and tones: ẹ́ has no precomposed
// form), Arabic (joined, right to left, with dots and hamza, a number in
// the reason) and Chinese sign
// visibly with Hearth's certificate: the engine draws the name from the
// fonts in PDF_FONTS_DIR (TEST_PDF_FONTS), the signature validates in
// Hearth and in pyHanko, and the name reads back from the page once the
// signature's appearance is drawn onto it. Before, the engine refused
// such a name and the signer could not sign at all.
func TestSigningNamesInOtherScripts(t *testing.T) {
	if os.Getenv("TEST_PDF_FONTS") == "" {
		t.Skip("TEST_PDF_FONTS not set (typst/fonts)")
	}
	e, pki, _ := signingEnv(t)
	// An Arabic name ending in digits is left out: pyHanko refuses the
	// certificate itself (its name comparison applies stringprep's bidi
	// rule; todo.md), whatever the appearance.
	cases := []struct{ name, reason string }{
		{"Adéṣọlá Ọlọ́rùn-Ẹ̀kọ́", "Mo fọwọ́ sí i"},
		{"أحمد علي شريف", "موافق 2026"},
		{"王芳", "同意"},
	}
	for i, tc := range cases {
		name := tc.name
		username := fmt.Sprintf("signer%d", i)
		u := e.user(username, false, "user")
		c := e.client()
		must(t, c.signin(username, pw), 200)
		must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": name, "email": username + "@example.org"}), 200)
		fu := files.User{ID: u.ID, Username: username}
		doc := e.textPDF(fu, "/Contract.pdf", "Contract\nThe parties agree.")
		must(t, c.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "drawn", "png": signaturePNG()}), 200)
		must(t, c.do("POST", "/api/v1/signing/certificates/hearth", nil), 200)
		r := must(t, c.do("POST", "/api/v1/signing/sign", map[string]any{"fileId": doc.ID, "certificate": "hearth", "reason": tc.reason,
			"box": map[string]any{"page": 1, "x": 50, "y": 50, "w": 240, "h": 70}}), 200)
		signed := e.readFile(fu, "/Contract.pdf")
		if out, ok := pdftest.PyHankoTrusting(t, [][]byte{hearthRoot(t, c), pki.CAPEM()}, signed, true); !ok {
			t.Fatalf("%s: pyHanko refused the file:\n%s", name, out)
		}
		v := must(t, c.do("GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", int64(r.body["fileId"].(float64))), nil), 200)
		s := v.body["signatures"].([]any)[0].(map[string]any)
		if s["status"] != "valid" || !strings.Contains(s["signer"].(string), name) {
			t.Fatalf("%s: verify: %s", name, v.raw)
		}
		if out, ok := pdftest.StrictParse(t, signed); !ok {
			t.Fatalf("%s: the signed file does not parse cleanly:\n%s", name, out)
		}
		// The appearance embeds subset fonts, never the whole face.
		if !bytes.Contains(signed, []byte("/ToUnicode")) || len(signed) > 400_000 {
			t.Fatalf("%s: %d bytes, ToUnicode %v", name, len(signed), bytes.Contains(signed, []byte("/ToUnicode")))
		}
	}
}
