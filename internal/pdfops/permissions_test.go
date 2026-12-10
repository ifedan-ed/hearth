package pdfops

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"hearth/internal/fault"
	"hearth/internal/pdfengine"
)

// Every change an Edit takes is an action with a permission: a new op
// added to PDFOp's list without one here fails, so no change is ever
// left to be refused only after the work.
func TestEveryOpHasAnAction(t *testing.T) {
	f, _ := reflect.TypeOf(PDFOp{}).FieldByName("Op")
	for _, op := range strings.Split(f.Tag.Get("enum"), ",") {
		name := opAction(op)
		if _, ok := actions[name]; !ok {
			t.Errorf("op %q has no action (opAction gave %q)", op, name)
		}
	}
	if opAction("no-such-op") != "" {
		t.Error("an unknown op was given an action")
	}
}

// Each operation needs exactly the permission ISO 32000-2 Table 22 gives
// it: filling and signing a field bit 9, comments bit 6, content bit 4,
// pages bit 11.
func TestOpsNeedTheirOwnPermission(t *testing.T) {
	want := map[string]Permission{
		"sign_field": PermFill,
		"note":       PermAnnotate, "stamp": PermAnnotate,
		"add_text": PermModify, "add_image": PermModify, "edit_block": PermModify, "image": PermModify,
		"add_field": PermModify, "field_props": PermModify, "field_rules": PermModify, "delete_field": PermModify,
		"flatten": PermModify, "watermark": PermModify, "header_footer": PermModify, "remove_marks": PermModify,
		"set_info": PermModify, "attach": PermModify, "detach": PermModify, "remove": PermModify, "turn": PermModify, "fit": PermModify,
		"rotate": PermAssemble, "delete": PermAssemble, "move": PermAssemble, "blank": PermAssemble, "insert": PermAssemble,
		"reverse": PermAssemble, "crop": PermAssemble, "bookmark": PermAssemble,
	}
	f, _ := reflect.TypeOf(PDFOp{}).FieldByName("Op")
	ops := strings.Split(f.Tag.Get("enum"), ",")
	if len(ops) != len(want) {
		t.Errorf("%d ops in PDFOp, %d here: add the new one with its permission", len(ops), len(want))
	}
	for op, p := range want {
		if got := actions[opAction(op)].needs; got != p {
			t.Errorf("%s needs permission %d, want %d", op, got, p)
		}
	}
}

// What each set of flags leaves refused, and how it is said.
func TestRestricted(t *testing.T) {
	if r := restricted(allowsAll, 3); r != nil {
		t.Fatalf("nothing restricted, yet %v", r)
	}
	// A form that allows filling only (bit 9).
	fill := restricted(PDFAllows{Fill: true, Print: true}, 3)
	for _, name := range []string{"fill", "sign", "print"} {
		if _, no := fill[name]; no {
			t.Errorf("fill only refuses %s", name)
		}
	}
	for name, want := range map[string]string{
		"annotate": "This PDF allows filling its form but not comments, highlights or drawings",
		"place":    "This PDF allows filling its form but not adding marks, text or pictures",
		"edit":     "This PDF allows filling its form but not editing its text and pictures",
		"form":     "This PDF allows filling its form but not changing its form's fields",
		"content":  "This PDF allows filling its form but not changing its content",
		"pages":    "This PDF allows filling its form but not changing its pages",
		"copy":     "This PDF allows filling its form but not copying its text and pictures",
	} {
		if fill[name] != want {
			t.Errorf("fill only, %s: %q, want %q", name, fill[name], want)
		}
	}
	// Filling and comments (bits 6 and 9), no content or page changes:
	// the flags of a form locked in Word or Acrobat with "commenting,
	// filling in form fields and signing".
	both := restricted(PDFAllows{Fill: true, Annotate: true, Print: true}, 3)
	if _, no := both["annotate"]; no || both["place"] == "" || both["pages"] == "" || both["fill"] != "" || both["sign"] != "" {
		t.Errorf("filling and comments: %v", both)
	}
	// Nothing allowed: no "allows filling" to lead with.
	none := restricted(PDFAllows{}, 3)
	if none["fill"] != "This PDF doesn't allow filling its form" || none["sign"] != "This PDF doesn't allow signing its signature field" ||
		none["place"] != "This PDF doesn't allow adding marks, text or pictures" || len(none) != len(actions) {
		t.Errorf("nothing allowed: %v", none)
	}
	// Without a form there is no filling to speak of.
	if got := restricted(PDFAllows{Fill: true}, 0)["pages"]; got != "This PDF doesn't allow changing its pages" {
		t.Errorf("no form: %q", got)
	}
}

