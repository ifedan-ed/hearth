package pdfops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"hearth/internal/fault"
	"hearth/internal/fieldrules"
	"hearth/internal/files"
	"hearth/internal/imageops"
	"hearth/internal/pdfengine"
)

// Doc is a PDF as the workspace opens it.
type PDFDoc struct {
	ID      int64  `json:"id"`
	Path    string `json:"path"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	ETag    string `json:"etag"`
	CanEdit bool   `json:"canEdit"`
	// CanShare: others may be asked to sign it (signing.Create).
	CanShare bool `json:"canShare"`
	// CanCreate: new files (splits, exports) may be made next to it.
	CanCreate bool `json:"canCreate"`
	// CanCopy: a copy to go on in may be made next to it (Copy).
	CanCopy bool `json:"canCopy"`
	// Undo, after an Edit saved as an incremental update, is how to go
	// back to the version before it (Service.Undo); absent when the edit
	// had to rewrite the file in full.
	Undo *PDFUndo `json:"undo,omitempty"`
	// MissingLetters, after a Save of typed text, are the letters no font
	// here has, each once: the file keeps them, and shows ? for each.
	MissingLetters string `json:"missingLetters,omitempty"`
}

// PDFUndo names the version before an edit by what it was: the first
// Length bytes of the edited file, whose SHA-256 is Hash. An incremental
// update only appends, so the older version is exactly that prefix and
// undoing writes it back byte for byte. An edit written in full names
// instead the kept version (files' versions) that holds those bytes.
type PDFUndo struct {
	Length int64  `json:"length"`
	Hash   string `json:"hash" maxLength:"64"`
	// Version, for a change written in full, is the id of the file's kept
	// version with the bytes before it.
	Version int64 `json:"version,omitempty"`
}

func (s *Service) doc(ctx context.Context, u files.User, n files.Node) PDFDoc {
	return PDFDoc{ID: n.ID, Path: n.Path, Name: n.Name, Size: n.Size, ETag: n.ETag, CanEdit: s.files.Changeable(ctx, u, n) == nil,
		CanShare: !u.Guest && n.Perm.Has(files.PermShare), CanCreate: s.files.CanAddBeside(ctx, u, n),
		CanCopy: s.files.CanWorkBeside(ctx, u, n)}
}

// Copy makes "name (copy).pdf" next to the PDF, byte for byte the version
// etag names: the workspace's Save as a copy, which then saves what is on
// screen into the new file as Save does. One may copy what one may only
// read; a file changed meanwhile is refused, as a save of it is, and so is
// a folder where the copy could not be changed.
func (s *Service) Copy(ctx context.Context, u files.User, id int64, etag string) (PDFDoc, error) {
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return PDFDoc{}, err
	}
	if !s.files.CanWorkBeside(ctx, u, n) {
		return PDFDoc{}, files.ErrForbidden
	}
	dir := path.Dir(n.Path)
	name, err := s.files.FreeName(ctx, u, dir, base(n.Name)+" (copy).pdf")
	if err != nil {
		return PDFDoc{}, err
	}
	d, err := s.files.CopyEntry(ctx, u, n.Path, path.Join(dir, name), files.CopyOptions{EntryID: n.ID, IfETag: etag})
	if err != nil {
		return PDFDoc{}, err
	}
	return s.doc(ctx, u, d.Node), nil
}

// Info is what the workspace shows about a PDF beyond its pages (which
// the browser reads itself).
type PDFInfo struct {
	PDFDoc
	Pages      int    `json:"pages"`
	Editable   bool   `json:"editable"`
	ReadOnly   string `json:"readOnlyReason,omitempty"`
	Encrypted  bool   `json:"encrypted"`
	Fields     int    `json:"fields"`
	Signatures int    `json:"signatures"`
	// Signed is how many of Signatures are signed (verify is offered).
	Signed int  `json:"signed"`
	OCR    bool `json:"ocr"`
	// Converts: office files can be converted (Export offers more).
	Converts bool `json:"converts"`
	// Locked: the PDF needs a password to open. Nothing else is read;
	// the workspace asks for the password to remove it (Unprotect).
	Locked bool `json:"locked"`
	// Restricted is what the PDF's own security settings do not allow
	// (permissions.go): each kind of change refused (fill, sign,
	// annotate, place, edit, form, content, pages, copy, print), with the
	// sentence that says so. The workspace switches those tools off with
	// that reason. Absent when nothing is restricted.
	Restricted map[string]string `json:"restricted,omitempty"`
}

// Open describes the PDF with id for u.
func (s *Service) Open(ctx context.Context, u files.User, id int64) (PDFInfo, error) {
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return PDFInfo{}, err
	}
	j, err := s.job()
	if err != nil {
		return PDFInfo{}, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return PDFInfo{}, err
	}
	rep, err := run(ctx, j,
		step("doc_open", map[string]any{"path": "in.pdf"}),
		step("form_fields", map[string]any{"doc": 1}),
		step("sign_list", map[string]any{"doc": 1}),
		infoStep())
	if err := passwordFault(err); err == ErrPassword {
		return PDFInfo{PDFDoc: s.doc(ctx, u, n), Locked: true, Encrypted: true, Editable: true}, nil
	} else if errors.Is(err, pdfengine.ErrOutOfMemory) {
		// Too large for the engine's memory (PDF_MEMORY_MB): the browser
		// still shows and searches it; the server's tools say why they are
		// off rather than the file failing to open.
		return PDFInfo{PDFDoc: s.doc(ctx, u, n), ReadOnly: pdfengine.ErrOutOfMemory.Message}, nil
	} else if err != nil {
		return PDFInfo{}, err
	}
	var opened struct {
		Pages     int    `json:"pages"`
		Editable  bool   `json:"editable"`
		Encrypted bool   `json:"encrypted"`
		Reason    string `json:"read_only_reason"`
	}
	var fields struct {
		Count int `json:"count"`
	}
	var sigs struct {
		Count  int `json:"count"`
		Signed int `json:"signed"`
	}
	_ = rep.First(0, &opened)
	_ = rep.First(1, &fields)
	_ = rep.First(2, &sigs)
	// A dynamic XFA form is shown, never changed (ErrDynamicXFA).
	if xfaRefusal(rep, 3) != nil {
		opened.Editable, opened.Reason = false, ErrDynamicXFA.Message
	}
	// What its security settings allow (all, when the answer is missing:
	// the engine refuses each change itself).
	allows, err := allowsOf(rep, 3)
	if err != nil {
		allows = allowsAll
	}
	return PDFInfo{PDFDoc: s.doc(ctx, u, n), Pages: opened.Pages, Editable: opened.Editable, ReadOnly: opened.Reason, Encrypted: opened.Encrypted,
		Fields: fields.Count, Signatures: sigs.Count, Signed: sigs.Signed, OCR: s.OCRReady(), Converts: s.Converts(ctx),
		Restricted: restricted(allows, fields.Count)}, nil
}

// Save stores content the browser made (pdf.js writes annotations,
// comments and form values into the file) as the PDF's new version.
//
// appendAt, when not 0, says body is only what the browser added after
// the file's present bytes: pdf.js saves as an incremental update (the
// file as it was, then the changed objects), so a highlight on a 60 MB
// book sends a few kilobytes, not the book again. appendAt must be the
// file's present size (the version the page has, etag). Such a save is
// an undoable step like an Edit's: its Undo is that prefix.
//
// letters says that what was typed has letters past Western European
// ones, which pdf.js stores without drawing them (saveTyped). check
// refuses a save that makes a signature invalid (brokenRefusal), as the
// other changes do until the person agrees.
func (s *Service) Save(ctx context.Context, u files.User, id int64, etag string, appendAt int64, letters, check bool, body io.Reader) (PDFDoc, error) {
	n, err := s.editable(ctx, u, id, etag)
	if err != nil {
		return PDFDoc{}, err
	}
	if letters || check {
		return s.saveTyped(ctx, u, n, appendAt, letters, check, body)
	}
	if appendAt != 0 {
		return s.saveAppended(ctx, u, n, appendAt, body)
	}
	// Only a PDF replaces a PDF: the first bytes say so.
	head := make([]byte, 5)
	k, _ := io.ReadFull(body, head)
	if string(head[:k]) != "%PDF-" {
		return PDFDoc{}, ErrNotPDF
	}
	out, _, err := s.files.Write(ctx, u, n.Path, atMost(io.MultiReader(bytes.NewReader(head), body), MaxInput), -1, files.WriteOptions{IfMatch: n.ETag})
	if err != nil {
		return PDFDoc{}, err
	}
	return s.doc(ctx, u, out), nil
}

// ErrAppendAt refuses an appended save made from other bytes than the
// file's present ones.
var ErrAppendAt = fault.Conflict("file_changed", "The file changed meanwhile: open it again to save.")

// saveAppended writes n's present bytes and then body (Save's appendAt)
// as n's next version, hashing the present bytes on the way for the undo.
// Both are streamed, so a long book's save takes no memory for the book.
func (s *Service) saveAppended(ctx context.Context, u files.User, n files.Node, appendAt int64, body io.Reader) (PDFDoc, error) {
	if appendAt != n.Size {
		return PDFDoc{}, ErrAppendAt
	}
	// One byte is read before anything is written: nothing added is no
	// change, not a new version.
	first := make([]byte, 1)
	if _, err := io.ReadFull(body, first); errors.Is(err, io.EOF) {
		return PDFDoc{}, ErrNoChange
	} else if err != nil {
		return PDFDoc{}, err
	}
	r, _, err := s.files.Read(ctx, u, n.Path, 0, -1)
	if err != nil {
		return PDFDoc{}, err
	}
	defer r.Close()
	h := sha256.New()
	head := io.TeeReader(io.LimitReader(r, n.Size), h)
	out, _, err := s.files.Write(ctx, u, n.Path, atMost(io.MultiReader(head, bytes.NewReader(first), body), MaxInput), -1, files.WriteOptions{IfMatch: n.ETag})
	if err != nil {
		return PDFDoc{}, err
	}
	d := s.doc(ctx, u, out)
	d.Undo = &PDFUndo{Length: n.Size, Hash: hex.EncodeToString(h.Sum(nil))}
	return d, nil
}

// saveTyped is Save for text the PDF standard fonts have no letters for
// (日本, Привет, a tick mark, Yoruba): pdf.js writes such a text box or
// field without an appearance and leaves drawing it to each program, most
// of which lose those letters. The engine draws them, with its fonts
// embedded, before the one new version is written. Without letters nothing
// is drawn; check: Save.
func (s *Service) saveTyped(ctx context.Context, u files.User, n files.Node, appendAt int64, letters, check bool, body io.Reader) (PDFDoc, error) {
	if appendAt != 0 && appendAt != n.Size {
		return PDFDoc{}, ErrAppendAt
	}
	j, err := s.job()
	if err != nil {
		return PDFDoc{}, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return PDFDoc{}, err
	}
	// flagNew: the flag that asks every program to draw the form's fields
	// itself is pdf.js's own, for the fields it could not draw; else the
	// form had it.
	flagNew := false
	if appendAt != 0 {
		// Kept in the job's folder, not in memory: it may be MaxInput.
		if err := j.Put("added", body, MaxInput); err != nil {
			return PDFDoc{}, err
		}
		added, err := j.Open("added")
		if err != nil {
			return PDFDoc{}, err
		}
		defer added.Close()
		if info, err := added.Stat(); err != nil {
			return PDFDoc{}, err
		} else if info.Size() == 0 {
			return PDFDoc{}, ErrNoChange
		}
		if flagNew, err = contains(added, "/NeedAppearances true"); err != nil {
			return PDFDoc{}, err
		}
		if _, err := added.Seek(0, io.SeekStart); err != nil {
			return PDFDoc{}, err
		}
		in, err := j.Open("in.pdf")
		if err != nil {
			return PDFDoc{}, err
		}
		defer in.Close()
		body = io.MultiReader(in, added)
	}
	// Only a PDF replaces a PDF: the first bytes say so.
	head := make([]byte, 5)
	k, _ := io.ReadFull(body, head)
	if string(head[:k]) != "%PDF-" {
		return PDFDoc{}, ErrNotPDF
	}
	if err := j.Put("typed.pdf", io.MultiReader(bytes.NewReader(head), body), MaxInput); err != nil {
		return PDFDoc{}, err
	}
	var drawn struct {
		Drawn   int    `json:"drawn"`
		Missing string `json:"missing"`
	}
	out := "out.pdf"
	if letters {
		var rep *pdfengine.Report
		rep, err = run(ctx, j, step("doc_open", map[string]any{"path": "typed.pdf"}), step("doc_draw_typed", map[string]any{"doc": 1, "flag_new": flagNew}), saveStep("out.pdf"))
		if err == nil {
			err = rep.First(1, &drawn)
		}
	}
	if ctx.Err() != nil {
		return PDFDoc{}, ctx.Err()
	}
	if err != nil {
		// What was typed is kept all the same, as pdf.js wrote it.
		s.log.Warn("pdf: typed text not drawn", "file", n.ID, "err", err)
	}
	if err != nil || drawn.Drawn == 0 {
		out = "typed.pdf"
	}
	if check {
		steps := []pdfengine.Step{step("doc_open", map[string]any{"path": "in.pdf"}), step("sign_list", map[string]any{"doc": 1})}
		rep, err := run(ctx, j, append(steps, afterListing(steps, out)...)...)
		if err != nil {
			return PDFDoc{}, err
		}
		if err := brokenRefusal(rep, 1, 3); err != nil {
			return PDFDoc{}, err
		}
	}
	d, err := s.keepStep(ctx, u, j, n, out)
	d.MissingLetters = drawn.Missing
	return d, err
}

// contains says whether words stand anywhere in r, read a piece at a time;
// the end of each piece is kept for words that go on in the next.
func contains(r io.Reader, words string) (bool, error) {
	buf := make([]byte, 64<<10)
	kept := 0
	for {
		n, err := r.Read(buf[kept:])
		have := buf[:kept+n]
		if bytes.Contains(have, []byte(words)) {
			return true, nil
		}
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		kept = copy(buf, have[max(0, len(have)-len(words)+1):])
	}
}

// atMost reads r, failing with ErrTooLarge once more than limit bytes
// have come: a file too large is refused, never cut short (a PDF without
// its end is a damaged one).
func atMost(r io.Reader, limit int64) io.Reader { return &capped{r: r, left: limit} }

type capped struct {
	r    io.Reader
	left int64
}

func (c *capped) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if c.left -= int64(n); c.left < 0 {
		return 0, ErrTooLarge
	}
	return n, err
}

// Op is one change in an Edit: pages, text, pictures, form fields.
// Page numbers are 1-based; rectangles are [x0, y0, x1, y1] in points
// from the top-left corner of the page as displayed (rotation applied).
type PDFOp struct {
	// Op: rotate, delete, move, blank, insert, edit_block, image,
	// add_text, add_image, add_field, field_props, field_rules and
	// delete_field (Prepare form), sign_field (a signature's picture put
	// into the form's own signature field Field: filling it, which a
	// locked form allows where drawing on its pages is not),
	// note (a comment), stamp (a rubber stamp: Stamp, in Rect),
	// flatten; and the page and document tools of
	// more.go: watermark, header_footer, remove_marks, crop, reverse,
	// set_info, bookmark, attach, detach, remove, turn (by any angle),
	// fit (to a sheet).
	Op      string    `json:"op" enum:"rotate,delete,move,blank,insert,edit_block,image,add_text,add_image,add_field,field_props,field_rules,delete_field,sign_field,note,stamp,flatten,watermark,header_footer,remove_marks,crop,reverse,set_info,bookmark,attach,detach,remove,turn,fit"`
	Pages   []int     `json:"pages,omitempty" maxItems:"10000"`
	Degrees int       `json:"degrees,omitempty"`
	To      int       `json:"to,omitempty"`
	At      int       `json:"at,omitempty"`
	Page    int       `json:"page,omitempty"`
	Rect    []float64 `json:"rect,omitempty" maxItems:"4"`
	Point   []float64 `json:"point,omitempty" maxItems:"2"`
	// File is another file's id (insert: a PDF; image, add_image: a
	// picture).
	File int64 `json:"file,omitempty"`
	// PNG (add_image instead of File; sign_field) is a picture made in the browser:
	// a signature or initials from the person's saved ones or drawn
	// there and then (Fill & Sign), at most 1 MB.
	PNG []byte `json:"png,omitempty" maxLength:"1398102"`
	// Paragraph (edit_block) is the block's number on the page, as the
	// engine groups the page's text (pdf/text in the browser, text_paragraphs
	// here: the same code on the same bytes).
	Paragraph int `json:"paragraph,omitempty"`
	// Before (edit_block) is the block's text as the editor showed it: if
	// the paragraph with that number reads otherwise, the edit is refused
	// rather than written into the wrong block.
	Before string `json:"before,omitempty" maxLength:"20000"`
	// Ranges (edit_block) are the runs the person made bold or italic: UTF-8
	// byte ranges of Text and the page's face for each, as the editor's
	// layout gave them.
	Ranges []PDFTextRange `json:"ranges,omitempty" maxItems:"1024"`
	Text   string         `json:"text,omitempty" maxLength:"20000"`
	Image  int            `json:"image,omitempty"`
	// Action (image): move takes Rect, the picture's whole new box (a move,
	// a resize, or both); crop takes Rect, the part to keep; remove_crop
	// shows the whole picture again. (bookmark): add, rename, delete, move
	// or page (more.go).
	Action string  `json:"action,omitempty" enum:"move,crop,remove_crop,delete,replace,rotate_by,flip_horizontal,flip_vertical,add,rename,page,"`
	Size   float64 `json:"size,omitempty"`
	// Font, Bold, Italic, Color and Width (add_text) set the new text as
	// the text near it on the page looks (the workspace picks them): one
	// of the standard families, a colour as #rrggbb, and the width it
	// wraps at in points (the engine's default is 200).
	Font   string  `json:"font,omitempty" enum:"helvetica,times,courier,"`
	Bold   bool    `json:"bold,omitempty"`
	Italic bool    `json:"italic,omitempty"`
	Color  string  `json:"color,omitempty" pattern:"^#[0-9a-fA-F]{6}$"`
	Width  float64 `json:"width,omitempty" minimum:"0" maximum:"14400"`
	// Width, DX and Align (edit_block) are the box the block is laid out
	// in when the editor set it: a one-row block widened into the free
	// room beside it so it stays one row, or a box dragged by its
	// handles. Width and DX (its left edge's move) are in points; Align
	// is how the text sits in it. The draft was laid out in the same box.
	DX float64 `json:"dx,omitempty" minimum:"-14400" maximum:"14400"`
	// Stamp (stamp) is which of the standard stamps, as Acrobat names
	// them; it is drawn to fill Rect, the box the person placed it in.
	Stamp string `json:"stamp,omitempty" enum:"approved,completed,confidential,draft,final,for comment,for public release,information only,not approved,not for public release,preliminary results,void,accepted,initial here,rejected,sign here,witness,"`
	Align string `json:"align,omitempty" enum:"left,center,right,"`
	Type  string `json:"type,omitempty" enum:"text,date,checkbox,radio,combo,list,signature,"`
	// Size (add_text: the text's size; edit_block: the whole block set in
	// this size, when the person shrank it to fit) is in points.
	//
	// Substitute (edit_block): the person agreed that characters the
	// block's own fonts have no glyph for are drawn in a matching face.
	// Without it such an edit is refused with missing_glyphs, so a face is
	// never swapped behind their back.
	Substitute bool     `json:"substitute,omitempty"`
	Name       string   `json:"name,omitempty" maxLength:"200"`
	Options    []string `json:"options,omitempty" maxItems:"200"`
	// Field and Fields (field_props, delete_field) name the form fields
	// changed, by their full names; field_props takes Fields to change
	// several at once (only Required and FontSize then), Field for one,
	// which may also be renamed (Name), moved or resized (Rect) and given
	// choices (Options). Group (add_field, radio) is the radio group a
	// new button joins (a new group otherwise), Export the button's value
	// in it (each button of a group needs its own). Widget (delete_field)
	// removes only that widget of the field (1-based: one radio button of
	// a group), the field with its last; (field_props) it is the one Rect
	// moves, the first without it. Required and FontSize
	// (field_props) are set when given; a FontSize of 0 is Auto.
	Field    string   `json:"field,omitempty" maxLength:"200"`
	Fields   []string `json:"fields,omitempty" maxItems:"1000"`
	Group    string   `json:"group,omitempty" maxLength:"200"`
	Export   string   `json:"export,omitempty" maxLength:"200"`
	Widget   int      `json:"widget,omitempty" minimum:"0"`
	Required *bool    `json:"required,omitempty"`
	FontSize *float64 `json:"fontSize,omitempty" minimum:"0" maximum:"200"`
	// Rules (field_rules) are what text field Field takes (rules.go):
	// written into the PDF as AF calls, MaxLen, the Required flag and
	// Hearth's validate script, so every reader enforces them.
	Rules *PDFFieldRules `json:"rules,omitempty"`
	// Margins (crop) are what to cut off each page: left, bottom, right
	// and top in the page's own unrotated units, from its full size.
	Margins []float64 `json:"margins,omitempty" minItems:"4" maxItems:"4"`
	// Angle (turn) is how far the pages' content turns, clockwise, in
	// degrees, any angle; Shrink scales it down so the whole turned page
	// stays on it.
	Angle  float64 `json:"angle,omitempty" minimum:"-360" maximum:"360"`
	Shrink bool    `json:"shrink,omitempty"`
	// Paper (fit) is the sheet the pages are fitted to; Fill covers the
	// whole sheet instead of showing the whole page.
	Paper string `json:"paper,omitempty" enum:"a4,letter,"`
	Fill  bool   `json:"fill,omitempty"`
	// Mark (watermark, header_footer) is what to draw on the pages.
	Mark *PDFStamp `json:"mark,omitempty"`
	// Path and Parent (bookmark) name bookmarks by their 1-based places
	// from the top level ([2, 1]: the first under the second).
	Path   []int `json:"path,omitempty" maxItems:"33"`
	Parent []int `json:"parent,omitempty" maxItems:"33"`
	// Categories (remove) are what to take out of the file; none is all
	// of them (sanitize).
	Categories []string `json:"categories,omitempty" maxItems:"9" enum:"metadata,attachments,comments,form-fields,hidden-text,hidden-layers,bookmarks,links-actions-scripts,private-data"`
}

// runLetters is the distinct letters of a styled run, in order, without
// spaces: what a refusal names when the run would be set in a similar face.
func runLetters(run string) string {
	var b strings.Builder
	for _, c := range run {
		if unicode.IsSpace(c) || strings.ContainsRune(b.String(), c) {
			continue
		}
		b.WriteRune(c)
	}
	return b.String()
}

// PDFTextRange is one styled run of an edit_block's text: in the page's
// own face (FontResource), or, for a run whose face lacks letters and the
// person agreed to a similar one, a standard family with weight and slant.
type PDFTextRange struct {
	Range        []int  `json:"range" minItems:"2" maxItems:"2"`
	FontResource string `json:"font_resource,omitempty" maxLength:"200"`
	Font         string `json:"font,omitempty" enum:"helvetica,times,courier,"`
	Bold         bool   `json:"bold,omitempty"`
	Italic       bool   `json:"italic,omitempty"`
}

// maxOps bounds one Edit.
const maxOps = 200

// Edit applies ops to the PDF in order, as one new version. etag is what
// the person's page has: a file changed meanwhile is refused. On a signed
// PDF a change other than comments makes the signatures invalid: it is
// refused with breaks_signatures (saying how many) unless breakSignatures
// says the person agreed, so the screen asks before anything is saved.
func (s *Service) Edit(ctx context.Context, u files.User, id int64, etag string, ops []PDFOp, breakSignatures bool) (PDFDoc, error) {
	if len(ops) == 0 || len(ops) > maxOps {
		return PDFDoc{}, ErrNoChange
	}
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
	total := n.Size
	steps, checks, err := editSteps(ops, u.Username, func(i int, op PDFOp, kind stageKind) (string, error) {
		if len(op.PNG) > 0 {
			return stagePNG(j, i, op.PNG)
		}
		return s.stageOther(ctx, u, j, i, op.File, kind, &total)
	})
	if err != nil {
		return PDFDoc{}, err
	}
	rep, err := run(ctx, j, steps...)
	if err != nil {
		// A change the document's security refuses is named by what the
		// person asked for (permissions.go), not by the engine's step.
		if f, ok := fault.As(err); ok && f.Code == codeNotAllowed {
			if named := editRefusal(rep, ops); named != nil {
				return PDFDoc{}, named
			}
		}
		return PDFDoc{}, err
	}
	if err := xfaRefusal(rep, 2); err != nil {
		return PDFDoc{}, err
	}
	if err := blockRefusal(rep, checks); err != nil {
		return PDFDoc{}, err
	}
	if !breakSignatures && !onlyComments(ops) {
		if err := signedRefusal(rep); err != nil {
			return PDFDoc{}, err
		}
	}
	return s.keepStep(ctx, u, j, n, "out.pdf")
}

// keepStep stores the job's file name (out.pdf), made from in.pdf (n's content), as
// n's next version and answers it with the way back (Undo):
//
//   - an incremental update (out begins with in byte for byte) goes back
//     to that prefix;
//   - a file the engine had to write in full (deleted pages, flattened
//     or cleaned files) goes back to the version the write kept of in,
//     named by its id, while it is kept (files' version thinning may
//     drop it, and the undo is then refused in words);
//   - out the same as in (a flatten with nothing to flatten) is no
//     change: nothing is written, and the version stays as it was, so
//     the screen's undo steps stay as they were.
func (s *Service) keepStep(ctx context.Context, u files.User, j *pdfengine.Job, n files.Node, name string) (PDFDoc, error) {
	undo, same, err := undoOf(j, "in.pdf", name)
	if err != nil {
		return PDFDoc{}, err
	}
	if same {
		return s.doc(ctx, u, n), nil
	}
	out, err := s.writeBack(ctx, u, j, name, n)
	if err != nil {
		return PDFDoc{}, err
	}
	if undo == nil {
		undo = s.keptBefore(ctx, u, j, out)
	}
	d := s.doc(ctx, u, out)
	d.Undo = undo
	return d, nil
}

// undoOf is the way back from the edit that turned the job's file in
// into out: in's length and hash when out begins with in byte for byte
// (an incremental update), else nil; same when out is in, unchanged.
func undoOf(j *pdfengine.Job, in, out string) (*PDFUndo, bool, error) {
	a, err := j.Open(in)
	if err != nil {
		return nil, false, err
	}
	defer a.Close()
	b, err := j.Open(out)
	if err != nil {
		return nil, false, err
	}
	defer b.Close()
	h := sha256.New()
	n, begins, err := prefixed(io.TeeReader(a, h), b)
	if err != nil || !begins {
		return nil, false, err
	}
	// Nothing after the prefix: the file did not change.
	if k, _ := io.ReadFull(b, make([]byte, 1)); k == 0 {
		return nil, true, nil
	}
	return &PDFUndo{Length: n, Hash: hex.EncodeToString(h.Sum(nil))}, false, nil
}

// prefixed says whether b begins with all of a, and how long a is (when
// it does). A piece of each is in memory at a time: a PDF may be half a
// gigabyte, and several people may be saving one.
func prefixed(a, b io.Reader) (int64, bool, error) {
	x, y := make([]byte, 256<<10), make([]byte, 256<<10)
	var n int64
	for {
		k, err := io.ReadFull(a, x)
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return n, false, err
		}
		if k == 0 {
			return n, true, nil
		}
		if _, rerr := io.ReadFull(b, y[:k]); errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) {
			return n, false, nil
		} else if rerr != nil {
			return n, false, rerr
		}
		if !bytes.Equal(x[:k], y[:k]) {
			return n, false, nil
		}
		n += int64(k)
	}
}

// keptBefore is the way back from a change written in full: the version
// of n's path the write kept of the content before it (the newest one of
// that size whose bytes hash as in.pdf), or nil when none was kept (a
// storage without versions).
func (s *Service) keptBefore(ctx context.Context, u files.User, j *pdfengine.Job, out files.Node) *PDFUndo {
	before, err := j.Open("in.pdf")
	if err != nil {
		return nil
	}
	defer before.Close()
	h := sha256.New()
	size, err := io.Copy(h, before)
	if err != nil {
		return nil
	}
	vs, err := s.files.Versions(ctx, u, out.Path)
	if err != nil {
		return nil
	}
	for _, v := range vs {
		if v.Size != size {
			continue
		}
		// The newest of that size is the one this write kept; its bytes
		// are checked again when it is asked for (Undo).
		return &PDFUndo{Length: v.Size, Hash: hex.EncodeToString(h.Sum(nil)), Version: v.ID}
	}
	return nil
}

// ErrNoUndo refuses an undo whose version is no longer the start of the
// file (it was changed in another way since, or rewritten in full).
var ErrNoUndo = fault.Conflict("no_undo", "This change can no longer be undone here.")

// Undo goes back to the version before an edit: the file's first
// u.Length bytes, which must still hash to u.Hash. etag is the version
// the page has, so an undo never goes back over someone else's change.
// What it writes is a new version (the edited one is kept as a version
// too), byte for byte the file as it was.
func (s *Service) Undo(ctx context.Context, u files.User, id int64, etag string, back PDFUndo) (PDFDoc, error) {
	n, err := s.editable(ctx, u, id, etag)
	if err != nil {
		return PDFDoc{}, err
	}
	if back.Length <= 0 || (back.Version == 0 && back.Length >= n.Size) {
		return PDFDoc{}, ErrNoUndo
	}
	var r io.ReadCloser
	if back.Version != 0 {
		// A change written in full: the version kept of the file before it.
		_, _, vr, err := s.files.ReadVersion(ctx, u, n.Path, back.Version)
		if errors.Is(err, files.ErrNotFound) {
			return PDFDoc{}, ErrNoUndo
		} else if err != nil {
			return PDFDoc{}, err
		}
		r = vr
	} else if r, _, err = s.files.Read(ctx, u, n.Path, 0, back.Length); err != nil {
		return PDFDoc{}, err
	}
	defer r.Close()
	// Copied into a job folder and checked there before anything is
	// written: the older version is never held in memory.
	j, err := s.job()
	if err != nil {
		return PDFDoc{}, err
	}
	defer j.Close()
	h := sha256.New()
	if err := j.Put("back.pdf", io.TeeReader(io.LimitReader(r, back.Length+1), h), -1); err != nil {
		return PDFDoc{}, err
	}
	f, err := j.Open("back.pdf")
	if err != nil {
		return PDFDoc{}, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil {
		return PDFDoc{}, err
	} else if st.Size() != back.Length || hex.EncodeToString(h.Sum(nil)) != back.Hash {
		return PDFDoc{}, ErrNoUndo
	}
	out, _, err := s.files.Write(ctx, u, n.Path, f, back.Length, files.WriteOptions{IfMatch: n.ETag})
	if err != nil {
		return PDFDoc{}, err
	}
	return s.doc(ctx, u, out), nil
}

// Background draws page as the in-place text editor shows it behind a
// block being edited: the page without that block's text (paragraph, as
// text_paragraphs numbers it), as a PNG at dpi. Everything else on the
// page, colours and rules and pictures under the text included, is
// drawn as it is, so the draft's glyphs sit on exactly what the saved
// page will show around them.
func (s *Service) Background(ctx context.Context, u files.User, id int64, page, paragraph int, dpi float64) ([]byte, error) {
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return nil, err
	}
	j, err := s.job()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return nil, err
	}
	render := pdfengine.Step{Tool: "page_render", Args: map[string]any{"doc": 1, "page": page, "dpi": min(max(dpi, 36), 300), "hide_text_block": paragraph}, Out: "bg.png"}
	if _, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), render); err != nil {
		return nil, err
	}
	return j.ReadFile("bg.png")
}

// otherFile copies into the job the other file change i names (a PDF, a
// picture or, to attach, any file) and returns its name there. Edit's
// copies through files.Service as the person; the fidelity harness's
// from its corpus.
type otherFile func(i int, op PDFOp, kind stageKind) (string, error)

// stageKind is what kind of file a change brings into its job.
type stageKind int

const (
	asPDF     stageKind = iota // pages to insert
	asPicture                  // a picture to place, replace or watermark with
	asAny                      // a file to attach
)

// editSteps are the engine steps of an Edit: open in.pdf, list its
// signatures (step 2, for signedRefusal), describe it (step 3, for
// xfaRefusal), each change in order (an edit_block after listings of its
// page's lines and paragraphs and before one of its lines, for
// blockRefusal and the block guard),
// save out.pdf. author signs
// comments (the person, never a name sent along).
func editSteps(ops []PDFOp, author string, other otherFile) ([]pdfengine.Step, []blockCheck, error) {
	steps := []pdfengine.Step{step("doc_open", map[string]any{"path": "in.pdf"}), step("sign_list", map[string]any{"doc": 1}), infoStep()}
	var checks []blockCheck
	for i, op := range ops {
		if op.Op == "field_rules" {
			// A step for each part of the rules (rulesSteps: the script,
			// then the properties), all in this one edit and one Undo.
			more, err := fieldRulesSteps(i, op)
			if err != nil {
				return nil, nil, err
			}
			steps = append(steps, more...)
			continue
		}
		st, err := opStep(i, op, author, other)
		if err != nil {
			return nil, nil, err
		}
		if op.Op == "crop" && len(op.Rect) == 4 && len(op.Pages) > 1 {
			// The engine crops one page to a box at a time (a box is a place
			// on one page; margins suit several).
			for _, p := range op.Pages {
				one := map[string]any{}
				for k, v := range st.Args {
					one[k] = v
				}
				one["pages"] = []int{p}
				steps = append(steps, step(st.Tool, one))
			}
			continue
		}
		if op.Op != "edit_block" {
			steps = append(steps, st)
			continue
		}
		// The page's lines and paragraphs before the block's rewrite and
		// its lines after, for the block guard (blockguard.go); the
		// paragraph listing is also what the edit's number names.
		lines := step("text_lines", map[string]any{"doc": 1, "page": op.Page})
		paras := step("text_paragraphs", map[string]any{"doc": 1, "page": op.Page})
		n := len(steps)
		checks = append(checks, blockCheck{step: n + 1, paragraph: op.Paragraph, before: op.Before, text: op.Text,
			guard: guardSteps{linesBefore: n, parasBefore: n + 1, linesAfter: n + 3}})
		steps = append(steps, lines, paras, st, lines)
	}
	return append(steps, saveStep("out.pdf")), checks, nil
}

// blockCheck is where an edit_block's page was listed (step, 0-based)
// and the block it expects there.
type blockCheck struct {
	step      int
	paragraph int
	before    string
	text      string // the block's new text
	guard     guardSteps
}

// letters is s without its spaces and hyphens.
func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '-' || r == '\u00ad' {
			return -1
		}
		return r
	}, s)
}

// listedParagraph is one paragraph of text_paragraphs' answer.
type listedParagraph struct {
	Paragraph  int    `json:"paragraph"`
	EditorText string `json:"editor_text"`
}

// ErrBlockMoved refuses an edit_block whose paragraph number no longer
// names the block the person edited (the file changed under the editor).
var ErrBlockMoved = fault.Conflict("block_moved", "This text changed meanwhile. Open the PDF again and edit it there.")

// blockRefusal checks each edit_block's paragraph against the text the
// editor showed, by its letters (the editor joins wrapped rows with a
// space where the listing has a newline, and drops the hyphen of a word
// broken at a row's end), then holds each rewrite to the block guard
// (blockguard.go).
func blockRefusal(rep *pdfengine.Report, checks []blockCheck) error {
	for _, c := range checks {
		var list struct {
			Paragraphs []listedParagraph `json:"paragraphs"`
		}
		if err := rep.First(c.step, &list); err != nil {
			return err
		}
		if c.before == "" {
			continue
		}
		i := slices.IndexFunc(list.Paragraphs, func(p listedParagraph) bool { return p.Paragraph == c.paragraph })
		if i < 0 || letters(list.Paragraphs[i].EditorText) != letters(c.before) {
			return ErrBlockMoved
		}
	}
	for _, c := range checks {
		if err := guardBlock(rep, c); err != nil {
			return err
		}
	}
	return nil
}

// onlyComments says whether every change is a comment: an annotation
// added in an incremental update, which signatures allow.
func onlyComments(ops []PDFOp) bool {
	for _, op := range ops {
		if op.Op != "note" && op.Op != "stamp" {
			return false
		}
	}
	return true
}

// signedRefusal reads the sign_list answer of step 2 and refuses with
// breaks_signatures when the document carries signatures.
func signedRefusal(rep *pdfengine.Report) error {
	var sigs struct {
		Signed int `json:"signed"`
	}
	if err := rep.First(1, &sigs); err != nil || sigs.Signed == 0 {
		return err
	}
	what := "its signature"
	if sigs.Signed > 1 {
		what = fmt.Sprintf("its %d signatures", sigs.Signed)
	}
	return fault.Conflict("breaks_signatures", "This PDF is signed. This change makes "+what+" invalid.")
}

// afterListing opens the saved file name as the next document of steps
// and lists its signatures with their verdicts (the last step), for
// brokenRefusal.
func afterListing(steps []pdfengine.Step, name string) []pdfengine.Step {
	doc := 1
	for _, st := range steps {
		if st.Tool == "doc_open" || st.Tool == "doc_create" {
			doc++
		}
	}
	return []pdfengine.Step{step("doc_open", map[string]any{"path": name}), step("sign_list", map[string]any{"doc": doc})}
}

// listedSignature is one signature of sign_list's answer, as
// brokenRefusal reads it.
type listedSignature struct {
	Field  string `json:"field"`
	Signed bool   `json:"signed"`
	Status string `json:"status"`
	// Modification: none, allowed or disallowed (what later revisions
	// changed, judged as Acrobat does under the signature's permissions).
	Modification string `json:"modification"`
}

// brokenRefusal compares the signatures before a change (the sign_list
// answer of step before) with the saved result's (step after) and
// refuses with breaks_signatures when a signature that was intact
// (valid, or intact with an unknown signer) is now invalid or reports
// changes it does not permit (FillForm: filling a signed form is what an
// approval signature permits, and passes).
func brokenRefusal(rep *pdfengine.Report, before, after int) error {
	var was, now struct {
		Signatures []listedSignature `json:"signatures"`
	}
	if err := rep.First(before, &was); err != nil {
		return err
	}
	if !slices.ContainsFunc(was.Signatures, func(s listedSignature) bool { return s.Signed }) {
		return nil
	}
	if err := rep.First(after, &now); err != nil {
		return err
	}
	broken := 0
	for _, w := range was.Signatures {
		if !w.Signed || w.Status == "invalid" || w.Modification == "disallowed" {
			continue
		}
		i := slices.IndexFunc(now.Signatures, func(s listedSignature) bool { return s.Field == w.Field })
		if i < 0 || now.Signatures[i].Status == "invalid" || now.Signatures[i].Modification == "disallowed" {
			broken++
		}
	}
	if broken == 0 {
		return nil
	}
	what := "its signature"
	if broken > 1 {
		what = fmt.Sprintf("%d of its signatures", broken)
	}
	return fault.Conflict("breaks_signatures", "This PDF is signed. This change makes "+what+" invalid.")
}

// infoStep describes document 1 (doc_info), for xfaRefusal.
func infoStep() pdfengine.Step { return step("doc_info", map[string]any{"doc": 1}) }

// ErrDynamicXFA refuses changes to a dynamic XFA form: its pages are laid
// out from the form by the viewer, and the engine writes them back as
// page content on any save, which loses the form for viewers that read
// XFA and blanks the page for those that do not.
var ErrDynamicXFA = fault.Invalid("xfa_dynamic", "This is a dynamic XFA form: it can be read here, not changed.")

// xfaRefusal reads the doc_info answer of step i and refuses a dynamic
// XFA form.
func xfaRefusal(rep *pdfengine.Report, i int) error {
	var info struct {
		XFA string `json:"xfa"`
	}
	if err := rep.First(i, &info); err != nil {
		return err
	}
	if info.XFA == "dynamic" {
		return ErrDynamicXFA
	}
	return nil
}

// saveStep saves document 1 to name as an incremental update: the
// original's bytes stay as they are and only the changed objects are
// appended. Pages the edit did not touch keep their content streams byte
// for byte, existing signatures stay valid where the change is one they
// allow, and nothing is recompressed or renumbered. (PdfCraft writes a
// new file in full when the path differs from the one opened, as Save
// As does; "full": false asks for Save. The engine still writes in full
// where it must: redaction, and a file whose cross-reference table it
// had to rebuild.)
func saveStep(name string) pdfengine.Step {
	return step("doc_save", map[string]any{"doc": 1, "path": name, "full": false})
}

// stageOther copies the file id (a PDF, a picture or any file) that
// change i names into the job, as u, and returns its name there. total is
// the size of what the job holds already: past maxStaged it is refused.
func (s *Service) stageOther(ctx context.Context, u files.User, j *pdfengine.Job, i int, id int64, kind stageKind, total *int64) (string, error) {
	on, err := s.node(ctx, u, id, kind != asPDF)
	if err != nil {
		return "", err
	}
	if *total += on.Size; *total > maxStaged {
		return "", ErrTooMuch
	}
	name := "file" + strconv.Itoa(i)
	switch kind {
	case asPicture:
		return s.stagePicture(ctx, u, j, id, name)
	case asPDF:
		name += ".pdf"
	}
	return name, s.stage(ctx, u, j, on, name)
}

// opStep turns one Op into its engine step.
func opStep(i int, op PDFOp, author string, other otherFile) (pdfengine.Step, error) {
	bad := func(msg string) error { return fault.Invalid("bad_op", fmt.Sprintf("Change %d: %s", i+1, msg)) }
	if len(op.Rect) != 0 && len(op.Rect) != 4 {
		return pdfengine.Step{}, bad("a rectangle has four numbers")
	}
	needPage := func() error {
		if op.Page < 1 {
			return bad("which page?")
		}
		return nil
	}
	a := map[string]any{"doc": 1}
	switch op.Op {
	case "rotate":
		if op.Degrees%90 != 0 || op.Degrees == 0 {
			return pdfengine.Step{}, bad("pages turn by 90, 180 or 270 degrees")
		}
		a["degrees"] = op.Degrees
		if len(op.Pages) > 0 {
			a["pages"] = op.Pages
		}
		return step("page_rotate", a), nil
	case "delete":
		if len(op.Pages) == 0 {
			return pdfengine.Step{}, bad("which pages?")
		}
		a["pages"] = op.Pages
		return step("page_delete", a), nil
	case "move":
		if len(op.Pages) == 0 || op.To < 1 {
			return pdfengine.Step{}, bad("which pages, and where to?")
		}
		a["pages"], a["to"] = op.Pages, op.To
		return step("page_move", a), nil
	case "blank":
		if op.At < 1 {
			return pdfengine.Step{}, bad("where?")
		}
		a["at"] = op.At
		return step("page_insert_blank", a), nil
	case "insert":
		if op.At < 1 {
			return pdfengine.Step{}, bad("where?")
		}
		name, err := other(i, op, asPDF)
		if err != nil {
			return pdfengine.Step{}, err
		}
		a["at"], a["path"] = op.At, name
		if len(op.Pages) > 0 {
			a["pages"] = op.Pages
		}
		return step("page_insert_file", a), nil
	case "edit_block":
		if err := needPage(); err != nil || op.Paragraph < 1 {
			return pdfengine.Step{}, bad("which block?")
		}
		a["page"], a["paragraph"], a["text"], a["substitute"] = op.Page, op.Paragraph, op.Text, op.Substitute
		if op.Size > 0 {
			a["size"] = op.Size
		}
		if op.Width > 0 {
			a["width"], a["dx"] = op.Width, op.DX
			if op.Align != "" {
				a["align"] = op.Align
			}
		}
		if len(op.Ranges) > 0 {
			ranges := make([]map[string]any, len(op.Ranges))
			for k, r := range op.Ranges {
				if len(r.Range) != 2 || r.Range[0] < 0 || r.Range[1] <= r.Range[0] || r.Range[1] > len(op.Text) || (r.FontResource == "") == (r.Font == "") {
					return pdfengine.Step{}, bad("a styled run is outside the text or has no single face")
				}
				if r.Font != "" && !op.Substitute {
					// A run set in a similar face (the editor sends one only when its
					// own face lacks letters) that the person did not agree to: name
					// the run's letters, as the engine's refusal names the missing ones.
					return pdfengine.Step{}, fault.Conflict("missing_glyphs", "This text's font has no letters for some of “"+runLetters(op.Text[r.Range[0]:r.Range[1]])+"”")
				}
				ranges[k] = map[string]any{"range": r.Range}
				if r.FontResource != "" {
					ranges[k]["font_resource"] = r.FontResource
				} else {
					ranges[k]["font"], ranges[k]["bold"], ranges[k]["italic"] = r.Font, r.Bold, r.Italic
				}
			}
			a["ranges"] = ranges
		}
		return step("text_edit", a), nil
	case "image":
		if err := needPage(); err != nil || op.Image < 1 || op.Action == "" {
			return pdfengine.Step{}, bad("which picture, and what to do?")
		}
		a["page"], a["image"], a["action"] = op.Page, op.Image, op.Action
		switch op.Action {
		case "move", "crop":
			if len(op.Rect) != 4 || op.Rect[2] <= op.Rect[0] || op.Rect[3] <= op.Rect[1] {
				return pdfengine.Step{}, bad("where to?")
			}
			a["rect"] = op.Rect
		case "replace":
			name, err := other(i, op, asPicture)
			if err != nil {
				return pdfengine.Step{}, err
			}
			a["path"] = name
		case "rotate_by":
			a["degrees"] = op.Degrees
		}
		return step("image_edit", a), nil
	case "add_text":
		if err := needPage(); err != nil || len(op.Point) != 2 || strings.TrimSpace(op.Text) == "" {
			return pdfengine.Step{}, bad("what text, and where?")
		}
		a["page"], a["at"], a["text"] = op.Page, op.Point, op.Text
		if op.Size > 0 {
			a["size"] = op.Size
		}
		if op.Font != "" {
			a["font"] = op.Font
		}
		if op.Bold {
			a["bold"] = true
		}
		if op.Italic {
			a["italic"] = true
		}
		if op.Color != "" {
			a["color"] = op.Color
		}
		if op.Width > 0 {
			a["width"] = op.Width
		}
		return step("page_add_text", a), nil
	case "add_image":
		// Without Rect the engine places the picture in its own shape,
		// centred, at its own size or smaller to fit the page (the Edit
		// mode's Add a picture; the person moves it after).
		if err := needPage(); err != nil {
			return pdfengine.Step{}, bad("which picture, and where?")
		}
		name, err := other(i, op, asPicture)
		if err != nil {
			return pdfengine.Step{}, err
		}
		a["page"], a["path"] = op.Page, name
		if len(op.Rect) == 4 {
			a["rect"] = op.Rect
			// A signature drawn or typed in the browser (Fill & Sign) keeps
			// its shape in the box, as the page showed it.
			if len(op.PNG) > 0 {
				a["rect"] = pdfengine.FitPNG(op.PNG, op.Rect)
			}
		}
		return step("page_add_image", a), nil
	case "add_field":
		if err := needPage(); err != nil || len(op.Rect) != 4 || op.Type == "" {
			return pdfengine.Step{}, bad("what kind of field, and where?")
		}
		a["page"], a["rect"], a["type"] = op.Page, op.Rect, op.Type
		if op.Name != "" {
			a["name"] = op.Name
		}
		if len(op.Options) > 0 {
			a["options"] = op.Options
		}
		if op.Type == "radio" {
			if op.Group != "" {
				a["group"] = op.Group
			}
			if op.Export != "" {
				a["export"] = op.Export
			}
		}
		return step("form_add_field", a), nil
	case "field_props":
		// One field (renamed, moved, given choices) or several at once
		// (aligned by their own rects in separate ops, or made required).
		switch {
		case op.Field != "" && len(op.Fields) == 0:
			a["field"] = op.Field
			if op.Name != "" && op.Name != op.Field {
				a["name"] = op.Name
			}
			if len(op.Rect) == 4 {
				if op.Rect[2]-op.Rect[0] < 4 || op.Rect[3]-op.Rect[1] < 4 {
					return pdfengine.Step{}, bad("a field must be at least 4 points each way")
				}
				a["rect"] = op.Rect
				if op.Widget > 0 {
					a["widget"] = op.Widget
				}
			}
			if op.Options != nil {
				a["options"] = op.Options
			}
		case op.Field == "" && len(op.Fields) > 0:
			if op.Name != "" || len(op.Rect) > 0 || op.Options != nil {
				return pdfengine.Step{}, bad("several fields take only required and the text size")
			}
			a["fields"] = op.Fields
		default:
			return pdfengine.Step{}, bad("which field?")
		}
		if op.Required != nil {
			a["required"] = *op.Required
		}
		if op.FontSize != nil {
			a["font_size"] = *op.FontSize
		}
		if len(a) == 2 {
			return pdfengine.Step{}, bad("what to change?")
		}
		return step("form_set_props", a), nil
	case "delete_field":
		if op.Field == "" {
			return pdfengine.Step{}, bad("which field?")
		}
		a["field"] = op.Field
		if op.Widget > 0 {
			a["widget"] = op.Widget
		}
		return step("form_delete_field", a), nil
	case "sign_field":
		// The engine draws the picture in the field, fitted and centred;
		// the field gets no value (it is no digital signature).
		if op.Field == "" || len(op.PNG) == 0 {
			return pdfengine.Step{}, bad("which signature field, and what signature?")
		}
		name, err := other(i, op, asPicture)
		if err != nil {
			return pdfengine.Step{}, err
		}
		a["field"], a["path"] = op.Field, name
		return step("form_set_image", a), nil
	case "note":
		if err := needPage(); err != nil || len(op.Point) != 2 || strings.TrimSpace(op.Text) == "" {
			return pdfengine.Step{}, bad("what comment, and where?")
		}
		// The comment is signed with who made it, never a name sent along.
		a["page"], a["type"], a["at"], a["contents"], a["author"] = op.Page, "note", op.Point, op.Text, author
		return step("comment_add", a), nil
	case "stamp":
		if err := needPage(); err != nil || len(op.Rect) != 4 || op.Stamp == "" || op.Rect[2]-op.Rect[0] < 4 || op.Rect[3]-op.Rect[1] < 4 {
			return pdfengine.Step{}, bad("which stamp, and where?")
		}
		// Signed with who placed it, as a comment is.
		a["page"], a["type"], a["stamp"], a["rect"], a["author"] = op.Page, "stamp", op.Stamp, op.Rect, author
		return step("comment_add", a), nil
	case "flatten":
		return step("doc_flatten", a), nil
	}
	if st, ok, err := moreStep(i, op, a, other, bad); ok {
		return st, err
	}
	return pdfengine.Step{}, bad("unknown change " + strconv.Quote(op.Op))
}

// Paragraphs lists the text blocks of a page as the engine groups them
// (text_paragraphs: number, text, rows, box, font, size): what an
// edit_block's Paragraph and Before refer to.
func (s *Service) Paragraphs(ctx context.Context, u files.User, id int64, page int) (json.RawMessage, error) {
	return s.query(ctx, u, id, step("text_paragraphs", map[string]any{"doc": 1, "page": page}))
}

// Images lists the pictures on a page.
func (s *Service) Images(ctx context.Context, u files.User, id int64, page int) (json.RawMessage, error) {
	return s.query(ctx, u, id, step("page_images", map[string]any{"doc": 1, "page": page}))
}

// Fields lists the form fields as the engine's form_fields does, each
// text field with its rules read back (rules.go ruleOf) beside what the
// engine says.
func (s *Service) Fields(ctx context.Context, u files.User, id int64) (json.RawMessage, error) {
	raw, err := s.query(ctx, u, id, step("form_fields", map[string]any{"doc": 1}))
	if err != nil {
		return nil, err
	}
	return withRules(raw)
}

// withRules adds rules to each text field of a form_fields answer,
// keeping every other key as the engine wrote it.
func withRules(raw json.RawMessage) (json.RawMessage, error) {
	var listed struct {
		Count  int                          `json:"count"`
		Fields []map[string]json.RawMessage `json:"fields"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		return nil, err
	}
	for _, f := range listed.Fields {
		var lf fieldrules.Listed
		b, _ := json.Marshal(f)
		if json.Unmarshal(b, &lf) != nil {
			continue
		}
		if r := fieldrules.Of(lf); r != nil {
			f["rules"], _ = json.Marshal(r)
		}
	}
	return json.Marshal(listed)
}

