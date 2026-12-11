// Package pdfpage reads the text a PDF page shows: the one way Hearth
// asks PDFium for a page's text, so the content index, the Copilot's
// page reader and anything else that reads pages agree on what a page
// says (decisions.md, 2026-12-10, "A page's text is the text it shows").
//
// PDFium's text of a page is the text of everything the page draws,
// seen or not. A page that draws more than it shows then reads as far
// more than its own text. The shape found in ordinary e-books (two
// textbooks made by an HTML-to-PDF converter): a chapter is one form
// 18,000 points tall, and each of its twenty or thirty pages draws the
// whole form, moved up a page's height, through a clip rectangle; every
// page read as the whole chapter. The same happens when pages share one
// content stream and each shows its part through its CropBox.
//
// So a page is read in two steps:
//
//  1. Does any of its text lie outside its visible box (the CropBox
//     within the MediaBox)? The boxes PDFium gives the page's text
//     answer: its lines' boxes for the plain text, read off the text
//     page the text is then read from, and the characters' own boxes
//     for the laid-out text. If none does, the page is read exactly as
//     before, at the same cost.
//  2. If some does, the page is loaded a second time, apart from the
//     copy PDFium keeps for drawing, and the text objects that do not
//     show are taken off that copy: those outside the visible box, and
//     those inside a form drawn through a clip that fall outside the
//     clip. The copy is then read as any page is, so the text keeps
//     PDFium's own order, spaces and line breaks.
//
// What is judged is a text object (one run of text, at most a line), by
// its box: it stays unless less than a quarter of its height, or no more
// than a sliver of its width, shows. A line cut through by the page's
// edge stays whole. Clips are read as rectangles (a path's bounding
// box, which can only keep more), and only where the page draws a form
// through one: text clipped away inside the page's own content stream,
// or by a form's own content, is left as it was, as is everything on a
// page with no text outside its box.
package pdfpage

import (
	"strings"
	"unicode/utf8"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/enums"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"

	"hearth/internal/pdflayout"
)

// Version names how pages are read. The content index stores it with
// each PDF's text (index_texts.reader) and reads again, once, a text
// that an older reader stored and this one would read otherwise: raise
// it whenever a change here changes what some page reads as.
//
//	1: PDFium's text of everything the page draws.
//	2: the text the page shows (this package).
const Version = 2

// Limits on the work one page and one opening of a file may cost.
const (
	// pageObjects is how many page objects are looked at on one page;
	// past it the rest of the page stays as it is. A chapter form of the
	// books above holds about 4,000.
	pageObjects = 400_000
	// formDepth bounds forms within forms.
	formDepth = 12
	// clipPaths and clipSegments bound the clip of one object that is
	// read; a longer one is taken as no clip at all.
	clipPaths, clipSegments = 16, 64
)

// HandleBudget: go-pdfium keeps a small record of every page object
// handed out until the instance is given back (it has no way to free
// one). After this many, Spent says so and the caller opens the file
// again on a fresh instance: about 40 MB. A variable for the tests of
// that reopening, which lower it.
var HandleBudget = 200_000

// shows is how much of a text object's height must lie inside the
// visible part for it to count as shown.
const shows = 0.25

// Reader reads pages of one open document on one PDFium instance.
type Reader struct {
	inst pdfium.Pdfium
	doc  references.FPDF_DOCUMENT
	// handles counts the page objects PDFium was asked for (HandleBudget).
	handles int
	// left is what remains of pageObjects on the page being read.
	left int
}

// On is a Reader for doc, open on inst.
func On(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT) *Reader {
	return &Reader{inst: inst, doc: doc}
}

// Spent says the instance has handed out as many page objects as it
// should hold: the caller closes the document, gives the instance back
// and carries on with a new Reader. Reading on regardless is correct,
// only heavier.
func (r *Reader) Spent() bool { return r.handles >= HandleBudget }

