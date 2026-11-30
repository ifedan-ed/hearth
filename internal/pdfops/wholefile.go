package pdfops

// Tools that write a PDF anew rather than append to it: passwords on and
// off, repair, and the print layouts (pages side by side, booklets). A
// rewrite is what the PDF format needs for each (encryption covers every
// object; a repaired cross-reference table is a new one; a sheet of
// several pages is a new page), so none of these can be undone the way
// an Edit is: each is a new version (the old one stays in the history)
// or a new file next to the original, whichever the person means.

import (
	"context"
	"fmt"
	"path"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/pdfengine"
)

// PDFProtect is the security to put on a copy of a PDF. Open is the
// password needed to open it; Owner, needed to change its security,
// turns the restrictions on: Printing (none, low, high), Changes (none,
// pages, fill-sign, comment-fill-sign, any-except-extract) and Copy.
type PDFProtect struct {
	Open     string `json:"open,omitempty" maxLength:"127"`
	Owner    string `json:"owner,omitempty" maxLength:"127"`
	Printing string `json:"printing,omitempty" enum:"none,low,high,"`
	Changes  string `json:"changes,omitempty" enum:"none,pages,fill-sign,comment-fill-sign,any-except-extract,"`
	Copy     bool   `json:"copy,omitempty"`
}

// ErrPassword asks for a PDF's password: the file is encrypted and the
// workspace (or the tool) needs it to read the pages.
var ErrPassword = fault.New(423, "password_required", "This PDF is protected by a password")

// ErrWrongPassword refuses a password that opens nothing.
var ErrWrongPassword = fault.Invalid("wrong_password", "That password does not open this PDF")

// ErrOwnerPassword refuses to lift security without the permissions
// (owner) password: what the file's author set to guard its restrictions
// is never broken, only removed by someone who has it (decisions.md,
// "PDF passwords").
var ErrOwnerPassword = fault.Invalid("owner_password", "This PDF's security can only be removed with its permissions password")

// passwordFault reads the engine's refusals of an encrypted file.
func passwordFault(err error) error {
	f, ok := fault.As(err)
	if !ok {
		return err
	}
	switch {
	case strings.Contains(f.Message, "the password is incorrect"):
		return ErrWrongPassword
	case strings.Contains(f.Message, "protected by a password"):
		return ErrPassword
	case strings.Contains(f.Message, "don't allow changing security"):
		return ErrOwnerPassword
	}
	return err
}

// Protect writes a copy of the PDF with passwords next to it, "name
// (protected).pdf": a copy, because a file Hearth keeps needs no
// password and the person means one for sending; the original stays as
// it is (its versions too).
func (s *Service) Protect(ctx context.Context, u files.User, id int64, p PDFProtect) (files.Node, error) {
	if p.Open == "" && p.Owner == "" {
		return files.Node{}, fault.Invalid("no_password", "Type a password to open it, or one for its permissions")
	}
	if p.Owner == "" && (p.Printing != "" || p.Changes != "" || p.Copy) {
		return files.Node{}, fault.Invalid("no_owner", "Restrictions need a permissions password")
	}
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return files.Node{}, err
	}
	made, err := s.makeFrom(ctx, u, n, func(j *pdfengine.Job) ([]string, error) {
		rep, err := run(ctx, j, protectSteps(p)...)
		if err == nil {
			// Written anew, a dynamic XFA form would lose its form.
			err = xfaRefusal(rep, 1)
		}
		return []string{"out.pdf"}, passwordFault(err)
	}, func(int) string { return base(n.Name) + " (protected).pdf" })
	if err != nil {
		return files.Node{}, err
	}
	return made.Files[0], nil
}

// protectSteps encrypt in.pdf into out.pdf (AES-256).
func protectSteps(p PDFProtect) []pdfengine.Step {
	a := map[string]any{"doc": 1}
	if p.Open != "" {
		a["open_password"] = p.Open
	}
	if p.Owner != "" {
		a["permissions_password"], a["copy"] = p.Owner, p.Copy
		if p.Printing != "" {
			a["printing"] = p.Printing
		}
		if p.Changes != "" {
			a["changes"] = p.Changes
		}
	}
	return []pdfengine.Step{step("doc_open", map[string]any{"path": "in.pdf"}), infoStep(), step("doc_protect", a),
		step("doc_save", map[string]any{"doc": 1, "path": "out.pdf", "full": true})}
}

// Unprotect removes a PDF's password and restrictions, as its new
// version, given the password: the one that opens it, which is enough
// when the file has no other, or its permissions password. A PDF with
// restrictions and no open password needs the permissions password
// (ErrOwnerPassword).
func (s *Service) Unprotect(ctx context.Context, u files.User, id int64, etag, password string, breakSignatures bool) (PDFDoc, error) {
	return s.rewrite(ctx, u, id, etag, breakSignatures, password, step("doc_unprotect", map[string]any{"doc": 1}))
}

// PDFRepaired is what Repair did.
type PDFRepaired struct {
	// Repairs are the engine's notes on what it found broken and mended
	// (none: the file was sound, and is written anew all the same).
	Repairs []string `json:"repairs"`
	Doc     PDFDoc   `json:"doc"`
}

// Repair writes the PDF anew from what the engine could read: a broken
// cross-reference table rebuilt, unreadable objects dropped, streams
// stored again, as the new version.
func (s *Service) Repair(ctx context.Context, u files.User, id int64, etag string, breakSignatures bool) (PDFRepaired, error) {
	var notes struct {
		Repairs []string `json:"repairs"`
	}
	d, err := s.rewrite(ctx, u, id, etag, breakSignatures, "", pdfengine.Step{}, func(rep *pdfengine.Report) { _ = rep.First(2, &notes) })
	if notes.Repairs == nil {
		notes.Repairs = []string{}
	}
	return PDFRepaired{Repairs: notes.Repairs, Doc: d}, err
}