// query runs one read-only step on the PDF and returns its answer.
func (s *Service) query(ctx context.Context, u files.User, id int64, st pdfengine.Step) (json.RawMessage, error) {
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return nil, err
	}
	j, err := s.job()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return nil, err
	}
	rep, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), st)
	if err != nil {
		return nil, err
	}
	return rep.Steps[1].Result[0], nil
}

// Made is what a tool that makes new files returns.
type PDFMade struct {
	Files []files.Node `json:"files"`
}

// Extract copies pages into a new PDF next to the original.
func (s *Service) Extract(ctx context.Context, u files.User, id int64, pages []int) (PDFMade, error) {
	if len(pages) == 0 {
		return PDFMade{}, ErrNoChange
	}
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return PDFMade{}, err
	}
	return s.makeFrom(ctx, u, n, func(j *pdfengine.Job) ([]string, error) {
		return partsJob(ctx, j, [][]int{pages})
	}, func(int) string { return extractName(n.Name, pages) })
}

// extractName names the PDF made of pages of the one called name: by the
// pages, or by how many they are when a file's name cannot hold them all
// (files.ValidName: 250 bytes, some kept for a number after it).
func extractName(name string, pages []int) string {
	if full := base(name) + " (pages " + pageList(pages) + ").pdf"; len(full) <= 240 {
		return full
	}
	return fmt.Sprintf("%s (%d pages).pdf", base(name), len(pages))
}

