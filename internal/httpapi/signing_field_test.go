package httpapi_test

import (
	"bytes"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/files"
	"hearth/internal/pdfengine"
	"hearth/internal/pdfengine/pdftest"
	"hearth/internal/pdfops/fidelity"
)

// signIn is a self-sign request (POST /signing/sign) for a document's own
// signature field. The box is what installed apps always send; with a
// field it is not used.
func signIn(c *client, id int64, field, certificate string) resp {
	return c.do("POST", "/api/v1/signing/sign", map[string]any{"fileId": id, "certificate": certificate, "field": field, "reason": "Applying",
		"box": map[string]any{"page": 1, "x": 10, "y": 10, "w": 120, "h": 40}})
}

// TestSigningIntoProtectedFormField: a form protected the way Word and
// Acrobat protect one for "commenting, filling in form fields and
// signing" (/P -1052: filling and signing allowed, content changes
// refused) is signed with a certificate in its own signature field. The
// signature fills the field: an update appended to the file, its flags
// unchanged, and pyHanko (no code shared with Hearth's engine), reading
// it as any reader does with no password, finds it intact, valid and
// trusted. A signature put on the page instead is refused, as is a field
// the form has not got or one already signed; a picture only goes into
// the field too.
func TestSigningIntoProtectedFormField(t *testing.T) {
	e, pki, _ := signingEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Forms"}), 201)

	// The form, made here: a text field and a signature field under a
	// parent, so the field's fully qualified name is dotted.
	plain := newPDF(t, c, "/Forms", "Rental", "Rental application\n\nName\n\nSignature")
	etag := info(t, c, plain).body["etag"].(string)
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", plain), map[string]any{"etag": etag, "ops": []map[string]any{
		{"op": "add_field", "page": 1, "type": "text", "rect": []float64{150, 120, 400, 142}, "name": "Name"},
		{"op": "add_field", "page": 1, "type": "signature", "rect": []float64{150, 220, 400, 270}, "name": "Applicant.Signature"},
	}}), 200)
	path := must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/protect", plain),
		map[string]any{"owner": "owner-pw", "changes": "comment-fill-sign", "printing": "high"}), 200).body["path"].(string)
	original := download(t, c, path)
	p, _ := permissionBits(t, original)
	if p != -1052 {
		t.Fatalf("/P %d, want -1052", p)
	}
	id := pnum(must(t, c.do("GET", "/api/v1/files/stat?path="+q(path), nil), 200).body["id"])
	opened := info(t, c, id).body

	must(t, c.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "drawn", "png": signaturePNG()}), 200)
	must(t, c.do("POST", "/api/v1/signing/certificates/hearth", nil), 200)

	// A certificate signature put on the page is a new field: a change of
	// content, which the form refuses, and the file stays as it was.
	r := c.do("POST", "/api/v1/signing/sign", map[string]any{"fileId": id, "certificate": "hearth",
		"box": map[string]any{"page": 1, "x": 300, "y": 600, "w": 200, "h": 60}})
	if r.status != 422 {
		t.Fatalf("a signature on the page of a form that refuses content changes: %d %s", r.status, r.raw)
	}
	if r := signIn(c, id, "Applicant.Nope", "hearth"); r.status != 422 || r.code() != "no_signature_field" {
		t.Fatalf("a field the form has not got: %d %s", r.status, r.raw)
	}
	if !bytes.Equal(download(t, c, path), original) {
		t.Fatal("a refused signature changed the file")
	}

	// Into its own signature field, by its fully qualified name.
	r = must(t, signIn(c, id, "Applicant.Signature", "hearth"), 200)
	if r.body["level"] != "B-LT" || pnum(r.body["fileId"]) != id {
		t.Fatalf("signed: %s", r.raw)
	}
	signed := download(t, c, path)
	if !bytes.HasPrefix(signed, original) {
		t.Fatal("signing rewrote the file instead of appending an update")
	}
	if after, _ := permissionBits(t, signed); after != p {
		t.Fatalf("/P changed from %d to %d", p, after)
	}
	sigs := pdftest.PyHankoSignatures(t, [][]byte{hearthRoot(t, c), pki.CAPEM()}, signed)
	if len(sigs) != 1 || !strings.HasSuffix(sigs[0].Field, "Signature") || !sigs[0].Intact || !sigs[0].Valid || !sigs[0].Trusted || !sigs[0].DocMDPOK {
		t.Fatalf("pyHanko: %+v", sigs)
	}
	if out, ok := pdftest.StrictParse(t, signed); !ok {
		t.Fatalf("qpdf and poppler on the signed form:\n%s", out)
	}
	// Hearth's own reading: the signature valid in its field, the form as
	// restricted as before, nothing left to sign.
	v := must(t, c.do("GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", id), nil), 200)
	if s := v.body["signatures"].([]any); len(s) != 1 || s[0].(map[string]any)["field"] != "Applicant.Signature" || s[0].(map[string]any)["status"] != "valid" {
		t.Fatalf("verify: %s", v.raw)
	}
	again := info(t, c, id).body
	if fmt.Sprint(again["restricted"]) != fmt.Sprint(opened["restricted"]) || again["encrypted"] != true {
		t.Errorf("after signing: restricted %v, was %v", again["restricted"], opened["restricted"])
	}
	// The analysis the apps read says the field is signed for good
	// (digital), so they need not ask the server to find out.
	needs := must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/needs", id), nil), 200)
	if n := needs.body["counts"].(map[string]any); pnum(n["sign"]) != 0 {
		t.Errorf("signed, yet still asked for: %s", needs.raw)
	}
	if s := needs.body["signatures"].([]any); len(s) != 1 || s[0].(map[string]any)["signed"] != true || s[0].(map[string]any)["digital"] != true {
		t.Errorf("the analysis of the signed field: %s", needs.raw)
	}

	// Signed once is signed: a second signature in it is refused.
	if r := signIn(c, id, "Applicant.Signature", "hearth"); r.status != 409 || r.code() != "field_signed" {
		t.Fatalf("an already signed field: %d %s", r.status, r.raw)
	}
	if !bytes.Equal(download(t, c, path), signed) {
		t.Fatal("a refused second signature changed the file")
	}

	// A picture only goes into the field as well, filling it with no
	// digital signature, on a copy of the unsigned form.
	must(t, c.do("PUT", "/api/v1/files/content?path="+q("/Forms/Picture.pdf"), original), 200)
	pid := pnum(must(t, c.do("GET", "/api/v1/files/stat?path="+q("/Forms/Picture.pdf"), nil), 200).body["id"])
	if r := must(t, signIn(c, pid, "Applicant.Signature", "none"), 200); r.body["level"] != "picture" {
		t.Fatalf("picture: %s", r.raw)
	}
	pic := download(t, c, "/Forms/Picture.pdf")
	if after, _ := permissionBits(t, pic); after != p || !bytes.HasPrefix(pic, original) {
		t.Fatalf("the picture: /P %d (was %d), appended %v", after, p, bytes.HasPrefix(pic, original))
	}
	fields := must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/fields", pid), nil), 200)
	if !strings.Contains(string(fields.raw), `"picture":true`) {
		t.Fatalf("the field holds no picture: %s", fields.raw)
	}
	// Signed by hand is signed: the field is read-only for every reader,
	// the analysis says signed (not digital),
	// and neither a second picture (Fill & Sign's sign_field, Sign a PDF)
	// nor a certificate goes in it.
	if !strings.Contains(string(fields.raw), `"read_only":true`) {
		t.Errorf("the field signed by hand is not read-only: %s", fields.raw)
	}
	// Read by pyHanko (no code shared with the engine), with no password.
	if out, _ := pdftest.PyHankoScript(t, map[string][]byte{"doc.pdf": pic}, readOnlyScript); !strings.Contains(out, "Applicant.Signature 1") {
		t.Errorf("pyHanko reads the field's flags as: %s", out)
	}
	needs = must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/needs", pid), nil), 200)
	if s := needs.body["signatures"].([]any); len(s) != 1 || s[0].(map[string]any)["signed"] != true || s[0].(map[string]any)["digital"] != nil {
		t.Errorf("the analysis of the field with a picture: %s", needs.raw)
	}
	for _, cert := range []string{"none", "hearth"} {
		if r := signIn(c, pid, "Applicant.Signature", cert); r.status != 409 || r.code() != "field_signed" || r.body["message"] != "This box is already signed" {
			t.Errorf("signing over the picture (%s): %d %s", cert, r.status, r.raw)
		}
	}
	etag = info(t, c, pid).body["etag"].(string)
	if r := c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", pid), map[string]any{"etag": etag, "ops": []map[string]any{
		{"op": "sign_field", "field": "Applicant.Signature", "png": signaturePNG()}}}); r.status != 409 || r.body["message"] != "This box is already signed" {
		t.Errorf("a second picture by Fill & Sign: %d %s", r.status, r.raw)
	}
	if !bytes.Equal(download(t, c, "/Forms/Picture.pdf"), pic) {
		t.Error("a refused second signature changed the file")
	}
	if r, ok := readElsewhere(t, pic); ok && (r.P != p || !r.Clean) {
		t.Errorf("pikepdf, qpdf and poppler on the picture: /P %d, %s", r.P, r.Said)
	}
}

