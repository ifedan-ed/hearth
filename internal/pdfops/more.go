package pdfops

// The page and document tools that are changes like any other Edit
// (watermarks, headers and footers, page numbers, crop, turning by any
// angle, fitting to a sheet, reverse, the
// document's information, bookmarks, attachments, removing what a file
// carries): each is one engine step in the same job as the rest of an
// Edit, so it is saved as an update appended to the file, undone and
// redone as one step, refused on a signed PDF unless the person agrees,
// and held to the fidelity harness like the other edits.

import (
	"fmt"
	"math"
	"strings"

	"hearth/internal/pdfengine"
)

// PDFStamp is what a watermark or a header and footer draws.
//
// A watermark is Text, or a picture (the PDFOp's File); turned by
// Degrees (counter-clockwise), at Opacity, at Scale of the page (a
// picture) or Size points (text; 0 fits it to the page), on top of the
// page or Behind it.
//
// A header and footer is up to three boxes each (left, centre, right)
// in Font at Size, Margins from the page's edges, with page numbers
// counting from Start on the first page marked: in a box, <<1>> is the
// page's number, <<n>> the document's pages, and the dates and Bates
// numbers PdfCraft knows (docs: docs/features.md, "PDF").
type PDFStamp struct {
	Text    string    `json:"text,omitempty" maxLength:"2000"`
	Opacity float64   `json:"opacity,omitempty" minimum:"0" maximum:"1"`
	Degrees float64   `json:"degrees,omitempty" minimum:"-360" maximum:"360"`
	Scale   float64   `json:"scale,omitempty" minimum:"0" maximum:"1"`
	Size    float64   `json:"size,omitempty" minimum:"0" maximum:"500"`
	Color   string    `json:"color,omitempty" pattern:"^(#[0-9a-fA-F]{6})?$"`
	Behind  bool      `json:"behind,omitempty"`
	Header  [3]string `json:"header,omitempty" maxLength:"500"`
	Footer  [3]string `json:"footer,omitempty" maxLength:"500"`
	Font    string    `json:"font,omitempty" enum:"helvetica,times,courier,"`
	// Margins are the top, bottom, left and right margins in points
	// (the engine's default: 36, 36, 72, 72).
	Margins []float64 `json:"margins,omitempty" minItems:"4" maxItems:"4"`
	Start   int       `json:"start,omitempty" minimum:"0" maximum:"1000000"`
	// Replace takes the file's earlier marks of this kind away first
	// (a header and footer made in Hearth, or one other tools made the
	// same way).
	Replace bool `json:"replace,omitempty"`
}

// fonts are the header and footer's families, by the names the engine takes.
var fonts = map[string]string{"helvetica": "Helvetica", "times": "Times", "courier": "Courier"}

// boxes are the engine's header and footer arguments, in PDFStamp's order.
var boxes = [2][3]string{{"header_left", "header_center", "header_right"}, {"footer_left", "footer_center", "footer_right"}}