// Text is the text page i (0-based) shows, as PDFium reads it.
//
// The page's text page is made once: its line boxes (FPDFText_CountRects,
// one pass in PDFium) say whether any text lies outside the visible box,
// and when none does the characters are read off that same text page in
// one call, so an ordinary page costs no more than PDFium's own reading
// (go-pdfium's GetPageText, one call a character) and reads the same.
func (r *Reader) Text(i int) (string, error) {
	page := r.byIndex(i)
	view, seen := r.view(page)
	tp, err := r.inst.FPDFText_LoadPage(&requests.FPDFText_LoadPage{Page: page})
	if err != nil {
		return "", err
	}
	if !seen || !r.linesOutside(tp.TextPage, view) {
		text, err := r.runes(tp.TextPage)
		_, _ = r.inst.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: tp.TextPage})
		return text, err
	}
	_, _ = r.inst.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: tp.TextPage})
	var text string
	err = r.apart(i, view, func(p requests.Page) error {
		t, err := r.inst.GetPageText(&requests.GetPageText{Page: p})
		if err != nil {
			return err
		}
		text = t.Text
		return nil
	})
	return text, err
}

// Chars are the characters page i (0-based) shows, each with its box:
// what internal/pdflayout lays out. GetPageTextStructured reads them in
// one pass with its buffers made once per page; asking
// FPDFText_GetCharBox for each character instead costs several times as
// much (go-pdfium makes and frees four buffers in PDFium's memory on
// every call). The boxes themselves say whether any text lies outside
// the visible box, so an ordinary page is read once, as before.
func (r *Reader) Chars(i int) ([]pdflayout.Char, error) {
	page := r.byIndex(i)
	chars, err := r.chars(page)
	if err != nil {
		return nil, err
	}
	view, seen := r.view(page)
	if !seen || !charsOutside(chars, view) {
		return chars, nil
	}
	err = r.apart(i, view, func(p requests.Page) error {
		chars, err = r.chars(p)
		return err
	})
	return chars, err
}

// byIndex names page i by its index, so PDFium's loaded page is shared
// with whoever draws it next.
func (r *Reader) byIndex(i int) requests.Page {
	return requests.Page{ByIndex: &requests.PageByIndex{Document: r.doc, Index: i}}
}

// chars reads a page's characters with their boxes.
func (r *Reader) chars(page requests.Page) ([]pdflayout.Char, error) {
	st, err := r.inst.GetPageTextStructured(&requests.GetPageTextStructured{Page: page, Mode: requests.GetPageTextStructuredModeChars})
	if err != nil {
		return nil, err
	}
	chars := make([]pdflayout.Char, len(st.Chars))
	for c, ch := range st.Chars {
		rn, _ := utf8.DecodeRuneInString(ch.Text)
		if ch.Text == "" {
			rn = 0
		}
		b := ch.PointPosition
		chars[c] = pdflayout.Char{R: rn, Left: b.Left, Bottom: b.Bottom, Right: b.Right, Top: b.Top}
	}
	return chars, nil
}

// runes is a text page's text as go-pdfium's GetPageText gives it
// (each character's Unicode, those PDFium cannot map left out), read in
// one call (FPDFText_GetText) instead of one call a character, which
// was half a dense page's reading. The buffer asked for is two UTF-16
// units a character, so characters past the Basic Multilingual Plane
// (two units each) always fit.
//
// The buffer holds the mark of a word broken at a line's end, which the
// laid-out reader and the index rely on, as U+FFFE; the character holds
// it as U+0002 (bufferMarks). PDFium keeps a few kinds of character out
// of its buffer: when any are missing, charsMissing finds where and puts them
// back; if it cannot (the buffer not in the characters' order, or longer
// than they are), every character is read one call each.
func (r *Reader) runes(tp references.FPDF_TEXTPAGE) (string, error) {
	n, err := r.inst.FPDFText_CountChars(&requests.FPDFText_CountChars{TextPage: tp})
	if err != nil || n.Count <= 0 {
		return "", err
	}
	t, err := r.inst.FPDFText_GetText(&requests.FPDFText_GetText{TextPage: tp, StartIndex: 0, Count: 2 * n.Count})
	if err != nil {
		return "", err
	}
	text := []rune(t.Text)
	if len(text) != n.Count {
		if put, ok := r.charsMissing(tp, text, n.Count); ok {
			text = put
		} else if text, err = r.eachRune(tp, n.Count); err != nil {
			return "", err
		}
	}
	return bufferMarks.Replace(string(text)), nil
}

// bufferMarks turns the text buffer's own marks into what the characters
// hold: PDFium writes U+FFFE in its buffer for the mark of a word broken
// at a line's end, which the character itself holds as U+0002
// (pdflayout.Hyphen); a character with no Unicode (a NUL in the buffer)
// is left out.
var bufferMarks = strings.NewReplacer("\ufffe", "\x02", "\x00", "")