// partsJob writes each part (pages of in.pdf, 1-based) as part1.pdf,
// part2.pdf, ... and returns their names.
//
// A part is the document with the other pages deleted, written in full:
// what belongs to the whole document stays (its information and XMP
// metadata, tags, layers, attachments, the bookmarks and fields of the
// kept pages), the kept pages' content streams are copied byte for byte,
// and nothing of the deleted pages is left in the file. (PdfCraft's
// page_extract builds a new document from the pages instead, which
// loses the metadata and the structure tree.) One process does every
// part: delete, save, undo, the next.
func partsJob(ctx context.Context, j *pdfengine.Job, parts [][]int) ([]string, error) {
	n, err := pageCount(ctx, j)
	if err != nil {
		return nil, err
	}
	return partSteps(ctx, j, n, parts)
}

// partSteps is partsJob for a document of n pages.
func partSteps(ctx context.Context, j *pdfengine.Job, n int, parts [][]int) ([]string, error) {
	steps := []pdfengine.Step{step("doc_open", map[string]any{"path": "in.pdf"})}
	var names []string
	for i, keep := range parts {
		drop, err := otherPages(n, keep)
		if err != nil {
			return nil, err
		}
		name := "part" + strconv.Itoa(i+1) + ".pdf"
		names = append(names, name)
		if len(drop) > 0 {
			steps = append(steps, step("page_delete", map[string]any{"doc": 1, "pages": drop}))
		}
		steps = append(steps, step("doc_save", map[string]any{"doc": 1, "path": name, "full": true}))
		if len(drop) > 0 && i < len(parts)-1 {
			steps = append(steps, step("edit_undo", map[string]any{"doc": 1}))
		}
	}
	_, err := run(ctx, j, steps...)
	return names, err
}