// moreStep turns the tools of this file into their engine steps; ok is
// false for an op it does not know. a is the step's arguments so far
// ({"doc": 1}); bad words a refusal of change i.
func moreStep(i int, op PDFOp, a map[string]any, other otherFile, bad func(string) error) (st pdfengine.Step, ok bool, err error) {
	if len(op.Pages) > 0 {
		a["pages"] = op.Pages
	}
	switch op.Op {
	case "watermark":
		m := op.Mark
		if m == nil || (strings.TrimSpace(m.Text) == "" && op.File == 0) {
			return st, true, bad("a watermark is a text or a picture")
		}
		if op.File != 0 {
			name, err := other(i, op, asPicture)
			if err != nil {
				return st, true, err
			}
			a["file"] = name
			if m.Scale > 0 {
				a["scale"] = m.Scale
			}
		} else {
			a["text"] = m.Text
			if m.Size > 0 {
				a["font_size"] = m.Size
			}
		}
		a["opacity"], a["rotation"], a["behind"], a["replace"] = clampOpacity(m.Opacity), m.Degrees, m.Behind, m.Replace
		if m.Color != "" {
			a["color"] = m.Color
		}
		return step("doc_watermark", a), true, nil
	case "header_footer":
		m := op.Mark
		if m == nil {
			return st, true, bad("what goes in the header or footer?")
		}
		any := false
		for k, row := range [2][3]string{m.Header, m.Footer} {
			for j, text := range row {
				if strings.TrimSpace(text) != "" {
					a[boxes[k][j]], any = text, true
				}
			}
		}
		if !any {
			return st, true, bad("what goes in the header or footer?")
		}
		if f := fonts[m.Font]; f != "" {
			a["font"] = f
		}
		if m.Size > 0 {
			a["font_size"] = m.Size
		}
		if m.Color != "" {
			a["color"] = m.Color
		}
		if len(m.Margins) == 4 {
			a["margins"] = m.Margins
		}
		if m.Start > 0 {
			a["start_number"] = m.Start
		}
		a["replace"] = m.Replace
		return step("doc_header_footer", a), true, nil
	case "remove_marks":
		if op.Name != "header_footer" && op.Name != "watermark" {
			return st, true, bad("remove headers and footers, or watermarks")
		}
		delete(a, "pages")
		a["kind"] = op.Name
		return step("doc_remove_marks", a), true, nil
	case "crop":
		// Rect is the part of the page to keep, in points from the top-left
		// corner of the page as displayed, or Margins are cut off; neither
		// puts the whole page back.
		switch {
		case len(op.Rect) == 4 && len(op.Margins) == 0:
			if op.Rect[2]-op.Rect[0] < 18 || op.Rect[3]-op.Rect[1] < 18 {
				return st, true, bad("a cropped page is at least a quarter of an inch each way")
			}
			a["rect"] = op.Rect
		case len(op.Margins) == 4 && len(op.Rect) == 0:
			for _, m := range op.Margins {
				if m < 0 || m > 14400 {
					return st, true, bad("margins are 0 or more")
				}
			}
			a["margins"] = op.Margins
		case len(op.Rect) != 0 || len(op.Margins) != 0:
			return st, true, bad("crop to a box or by four margins")
		}
		return step("page_set_box", a), true, nil
	case "turn":
		// Any angle the content turns by inside the page's box (a turn
		// of the sheet by right angles is rotate); the engine maps links,
		// comments, fields and bookmarks with it (the engine's commit "Hearth patch 0022").
		if math.IsNaN(op.Angle) || math.Abs(op.Angle) > 360 || math.Mod(op.Angle, 360) == 0 {
			return st, true, bad("turn by an angle between -360 and 360 degrees, not a whole circle")
		}
		a["degrees"], a["shrink"] = op.Angle, op.Shrink
		return step("page_turn", a), true, nil
	case "fit":
		if op.Paper != "a4" && op.Paper != "letter" {
			return st, true, bad("fit to A4 or Letter")
		}
		a["paper"], a["fill"] = op.Paper, op.Fill
		return step("page_fit", a), true, nil
	case "reverse":
		if len(op.Pages) == 1 {
			return st, true, bad("reverse two pages or more")
		}
		return step("page_reverse", a), true, nil
	case "set_info":
		if !infoKey(op.Name) {
			return st, true, bad("a document property is a name without spaces or / # ( ) < > [ ] { } %")
		}
		a["key"], a["value"] = op.Name, op.Text
		return step("doc_set_info", a), true, nil
	case "bookmark":
		return bookmarkStep(op, a, bad)
	case "attach":
		if op.File == 0 || !validName(op.Name) {
			return st, true, bad("which file, under what name?")
		}
		name, err := other(i, op, asAny)
		if err != nil {
			return st, true, err
		}
		a["path"], a["name"] = name, op.Name
		return step("attachment_add", a), true, nil
	case "detach":
		if op.Name == "" {
			return st, true, bad("which attachment?")
		}
		a["name"] = op.Name
		return step("attachment_delete", a), true, nil
	case "remove":
		delete(a, "pages")
		if len(op.Categories) > 0 {
			a["categories"] = op.Categories
		}
		return step("doc_remove_hidden", a), true, nil
	}
	return st, false, nil
}

// bookmarkStep is one change to the bookmarks: add (Text under Parent,
// to Page, at position At), rename (Path to Text), delete (Path), move
// (Path under Parent at At) or page (Path to Page).
func bookmarkStep(op PDFOp, a map[string]any, bad func(string) error) (pdfengine.Step, bool, error) {
	delete(a, "pages")
	if op.Action != "add" && len(op.Path) == 0 {
		return pdfengine.Step{}, true, bad("which bookmark?")
	}
	if len(op.Path) > 0 {
		a["path"] = op.Path
	}
	title := strings.TrimSpace(op.Text)
	switch op.Action {
	case "add":
		if title == "" || op.Page < 1 {
			return pdfengine.Step{}, true, bad("a bookmark has a title and a page")
		}
		a["title"], a["page"] = title, op.Page
		if len(op.Parent) > 0 {
			a["parent"] = op.Parent
		}
		if op.At > 0 {
			a["position"] = op.At
		}
		return step("bookmark_add", a), true, nil
	case "rename":
		if title == "" {
			return pdfengine.Step{}, true, bad("a bookmark has a title")
		}
		a["title"] = title
		return step("bookmark_rename", a), true, nil
	case "delete":
		return step("bookmark_delete", a), true, nil
	case "move":
		if len(op.Parent) > 0 {
			a["parent"] = op.Parent
		}
		if op.At > 0 {
			a["position"] = op.At
		}
		return step("bookmark_move", a), true, nil
	case "page":
		if op.Page < 1 {
			return pdfengine.Step{}, true, bad("which page?")
		}
		a["page"] = op.Page
		return step("bookmark_set_page", a), true, nil
	}
	return pdfengine.Step{}, true, bad(fmt.Sprintf("a bookmark is added, renamed, deleted, moved or pointed at a page, not %q", op.Action))
}

// clampOpacity is a mark's opacity, 0.5 when none is given (a mark that
// cannot be seen is never what was meant).
func clampOpacity(o float64) float64 {
	if o <= 0 || o > 1 {
		return 0.5
	}
	return o
}

// infoKey says whether k may name a document property: what the PDF's
// information dictionary allows as a name, at most 127 bytes.
func infoKey(k string) bool {
	return k != "" && len(k) <= 127 && !strings.ContainsAny(k, " \t\r\n/#()<>[]{}%")
}
