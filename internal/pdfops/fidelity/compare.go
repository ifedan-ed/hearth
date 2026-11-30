package fidelity

import (
	"bytes"
	"fmt"
	"image"
	"math"
	"sort"
	"strings"
)

// Snapshot is one file as the harness knows it: its bytes, its structure
// (qpdf) and the pages PDFium drew (only those asked for: a long book is
// sampled, while its structure is read whole).
type Snapshot struct {
	Path     string
	Data     []byte
	Password string
	Struct   *Structure
	Pages    map[int]*Page
	Count    int
}

// Expect is what an operation is allowed to change, as the operation
// itself reports it. Everything not named here must stay as it was.
type Expect struct {
	// PageMap gives, for each page of the result, the page of the
	// original it is (0-based), or -1 for a page the operation made.
	PageMap []int
	// Changed are the result's pages the operation edits; every other
	// page must keep its content streams byte for byte.
	Changed map[int]bool
	// Masks are the regions of changed pages that may differ (points from
	// the top-left of the displayed page).
	Masks map[int]Mask
	// Turned is how far the operation turned a page (degrees clockwise).
	Turned map[int]int
	// Tolerance is the channel difference still counted as equal, and
	// AllowedBeyond the share of a page's pixels that may differ by more
	// (compress: recompressed pictures); both 0 for exact operations.
	Tolerance     int
	AllowedBeyond float64
	// NewFonts: the operation may add fonts to changed pages (new text in
	// a standard face, a field's appearance).
	NewFonts bool
	// Rewrites: changed pages may get new content streams (whole-page
	// operations: flatten, OCR, compress). Others must keep theirs.
	Rewrites bool
	// Incremental: the result must be the original plus an appended
	// update (the original's bytes as its first bytes), as a signature
	// requires.
	Incremental bool
	// Allow lists what may change: outlines, attachments, tags, layers,
	// fields, info, xmp, annots, signatures, text, encryption, links.
	Allow map[string]bool
	// TextMayGrow: text may be added outside the mask (OCR's invisible
	// layer) but never removed or moved.
	TextMayGrow bool
	// Drawn are pages whose two pictures the operation drew itself at one
	// exact scale (PDFium.Draw), compared here in place of the ordinary
	// renders: a crop draws the original through the box and the result
	// on the same size of picture. Cutting the box out of the original's
	// ordinary render was wrong on most paper: that render is a whole
	// number of pixels (827 x 1170 for A4 at 100 dpi), so PDFium stretches
	// the page to fill it, the cropped page is stretched by another
	// amount, and every glyph lands up to a pixel off.
	Drawn map[int]Drawn
	// Redrawn are pages whose content the operation moved as a whole (a
	// turn by any angle, a fit to a sheet): the operation compares their
	// pixels itself, the original drawn under the expected map against
	// the result (Draw); here their text is compared as a turned page's.
	Redrawn map[int]bool
}

// Drawn is a page's pair of pictures the operation drew: the original
// as the result must look, and the result, at Scale pixels per point.
// Box is the part of the original page the result shows (points from its
// top-left corner as displayed), for poppler's second opinion.
type Drawn struct {
	Before, After *image.RGBA
	Scale         float64
	Box           Rect
}

// Failure is one way a result broke the guarantee.
type Failure struct {
	File string
	Op   string
	// Page is the result's page, 1-based (0: the document as a whole).
	Page int
	// Kind: pixels, content, fonts, text, annots, outlines, attachments,
	// tags, layers, fields, info, xmp, signatures, validity, incremental,
	// pages, encryption, error.
	Kind   string
	Pixels int
	Detail string
	// Pictures: before, after and the difference (paths in the report).
	Before, After, DiffPic string
	// Renderer names who saw the pixel difference: "pdfium", or
	// "pdfium+poppler" when the second renderer agrees.
	Renderer string
}

func (f Failure) String() string {
	where := "document"
	if f.Page > 0 {
		where = fmt.Sprintf("page %d", f.Page)
	}
	px := ""
	if f.Pixels > 0 {
		px = fmt.Sprintf(" (%d pixels)", f.Pixels)
	}
	seen := ""
	if f.Renderer != "" {
		seen = " [" + f.Renderer + "]"
	}
	return fmt.Sprintf("%s / %s / %s / %s%s: %s%s", f.File, f.Op, where, f.Kind, px, f.Detail, seen)
}