// otherPages are the pages of a document of n pages not in keep, checking
// keep names pages it has.
func otherPages(n int, keep []int) ([]int, error) {
	kept := map[int]bool{}
	for _, p := range keep {
		if p < 1 || p > n {
			return nil, noPage(p)
		}
		kept[p] = true
	}
	var drop []int
	for p := 1; p <= n; p++ {
		if !kept[p] {
			drop = append(drop, p)
		}
	}
	return drop, nil
}

// noPage refuses a page the PDF does not have.
func noPage(p int) error {
	return fault.Invalid("bad_page", fmt.Sprintf("The PDF has no page %d", p))
}

// Split is how a PDF is cut: Every N pages, Before the given pages, or
// into the given Ranges ([[first, last], ...]).
type PDFSplit struct {
	Every  int      `json:"every,omitempty" minimum:"0"`
	Before []int    `json:"before,omitempty" maxItems:"10000"`
	Ranges [][2]int `json:"ranges,omitempty" maxItems:"1000"`
}

// SplitPDF cuts the PDF into new files next to it, "name (part n).pdf".
func (s *Service) SplitPDF(ctx context.Context, u files.User, id int64, how PDFSplit) (PDFMade, error) {
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return PDFMade{}, err
	}
	return s.makeFrom(ctx, u, n, func(j *pdfengine.Job) ([]string, error) { return splitJob(ctx, j, how) },
		func(i int) string { return fmt.Sprintf("%s (part %d).pdf", base(n.Name), i+1) })
}

