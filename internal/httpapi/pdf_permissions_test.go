package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/files"
	"hearth/internal/pdfengine/pdftest"
	"hearth/internal/pdfops/fidelity"
)

// permissionCase is one way a form is protected: the flags its /Encrypt
// dictionary must carry (/P, ISO 32000-2 Table 22) and the kinds of
// change those flags refuse (pdfops' actions).
type permissionCase struct {
	name    string
	protect map[string]any // Hearth's own Protect, or
	qpdf    []string       // qpdf's flags (the tools image), for flags Protect does not make
	bits    []int          // the permission bits set among 3, 4, 5, 6, 9, 11
	refused []string
}

// permissionCases: a form that allows filling only; one that allows
// filling and comments (what Word and Acrobat write for "commenting,
// filling in form fields and signing": /P -1052); one that allows
// nothing; one that restricts nothing though it has a permissions
// password.
var permissionCases = []permissionCase{
	{name: "fill only", protect: map[string]any{"owner": "owner-pw", "changes": "fill-sign", "printing": "high"},
		bits: []int{3, 9}, refused: []string{"annotate", "place", "edit", "form", "content", "pages", "copy"}},
	{name: "fill and comments", protect: map[string]any{"owner": "owner-pw", "changes": "comment-fill-sign", "printing": "high"},
		bits: []int{3, 6, 9}, refused: []string{"place", "edit", "form", "content", "pages", "copy"}},
	{name: "nothing", protect: map[string]any{"owner": "owner-pw", "changes": "none", "printing": "none"},
		bits: nil, refused: []string{"fill", "sign", "annotate", "place", "edit", "form", "content", "pages", "copy", "print"}},
	{name: "everything", qpdf: []string{"--encrypt", "", "owner-pw", "256", "--"},
		bits: []int{3, 4, 5, 6, 9, 11}, refused: nil},
}

// permissionBits reads /P from a file's /Encrypt dictionary (which is
// never itself encrypted) and returns it with the bits set among those
// Table 22 names.
func permissionBits(t *testing.T, pdf []byte) (int, []int) {
	t.Helper()
	at := bytes.LastIndex(pdf, []byte("/Filter/Standard"))
	if at < 0 {
		at = bytes.LastIndex(pdf, []byte("/Filter /Standard"))
	}
	if at < 0 {
		t.Fatal("the file has no /Encrypt dictionary")
	}
	start, end := bytes.LastIndex(pdf[:at], []byte("obj")), at+bytes.Index(pdf[at:], []byte("endobj"))
	m := regexp.MustCompile(`/P\s+(-?\d+)`).FindSubmatch(pdf[start:end])
	if m == nil {
		t.Fatalf("no /P in %s", pdf[start:end])
	}
	p, _ := strconv.Atoi(string(m[1]))
	var bits []int
	for _, b := range []int{3, 4, 5, 6, 9, 11} {
		if uint32(p)>>(b-1)&1 == 1 {
			bits = append(bits, b)
		}
	}
	return p, bits
}

// otherReader is what pikepdf and qpdf (the tools image: no code shared
// with Hearth's engine) make of a saved file, opened with no password as
// any reader opens it: its flags, its fields' values, and whether the
// signature field's appearance draws a picture.
type otherReader struct {
	P       int               `json:"p"`
	Fields  map[string]string `json:"fields"`
	Picture bool              `json:"picture"`
	Clean   bool              `json:"-"`
	Said    string            `json:"-"`
}

// readElsewhere reads pdf with the tools image; ok is false without it.
func readElsewhere(t *testing.T, pdf []byte) (otherReader, bool) {
	t.Helper()
	if !fidelity.HaveTools() {
		return otherReader{}, false
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "doc.pdf"), pdf, 0o644); err != nil {
		t.Fatal(err)
	}
	const script = `
import json, pikepdf
pdf = pikepdf.open('/w/doc.pdf')  # the empty user password
out = {'p': int(pdf.encryption.P), 'fields': {}, 'picture': False}
for f in pdf.Root.AcroForm.Fields:
    name = str(f.T)
    out['fields'][name] = str(f.get('/V', ''))
    if f.get('/FT') == '/Sig':
        n = f.AP.N
        out['picture'] = '/V' not in f and any(n.Resources.XObject[k].get('/Subtype') == '/Image' for k in n.Resources.XObject.keys())
print(json.dumps(out))
`
	out, err := exec.Command("docker", "run", "--rm", "--network", "none", "-v", dir+":/w:ro", "--entrypoint", "python3", fidelity.ToolsImage, "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("pikepdf could not read the saved file with no password: %v\n%s", err, out)
	}
	var r otherReader
	if err := json.Unmarshal(bytes.TrimSpace(out), &r); err != nil {
		t.Fatalf("pikepdf's answer: %v\n%s", err, out)
	}
	r.Said, r.Clean = pdftest.StrictParse(t, pdf)
	return r, true
}