// The engine's refusals in Hearth's words; a refusal to change the
// security itself, and anything else, are left to their own handling.
func TestPermissionFault(t *testing.T) {
	engine := func(what string) string {
		return "step 4 (page_add_image): the document's security settings don't allow " + what + "; open it with the owner password to make this change"
	}
	for what, want := range map[string]string{
		"changes to the document": "This PDF doesn't allow changing its content",
		"changes":                 "This PDF doesn't allow changing its content",
		"page changes":            "This PDF doesn't allow changing its pages",
		"comments":                "This PDF doesn't allow comments, highlights or drawings",
		"filling in form fields":  "This PDF doesn't allow filling its form",
		"copying text and images": "This PDF doesn't allow copying its text and pictures",
		"printing":                "This PDF doesn't allow printing",
		"extracting pages":        "This PDF doesn't allow changing its pages",
		"splitting the document":  "This PDF doesn't allow changing its pages",
	} {
		err, ok := permissionFault(engine(what))
		f, _ := fault.As(err)
		if !ok || f == nil || f.Code != "not_allowed" || f.Status != 422 || f.Message != want {
			t.Errorf("%s: %v (%v), want %q", what, err, ok, want)
		}
	}
	for _, other := range []string{engine("changing security"), "the password is incorrect", "page 9 does not exist"} {
		if err, ok := permissionFault(other); ok {
			t.Errorf("%q was taken for a permission: %v", other, err)
		}
	}
}

// An Edit the engine stopped is refused by the name of what the person
// asked for: the first change the document's flags do not allow.
func TestEditRefusal(t *testing.T) {
	report := func(security string) *pdfengine.Report {
		info := json.RawMessage(`{"security":` + security + `}`)
		return &pdfengine.Report{Steps: []pdfengine.StepResult{{}, {}, {Result: []json.RawMessage{info}}}}
	}
	fillOnly := report(`{"protected":true,"opened_as_owner":false,"printing":"high","modify":false,"assemble":false,"copy":false,"annotate":false,"fill_forms":true}`)
	message := func(err error) string {
		if f, ok := fault.As(err); ok && f.Code == "not_allowed" {
			return f.Message
		}
		return ""
	}
	if got := message(editRefusal(fillOnly, []PDFOp{{Op: "sign_field"}, {Op: "add_image"}, {Op: "rotate"}})); got != "This PDF doesn't allow adding marks, text or pictures" {
		t.Errorf("a signature in the field, then a mark: %q", got)
	}
	if got := message(editRefusal(fillOnly, []PDFOp{{Op: "note"}})); got != "This PDF doesn't allow comments, highlights or drawings" {
		t.Errorf("a comment: %q", got)
	}
	if err := editRefusal(fillOnly, []PDFOp{{Op: "sign_field"}}); err != nil {
		t.Errorf("signing its field is filling: %v", err)
	}
	// Opened as the owner, or not protected: nothing of ours to refuse.
	for _, all := range []string{`{"protected":false}`, `{"protected":true,"opened_as_owner":true,"printing":"none"}`} {
		if err := editRefusal(report(all), []PDFOp{{Op: "add_image"}, {Op: "delete"}}); err != nil {
			t.Errorf("%s: %v", all, err)
		}
	}
	if err := editRefusal(nil, []PDFOp{{Op: "add_image"}}); err != nil {
		t.Errorf("no report: %v", err)
	}
}

// The signature's picture goes to the engine as the field's image.
func TestSignFieldStep(t *testing.T) {
	other := func(_ int, op PDFOp, k stageKind) (string, error) {
		if k != asPicture || len(op.PNG) == 0 {
			t.Fatalf("staged as %d with %d bytes", k, len(op.PNG))
		}
		return "file0.png", nil
	}
	st, err := opStep(0, PDFOp{Op: "sign_field", Field: "Applicant.Signature", PNG: []byte("png")}, "ada", other)
	if err != nil || st.Tool != "form_set_image" || st.Args["field"] != "Applicant.Signature" || st.Args["path"] != "file0.png" {
		t.Fatalf("sign_field: %v %v", st, err)
	}
	for _, bad := range []PDFOp{{Op: "sign_field", PNG: []byte("png")}, {Op: "sign_field", Field: "S"}} {
		if _, err := opStep(0, bad, "ada", other); err == nil {
			t.Errorf("%+v was taken", bad)
		}
	}
}