// splitJob cuts in.pdf into parts in the job (partsJob) and names them
// in order.
func splitJob(ctx context.Context, j *pdfengine.Job, how PDFSplit) ([]string, error) {
	n, err := pageCount(ctx, j)
	if err != nil {
		return nil, err
	}
	parts, err := splitParts(n, how)
	if err != nil {
		return nil, err
	}
	return partSteps(ctx, j, n, parts)
}

// splitParts are the pages of each part of a document of n pages: the
// given ranges, every N pages, or before the given pages. What was asked
// for is held to the document before any list of pages is made.
func splitParts(n int, how PDFSplit) ([][]int, error) {
	var parts [][]int
	fits := func(count int) error {
		if count > maxParts {
			return fault.Invalid("too_many_parts", fmt.Sprintf("Split into at most %d files", maxParts))
		}
		if count*n > maxPartPages {
			return fault.Invalid("too_many_parts", fmt.Sprintf("A PDF of %d pages splits into at most %d files at a time", n, max(1, maxPartPages/n)))
		}
		return nil
	}
	switch {
	case len(how.Ranges) > 0:
		if err := fits(len(how.Ranges)); err != nil {
			return nil, err
		}
		for _, r := range how.Ranges {
			if r[0] < 1 || r[1] < r[0] {
				return nil, fault.Invalid("bad_range", "A range runs from a page to a later one")
			}
			if r[1] > n {
				return nil, noPage(r[1])
			}
			parts = append(parts, pageRange(r[0], r[1]))
		}
	case how.Every > 0 || len(how.Before) > 0:
		cuts := []int{1}
		// As many pages as the document has, or more, is one part.
		if every := min(how.Every, n); every > 0 {
			for p := 1 + every; p <= n; p += every {
				cuts = append(cuts, p)
			}
		} else {
			for _, p := range slices.Sorted(slices.Values(how.Before)) {
				if p > cuts[len(cuts)-1] && p <= n {
					cuts = append(cuts, p)
				}
			}
		}
		if err := fits(len(cuts)); err != nil {
			return nil, err
		}
		for i, c := range cuts {
			last := n
			if i+1 < len(cuts) {
				last = cuts[i+1] - 1
			}
			parts = append(parts, pageRange(c, last))
		}
	default:
		return nil, ErrNoChange
	}
	return parts, nil
}