// readOnlyScript prints each signature field's fully qualified name and
// whether it is read-only (/Ff bit 1, inherited or its own), as pyHanko
// reads the file with no password.
const readOnlyScript = `
from pyhanko.pdf_utils.reader import PdfFileReader
from pyhanko.sign.fields import enumerate_sig_fields
r = PdfFileReader(open('/w/doc.pdf', 'rb'))
if r.encrypted:
    r.decrypt('')
for name, value, ref in enumerate_sig_fields(r, filled_status=None):
    f = ref.get_object()
    ff = 0
    while f is not None:
        if '/Ff' in f:
            ff = int(f['/Ff'])
            break
        f = f.get('/Parent')
        f = f.get_object() if f is not None else None
    print(name, ff & 1)
`

// lockScript signs in.pdf with pyHanko as the landlord, in a new
// signature field Landlord whose lock (FieldMDP, Include) names the
// Tenant field: once the landlord has signed, the tenant's field may not
// change.
const lockScript = `
from pyhanko.sign import signers
from pyhanko.sign.fields import SigFieldSpec, FieldMDPSpec, FieldMDPAction, append_signature_field
from pyhanko.pdf_utils.incremental_writer import IncrementalPdfFileWriter
signer = signers.SimpleSigner.load_pkcs12('/w/id.p12', passphrase=b'pw')
with open('/w/in.pdf', 'rb') as f:
    w = IncrementalPdfFileWriter(f)
    append_signature_field(w, SigFieldSpec(sig_field_name='Landlord', on_page=0, box=(60, 60, 260, 110),
        field_mdp_spec=FieldMDPSpec(FieldMDPAction.INCLUDE, fields=['Tenant'])))
    with open('/w/out.pdf', 'wb') as out:
        signers.sign_pdf(w, signers.PdfSignatureMetadata(field_name='Landlord'), signer=signer, output=out)
print('signed')
`

