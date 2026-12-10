package httpapi_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"

	"hearth/internal/files"
	"hearth/internal/pdfengine/pdftest"
)

// streamsText is every stream of a PDF, inflated where it is Flate
// (appearance streams are), joined: what a check for words drawn on the
// page reads, since a signature's box is a form XObject's content, not
// page text a text extractor returns.
func streamsText(pdf []byte) string {
	var b strings.Builder
	re := regexp.MustCompile(`stream\r?\n`)
	for _, loc := range re.FindAllIndex(pdf, -1) {
		start := loc[1]
		end := bytes.Index(pdf[start:], []byte("endstream"))
		if end < 0 {
			continue
		}
		raw := pdf[start : start+end]
		if zr, err := zlib.NewReader(bytes.NewReader(raw)); err == nil {
			out, _ := io.ReadAll(zr)
			b.Write(out)
		} else {
			b.Write(raw)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// The words a visible certificate signature draws besides the picture.
var detailWords = []string{"(Digitally signed by)", "(Date: "}

// Signing yourself with "Show name and date" off: the box holds the
// picture alone, and the signature is as valid as before (pyHanko,
// timestamp and long-term validation data included), its signer and time
// still in the signature. On (the default), the words are there.
func TestSigningYourselfWithoutNameAndDate(t *testing.T) {
	e, pki, _ := signingEnv(t)
	ann := e.user("ann", false, "user")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	fu := files.User{ID: ann.ID, Username: "ann"}
	must(t, c.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "drawn", "png": signaturePNG()}), 200)
	must(t, c.do("POST", "/api/v1/signing/certificates/hearth", nil), 200)
	roots := [][]byte{hearthRoot(t, c), pki.CAPEM()}
	box := map[string]any{"page": 1, "x": 300, "y": 600, "w": 200, "h": 60}
	var files [][]byte

	for _, hide := range []bool{true, false} {
		name := fmt.Sprintf("/Form %v.pdf", hide)
		doc := e.textPDF(fu, name, "Authors' statement\nSignature: ..........")
		body := map[string]any{"fileId": doc.ID, "certificate": "hearth", "box": box}
		if hide {
			body["hideDetails"] = true
		}
		r := must(t, c.do("POST", "/api/v1/signing/sign", body), 200)
		if r.body["level"] != "B-LT" {
			t.Fatalf("level = %v", r.body["level"])
		}
		signed := e.readFile(fu, name)
		drawn := streamsText(signed)
		for _, w := range detailWords {
			if hide && strings.Contains(drawn, w) {
				t.Errorf("name and date off, yet the box draws %q", w)
			}
			if !hide && !strings.Contains(drawn, w) {
				t.Errorf("name and date on (the default), yet the box lacks %q", w)
			}
		}
		// The picture is drawn either way.
		if !strings.Contains(drawn, "/Im1 Do") {
			t.Errorf("hide=%v: the signature's picture is not drawn", hide)
		}
		// Hearth's own check: valid, timestamped, with validation data.
		v := must(t, c.do("GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", doc.ID), nil), 200)
		if s := v.body["signatures"].([]any)[0].(map[string]any); s["status"] != "valid" || s["level"] != "B-LT" {
			t.Fatalf("hide=%v: verify: %s", hide, v.raw)
		}
		files = append(files, signed)
	}
	// An independent validator, last (it skips where its image is missing).
	for i, signed := range files {
		out, ok := pdftest.PyHankoTrusting(t, roots, signed, true)
		if !ok {
			t.Fatalf("file %d: pyHanko refused it:\n%s", i, out)
		}
		for _, want := range []string{"The TSA certificate is trusted", "The signature is cryptographically sound"} {
			if !strings.Contains(out, want) {
				t.Errorf("file %d: pyHanko's report lacks %q:\n%s", i, want, out)
			}
		}
	}
}

// A signer of a request with the switch off: their signature fields show
// the picture alone, and the finished file validates.
func TestSigningRequestWithoutNameAndDate(t *testing.T) {
	e, pki, _ := signingEnv(t)
	owner := e.user("olga", false, "user")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olga", pw), 200)
	fu := files.User{ID: owner.ID, Username: "olga"}
	doc := e.textPDF(fu, "/Statement.pdf", "Authors' statement\nSignature: ..........")
	req := map[string]any{"fileId": doc.ID, "ordered": false, "expiresDays": 30,
		"signers": []any{map[string]any{"name": "Carol Outside", "email": "carol@example.org", "verify": "link"}},
		"fields": []any{
			map[string]any{"signer": 0, "kind": "signature", "box": map[string]any{"page": 1, "x": 60, "y": 600, "w": 180, "h": 50}},
			map[string]any{"signer": 0, "kind": "signature", "box": map[string]any{"page": 1, "x": 320, "y": 600, "w": 180, "h": 50}},
		}}
	r := must(t, oc.do("POST", "/api/v1/signing/requests", req), 200)
	link := r.body["signers"].([]any)[0].(map[string]any)["link"].(string)
	tok := link[strings.LastIndex(link, "/")+1:]
	must(t, anon.do("POST", "/api/v1/sign/"+tok+"/consent", nil), 200)
	done := must(t, anon.do("POST", "/api/v1/sign/"+tok+"/sign", map[string]any{"source": "drawn", "signature": signaturePNG(), "hideDetails": true}), 200)
	if done.body["status"] != "completed" {
		t.Fatalf("after signing: %s", done.raw)
	}
	final := e.readFile(fu, "/Statement (signed).pdf")
	drawn := streamsText(final)
	for _, w := range detailWords {
		if strings.Contains(drawn, w) {
			t.Errorf("name and date off, yet a field draws %q", w)
		}
	}
	if strings.Count(drawn, "/Im1 Do") < 2 {
		t.Errorf("the two fields do not both draw the picture")
	}
	n, err := e.app.Files.Stat(context.Background(), fu, "/Statement (signed).pdf")
	if err != nil {
		t.Fatal(err)
	}
	v := must(t, oc.do("GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", n.ID), nil), 200)
	// The two signatures valid (the archive timestamp after them is the
	// test authority's, which Hearth does not trust: not looked at here).
	valid := 0
	for _, sg := range v.body["signatures"].([]any) {
		m := sg.(map[string]any)
		if m["docTimestamp"] == true {
			continue
		}
		if m["status"] != "valid" {
			t.Fatalf("verify: %s", v.raw)
		}
		valid++
	}
	if valid != 2 {
		t.Fatalf("verify: %d signatures, want 2: %s", valid, v.raw)
	}
	out, ok := pdftest.PyHankoTrusting(t, [][]byte{hearthRoot(t, oc), pki.CAPEM()}, final, true)
	if !ok || strings.Count(out, "judged VALID") != 2 || !strings.Contains(out, "Carol Outside") {
		t.Fatalf("pyHanko on the signed request:\n%s", out)
	}
}