// maxParts bounds one split: every part is a file written.
const maxParts = 1000

// maxPartPages bounds a split's parts times the document's pages: each
// part names every page it keeps or drops (partSteps), all in memory at
// once.
const maxPartPages = 20_000_000

// pageRange is the pages first to last.
func pageRange(first, last int) []int {
	var out []int
	for p := first; p <= last; p++ {
		out = append(out, p)
	}
	return out
}

// pageCount opens in.pdf and says how many pages it has (refusing a
// dynamic XFA form, whose parts would lose their pages).
func pageCount(ctx context.Context, j *pdfengine.Job) (int, error) {
	rep, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), infoStep())
	if err != nil {
		return 0, err
	}
	if err := xfaRefusal(rep, 1); err != nil {
		return 0, err
	}
	var opened struct {
		Pages int `json:"pages"`
	}
	return opened.Pages, rep.First(0, &opened)
}

// makeFrom stages n, lets work produce files in the job, and saves them as
// new files next to n, named by name(i).
func (s *Service) makeFrom(ctx context.Context, u files.User, n files.Node, work func(*pdfengine.Job) ([]string, error), name func(int) string) (PDFMade, error) {
	j, err := s.job()
	if err != nil {
		return PDFMade{}, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return PDFMade{}, err
	}
	outs, err := work(j)
	if err != nil {
		return PDFMade{}, err
	}
	made := PDFMade{Files: []files.Node{}}
	for i, o := range outs {
		f, err := s.writeNew(ctx, u, j, o, path.Dir(n.Path), name(i))
		if err != nil {
			return made, err
		}
		made.Files = append(made.Files, f)
	}
	return made, nil
}