// charsMissing is the text of the page's n characters given text, its
// text buffer, which lacks some: where the buffer's index and the
// character's index part (FPDFText_GetCharIndexFromTextIndex), found by
// halving, the characters between are read and put in. A few calls for
// each place a character is missing. False when the buffer is not in
// the characters' order or a call fails.
func (r *Reader) charsMissing(tp references.FPDF_TEXTPAGE, text []rune, n int) ([]rune, bool) {
	if len(text) == 0 {
		return nil, false
	}
	at := map[int]int{}
	charOf := func(i int) (int, bool) {
		if c, ok := at[i]; ok {
			return c, true
		}
		res, err := r.inst.FPDFText_GetCharIndexFromTextIndex(&requests.FPDFText_GetCharIndexFromTextIndex{TextPage: tp, NTextIndex: i})
		if err != nil || res.CharIndex < i || res.CharIndex >= n {
			return 0, false
		}
		at[i] = res.CharIndex
		return res.CharIndex, true
	}
	// gaps: the character indices with no place in the buffer, in order.
	var gaps []int
	ok := true
	var walk func(lo, hi int)
	walk = func(lo, hi int) {
		if !ok {
			return
		}
		cl, ok1 := charOf(lo)
		ch, ok2 := charOf(hi)
		if !ok1 || !ok2 || ch-hi < cl-lo {
			ok = false
			return
		}
		if ch-hi == cl-lo {
			return // none missing between
		}
		if hi == lo+1 {
			for c := cl + 1; c < ch; c++ {
				gaps = append(gaps, c)
			}
			return
		}
		mid := (lo + hi) / 2
		walk(lo, mid)
		walk(mid, hi)
	}
	first, okFirst := charOf(0)
	if !okFirst {
		return nil, false
	}
	for c := 0; c < first; c++ {
		gaps = append(gaps, c)
	}
	walk(0, len(text)-1)
	last, okLast := charOf(len(text) - 1)
	if !ok || !okLast {
		return nil, false
	}
	for c := last + 1; c < n; c++ {
		gaps = append(gaps, c)
	}
	if len(text)+len(gaps) != n {
		return nil, false
	}
	// Merge: the buffer's characters and the missing ones, in character
	// order (the buffer's i-th character is character i plus the gaps
	// before it).
	out := make([]rune, 0, n)
	g := 0
	for c, i := 0, 0; c < n; c++ {
		if g < len(gaps) && gaps[g] == c {
			g++
			u, err := r.inst.FPDFText_GetUnicode(&requests.FPDFText_GetUnicode{TextPage: tp, Index: c})
			if err != nil {
				return nil, false
			}
			if u.Unicode != 0 {
				out = append(out, rune(u.Unicode))
			}
			continue
		}
		out = append(out, text[i])
		i++
	}
	return out, true
}

// eachRune reads the text page's characters one call each, as
// go-pdfium's GetPageText does.
func (r *Reader) eachRune(tp references.FPDF_TEXTPAGE, n int) ([]rune, error) {
	out := make([]rune, 0, n)
	for c := 0; c < n; c++ {
		u, err := r.inst.FPDFText_GetUnicode(&requests.FPDFText_GetUnicode{TextPage: tp, Index: c})
		if err != nil {
			return nil, err
		}
		if u.Unicode != 0 {
			out = append(out, rune(u.Unicode))
		}
	}
	return out, nil
}

// apart reads, through read, a copy of page i loaded apart from the one
// PDFium keeps for drawing (so pictures of the page are drawn from the
// page as it is), with the text that does not show within view taken
// off. Text and Chars both read a page that draws more than it shows
// through here, so they cannot differ on what it holds.
func (r *Reader) apart(i int, view rect, read func(requests.Page) error) error {
	own, err := r.inst.FPDF_LoadPage(&requests.FPDF_LoadPage{Document: r.doc, Index: i})
	if err != nil {
		return err
	}
	defer r.inst.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: own.Page})
	page := requests.Page{ByReference: &own.Page}
	r.prune(page, view)
	return read(page)
}