// PixelDiff is one page's comparison, kept for the report's pictures.
type PixelDiff struct {
	Page   int // result page, 1-based
	Before *Page
	After  *Page
	Diff   Diff
}

// Check compares before and after under e and lists every failure, with
// the pixel comparisons made (for pictures).
func Check(file, op string, before, after *Snapshot, e Expect) ([]Failure, []PixelDiff) {
	var fails []Failure
	fail := func(page int, kind, format string, args ...any) {
		fails = append(fails, Failure{File: file, Op: op, Page: page, Kind: kind, Detail: fmt.Sprintf(format, args...)})
	}
	bs, as := before.Struct, after.Struct
	if as.Error != "" {
		fail(0, "validity", "qpdf cannot open the result: %s", as.Error)
		return fails, nil
	}
	if len(as.Pages) != len(e.PageMap) {
		fail(0, "pages", "%d pages, expected %d", len(as.Pages), len(e.PageMap))
		return fails, nil
	}
	checkDocument(bs, as, e, func(kind, format string, args ...any) { fail(0, kind, format, args...) })
	if e.Incremental && !bytes.HasPrefix(after.Data, before.Data) {
		fail(0, "incremental", "the original's bytes were rewritten, not appended to")
	}

	var diffs []PixelDiff
	for i, j := range e.PageMap {
		if j < 0 {
			continue
		}
		page := i + 1
		bp, ap := bs.Pages[j], as.Pages[i]
		changed := e.Changed[i]
		mask := e.Masks[i]
		if ap.Rotate != (bp.Rotate+e.Turned[i]+360)%360 {
			fail(page, "pages", "turned to %d degrees, expected %d", ap.Rotate, (bp.Rotate+e.Turned[i]+360)%360)
		}
		if !changed || !e.Rewrites {
			if !changed && ap.ContentKey() != bp.ContentKey() {
				fail(page, "content", "an untouched page's content streams were rewritten")
			}
		}
		checkFonts(bp.Fonts, ap.Fonts, changed && e.NewFonts, func(format string, args ...any) { fail(page, "fonts", format, args...) })
		if !e.Allow["annots"] {
			checkAnnots(bp, ap, mask, func(format string, args ...any) { fail(page, "annots", format, args...) })
		}

		b, a := before.Pages[j], after.Pages[i]
		if b == nil || a == nil {
			continue
		}
		if e.Redrawn[i] {
			if !e.Allow["text"] {
				checkText(b.Chars, a.Chars, nil, true, false, func(format string, args ...any) { fail(page, "text", format, args...) })
			}
			continue
		}
		// A page only turned, whose content streams are the original's
		// byte for byte, is proven unchanged by its structure: drawing it
		// turned anti-aliases differently from turning the picture, so its
		// pixels are not compared (its text still is).
		if e.Turned[i] != 0 && ap.ContentKey() == bp.ContentKey() {
			if !e.Allow["text"] {
				checkText(b.Chars, a.Chars, nil, true, false, func(format string, args ...any) { fail(page, "text", format, args...) })
			}
			continue
		}
		if dr, ok := e.Drawn[i]; ok {
			b = &Page{Image: dr.Before, Scale: dr.Scale, Chars: b.Chars}
			a = &Page{Image: dr.After, Scale: dr.Scale, Chars: a.Chars}
		}
		img := Rotate(b.Image, e.Turned[i])
		d := Compare(img, a.Image, a.Scale, maskPadded(mask, changed), e.Tolerance)
		diffs = append(diffs, PixelDiff{Page: page, Before: b, After: a, Diff: d})
		allowed := int(e.AllowedBeyond * float64(a.Image.Bounds().Dx()*a.Image.Bounds().Dy()))
		switch {
		case d.SizeChanged:
			fail(page, "pixels", "the page changed size")
		case d.Beyond > allowed:
			fails = append(fails, Failure{File: file, Op: op, Page: page, Kind: "pixels", Pixels: d.Beyond,
				Detail: fmt.Sprintf("%d pixels differ outside the edited region (largest difference %d of 255)", d.Beyond, d.MaxDelta), Renderer: "pdfium"})
		}
		// An untouched page whose content streams are the original's byte
		// for byte has the same text by construction; PDFium's reading of
		// some fonts (control codes, odd encodings) wanders a little from
		// one load to the next, which is not the file's doing.
		same := ap.ContentKey() == bp.ContentKey()
		if !e.Allow["text"] && (changed || !same) {
			checkText(b.Chars, a.Chars, maskPadded(mask, changed), e.Turned[i] != 0, e.TextMayGrow, func(format string, args ...any) { fail(page, "text", format, args...) })
		}
	}
	return fails, diffs
}