// Merge joins PDFs in the order given into a new file in folder.
func (s *Service) Merge(ctx context.Context, u files.User, ids []int64, folder, name string) (files.Node, error) {
	if len(ids) < 2 || len(ids) > 100 {
		return files.Node{}, fault.Invalid("merge_count", "Pick two to a hundred PDFs to merge")
	}
	if name = strings.TrimSpace(name); !validName(name) {
		return files.Node{}, fault.Invalid("bad_name", "Give the merged PDF a name")
	}
	j, err := s.job()
	if err != nil {
		return files.Node{}, err
	}
	defer j.Close()
	var paths []string
	var total int64
	for i, id := range ids {
		n, err := s.node(ctx, u, id, false)
		if err != nil {
			return files.Node{}, err
		}
		if total += n.Size; total > maxStaged {
			return files.Node{}, ErrTooMuch
		}
		p := "in" + strconv.Itoa(i) + ".pdf"
		if err := s.stage(ctx, u, j, n, p); err != nil {
			return files.Node{}, err
		}
		paths = append(paths, p)
	}
	if _, err := run(ctx, j, mergeSteps(paths)...); err != nil {
		return files.Node{}, err
	}
	return s.writeNew(ctx, u, j, "out.pdf", folder, pdfName(name))
}

// maxStaged bounds what one job copies into its folder when it takes many
// files (a merge, a PDF of pictures, an edit that brings in other files):
// each may be MaxInput, and a hundred
// of those would fill the server's disk for everyone.
const maxStaged = 2 << 30

// ErrTooMuch refuses such a job.
var ErrTooMuch = fault.New(413, "too_large", "These files are too large together (2 GB at most)")

// mergeSteps join the staged PDFs paths into out.pdf.
func mergeSteps(paths []string) []pdfengine.Step {
	return []pdfengine.Step{step("doc_combine", map[string]any{"paths": paths, "out": "out.pdf"})}
}

// Compressed is what Compress did.
type PDFCompressed struct {
	Before int64 `json:"before"`
	After  int64 `json:"after"`
	// Saved: the smaller file became the new version (a larger or equal
	// result is not kept).
	Saved bool   `json:"saved"`
	Doc   PDFDoc `json:"doc"`
}

// Compress optimises the PDF (preset standard or mobile, which also lowers
// picture resolution) and keeps the result when it is smaller.
func (s *Service) Compress(ctx context.Context, u files.User, id int64, etag, preset string) (PDFCompressed, error) {
	if preset != "mobile" {
		preset = "standard"
	}
	n, err := s.editable(ctx, u, id, etag)
	if err != nil {
		return PDFCompressed{}, err
	}
	j, err := s.job()
	if err != nil {
		return PDFCompressed{}, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return PDFCompressed{}, err
	}
	rep, err := run(ctx, j, compressSteps(preset)...)
	if f, ok := fault.As(err); ok && strings.Contains(f.Message, "is signed") {
		// Compressing writes the file anew, which no signature survives.
		return PDFCompressed{}, fault.Conflict("signed", "A signed PDF cannot be made smaller: its signatures would become invalid.")
	}
	if err != nil {
		return PDFCompressed{}, err
	}
	if err := xfaRefusal(rep, 1); err != nil {
		return PDFCompressed{}, err
	}
	var r struct {
		Before int64 `json:"bytes_before"`
		After  int64 `json:"bytes_after"`
	}
	if err := rep.First(2, &r); err != nil {
		return PDFCompressed{}, err
	}
	out := PDFCompressed{Before: n.Size, After: r.After, Doc: s.doc(ctx, u, n)}
	if r.After <= 0 || r.After >= n.Size {
		out.After = n.Size
		return out, nil
	}
	saved, err := s.writeBack(ctx, u, j, "out.pdf", n)
	if err != nil {
		return PDFCompressed{}, err
	}
	out.Saved, out.Doc = true, s.doc(ctx, u, saved)
	return out, nil
}

// compressSteps write an optimised copy of in.pdf to out.pdf.
//
// "standard" (Keep the quality) is lossless: pictures keep their
// resolution and their encoding (PdfCraft's own standard preset would
// resample colour pictures to 150 ppi and store them again as JPEG at
// quality 60), so what shrinks is the file's structure: object streams,
// unused objects, uncompressed streams, thumbnails. "mobile" (Smaller
// pictures) is the declared lossy one: pictures to 96 ppi.
func compressSteps(preset string) []pdfengine.Step {
	a := map[string]any{"doc": 1, "path": "out.pdf", "preset": preset}
	if preset == "standard" {
		keep := map[string]any{"downsample": false, "compression": "retain"}
		a["color"], a["gray"], a["mono"] = keep, keep, keep
	}
	return []pdfengine.Step{step("doc_open", map[string]any{"path": "in.pdf"}), infoStep(), step("doc_optimize", a)}
}

// ExportFormats are what Export writes, by extension.
var ExportFormats = []string{"docx", "pptx", "rtf", "html", "md", "txt"}

// Export writes the PDF as a Word, PowerPoint, RTF, HTML, Markdown or
// plain text file next to it (plain text: the pages' text in reading
// order, pages apart by a form feed).
func (s *Service) Export(ctx context.Context, u files.User, id int64, format string) (files.Node, error) {
	ok := false
	for _, f := range ExportFormats {
		ok = ok || f == format
	}
	if !ok {
		return files.Node{}, fault.Invalid("bad_format", "Export to docx, pptx, rtf, html, md or txt")
	}
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return files.Node{}, err
	}
	made, err := s.makeFrom(ctx, u, n, func(j *pdfengine.Job) ([]string, error) {
		tool := "doc_export_office"
		if format == "txt" {
			tool = "doc_export_text"
		}
		args := map[string]any{"doc": 1, "path": "out." + format}
		if tool == "doc_export_office" {
			// The document's title when the PDF names none: the person's
			// name for the file, not the working copy's "in" (Word's and
			// PowerPoint's properties, the web page's <title>).
			args["title"] = base(n.Name)
		}
		_, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), step(tool, args))
		return []string{"out." + format}, err
	}, func(int) string { return base(n.Name) + "." + format })
	if err != nil {
		return files.Node{}, err
	}
	return made.Files[0], nil
}

// Comparison is doc_compare's answer as it comes (changes with their old
// and new text, pages and boxes in points from the bottom-left, and the
// regions that look different), plus what was compared.
type PDFComparison struct {
	Old string `json:"old"`
	// OldTime is set when the older one is a kept version: when it was
	// saved, for the browser to show in the person's own time zone.
	OldTime *time.Time      `json:"oldTime,omitempty"`
	New     string          `json:"new"`
	Result  json.RawMessage `json:"result"`
}

