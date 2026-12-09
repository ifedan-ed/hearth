package pdfops

// What a PDF's own security settings allow.
//
// A PDF can be encrypted with a permissions (owner) password and flags
// that say what someone who opens it without that password may do (the
// /P entry of its /Encrypt dictionary; ISO 32000-2 Table 22). Each flag
// is its own permission: a form its author locked against changes very
// often still allows filling in its fields and signing (bit 9), and
// commenting (bit 6), while changing its content (bit 4) or its pages
// (bit 11) is refused.
//
// Hearth keeps to exactly what the flags say, per kind of change, never
// "restricted, so nothing": every change the workspace makes is one
// action here, with the permission it needs. The engine is what refuses
// (it checks every edit against the flags); this file says the same
// beforehand, so the workspace can switch a tool off with its reason
// rather than refuse the work once it is done (PDFInfo.Restricted), and
// words a refusal plainly when one still comes (notAllowed, in run).
// TestPDFSecurityFlags (internal/httpapi) holds the two together: every
// change against files that allow filling only, filling and comments,
// nothing and everything.

import (
	"strings"

	"hearth/internal/fault"
	"hearth/internal/pdfengine"
)

// Permission is one thing a PDF's security settings allow or refuse.
type Permission int

const (
	// PermFill: fill in existing form fields, signature fields too (bit
	// 9; bit 6 allows it as well).
	PermFill Permission = iota
	// PermAnnotate: add and change comments, highlights, drawings and
	// stamps (bit 6).
	PermAnnotate
	// PermModify: change the document's content: text, pictures, what
	// is drawn on its pages, its fields, its properties (bit 4).
	PermModify
	// PermAssemble: insert, delete, turn and reorder pages, and
	// bookmarks (bit 11).
	PermAssemble
	// PermCopy: copy text and pictures out (bit 5).
	PermCopy
	// PermPrint: print (bit 3).
	PermPrint
)

// PDFAllows is what a PDF's security settings allow someone who opened
// it without its permissions password. A PDF with no security, or one
// opened as its owner, allows everything.
type PDFAllows struct {
	Fill, Annotate, Modify, Assemble, Copy, Print bool
}

// allowsAll is a PDF with nothing restricted.
var allowsAll = PDFAllows{Fill: true, Annotate: true, Modify: true, Assemble: true, Copy: true, Print: true}

// Has says whether p is allowed.
func (a PDFAllows) Has(p Permission) bool {
	switch p {
	case PermFill:
		return a.Fill
	case PermAnnotate:
		return a.Annotate
	case PermModify:
		return a.Modify
	case PermAssemble:
		return a.Assemble
	case PermCopy:
		return a.Copy
	case PermPrint:
		return a.Print
	}
	return false
}

// allowsOf reads what the document allows from the doc_info answer of
// step i (its "security": the engine's reading of the flags for the
// password the file was opened with, so the handler's revision and the
// owner's password are already taken into account).
func allowsOf(rep *pdfengine.Report, i int) (PDFAllows, error) {
	var info struct {
		Security struct {
			Protected bool   `json:"protected"`
			Owner     bool   `json:"opened_as_owner"`
			Printing  string `json:"printing"`
			Modify    bool   `json:"modify"`
			Assemble  bool   `json:"assemble"`
			Copy      bool   `json:"copy"`
			Annotate  bool   `json:"annotate"`
			Fill      bool   `json:"fill_forms"`
		} `json:"security"`
	}
	if err := rep.First(i, &info); err != nil {
		return PDFAllows{}, err
	}
	s := info.Security
	if !s.Protected || s.Owner {
		return allowsAll, nil
	}
	return PDFAllows{Fill: s.Fill, Annotate: s.Annotate, Modify: s.Modify, Assemble: s.Assemble, Copy: s.Copy, Print: s.Printing != "none"}, nil
}

// action is one kind of change the workspace makes: the permission it
// needs and what a refusal calls it ("This PDF doesn't allow ...").
type action struct {
	needs Permission
	what  string
}