// view is the page's visible box (the CropBox within the MediaBox, in
// the page's own unturned space); false when it cannot be read or is
// empty, and the page is then read as it is.
func (r *Reader) view(page requests.Page) (rect, bool) {
	bb, err := r.inst.FPDF_GetPageBoundingBox(&requests.FPDF_GetPageBoundingBox{Page: page})
	if err != nil {
		return rect{}, false
	}
	view := rect{float64(bb.Rect.Left), float64(bb.Rect.Bottom), float64(bb.Rect.Right), float64(bb.Rect.Top)}.ordered()
	return view, !view.empty()
}

// linesOutside says whether a line of the text page reaches past view:
// PDFium's boxes of the page's runs of text, a few dozen on a page.
func (r *Reader) linesOutside(tp references.FPDF_TEXTPAGE, view rect) bool {
	n, err := r.inst.FPDFText_CountRects(&requests.FPDFText_CountRects{TextPage: tp, StartIndex: 0, Count: -1})
	if err != nil {
		return false
	}
	for k := 0; k < n.Count; k++ {
		b, err := r.inst.FPDFText_GetRect(&requests.FPDFText_GetRect{TextPage: tp, Index: k})
		if err != nil {
			continue
		}
		if outside(rect{b.Left, b.Bottom, b.Right, b.Top}.ordered(), view) {
			return true
		}
	}
	return false
}

// charsOutside says whether a character's box reaches past view.
func charsOutside(chars []pdflayout.Char, view rect) bool {
	for _, c := range chars {
		if c.Left == 0 && c.Right == 0 && c.Bottom == 0 && c.Top == 0 {
			continue // no box: a character PDFium made up (a space, a line break)
		}
		if outside(rect{c.Left, c.Bottom, c.Right, c.Top}.ordered(), view) {
			return true
		}
	}
	return false
}

// prune takes off page (a copy loaded apart) the text objects that do
// not show within view. An object PDFium will not tell about stays.
func (r *Reader) prune(page requests.Page, view rect) {
	n, err := r.inst.FPDFPage_CountObjects(&requests.FPDFPage_CountObjects{Page: page})
	if err != nil {
		return
	}
	r.left = pageObjects
	// Last to first: taking one off moves only those after it.
	for i := n.Count - 1; i >= 0 && r.left > 0; i-- {
		o, err := r.inst.FPDFPage_GetObject(&requests.FPDFPage_GetObject{Page: page, Index: i})
		if err != nil {
			continue
		}
		r.took()
		obj := o.PageObject
		drop := func() {
			if _, err := r.inst.FPDFPage_RemoveObject(&requests.FPDFPage_RemoveObject{Page: page, PageObject: obj}); err == nil {
				r.destroy(obj)
			}
		}
		switch r.kind(obj) {
		case enums.FPDF_PAGEOBJ_TEXT:
			if b, ok := r.bounds(obj); ok && lineHidden(b, view) {
				drop()
			}
		case enums.FPDF_PAGEOBJ_FORM:
			b, ok := r.bounds(obj)
			if !ok {
				continue
			}
			window := view.and(r.clip(obj))
			switch {
			case b.and(window).empty():
				drop()
			case !window.holds(b):
				r.pruneForm(obj, r.matrix(obj), window, 1)
			}
		}
	}
}

// pruneForm takes the text objects that do not show within window (in
// page space) out of a form whose own space m maps to the page's, and
// does the same in the forms it draws.
func (r *Reader) pruneForm(form references.FPDF_PAGEOBJECT, m matrix, window rect, depth int) {
	if depth > formDepth {
		return
	}
	n, err := r.inst.FPDFFormObj_CountObjects(&requests.FPDFFormObj_CountObjects{PageObject: form})
	if err != nil {
		return
	}
	for i := n.Count - 1; i >= 0 && r.left > 0; i-- {
		o, err := r.inst.FPDFFormObj_GetObject(&requests.FPDFFormObj_GetObject{PageObject: form, Index: uint64(i)})
		if err != nil {
			continue
		}
		r.took()
		obj := o.PageObject
		drop := func() {
			// go-pdfium's names: PageObject is the form, FormObject the
			// object in it.
			if _, err := r.inst.FPDFFormObj_RemoveObject(&requests.FPDFFormObj_RemoveObject{PageObject: form, FormObject: obj}); err == nil {
				r.destroy(obj)
			}
		}
		kind := r.kind(obj)
		if kind != enums.FPDF_PAGEOBJ_TEXT && kind != enums.FPDF_PAGEOBJ_FORM {
			continue
		}
		in, ok := r.bounds(obj)
		if !ok {
			continue
		}
		b := m.box(in)
		if kind == enums.FPDF_PAGEOBJ_TEXT {
			if lineHidden(b, window) {
				drop()
			}
			continue
		}
		inner := window
		if c := r.clip(obj); c != everywhere {
			inner = window.and(m.box(c))
		}
		switch {
		case b.and(inner).empty():
			drop()
		case !inner.holds(b):
			r.pruneForm(obj, r.matrix(obj).then(m), inner, depth+1)
		}
	}
}