// maskPadded is the mask a page is compared under: none for an
// untouched page, the operation's boxes grown by MaskPad otherwise.
func maskPadded(m Mask, changed bool) Mask {
	if !changed {
		return nil
	}
	out := make(Mask, len(m))
	for i, r := range m {
		out[i] = r.Pad(MaskPad)
	}
	return out
}

// checkDocument compares what belongs to the whole document.
func checkDocument(b, a *Structure, e Expect, fail func(kind, format string, args ...any)) {
	if a.Check.Status > max(b.Check.Status, 0) && !(b.Check.Status == 0 && a.Check.Status == 0) {
		fail("validity", "qpdf --check: %d (was %d): %s", a.Check.Status, b.Check.Status, strings.Join(a.Check.Messages, "; "))
	}
	if !e.Allow["encryption"] && a.Encrypted != b.Encrypted {
		fail("encryption", "encrypted %v, was %v", a.Encrypted, b.Encrypted)
	}
	if !e.Allow["outlines"] && !equalStrings(b.Outlines, a.Outlines) {
		fail("outlines", "bookmarks changed: %d before, %d after", len(b.Outlines), len(a.Outlines))
	}
	if !e.Allow["attachments"] && !equalMaps(b.Attachments, a.Attachments) {
		fail("attachments", "attachments changed: %v before, %v after", keys(b.Attachments), keys(a.Attachments))
	}
	if !e.Allow["tags"] && (b.Tags.Present != a.Tags.Present || b.Tags.Elements > a.Tags.Elements) {
		fail("tags", "structure tree: %d elements before, %d after (present %v, %v)", b.Tags.Elements, a.Tags.Elements, b.Tags.Present, a.Tags.Present)
	}
	if !e.Allow["layers"] && !equalStrings(b.Layers, a.Layers) {
		fail("layers", "layers %v before, %v after", b.Layers, a.Layers)
	}
	if !e.Allow["fields"] {
		if missing := minus(b.Fields, a.Fields); len(missing) > 0 {
			fail("fields", "%d form fields lost (%s)", len(missing), strings.Join(first(missing, 5), ", "))
		}
	}
	if !e.Allow["signatures"] && a.Signatures < b.Signatures {
		fail("signatures", "%d signatures before, %d after", b.Signatures, a.Signatures)
	}
	if !e.Allow["info"] {
		for k, v := range b.Info {
			if a.Info[k] != v {
				fail("info", "document information %s: %q became %q", k, v, a.Info[k])
			}
		}
	}
	if !e.Allow["xmp"] && b.XMP != a.XMP {
		fail("xmp", "the XMP metadata changed (beyond its dates and ids)")
	}
}

// fontKey names a font by face and program: the same name with another
// program is a font re-subset or replaced.
func fontKey(f Font) string { return f.Base + "|" + f.Subtype + "|" + f.Program }

// checkFonts checks the page keeps every font it had, unchanged, and gains
// none unless allowed.
func checkFonts(before, after []Font, mayAdd bool, fail func(format string, args ...any)) {
	have := map[string]bool{}
	for _, f := range after {
		have[fontKey(f)] = true
	}
	had := map[string]bool{}
	for _, f := range before {
		had[fontKey(f)] = true
		if !have[fontKey(f)] {
			// The page may have stopped using a font only if the edit took
			// out all of its text, which a fidelity edit never does.
			fail("font %s (%s, embedded %v) is gone or its program changed", f.Base, f.Subtype, f.Embedded)
		}
	}
	if mayAdd {
		return
	}
	for _, f := range after {
		if !had[fontKey(f)] {
			fail("font %s (%s, embedded %v) was added", f.Base, f.Subtype, f.Embedded)
		}
	}
}

// checkAnnots checks annotations outside the mask kept their place and
// appearance. One whose box overlaps the mask is the operation's to
// change (a link over redacted words goes with them).
func checkAnnots(bp, ap PageStruct, mask Mask, fail func(format string, args ...any)) {
	key := func(a Annot) string {
		return fmt.Sprintf("%s|%v|%s|%s|%s", a.Subtype, a.Rect, a.AP, a.URI, a.Field)
	}
	have := map[string]int{}
	for _, a := range ap.Annots {
		have[key(a)]++
	}
	for _, a := range bp.Annots {
		if have[key(a)] > 0 {
			have[key(a)]--
			continue
		}
		if len(a.Rect) == 4 && overlapsAny(Display(a.Rect, bp), mask) {
			continue
		}
		fail("%s annotation at %v changed or is gone", a.Subtype, a.Rect)
	}
}