// rewrite opens the PDF (with password, if any), runs change (none:
// just writes it anew), saves it in full and stores that as the new
// version. read, when given, sees the report first (steps: open,
// sign_list, doc_info, change).
func (s *Service) rewrite(ctx context.Context, u files.User, id int64, etag string, breakSignatures bool, password string, change pdfengine.Step, read ...func(*pdfengine.Report)) (PDFDoc, error) {
	n, err := s.editable(ctx, u, id, etag)
	if err != nil {
		return PDFDoc{}, err
	}
	j, err := s.job()
	if err != nil {
		return PDFDoc{}, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return PDFDoc{}, err
	}
	rep, err := run(ctx, j, rewriteSteps(password, change)...)
	if err != nil {
		return PDFDoc{}, passwordFault(err)
	}
	if err := xfaRefusal(rep, 2); err != nil {
		return PDFDoc{}, err
	}
	if !breakSignatures {
		if err := signedRefusal(rep); err != nil {
			return PDFDoc{}, err
		}
	}
	for _, r := range read {
		r(rep)
	}
	out, err := s.writeBack(ctx, u, j, "out.pdf", n)
	if err != nil {
		return PDFDoc{}, err
	}
	return s.doc(ctx, u, out), nil
}

// rewriteSteps open in.pdf (with password, if any), list its signatures
// (step 2, for signedRefusal), describe it (step 3, for xfaRefusal), run
// change (none: nothing) and write out.pdf in full.
func rewriteSteps(password string, change pdfengine.Step) []pdfengine.Step {
	open := map[string]any{"path": "in.pdf"}
	if password != "" {
		open["password"] = password
	}
	steps := []pdfengine.Step{step("doc_open", open), step("sign_list", map[string]any{"doc": 1}), infoStep()}
	if change.Tool != "" {
		steps = append(steps, change)
	}
	return append(steps, step("doc_save", map[string]any{"doc": 1, "path": "out.pdf", "full": true}))
}

// PDFLayout is a print layout: Kind "nup" puts PerSheet pages on each
// sheet (2, 4, 6, 9 or 16, in reading order, with a thin Border if
// asked); "booklet" folds the pages into a booklet (sheets printed on
// both sides, flipped on the short edge, bound on the left or, for
// right-to-left documents, the right). Paper is the sheet: A4 or Letter.
type PDFLayout struct {
	Kind     string `json:"kind" enum:"nup,booklet"`
	PerSheet int    `json:"perSheet,omitempty" enum:"0,2,4,6,9,16"`
	Paper    string `json:"paper" enum:"A4,Letter"`
	Border   bool   `json:"border,omitempty"`
	Binding  string `json:"binding,omitempty" enum:"left,right,"`
}

// Layout writes the PDF laid out for printing as a new file next to it,
// "name (2 per sheet).pdf" or "name (booklet).pdf". Each page is placed
// whole on its sheet as it was drawn (text stays text), with its
// comments and form values as they show.
func (s *Service) Layout(ctx context.Context, u files.User, id int64, l PDFLayout) (files.Node, error) {
	a, name, err := layoutArgs(l)
	if err != nil {
		return files.Node{}, err
	}
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return files.Node{}, err
	}
	made, err := s.makeFrom(ctx, u, n, func(j *pdfengine.Job) ([]string, error) {
		rep, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), infoStep(), step("doc_print", a))
		if err == nil {
			err = xfaRefusal(rep, 1)
		}
		return []string{"out.pdf"}, err
	}, func(int) string { return base(n.Name) + " (" + name + ").pdf" })
	if err != nil {
		return files.Node{}, err
	}
	return made.Files[0], nil
}

// layoutArgs are doc_print's arguments for l, and the words the new
// file's name gets.
func layoutArgs(l PDFLayout) (map[string]any, string, error) {
	if l.Paper != "A4" && l.Paper != "Letter" {
		return nil, "", fault.Invalid("bad_paper", "Lay the pages out on A4 or Letter")
	}
	a := map[string]any{"doc": 1, "path": "out.pdf", "paper": l.Paper, "comments_forms": "document-and-markups"}
	switch l.Kind {
	case "nup":
		switch l.PerSheet {
		case 2, 4, 6, 9, 16:
		default:
			return nil, "", fault.Invalid("bad_layout", "Put 2, 4, 6, 9 or 16 pages on a sheet")
		}
		a["layout"], a["per_sheet"], a["border"], a["order"] = "multiple", l.PerSheet, l.Border, "horizontal"
		return a, fmt.Sprintf("%d per sheet", l.PerSheet), nil
	case "booklet":
		binding := l.Binding
		if binding == "" {
			binding = "left"
		}
		a["layout"], a["booklet_subset"], a["binding"] = "booklet", "both", binding
		return a, "booklet", nil
	}
	return nil, "", fault.Invalid("bad_layout", "A layout is pages per sheet or a booklet")
}

// freeFileName is name made safe to be a file's: what a PDF calls an
// attachment may hold any character, a file's name may not.
func freeFileName(name, fallback string) string {
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`/\`, r) {
			return '_'
		}
		return r
	}, strings.TrimSpace(path.Base("/"+name)))
	name = strings.TrimLeft(name, ".")
	if len(name) > 200 {
		ext := path.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		name = strings.ToValidUTF8(name[:200-len(ext)], "") + ext
	}
	if !validName(name) {
		return fallback
	}
	return name
}