// TestSigningFieldKeepsEarlierSignatures: a document someone else has
// signed (with pyHanko), their signature locking one field (FieldMDP).
// That field is refused, with a certificate or a picture, and the file
// stays as it was; the landlord's own field is refused as signed; a
// picture in any field is refused (it would break the landlord's
// signature); another field is signed with a certificate, and pyHanko
// finds both signatures intact, valid and trusted, the earlier one
// changed only by form filling it allows.
func TestSigningFieldKeepsEarlierSignatures(t *testing.T) {
	e, pki, _ := signingEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Lease"}), 201)

	plain := newPDF(t, c, "/Lease", "Lease", "Lease\n\nLandlord\n\nTenant\n\nWitness")
	etag := info(t, c, plain).body["etag"].(string)
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", plain), map[string]any{"etag": etag, "ops": []map[string]any{
		{"op": "add_field", "page": 1, "type": "signature", "rect": []float64{150, 220, 400, 270}, "name": "Tenant"},
		{"op": "add_field", "page": 1, "type": "signature", "rect": []float64{150, 320, 400, 370}, "name": "Witness"},
		{"op": "add_field", "page": 1, "type": "signature", "rect": []float64{150, 420, 400, 470}, "name": "Guarantor"},
	}}), 200)
	_, dir := pdftest.PyHankoScript(t, map[string][]byte{"in.pdf": download(t, c, "/Lease/Lease.pdf"),
		"id.p12": pki.Identity(t, "Lee Landlord", "lee@example.org", "pw")}, lockScript)
	locked, err := os.ReadFile(filepath.Join(dir, "out.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(locked, []byte("/FieldMDP")) {
		t.Fatal("pyHanko wrote no FieldMDP lock")
	}
	const path = "/Lease/Lease (landlord).pdf"
	must(t, c.do("PUT", "/api/v1/files/content?path="+q(path), locked), 200)
	id := pnum(must(t, c.do("GET", "/api/v1/files/stat?path="+q(path), nil), 200).body["id"])
	roots := [][]byte{hearthRoot(t, c), pki.CAPEM()}
	if s := pdftest.PyHankoSignatures(t, roots, locked); len(s) != 1 || !s[0].Intact || !s[0].Valid || !s[0].Trusted {
		t.Fatalf("the landlord's signature, before: %+v", s)
	}

	must(t, c.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "drawn", "png": signaturePNG()}), 200)
	must(t, c.do("POST", "/api/v1/signing/certificates/hearth", nil), 200)

	if r := signIn(c, id, "Tenant", "hearth"); r.status != 409 || r.code() != "field_locked" {
		t.Fatalf("the locked Tenant field: %d %s", r.status, r.raw)
	}
	if r := signIn(c, id, "Landlord", "hearth"); r.status != 409 || r.code() != "field_signed" {
		t.Fatalf("the landlord's signed field: %d %s", r.status, r.raw)
	}
	if !bytes.Equal(download(t, c, path), locked) {
		t.Fatal("a refused signature changed the file")
	}

	// A picture in a field of a signed document would break the
	// landlord's signature (pyHanko judges a new look on a field that
	// takes no value a change form filling does not cover): refused.
	if r := signIn(c, id, "Guarantor", "none"); r.status != 409 || r.code() != "breaks_signatures" {
		t.Fatalf("a picture in the signed lease: %d %s", r.status, r.raw)
	}
	if !bytes.Equal(download(t, c, path), locked) {
		t.Fatal("a refused picture changed the file")
	}
	must(t, signIn(c, id, "Witness", "hearth"), 200)
	final := download(t, c, path)
	if !bytes.HasPrefix(final, locked) {
		t.Fatal("signing rewrote the file instead of appending an update")
	}
	sigs := pdftest.PyHankoSignatures(t, roots, final)
	if len(sigs) != 2 {
		t.Fatalf("pyHanko: %+v", sigs)
	}
	for _, s := range sigs {
		if !s.Intact || !s.Valid || !s.Trusted || !s.DocMDPOK {
			t.Errorf("pyHanko on %s: %+v", s.Field, s)
		}
		if s.Field == "Landlord" && s.Modification != "FORM_FILLING" && s.Modification != "LTA_UPDATES" {
			t.Errorf("the landlord's signature after the witness signed: %+v", s)
		}
	}
	if out, ok := pdftest.StrictParse(t, final); !ok {
		t.Fatalf("qpdf and poppler on the signed lease:\n%s", out)
	}
}