func overlapsAny(r Rect, mask Mask) bool {
	for _, m := range mask {
		if r.Overlaps(m.Pad(MaskPad)) {
			return true
		}
	}
	return false
}

// CheckText is checkText for callers outside (the second reader's words):
// the failures it finds, as details.
func CheckText(before, after []Char, mask Mask) []string {
	var out []string
	padded := make(Mask, len(mask))
	for i, r := range mask {
		padded[i] = r.Pad(MaskPad)
	}
	checkText(before, after, padded, false, false, func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) })
	return out
}

// checkText compares the characters outside the mask: same text, same
// order, same places (to a hundredth of a point). A turned page compares
// text and order only. With grow, characters may be added (OCR's layer)
// but none of the original's may go.
func checkText(before, after []Char, mask Mask, turned, grow bool, fail func(format string, args ...any)) {
	outside := func(cs []Char) []Char {
		var out []Char
		for _, c := range cs {
			// Spaces and control characters are layout, not text: PDFium
			// places the ones it makes up (word breaks, "\x03") slightly
			// differently from one reading to the next.
			if strings.TrimSpace(c.Text) == "" || isControl(c.Text) || (len(mask) > 0 && mask.CoversBox(c.Box)) {
				continue
			}
			out = append(out, c)
		}
		return out
	}
	b, a := outside(before), outside(after)
	if grow {
		if missing := lostChars(b, a); missing > 0 {
			fail("%d characters outside the edit are gone or moved", missing)
		}
		return
	}
	if turned {
		// The same characters; their order and places follow the turn.
		count := map[string]int{}
		for _, c := range b {
			count[c.Text]++
		}
		for _, c := range a {
			count[c.Text]--
		}
		var diff []string
		for t, n := range count {
			if n != 0 {
				diff = append(diff, fmt.Sprintf("%q: %+d", t, -n))
			}
		}
		if len(diff) > 0 {
			sort.Strings(diff)
			fail("the turned page's text differs: %d characters before, %d after (%s)", len(b), len(a), strings.Join(first(diff, 8), ", "))
		}
		return
	}
	if len(b) != len(a) {
		fail("%d characters outside the edit before, %d after", len(b), len(a))
		return
	}
	moved := 0
	var firstMoved string
	for i := range b {
		if b[i].Text != a[i].Text {
			fail("text outside the edit differs at character %d: %q at %.1f,%.1f became %q at %.1f,%.1f", i, b[i].Text, b[i].Box[0], b[i].Box[1], a[i].Text, a[i].Box[0], a[i].Box[1])
			return
		}
		if !near(b[i].Box, a[i].Box, 0.01) {
			moved++
			if firstMoved == "" {
				firstMoved = fmt.Sprintf("%q at %.2f,%.2f now %.2f,%.2f", b[i].Text, b[i].Box[0], b[i].Box[1], a[i].Box[0], a[i].Box[1])
			}
		}
	}
	if moved > 0 {
		fail("%d characters outside the edit moved (first: %s)", moved, firstMoved)
	}
}

func isControl(s string) bool {
	for _, r := range s {
		if r >= 0x20 && r != 0x7f && r != 0xfffe && r != 0xfffd {
			return false
		}
	}
	return true
}

// lostChars counts characters of b with no equal character at the same
// place in a.
func lostChars(b, a []Char) int {
	type k struct {
		t    string
		x, y int
	}
	key := func(c Char) k { return k{c.Text, int(math.Round(c.Box[0] * 50)), int(math.Round(c.Box[1] * 50))} }
	have := map[k]int{}
	for _, c := range a {
		have[key(c)]++
	}
	lost := 0
	for _, c := range b {
		if have[key(c)] > 0 {
			have[key(c)]--
		} else {
			lost++
		}
	}
	return lost
}

func near(a, b Rect, tol float64) bool {
	for i := range a {
		if math.Abs(a[i]-b[i]) > tol {
			return false
		}
	}
	return true
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// minus is what a has that b lacks.
func minus(a, b []string) []string {
	have := map[string]bool{}
	for _, s := range b {
		have[s] = true
	}
	var out []string
	for _, s := range a {
		if !have[s] {
			out = append(out, s)
		}
	}
	return out
}

func first(s []string, n int) []string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