// actions are the kinds of change, by the names PDFInfo.Restricted is
// keyed with (the workspace asks by them: web/src/screens/pdf).
var actions = map[string]action{
	// Typing into the form's fields, ticking its boxes.
	"fill": {PermFill, "filling its form"},
	// A signature put into one of the form's own signature fields.
	"sign": {PermFill, "signing its signature field"},
	// Comments, highlights, drawings, text boxes and stamps: annotations
	// over the pages.
	"annotate": {PermAnnotate, "comments, highlights or drawings"},
	// What is drawn onto a page itself: Fill & Sign's marks, and text,
	// signatures and pictures put anywhere by hand.
	"place": {PermModify, "adding marks, text or pictures"},
	// The page's own text and pictures rewritten.
	"edit": {PermModify, "editing its text and pictures"},
	// Prepare form: fields added, changed, removed.
	"form": {PermModify, "changing its form's fields"},
	// Everything else that changes the document: watermarks, headers
	// and footers, properties, attachments, flattening, removing what it
	// carries, pages turned by any angle or fitted to a sheet.
	"content": {PermModify, "changing its content"},
	// Pages inserted, deleted, moved, turned by quarters, cropped, and
	// bookmarks.
	"pages": {PermAssemble, "changing its pages"},
	"copy":  {PermCopy, "copying its text and pictures"},
	"print": {PermPrint, "printing"},
}

// opAction is the action each change of an Edit is (PDFOp.Op), "" for
// one this file does not know (the engine then decides alone).
func opAction(op string) string {
	switch op {
	case "sign_field":
		return "sign"
	case "note", "stamp":
		return "annotate"
	case "add_text", "add_image":
		return "place"
	case "edit_block", "image":
		return "edit"
	case "add_field", "field_props", "field_rules", "delete_field":
		return "form"
	case "flatten", "watermark", "header_footer", "remove_marks", "set_info", "attach", "detach", "remove", "turn", "fit":
		return "content"
	case "rotate", "delete", "move", "blank", "insert", "reverse", "crop", "bookmark":
		return "pages"
	}
	return ""
}

// refusal is the sentence for an action the document does not allow.
// form: the document has a form that may be filled, which is said first
// ("This PDF allows filling its form but not ..."): on a locked form
// that is what the person came to do, and it still works.
func refusal(name string, form bool) string {
	what := actions[name].what
	if form && actions[name].needs != PermFill {
		return "This PDF allows filling its form but not " + what
	}
	return "This PDF doesn't allow " + what
}

// restricted lists the actions a allows not, each with its sentence;
// nil when it allows them all. fields is how many form fields the
// document has.
func restricted(a PDFAllows, fields int) map[string]string {
	var out map[string]string
	for name, act := range actions {
		if a.Has(act.needs) {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[name] = refusal(name, a.Fill && fields > 0)
	}
	return out
}

// ErrNotAllowed's code: a change the PDF's security settings refuse.
const codeNotAllowed = "not_allowed"

// notAllowed is the refusal of an action.
func notAllowed(name string) error {
	return fault.Invalid(codeNotAllowed, refusal(name, false))
}

// enginePhrases are the engine's names for what a document's security
// refuses ("the document's security settings don't allow <phrase>; open
// it with ..."), each with the action it is here. Changing security is
// not among them: that refusal is ErrOwnerPassword's (passwordFault).
var enginePhrases = []struct{ phrase, action string }{
	{"filling in form fields", "fill"},
	{"comments", "annotate"},
	{"page changes", "pages"},
	{"extracting pages", "pages"},
	{"splitting the document", "pages"},
	{"copying pages", "pages"},
	{"copying text and images", "copy"},
	{"printing", "print"},
	{"changes", "content"},
}

// permissionFault turns the engine's refusal of something the document's
// security does not allow into Hearth's own (code not_allowed, a plain
// sentence naming what is not allowed); ok is false for any other
// message, and for a refusal to change the security itself.
func permissionFault(msg string) (error, bool) {
	_, rest, found := strings.Cut(msg, "security settings don't allow ")
	if !found || strings.HasPrefix(rest, "changing security") {
		return nil, false
	}
	for _, p := range enginePhrases {
		if strings.HasPrefix(rest, p.phrase) {
			return notAllowed(p.action), true
		}
	}
	return nil, false
}

// editRefusal names the first of ops the document does not allow, from
// the doc_info answer the Edit's run got before its changes (step 2):
// the refusal an Edit gives when the engine stopped at one. nil when the
// report has no answer or every op is allowed (the engine's own refusal
// then stands).
func editRefusal(rep *pdfengine.Report, ops []PDFOp) error {
	if rep == nil {
		return nil
	}
	a, err := allowsOf(rep, 2)
	if err != nil {
		return nil
	}
	for _, op := range ops {
		if name := opAction(op.Op); name != "" && !a.Has(actions[name].needs) {
			return notAllowed(name)
		}
	}
	return nil
}