// A signature in a box of the person's choosing leaves an earlier one
// whole too: a document certified against any change takes none, one that
// is only signed does.
func TestSigningInABoxKeepsEarlierSignatures(t *testing.T) {
	e, pki, _ := signingEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "drawn", "png": signaturePNG()}), 200)
	must(t, c.do("POST", "/api/v1/signing/certificates/hearth", nil), 200)
	newPDF(t, c, "/", "Deed", "Deed")
	engine, err := pdfengine.New(pdfengine.Config{Path: os.Getenv("TEST_PDF_ENGINE"), Limiter: jailtest.Program(t), Timeout: time.Minute, MemoryMB: 1536, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, certified := range []bool{true, false} {
		j, err := engine.NewJob()
		if err != nil {
			t.Fatal(err)
		}
		defer j.Close()
		_ = j.PutBytes("in.pdf", download(t, c, "/Deed.pdf"))
		_ = j.PutBytes("id.p12", pki.Identity(t, "Lee", "lee@example.org", "pw"))
		args := map[string]any{"path": "in.pdf", "out": "out.pdf", "id": "id.p12", "password": "pw"}
		if certified {
			args["certify"] = 1
		}
		if _, err := j.Run(t.Context(), []pdfengine.Step{{Tool: "hearth_sign", Args: args}}); err != nil {
			t.Fatal(err)
		}
		signed, err := j.ReadFile("out.pdf")
		if err != nil {
			t.Fatal(err)
		}
		path := fmt.Sprintf("/deed %v.pdf", certified)
		must(t, c.do("PUT", "/api/v1/files/content?path="+q(path), signed), 200)
		id := pnum(must(t, c.do("GET", "/api/v1/files/stat?path="+q(path), nil), 200).body["id"])
		box := func(certificate string) resp {
			return c.do("POST", "/api/v1/signing/sign", map[string]any{"fileId": id, "certificate": certificate, "box": map[string]any{"page": 1, "x": 100, "y": 100, "w": 160, "h": 50}})
		}
		if r := box("none"); r.status != 409 || r.code() != "breaks_signatures" {
			t.Errorf("certified %v: a picture: %d %s", certified, r.status, r.raw)
		}
		r := box("hearth")
		if certified && (r.status != 409 || r.code() != "field_locked") || !certified && r.status != 200 {
			t.Errorf("certified %v: a certificate: %d %s", certified, r.status, r.raw)
		}
		if now := download(t, c, path); bytes.Equal(now, signed) != certified || !bytes.HasPrefix(now, signed) {
			t.Errorf("certified %v: the file is not what it should be", certified)
		}
	}
}

// One document signed in three boxes, twice by one person and then with
// their own certificate: each signature gets a field of its own, and
// pyHanko finds every one of them intact, valid and trusted.
func TestSigningInABoxAgain(t *testing.T) {
	e, pki, _ := signingEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "drawn", "png": signaturePNG()}), 200)
	must(t, c.do("POST", "/api/v1/signing/certificates/hearth", nil), 200)
	must(t, c.do("PUT", "/api/v1/signing/certificates/own", map[string]any{"p12": pki.Identity(t, "Dan Own", "dan@example.org", "pw"), "password": "pw"}), 200)
	id := newPDF(t, c, "/", "Deed", "Deed")
	roots := [][]byte{hearthRoot(t, c), pki.CAPEM()}
	for i, certificate := range []string{"hearth", "hearth", "own"} {
		before := download(t, c, "/Deed.pdf")
		must(t, c.do("POST", "/api/v1/signing/sign", map[string]any{"fileId": id, "certificate": certificate,
			"box": map[string]any{"page": 1, "x": 100, "y": 100 + 120*i, "w": 160, "h": 50}}), 200)
		after := download(t, c, "/Deed.pdf")
		if !bytes.HasPrefix(after, before) {
			t.Fatalf("signature %d rewrote the file instead of appending an update", i+1)
		}
		sigs := pdftest.PyHankoSignatures(t, roots, after)
		if len(sigs) != i+1 {
			t.Fatalf("after signature %d, pyHanko: %+v", i+1, sigs)
		}
		names := map[string]bool{}
		for _, s := range sigs {
			names[s.Field] = true
			if !s.Intact || !s.Valid || !s.Trusted || !s.DocMDPOK {
				t.Errorf("after signature %d, pyHanko on %s: %+v", i+1, s.Field, s)
			}
		}
		if len(names) != i+1 {
			t.Errorf("after signature %d the fields are %v", i+1, names)
		}
	}
}