// TestPDFSecurityFlags: a PDF's own security settings are kept to per
// kind of change, exactly as its flags say. On a form that allows
// filling, its fields are filled and its signature field signed, saved
// as an update of the same file with its encryption and flags untouched
// and readable by other readers with no password; what the flags refuse
// is refused with a sentence naming it, and the workspace is told
// beforehand (PDFInfo.restricted). Every change is tried against forms
// that allow filling only, filling and comments, nothing, and
// everything: the engine's verdict must be the one the workspace was
// told.
func TestPDFSecurityFlags(t *testing.T) {
	e := pdfEnv(t)
	dan := e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Forms"}), 201)

	// The form, made here: two pages, a text field, a tick box and a
	// signature field.
	plain := newPDF(t, c, "/Forms", "Application", "Application form\n\nName\n\nI agree\n\nSignature\f Second page.")
	other := newPDF(t, c, "/Forms", "Other", "Another document.")
	edit := func(id int64, ops ...map[string]any) resp {
		etag := info(t, c, id).body["etag"].(string)
		return c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": ops})
	}
	must(t, edit(plain,
		map[string]any{"op": "add_field", "page": 1, "type": "text", "rect": []float64{150, 120, 400, 142}, "name": "Name"},
		map[string]any{"op": "add_field", "page": 1, "type": "checkbox", "rect": []float64{150, 170, 164, 184}, "name": "Agree"},
		map[string]any{"op": "add_field", "page": 1, "type": "signature", "rect": []float64{150, 220, 400, 270}, "name": "Signature"}), 200)
	if r := info(t, c, plain).body; r["restricted"] != nil {
		t.Fatalf("a PDF with no security is restricted: %v", r["restricted"])
	}

	// Each change the workspace makes, as a person would ask for it, with
	// the kind it is. (image, detach and field_rules need what the form
	// has not got; their kinds are held by pdfops' own tests.)
	sig := signaturePNG()
	changes := []struct {
		action string
		op     map[string]any
	}{
		{"sign", map[string]any{"op": "sign_field", "field": "Signature", "png": sig}},
		{"annotate", map[string]any{"op": "note", "page": 1, "point": []float64{300, 60}, "text": "Checked"}},
		{"annotate", map[string]any{"op": "stamp", "page": 1, "rect": []float64{300, 300, 420, 340}, "stamp": "approved"}},
		{"place", map[string]any{"op": "add_text", "page": 1, "point": []float64{150, 400}, "text": "10/12/2026", "size": 10}},
		{"place", map[string]any{"op": "add_image", "page": 1, "rect": []float64{150, 450, 310, 490}, "png": sig}},
		{"edit", map[string]any{"op": "edit_block", "page": 2, "paragraph": 1, "before": "Second page.", "text": "Second page, changed."}},
		{"form", map[string]any{"op": "add_field", "page": 2, "type": "text", "rect": []float64{100, 200, 300, 222}, "name": "Extra"}},
		{"form", map[string]any{"op": "field_props", "field": "Name", "required": true}},
		{"form", map[string]any{"op": "delete_field", "field": "Agree"}},
		{"content", map[string]any{"op": "watermark", "mark": map[string]any{"text": "DRAFT"}}},
		{"content", map[string]any{"op": "header_footer", "mark": map[string]any{"footer": []string{"", "<<1>>", ""}}}},
		{"content", map[string]any{"op": "set_info", "name": "Title", "text": "Application"}},
		{"content", map[string]any{"op": "attach", "file": other, "name": "other.pdf"}},
		{"content", map[string]any{"op": "flatten"}},
		{"content", map[string]any{"op": "remove", "categories": []string{"metadata"}}},
		{"content", map[string]any{"op": "turn", "pages": []int{2}, "angle": 10}},
		{"content", map[string]any{"op": "fit", "paper": "a4"}},
		{"pages", map[string]any{"op": "rotate", "pages": []int{2}, "degrees": 90}},
		{"pages", map[string]any{"op": "delete", "pages": []int{2}}},
		{"pages", map[string]any{"op": "move", "pages": []int{2}, "to": 1}},
		{"pages", map[string]any{"op": "blank", "at": 2}},
		{"pages", map[string]any{"op": "insert", "at": 2, "file": other}},
		{"pages", map[string]any{"op": "reverse"}},
		{"pages", map[string]any{"op": "crop", "margins": []float64{10, 10, 10, 10}}},
		{"pages", map[string]any{"op": "bookmark", "action": "add", "text": "Start", "page": 1}},
	}

	for i, pc := range permissionCases {
		t.Run(pc.name, func(t *testing.T) {
			// The protected form, with the flags the case names.
			var path string
			if pc.protect != nil {
				r := must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/protect", plain), pc.protect), 200)
				path = r.body["path"].(string)
			} else {
				if !fidelity.HaveTools() {
					t.Skipf("the %s image is missing (scripts/pdftools/build.sh)", fidelity.ToolsImage)
				}
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "in.pdf"), download(t, c, "/Forms/Application.pdf"), 0o644); err != nil {
					t.Fatal(err)
				}
				_ = os.Chmod(dir, 0o777)
				args := append([]string{"run", "--rm", "--network", "none", "-v", dir + ":/w", fidelity.ToolsImage, "qpdf"}, pc.qpdf...)
				if out, err := exec.Command("docker", append(args, "/w/in.pdf", "/w/out.pdf")...).CombinedOutput(); err != nil {
					t.Fatalf("qpdf: %v\n%s", err, out)
				}
				made, err := os.ReadFile(filepath.Join(dir, "out.pdf"))
				if err != nil {
					t.Fatal(err)
				}
				path = fmt.Sprintf("/Forms/case%d.pdf", i)
				must(t, c.do("PUT", "/api/v1/files/content?path="+q(path), made), 200)
			}
			original := download(t, c, path)
			p, bits := permissionBits(t, original)
			if fmt.Sprint(bits) != fmt.Sprint(pc.bits) {
				t.Fatalf("/P %d sets bits %v, want %v", p, bits, pc.bits)
			}
			if pc.name == "fill and comments" && p != -1052 {
				t.Errorf("/P %d, want -1052 (what Word and Acrobat write for commenting, filling and signing)", p)
			}
			id := pnum(must(t, c.do("GET", "/api/v1/files/stat?path="+q(path), nil), 200).body["id"])

			// What the workspace is told before anything is tried.
			opened := info(t, c, id).body
			if opened["locked"] == true || opened["encrypted"] != true || opened["editable"] != true {
				t.Fatalf("opened: %v", opened)
			}
			told, _ := opened["restricted"].(map[string]any)
			if len(told) != len(pc.refused) {
				t.Errorf("restricted: %v, want %v", told, pc.refused)
			}
			for _, name := range pc.refused {
				s, _ := told[name].(string)
				if !strings.HasPrefix(s, "This PDF ") {
					t.Errorf("%s has no reason: %q", name, s)
				}
			}
			if _, no := told["place"]; no && told["fill"] == nil && told["place"] != "This PDF allows filling its form but not adding marks, text or pictures" {
				t.Errorf("the reason for marks: %v", told["place"])
			}

			// Every change, each on a copy of its own: the engine allows
			// exactly what the workspace was told it would.
			for k, ch := range changes {
				copyPath := fmt.Sprintf("/Forms/case%d-%d.pdf", i, k)
				must(t, c.do("POST", "/api/v1/files/copy", map[string]any{"from": path, "to": copyPath}), 200)
				cid := pnum(must(t, c.do("GET", "/api/v1/files/stat?path="+q(copyPath), nil), 200).body["id"])
				r := edit(cid, ch.op)
				_, refused := told[ch.action]
				switch {
				case !refused && r.status != 200:
					t.Errorf("%s (%s) is allowed, yet: %d %s", ch.op["op"], ch.action, r.status, r.raw)
				case refused && (r.status != 422 || r.code() != "not_allowed" || !strings.HasPrefix(r.body["message"].(string), "This PDF doesn't allow ")):
					t.Errorf("%s (%s) is not allowed, yet: %d %s", ch.op["op"], ch.action, r.status, r.raw)
				case refused:
					if !bytes.Equal(download(t, c, copyPath), original) {
						t.Errorf("%s was refused and the file changed", ch.op["op"])
					}
				default:
					// Saved with the same security: an update of the same
					// file where the engine appends, the same flags always.
					if after, _ := permissionBits(t, download(t, c, copyPath)); after != p {
						t.Errorf("%s changed /P from %d to %d", ch.op["op"], p, after)
					}
				}
			}

			// Filling the form and signing its signature field.
			ctx := context.Background()
			u := files.User{ID: dan.ID, Username: "dan"}
			etag := opened["etag"].(string)
			_, fillErr := e.app.PDFTools.FillForm(ctx, u, id, etag, map[string]any{"Name": "Ada Lovelace", "Agree": true})
			_, noFill := told["fill"]
			if noFill {
				if fillErr == nil || !strings.Contains(fillErr.Error(), "This PDF doesn't allow filling its form") {
					t.Fatalf("filling a form that allows none: %v", fillErr)
				}
				if r := edit(id, map[string]any{"op": "sign_field", "field": "Signature", "png": sig}); r.status != 422 || r.body["message"] != "This PDF doesn't allow signing its signature field" {
					t.Fatalf("signing a form that allows none: %d %s", r.status, r.raw)
				}
				return
			}
			if fillErr != nil {
				t.Fatalf("filling: %v", fillErr)
			}
			needs := must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/needs", id), nil), 200)
			if n := needs.body["counts"].(map[string]any); pnum(n["sign"]) != 1 || pnum(n["fill"]) != 0 {
				t.Fatalf("filled, not signed yet: %s", needs.raw)
			}
			must(t, edit(id, map[string]any{"op": "sign_field", "field": "Signature", "png": sig}), 200)
			saved := download(t, c, path)
			if !bytes.HasPrefix(saved, original) {
				t.Error("filling and signing rewrote the file instead of appending an update")
			}
			if after, _ := permissionBits(t, saved); after != p {
				t.Errorf("/P changed from %d to %d", p, after)
			}
			// Read back with no password: the values, the signature in its
			// field, nothing left to sign, still as restricted as before.
			again := info(t, c, id).body
			if fmt.Sprint(again["restricted"]) != fmt.Sprint(opened["restricted"]) || again["encrypted"] != true {
				t.Errorf("after saving: restricted %v, was %v", again["restricted"], opened["restricted"])
			}
			fields := must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/fields", id), nil), 200)
			var list struct {
				Fields []struct {
					Name    string `json:"name"`
					Value   any    `json:"value"`
					Picture bool   `json:"picture"`
				} `json:"fields"`
			}
			if err := json.Unmarshal(fields.raw, &list); err != nil {
				t.Fatal(err)
			}
			got := map[string]any{}
			for _, f := range list.Fields {
				got[f.Name] = f.Value
				if f.Name == "Signature" && (!f.Picture || f.Value != nil) {
					t.Errorf("the signature field: picture %v, value %v (a picture and no digital signature)", f.Picture, f.Value)
				}
			}
			if got["Name"] != "Ada Lovelace" || got["Agree"] != true {
				t.Errorf("the values read back: %v", got)
			}
			needs = must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/needs", id), nil), 200)
			if n := needs.body["counts"].(map[string]any); pnum(n["sign"]) != 0 || pnum(n["fill"]) != 0 {
				t.Errorf("signed in its field, yet still asked for: %s", needs.raw)
			}
			// Signed by hand is signed: a second picture is refused, the
			// file as it was.
			before := download(t, c, path)
			if r := edit(id, map[string]any{"op": "sign_field", "field": "Signature", "png": sig}); r.status != 409 || r.body["message"] != "This box is already signed" {
				t.Errorf("signing the signed box again: %d %s", r.status, r.raw)
			}
			if !bytes.Equal(download(t, c, path), before) {
				t.Error("a refused second signature changed the file")
			}
			// A field that is no signature field takes no signature.
			if r := edit(id, map[string]any{"op": "sign_field", "field": "Name", "png": sig}); r.status != 422 {
				t.Errorf("a signature in a text field: %d %s", r.status, r.raw)
			}

			// Other readers, with no password.
			r, ok := readElsewhere(t, download(t, c, path))
			if !ok {
				t.Logf("the %s image is missing: not read by qpdf and pikepdf", fidelity.ToolsImage)
				return
			}
			if !r.Clean {
				t.Errorf("qpdf --check or pdfinfo complained:\n%s", r.Said)
			}
			if r.P != p {
				t.Errorf("pikepdf reads /P %d, was %d", r.P, p)
			}
			if r.Fields["Name"] != "Ada Lovelace" || r.Fields["Agree"] == "" || r.Fields["Agree"] == "/Off" || !r.Picture {
				t.Errorf("pikepdf reads %v, picture %v", r.Fields, r.Picture)
			}
		})
	}
}