// Compare compares the PDF (the newer) with an older one: another PDF
// (other) or one of its own kept versions (version).
func (s *Service) Compare(ctx context.Context, u files.User, id, other, version int64) (PDFComparison, error) {
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return PDFComparison{}, err
	}
	j, err := s.job()
	if err != nil {
		return PDFComparison{}, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "new.pdf"); err != nil {
		return PDFComparison{}, err
	}
	var oldName string
	var oldTime *time.Time
	switch {
	case version > 0:
		_, v, r, err := s.files.ReadVersion(ctx, u, n.Path, version)
		if err != nil {
			return PDFComparison{}, err
		}
		err = j.Put("old.pdf", r, MaxInput)
		r.Close()
		if err != nil {
			return PDFComparison{}, err
		}
		oldName, oldTime = "Earlier version", &v.MTime
	case other > 0:
		on, err := s.node(ctx, u, other, false)
		if err != nil {
			return PDFComparison{}, err
		}
		if err := s.stage(ctx, u, j, on, "old.pdf"); err != nil {
			return PDFComparison{}, err
		}
		oldName = on.Name
	default:
		return PDFComparison{}, fault.Invalid("compare_what", "Pick a version or another PDF to compare with")
	}
	rep, err := run(ctx, j, step("doc_open", map[string]any{"path": "new.pdf"}), step("doc_open", map[string]any{"path": "old.pdf"}),
		step("doc_compare", map[string]any{"doc": 1, "other": 2, "visual": true, "limit": 2000}))
	if err != nil {
		return PDFComparison{}, err
	}
	return PDFComparison{Old: oldName, OldTime: oldTime, New: n.Name, Result: rep.Steps[2].Result[0]}, nil
}

// NewPDF is a PDF to make: From blank (Pages pages), text (Text) or
// images (the picture files Images, a page each).
type NewPDF struct {
	Folder string  `json:"folder" maxLength:"4096"`
	Name   string  `json:"name" maxLength:"250"`
	From   string  `json:"from" enum:"blank,text,images"`
	Pages  int     `json:"pages,omitempty" minimum:"0" maximum:"1000"`
	Text   string  `json:"text,omitempty" maxLength:"1000000"`
	Images []int64 `json:"images,omitempty" maxItems:"500"`
	// Paper (images) is the sheet every picture is fitted to, lying or
	// standing as the picture does; without it a page is as large as its
	// picture. Margin is the empty edge on that sheet.
	Paper  string  `json:"paper,omitempty" enum:"a4,letter,"`
	Margin float64 `json:"margin,omitempty" minimum:"0" maximum:"50" doc:"The empty edge around each picture on the paper, in millimetres"`
}

// papers are the sheets of NewPDF, in points, as the engine's page_fit
// knows them.
var papers = map[string][2]float64{"a4": {595.276, 841.89}, "letter": {612, 792}}

// Create makes a new PDF in a folder.
func (s *Service) Create(ctx context.Context, u files.User, in NewPDF) (files.Node, error) {
	if !s.Enabled() {
		return files.Node{}, pdfengine.ErrOff
	}
	name := strings.TrimSpace(in.Name)
	if !validName(name) {
		return files.Node{}, fault.Invalid("bad_name", "Give the PDF a name")
	}
	j, err := s.job()
	if err != nil {
		return files.Node{}, err
	}
	defer j.Close()
	a := map[string]any{"from": in.From}
	switch in.From {
	case "blank":
		a["pages"] = max(1, in.Pages)
	case "text":
		if strings.TrimSpace(in.Text) == "" {
			return files.Node{}, fault.Invalid("no_text", "Type the text the PDF holds")
		}
		a["text"] = in.Text
	case "images":
		if len(in.Images) == 0 {
			return files.Node{}, fault.Invalid("no_images", "Pick the pictures, a page each")
		}
		var paths []string
		var total int64
		for i, id := range in.Images {
			n, err := s.node(ctx, u, id, true)
			if err != nil {
				return files.Node{}, err
			}
			if total += n.Size; total > maxStaged {
				return files.Node{}, ErrTooMuch
			}
			p, err := s.stagePicture(ctx, u, j, id, "img"+strconv.Itoa(i))
			if err != nil {
				return files.Node{}, err
			}
			paths = append(paths, p)
		}
		a["paths"] = paths
	default:
		return files.Node{}, fault.Invalid("bad_from", "A new PDF is blank, from text or from pictures")
	}
	steps := []pdfengine.Step{step("doc_create", a)}
	sheet, fitted := papers[in.Paper]
	fitted = fitted && in.From == "images"
	edge := in.Margin * 72 / 25.4
	if fitted {
		steps = append(steps, step("page_fit", map[string]any{"doc": 1, "width": sheet[0] - 2*edge, "height": sheet[1] - 2*edge}))
	}
	out := "out.pdf"
	rep, err := run(ctx, j, append(steps, step("doc_save", map[string]any{"doc": 1, "path": out}))...)
	if err != nil {
		return files.Node{}, err
	}
	if fitted && edge > 0 {
		var fit struct {
			Sizes [][2]float64 `json:"page_sizes"`
		}
		if err := rep.First(1, &fit); err != nil {
			return files.Node{}, err
		}
		if _, err := run(ctx, j, edgeSteps(out, "edged.pdf", fit.Sizes, edge)...); err != nil {
			return files.Node{}, err
		}
		out = "edged.pdf"
	}
	return s.writeNew(ctx, u, j, out, in.Folder, pdfName(name))
}

// edgeSteps puts an empty edge around every page of from (their sizes in
// points) and saves it as to: the page grows outward around what is on
// it. It is a second run because which way each page lies is known only
// from the first one's answer.
func edgeSteps(from, to string, sizes [][2]float64, edge float64) []pdfengine.Step {
	steps := []pdfengine.Step{step("doc_open", map[string]any{"path": from})}
	for i, s := range sizes {
		steps = append(steps, step("page_set_box", map[string]any{"doc": 1, "pages": []int{i + 1}, "box": "media",
			"rect": []float64{-edge, -edge, s[0] + edge, s[1] + edge}}))
	}
	return append(steps, step("doc_save", map[string]any{"doc": 1, "path": to}))
}

// pictureExts are the picture types the engine places on pages.
var pictureExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".tif": true, ".tiff": true, ".gif": true, ".bmp": true}

// convertedExts are picture types the picture engine turns into one the
// PDF engine places: photos from phones (HEIC, HEIF) and the web's own
// kinds (WebP, AVIF).
var convertedExts = map[string]bool{".heic": true, ".heif": true, ".webp": true, ".avif": true}

// stagePicture copies the picture file id into the job as name plus its
// extension and returns that name. HEIC, WebP and AVIF pictures, and
// JPEGs a camera stored turned (EXIF orientation), go through the
// picture engine first, so the page shows them upright: as JPEG, or as
// PNG when they have transparency.
func (s *Service) stagePicture(ctx context.Context, u files.User, j *pdfengine.Job, id int64, name string) (string, error) {
	n, err := s.node(ctx, u, id, true)
	if err != nil {
		return "", err
	}
	ext := strings.ToLower(path.Ext(n.Name))
	native := pictureExts[ext]
	if !native && !convertedExts[ext] {
		return "", fault.Invalid("not_image", n.Name+" is not a picture a page can hold (PNG, JPEG, HEIC, WebP, AVIF, TIFF, GIF or BMP)")
	}
	if (ext == ".jpg" || ext == ".jpeg" || !native) && s.images.Enabled() {
		r, _, err := s.files.Read(ctx, u, n.Path, 0, -1)
		if err != nil {
			return "", err
		}
		info, err := s.images.Info(ctx, io.LimitReader(r, MaxInput))
		r.Close()
		if err != nil {
			return "", fault.Invalid("not_image", n.Name+" cannot be read as a picture")
		}
		if native && info.Orientation <= 1 {
			return name + ext, s.stage(ctx, u, j, n, name+ext)
		}
		format, out := imageops.JPEG, ".jpg"
		if info.Alpha {
			format, out = imageops.PNG, ".png"
		}
		r, _, err = s.files.Read(ctx, u, n.Path, 0, -1)
		if err != nil {
			return "", err
		}
		defer r.Close()
		res, err := s.images.Render(ctx, io.LimitReader(r, MaxInput), imageops.Recipe{Output: imageops.Output{Format: format, Quality: 92}}, nil, 0)
		if err != nil {
			return "", err
		}
		defer res.Close()
		return name + out, j.Put(name+out, res.File, MaxInput)
	}
	if !native {
		return "", fault.New(503, "images_off", n.Name+" needs the picture engine, which is not set up on this server")
	}
	return name + ext, s.stage(ctx, u, j, n, name+ext)
}

// maxPNG bounds a picture sent with a change (a signature).
const maxPNG = 1 << 20

// stagePNG puts a picture sent with change i into the job, once it is
// checked to be a real PNG of sensible size: its bytes go into the PDF.
func stagePNG(j *pdfengine.Job, i int, data []byte) (string, error) {
	if len(data) > maxPNG {
		return "", fault.Invalid("bad_picture", "The picture is larger than 1 MB")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 8 || cfg.Height < 8 || cfg.Width > 4000 || cfg.Height > 4000 {
		return "", fault.Invalid("bad_picture", "The picture is not a PNG of 8 to 4000 pixels a side")
	}
	name := "file" + strconv.Itoa(i) + ".png"
	return name, j.PutBytes(name, data)
}

// pageList writes pages as "1-3, 7".
func pageList(pages []int) string {
	var b strings.Builder
	for i := 0; i < len(pages); i++ {
		k := i
		for k+1 < len(pages) && pages[k+1] == pages[k]+1 {
			k++
		}
		if b.Len() > 0 {
			b.WriteString(", ")
		}
		b.WriteString(strconv.Itoa(pages[i]))
		if k > i {
			b.WriteString("-" + strconv.Itoa(pages[k]))
		}
		i = k
	}
	return b.String()
}