// took counts one page object handed out by PDFium.
func (r *Reader) took() {
	r.handles++
	r.left--
}

// destroy frees an object taken off its page or form (PDFium hands its
// ownership to the caller).
func (r *Reader) destroy(obj references.FPDF_PAGEOBJECT) {
	_, _ = r.inst.FPDFPageObj_Destroy(&requests.FPDFPageObj_Destroy{PageObject: obj})
}

// kind is an object's type (unknown when PDFium will not say).
func (r *Reader) kind(obj references.FPDF_PAGEOBJECT) enums.FPDF_PAGEOBJ {
	t, err := r.inst.FPDFPageObj_GetType(&requests.FPDFPageObj_GetType{PageObject: obj})
	if err != nil {
		return enums.FPDF_PAGEOBJ_UNKNOWN
	}
	return t.Type
}

// bounds is an object's box in the space of what holds it (the page, or
// the form it is in).
func (r *Reader) bounds(obj references.FPDF_PAGEOBJECT) (rect, bool) {
	b, err := r.inst.FPDFPageObj_GetBounds(&requests.FPDFPageObj_GetBounds{PageObject: obj})
	if err != nil {
		return rect{}, false
	}
	return rect{float64(b.Left), float64(b.Bottom), float64(b.Right), float64(b.Top)}.ordered(), true
}

// matrix is a form object's matrix: its own space to the space of what
// holds it (the identity when PDFium will not say).
func (r *Reader) matrix(obj references.FPDF_PAGEOBJECT) matrix {
	m, err := r.inst.FPDFPageObj_GetMatrix(&requests.FPDFPageObj_GetMatrix{PageObject: obj})
	if err != nil {
		return identity
	}
	x := m.Matrix
	return matrix{float64(x.A), float64(x.B), float64(x.C), float64(x.D), float64(x.E), float64(x.F)}
}

// clip is the rectangle an object is clipped to, in the space of what
// holds it: the meeting of its clip paths' bounding boxes (exact for
// the rectangles converters write, never smaller than the true clip
// otherwise); everywhere when it has no clip or one too long to read.
func (r *Reader) clip(obj references.FPDF_PAGEOBJECT) rect {
	out := everywhere
	cp, err := r.inst.FPDFPageObj_GetClipPath(&requests.FPDFPageObj_GetClipPath{PageObject: obj})
	if err != nil {
		return out
	}
	n, err := r.inst.FPDFClipPath_CountPaths(&requests.FPDFClipPath_CountPaths{ClipPath: cp.ClipPath})
	if err != nil || n.Count <= 0 || n.Count > clipPaths {
		return out
	}
	for p := 0; p < n.Count; p++ {
		segs, err := r.inst.FPDFClipPath_CountPathSegments(&requests.FPDFClipPath_CountPathSegments{ClipPath: cp.ClipPath, PathIndex: p})
		if err != nil || segs.Count <= 0 || segs.Count > clipSegments {
			continue
		}
		box, whole := nowhere, true
		for s := 0; s < segs.Count; s++ {
			seg, err := r.inst.FPDFClipPath_GetPathSegment(&requests.FPDFClipPath_GetPathSegment{ClipPath: cp.ClipPath, PathIndex: p, SegmentIndex: s})
			if err != nil {
				whole = false
				break
			}
			r.handles++
			pt, err := r.inst.FPDFPathSegment_GetPoint(&requests.FPDFPathSegment_GetPoint{PathSegment: seg.PathSegment})
			if err != nil {
				whole = false
				break
			}
			box = box.with(float64(pt.X), float64(pt.Y))
		}
		if whole {
			out = out.and(box)
		}
	}
	return out
}