// A page shown turned (/Rotate), as scanners and phones write them: a
// certificate's signature in a box, and a field's words, stand on it as
// they do on a page that is not turned.
func TestSigningOnATurnedPage(t *testing.T) {
	e, _, _ := signingEnv(t)
	dan := files.User{ID: e.user("dan", false, "user").ID}
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "drawn", "png": signaturePNG()}), 200)
	must(t, c.do("POST", "/api/v1/signing/certificates/hearth", nil), 200)
	reader, err := fidelity.NewPDFium()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	// Where they stand on the page as shown.
	boxes := map[string]fidelity.Rect{"the signature": {100, 300, 300, 360}, "the field": {100, 400, 300, 420}}
	upright := map[string]*image.RGBA{}
	for _, turn := range []int{0, 90, 180, 270} {
		name := fmt.Sprintf("Turned %d", turn)
		id := newPDF(t, c, "/", name, "Deed")
		etag := func() string { return info(t, c, id).body["etag"].(string) }
		field := boxes["the field"]
		ops := []map[string]any{{"op": "add_field", "page": 1, "type": "text", "rect": field[:], "name": "Name"}}
		if turn != 0 {
			ops = append([]map[string]any{{"op": "rotate", "pages": []int{1}, "degrees": turn}}, ops...)
		}
		must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag(), "ops": ops}), 200)
		if _, err := e.app.PDFTools.FillForm(t.Context(), dan, id, etag(), map[string]any{"Name": "Filled and signed"}); err != nil {
			t.Fatal(err)
		}
		b := boxes["the signature"]
		must(t, c.do("POST", "/api/v1/signing/sign", map[string]any{"fileId": id, "certificate": "hearth",
			"box": map[string]any{"page": 1, "x": b[0], "y": b[1], "w": b[2] - b[0], "h": b[3] - b[1]}}), 200)
		pages, _, err := reader.Pages(download(t, c, "/"+name+".pdf"), "", []int{0})
		if err != nil {
			t.Fatal(err)
		}
		for part, box := range boxes {
			img := fidelity.CropTo(pages[0].Image, box, pages[0].Scale)
			if turn == 0 {
				upright[part] = img
				continue
			}
			// (A pixel's shift, and the clock in the signature, which goes on.)
			if ink, off := inkOff(upright[part], img); ink < 200 || off > ink/3 {
				t.Errorf("turned %d: %s is not drawn as on an upright page (%d of %d dark points elsewhere)", turn, part, off, ink)
			}
		}
	}
}

// inkOff counts the dark points of want, and those with no dark point of
// got within two pixels.
func inkOff(want, got *image.RGBA) (ink, off int) {
	dark := func(m *image.RGBA, x, y int) bool {
		return image.Pt(x, y).In(m.Rect) && int(m.RGBAAt(x, y).R)+int(m.RGBAAt(x, y).G) < 260
	}
	for y := range want.Rect.Dy() {
		for x := range want.Rect.Dx() {
			if !dark(want, x, y) {
				continue
			}
			ink++
			near := false
			for dy := -2; dy <= 2 && !near; dy++ {
				for dx := -2; dx <= 2 && !near; dx++ {
					near = dark(got, x+dx, y+dy)
				}
			}
			if !near {
				off++
			}
		}
	}
	return ink, off
}
