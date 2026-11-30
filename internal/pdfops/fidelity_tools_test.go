package pdfops

// The fidelity harness's operations for the page and document tools
// (more.go, wholefile.go): each is applied as Hearth applies it and held
// to what it may change. Marks may change only their bands (headers,
// footers, page numbers) or, for a watermark, the page's picture but
// none of its structure; a crop shows exactly the cropped part of the
// original page, its content streams untouched; reversing, properties,
// bookmarks and attachments change only what they name; repair and a
// password put on and taken off again write the file anew and change
// nothing that shows.

import (
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"

	"hearth/internal/pdfengine"
	"hearth/internal/pdfops/fidelity"
)

func toolOperations() []fidOp {
	return []fidOp{
		{"watermark", true, opWatermark},
		{"header_footer", false, opHeaderFooter},
		{"page_numbers", true, opPageNumbers},
		{"crop", true, opCrop},
		{"reverse", false, opReverse},
		{"set_info", false, opSetInfo},
		{"bookmark_add", false, opBookmarkAdd},
		{"attach", false, opAttach},
		{"remove_comments", false, opRemoveComments},
		{"repair", false, opRepair},
		{"password_roundtrip", false, opPasswordRoundtrip},
		{"page_angle", true, opPageAngle},
		{"page_fit", true, opPageFit("a4", false)},
		{"page_fill", false, opPageFit("letter", true)},
	}
}

// size is page i's size as displayed (0-based), in points.
func (r *opRun) size(i int) (w, h float64) {
	p := r.before.Struct.Pages[i]
	box := p.CropBox
	if len(box) != 4 {
		box = p.MediaBox
	}
	d := fidelity.Display(box, p)
	return d[2] - d[0], d[3] - d[1]
}

// everyPage is the Expect of a mark drawn on all pages within mask(i).
func (r *opRun) everyPage(mask func(i int) fidelity.Mask) fidelity.Expect {
	n := len(r.before.Struct.Pages)
	e := fidelity.Expect{PageMap: identity(n), Changed: map[int]bool{}, Masks: map[int]fidelity.Mask{}, Incremental: true, NewFonts: true}
	for i := 0; i < n; i++ {
		e.Changed[i], e.Masks[i] = true, mask(i)
	}
	return e
}

func opWatermark(r *opRun) (*opResult, error) {
	out, err := r.edit(PDFOp{Op: "watermark", Mark: &PDFStamp{Text: "DRAFT", Opacity: 0.3, Degrees: 45}})
	if err != nil {
		return refused(err)
	}
	// The watermark crosses the whole page: what is held is everything
	// but its picture (fonts, comments, fields, outline, text kept).
	return &opResult{out: out, expect: r.everyPage(func(i int) fidelity.Mask {
		w, h := r.size(i)
		return fidelity.Mask{{0, 0, w, h}}
	})}, nil
}

// band is the height of a header's or footer's strip: the engine's 36
// pt margin and a 10 pt line, with room for descenders.
const band = 56.0

func opHeaderFooter(r *opRun) (*opResult, error) {
	out, err := r.edit(PDFOp{Op: "header_footer", Mark: &PDFStamp{Header: [3]string{"Report", "", "<<dd/mm/yyyy>>"}, Footer: [3]string{"", "<<1>> of <<n>>", ""}}})
	if err != nil {
		return refused(err)
	}
	return &opResult{out: out, expect: r.everyPage(func(i int) fidelity.Mask {
		w, h := r.size(i)
		return fidelity.Mask{{0, 0, w, band}, {0, h - band, w, h}}
	})}, nil
}

// opPageNumbers numbers every page but the first from 2, at the foot's
// centre: the first page stays untouched.
func opPageNumbers(r *opRun) (*opResult, error) {
	n := len(r.before.Struct.Pages)
	if n < 2 {
		return &opResult{skip: "one page"}, nil
	}
	out, err := r.edit(PDFOp{Op: "header_footer", Pages: pageRange(2, n), Mark: &PDFStamp{Footer: [3]string{"", "Page <<1>>", ""}, Start: 2}})
	if err != nil {
		return refused(err)
	}
	e := r.everyPage(func(i int) fidelity.Mask {
		w, h := r.size(i)
		return fidelity.Mask{{0, h - band, w, h}}
	})
	delete(e.Changed, 0)
	delete(e.Masks, 0)
	return &opResult{out: out, expect: e}, nil
}

// opCrop crops page 1 to a box an inch in from each side, on whole
// pixels of the comparison's drawing, so the cropped page draws exactly
// that part of the original. The result's page must be the box's size to
// within 1e-5 point (the engine writes boxes to a millionth; a box mapped
// through f32 was 3e-5 out, and PDFium, which rounds a page's pixels up,
// drew Form W-9 cropped a pixel wider), and its picture the original's drawn
// through the box: both drawn by PDFium.Draw at exactly DPI/72 pixels a
// point onto the box's own whole pixels (fidelity.Expect.Drawn), since
// the ordinary render stretches each page to a whole number of pixels
// and the original and the cropped page by different amounts.
func opCrop(r *opRun) (*opResult, error) {
	w, h := r.size(0)
	step := 72.0 / fidelity.DPI
	box := fidelity.Rect{72, 72, 72 + step*math.Floor((w-144)/step), 72 + step*math.Floor((h-144)/step)}
	if box.Empty() {
		return &opResult{skip: "page 1 is too small"}, nil
	}
	out, err := r.edit(PDFOp{Op: "crop", Pages: []int{1}, Rect: box[:]})
	if err != nil {
		return refused(err)
	}
	e := fidelity.Expect{PageMap: identity(len(r.before.Struct.Pages)), Changed: map[int]bool{}, Masks: map[int]fidelity.Mask{}, Incremental: true}
	res := &opResult{out: out, expect: e, note: fmt.Sprintf("to %.0f x %.0f", box[2]-box[0], box[3]-box[1])}
	fail := func(kind, format string, args ...any) {
		res.extra = append(res.extra, fidelity.Failure{File: r.entry.Name, Op: "crop", Page: 1, Kind: kind, Detail: fmt.Sprintf(format, args...)})
	}
	after, err := r.h.tools.Inspect(out, r.entry.Password)
	if err != nil || after.Error != "" || len(after.Pages) == 0 {
		return res, nil // fidelity.Check reports the unreadable result
	}
	ap := after.Pages[0]
	if d := fidelity.Display(boxOf(ap), ap); math.Abs(d[2]-d[0]-(box[2]-box[0])) > 1e-5 || math.Abs(d[3]-d[1]-(box[3]-box[1])) > 1e-5 {
		fail("pages", "the page is %.6f x %.6f, expected %.6f x %.6f", d[2]-d[0], d[3]-d[1], box[2]-box[0], box[3]-box[1])
	}
	data, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	k := float64(fidelity.DPI) / 72
	pw, ph := int(math.Round((box[2]-box[0])*k)), int(math.Round((box[3]-box[1])*k))
	ref, err1 := r.h.pdfium.Draw(r.before.Data, r.before.Password, 0, affine{k, 0, 0, k, -box[0] * k, -box[1] * k}, pw, ph)
	got, err2 := r.h.pdfium.Draw(data, r.entry.Password, 0, affine{k, 0, 0, k, 0, 0}, pw, ph)
	if err1 != nil || err2 != nil {
		fail("unverifiable", "the cropped page's pixels not compared: %v %v", err1, err2)
		return res, nil
	}
	// Comments wholly outside the box are still in the file, only not
	// shown; those the box cuts are drawn cut.
	res.expect.Drawn = map[int]fidelity.Drawn{0: {Before: ref, After: got, Scale: k, Box: box}}
	return res, nil
}

func opReverse(r *opRun) (*opResult, error) {
	n := len(r.before.Struct.Pages)
	if n < 2 {
		return &opResult{skip: "one page"}, nil
	}
	out, err := r.edit(PDFOp{Op: "reverse"})
	if err != nil {
		return refused(err)
	}
	pm := make([]int, n)
	for i := range pm {
		pm[i] = n - 1 - i
	}
	return &opResult{out: out, expect: r.pageOp(pm)}, nil
}

// unchanged is the Expect of a change to what belongs to the document
// (allow: what it may change), its pages as they were.
func (r *opRun) unchanged(allow ...string) fidelity.Expect {
	e := fidelity.Expect{PageMap: identity(len(r.before.Struct.Pages)), Changed: map[int]bool{}, Masks: map[int]fidelity.Mask{}, Incremental: true,
		Allow: map[string]bool{}}
	for _, a := range allow {
		e.Allow[a] = true
	}
	return e
}

func opSetInfo(r *opRun) (*opResult, error) {
	out, err := r.edit(PDFOp{Op: "set_info", Name: "Title", Text: "Checked by the harness"}, PDFOp{Op: "set_info", Name: "Author", Text: "Ada"})
	if err != nil {
		return refused(err)
	}
	return &opResult{out: out, expect: r.unchanged("info", "xmp")}, nil
}

func opBookmarkAdd(r *opRun) (*opResult, error) {
	out, err := r.edit(PDFOp{Op: "bookmark", Action: "add", Text: "Harness", Page: 1})
	if err != nil {
		return refused(err)
	}
	return &opResult{out: out, expect: r.unchanged("outlines")}, nil
}

func opAttach(r *opRun) (*opResult, error) {
	out, err := r.edit(PDFOp{Op: "attach", File: 1, Name: "notes.pdf"})
	if err != nil {
		return refused(err)
	}
	return &opResult{out: out, expect: r.unchanged("attachments")}, nil
}

// opRemoveComments takes the comments out: the pages may differ only
// where comments were drawn (links and fields stay).
func opRemoveComments(r *opRun) (*opResult, error) {
	n := len(r.before.Struct.Pages)
	e := fidelity.Expect{PageMap: identity(n), Changed: map[int]bool{}, Masks: map[int]fidelity.Mask{}, Allow: map[string]bool{"annots": true}}
	any := false
	for i, p := range r.before.Struct.Pages {
		for _, a := range p.Annots {
			if a.Subtype == "Link" || a.Subtype == "Widget" || a.Subtype == "Popup" || len(a.Rect) != 4 {
				continue
			}
			e.Changed[i], any = true, true
			e.Masks[i] = append(e.Masks[i], fidelity.Display(a.Rect, p))
		}
	}
	if !any {
		return &opResult{skip: "no comments"}, nil
	}
	out, err := r.edit(PDFOp{Op: "remove", Categories: []string{"comments"}})
	if err != nil {
		return refused(err)
	}
	return &opResult{out: out, expect: e}, nil
}

// rewritten is the Expect of a file written anew that must look and
// read the same.
func (r *opRun) rewritten() fidelity.Expect {
	return fidelity.Expect{PageMap: identity(len(r.before.Struct.Pages)), Changed: map[int]bool{}, Masks: map[int]fidelity.Mask{},
		Allow: map[string]bool{"encryption": true}}
}

func opRepair(r *opRun) (*opResult, error) {
	j, err := r.job()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	rep, err := run(r.h.ctx, j, rewriteSteps("", pdfengine.Step{})...)
	if err != nil {
		return refused(err)
	}
	if err := xfaRefusal(rep, 2); err != nil {
		return refused(err)
	}
	if err := signedRefusal(rep); err != nil {
		return &opResult{limit: "asks first: " + err.Error()}, nil
	}
	out, err := r.keep(j, "out.pdf")
	if err != nil {
		return nil, err
	}
	return &opResult{out: out, expect: r.rewritten()}, nil
}

// opPasswordRoundtrip protects a copy (Protect's own steps) and removes
// the password again from it (Unprotect's): what comes back must be the
// original in all but its bytes.
func opPasswordRoundtrip(r *opRun) (*opResult, error) {
	if r.entry.Password != "" {
		return &opResult{skip: "already protected"}, nil
	}
	j, err := r.job()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	rep, err := run(r.h.ctx, j, protectSteps(PDFProtect{Open: "harness", Owner: "owner"})...)
	if err != nil {
		return refused(err)
	}
	if err := xfaRefusal(rep, 1); err != nil {
		return refused(err)
	}
	if _, err := run(r.h.ctx, j, step("doc_open", map[string]any{"path": "out.pdf", "password": "owner"}), step("doc_unprotect", map[string]any{"doc": 1}),
		step("doc_save", map[string]any{"doc": 1, "path": "back.pdf", "full": true})); err != nil {
		return refused(err)
	}
	out, err := r.keep(j, "back.pdf")
	if err != nil {
		return nil, err
	}
	return &opResult{out: out, expect: r.rewritten()}, nil
}

// opPageAngle turns page 1's content by 7 degrees, shrunk to keep all of
// it: the content as the original drawn under that turn, its own
// streams kept, its links and fields where the turn took them.
func opPageAngle(r *opRun) (*opResult, error) {
	const deg = 7.0
	out, err := r.edit(PDFOp{Op: "turn", Pages: []int{1}, Angle: deg, Shrink: true})
	if err != nil {
		return refused(err)
	}
	w, h := r.size(0)
	rad := deg * math.Pi / 180
	sin, cos := math.Abs(math.Sin(rad)), math.Cos(rad)
	k := math.Min(1, math.Min(w/(w*cos+h*sin), h/(w*sin+h*cos)))
	// Clockwise on the displayed page (y down) about its centre.
	a, b := k*math.Cos(rad), k*math.Sin(rad)
	cx, cy := w/2, h/2
	m := affine{a, b, -b, a, cx - a*cx + b*cy, cy - b*cx - a*cy}
	return r.reframed(out, m, w, h, fmt.Sprintf("%.0f degrees, shrunk %.3f", deg, k))
}

// opPageFit fits page 1 to a sheet (a4, letter), the whole page or
// filling the sheet: scaled about its centre, the sheet in the page's
// own orientation.
func opPageFit(paper string, fill bool) func(r *opRun) (*opResult, error) {
	return func(r *opRun) (*opResult, error) {
		out, err := r.edit(PDFOp{Op: "fit", Pages: []int{1}, Paper: paper, Fill: fill})
		if err != nil {
			return refused(err)
		}
		w, h := r.size(0)
		sheet := map[string][2]float64{"a4": {595.276, 841.89}, "letter": {612, 792}}[paper]
		sw, sh := sheet[0], sheet[1]
		if w > h {
			sw, sh = sh, sw
		}
		k := math.Min(sw/w, sh/h)
		if fill {
			k = math.Max(sw/w, sh/h)
		}
		m := affine{k, 0, 0, k, sw/2 - k*w/2, sh/2 - k*h/2}
		return r.reframed(out, m, sw, sh, fmt.Sprintf("%s, scaled %.3f", paper, k))
	}
}

// affine maps displayed points (top-left origin, y down): x' = a x + c y
// + e, y' = b x + d y + f.
type affine [6]float64

func (m affine) at(x, y float64) (float64, float64) {
	return m[0]*x + m[2]*y + m[4], m[1]*x + m[3]*y + m[5]
}

func (m affine) inverse() affine {
	det := m[0]*m[3] - m[1]*m[2]
	a, b, c, d := m[3]/det, -m[1]/det, -m[2]/det, m[0]/det
	return affine{a, b, c, d, -(a*m[4] + c*m[5]), -(b*m[4] + d*m[5])}
}

func (m affine) then(n affine) affine {
	return affine{
		n[0]*m[0] + n[2]*m[1], n[1]*m[0] + n[3]*m[1],
		n[0]*m[2] + n[2]*m[3], n[1]*m[2] + n[3]*m[3],
		n[0]*m[4] + n[2]*m[5] + n[4], n[1]*m[4] + n[3]*m[5] + n[5],
	}
}

// reframed is the Expect of page 1 moved whole by m (displayed points
// before to displayed points after, the result's page sw x sh) and the
// checks only this kind of change can make: the page's size, its own
// content streams kept between the two the change adds, links and
// fields moved as m moves their centres, and the result's pixels equal
// to the original's drawn under m.
func (r *opRun) reframed(out string, m affine, sw, sh float64, note string) (*opResult, error) {
	n := len(r.before.Struct.Pages)
	e := fidelity.Expect{PageMap: identity(n), Changed: map[int]bool{0: true}, Masks: map[int]fidelity.Mask{}, Incremental: true,
		Allow: map[string]bool{"annots": true}, Redrawn: map[int]bool{0: true}}
	after, err := r.h.tools.Inspect(out, r.entry.Password)
	if err != nil || after.Error != "" || len(after.Pages) != n {
		return &opResult{out: out, expect: e, note: note}, nil
	}
	var extra []fidelity.Failure
	fail := func(kind, format string, args ...any) {
		extra = append(extra, fidelity.Failure{File: r.entry.Name, Op: r.op, Page: 1, Kind: kind, Detail: fmt.Sprintf(format, args...)})
	}
	bp, ap := r.before.Struct.Pages[0], after.Pages[0]
	if d := fidelity.Display(boxOf(ap), ap); math.Abs(d[2]-d[0]-sw) > 0.01 || math.Abs(d[3]-d[1]-sh) > 0.01 {
		fail("pages", "the page is %.2f x %.2f, expected %.2f x %.2f", d[2]-d[0], d[3]-d[1], sw, sh)
	}
	if !keptBetween(bp, ap) {
		fail("content", "the page's own content streams were not kept, in order, between the two added")
	}
	extra = append(extra, movedAnnots(bp, ap, m, fail)...)
	extra = append(extra, r.redrawnPixels(out, m, sw, sh, ap)...)
	return &opResult{out: out, expect: e, note: note, extra: extra}, nil
}

func boxOf(p fidelity.PageStruct) []float64 {
	if len(p.CropBox) == 4 {
		return p.CropBox
	}
	return p.MediaBox
}

// keptBetween says whether after's content streams are before's, with
// exactly one stream added on each side.
func keptBetween(before, after fidelity.PageStruct) bool {
	if len(after.Contents) != len(before.Contents)+2 {
		return false
	}
	for i, c := range before.Contents {
		if after.Contents[i+1].SHA != c.SHA {
			return false
		}
	}
	return true
}

// annotKey names an annotation by what it is, not where.
func annotKey(a fidelity.Annot) string {
	return a.Subtype + "|" + a.Field + "|" + a.URI + "|" + a.Contents
}

// movedAnnots checks every annotation is still there, and that links
// and fields have their centres where m takes the old ones (to a
// twentieth of a point).
func movedAnnots(bp, ap fidelity.PageStruct, m affine, fail func(kind, format string, args ...any)) []fidelity.Failure {
	count := map[string]int{}
	for _, a := range bp.Annots {
		count[annotKey(a)]++
	}
	for _, a := range ap.Annots {
		count[annotKey(a)]--
	}
	for k, c := range count {
		if c != 0 {
			fail("annots", "annotation %s: %d more before than after", k, c)
		}
	}
	if len(bp.Annots) != len(ap.Annots) {
		return nil
	}
	for i, a := range bp.Annots {
		if a.Subtype != "Link" && a.Subtype != "Widget" {
			continue
		}
		b, n := fidelity.Display(a.Rect, bp), fidelity.Display(ap.Annots[i].Rect, ap)
		x, y := m.at((b[0]+b[2])/2, (b[1]+b[3])/2)
		if math.Abs(x-(n[0]+n[2])/2) > 0.05 || math.Abs(y-(n[1]+n[3])/2) > 0.05 {
			fail("annots", "%s %q at %.1f,%.1f went to %.1f,%.1f, expected %.1f,%.1f", a.Subtype, a.Field+a.URI, (b[0]+b[2])/2, (b[1]+b[3])/2, (n[0]+n[2])/2, (n[1]+n[3])/2, x, y)
		}
	}
	return nil
}

// redrawnPixels draws the original's page 1 under m and the result's
// page 1 as it is, both by PDFium's matrix drawing, and compares them
// to within a pixel (nearest), everywhere but within 1.5 points of the
// original page's turned edge (anti-aliased differently along a clip
// than along a page) and on fields, pop-ups and notes, which stay
// upright by design. Outside the original page the result must be
// paper. The same ink drawn by the page's own matrix and by the
// drawing's lands with the same shapes but not always the same
// anti-aliasing: a glyph's stem or a hairline a pixel's coverage apart
// (at most 70 of 255 on the corpus), a picture resampled at another
// scale (a scan's edges). So a pixel differs at more than 8 of 255; at
// most 0.1% of the page's other pixels and 2% of its pictures' may, and
// none by more than 96 (ink where there was none, or none where there
// was), but for 0.01% of the pictures' (a resampled scan's sharpest
// edges).
func (r *opRun) redrawnPixels(out string, m affine, sw, sh float64, ap fidelity.PageStruct) []fidelity.Failure {
	data, err := os.ReadFile(out)
	if err != nil {
		return []fidelity.Failure{{Page: 1, Kind: "error", Detail: err.Error()}}
	}
	k := float64(fidelity.DPI) / 72
	if sw*sh*k*k > 24<<20 {
		k = math.Sqrt(float64(24<<20) / (sw * sh))
	}
	pw, ph := int(math.Ceil(sw*k)), int(math.Ceil(sh*k))
	px := affine{k, 0, 0, k, 0, 0}
	ref, err1 := r.h.pdfium.Draw(r.before.Data, r.before.Password, 0, m.then(px), pw, ph)
	res, err2 := r.h.pdfium.Draw(data, r.entry.Password, 0, px, pw, ph)
	if err1 != nil || err2 != nil {
		return []fidelity.Failure{{Page: 1, Kind: "unverifiable", Detail: fmt.Sprintf("the redrawn page's pixels not compared: %v %v", err1, err2)}}
	}
	w, h := r.size(0)
	inv := m.inverse()
	// where is the box a part of the original page (displayed points) lands in.
	where := func(b fidelity.Rect) fidelity.Rect {
		x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
		for _, c := range [][2]float64{{b[0], b[1]}, {b[2], b[1]}, {b[2], b[3]}, {b[0], b[3]}} {
			x, y := m.at(c[0], c[1])
			x0, y0, x1, y1 = math.Min(x0, x), math.Min(y0, y), math.Max(x1, x), math.Max(y1, y)
		}
		return fidelity.Rect{x0, y0, x1, y1}
	}
	upright := []string{"Widget", "Popup", "Text"}
	var mask, pictures fidelity.Mask
	for _, a := range ap.Annots {
		if slices.Contains(upright, a.Subtype) {
			mask = append(mask, fidelity.Display(a.Rect, ap).Pad(fidelity.MaskPad))
		}
	}
	for _, a := range r.before.Struct.Pages[0].Annots {
		if slices.Contains(upright, a.Subtype) {
			mask = append(mask, where(fidelity.Display(a.Rect, r.before.Struct.Pages[0])).Pad(fidelity.MaskPad))
		}
	}
	pics, _ := r.pictures(r.in, 1)
	for _, pc := range pics {
		pictures = append(pictures, where(pc.shown()).Pad(fidelity.MaskPad))
	}
	// The band along the original page's edge, in its own points.
	band := fidelity.MaskPad / math.Sqrt(math.Abs(m[0]*m[3]-m[1]*m[2]))
	type tally struct{ total, differ, ink, worst int }
	var page, pic tally
	var at image.Point
	worst := 0
	for y := 0; y < ph; y++ {
		for x := 0; x < pw; x++ {
			qx, qy := (float64(x)+0.5)/k, (float64(y)+0.5)/k
			if mask.Covers(qx, qy) {
				continue
			}
			bx, by := inv.at(qx, qy)
			if math.Min(math.Min(math.Abs(bx), math.Abs(bx-w)), math.Min(math.Abs(by), math.Abs(by-h))) < band {
				continue
			}
			t := &page
			if pictures.Covers(qx, qy) {
				t = &pic
			}
			t.total++
			d := nearest(res, ref, x, y, bx > 0 && bx < w && by > 0 && by < h)
			if d > 8 {
				t.differ++
			}
			if d > 96 {
				t.ink++
			}
			t.worst = max(t.worst, d)
			if d > worst {
				worst, at = d, image.Pt(x, y)
			}
		}
	}
	bad := page.differ*1000 > page.total || page.ink > 0 || pic.differ*50 > pic.total || pic.ink*10000 > pic.total
	note := fmt.Sprintf("page: %d of %d pixels beyond 8, %d beyond 96 (largest %d); pictures: %d of %d beyond 8, %d beyond 96 (largest %d); at pixel %d,%d",
		page.differ, page.total, page.ink, page.worst, pic.differ, pic.total, pic.ink, pic.worst, at.X, at.Y)
	if !bad {
		return nil
	}
	// Both pictures beside the report, for a look.
	if dir := os.Getenv("FIDELITY_OUT"); dir != "" {
		base := filepath.Join(dir, "redrawn", r.entry.Name+"-"+r.op)
		_ = os.MkdirAll(filepath.Dir(base), 0o755)
		for name, img := range map[string]*image.RGBA{"expected": ref, "result": res} {
			if f, err := os.Create(base + "-" + name + ".png"); err == nil {
				_ = png.Encode(f, img)
				_ = f.Close()
			}
		}
	}
	return []fidelity.Failure{{Page: 1, Kind: "pixels", Pixels: page.differ + pic.differ, Renderer: "pdfium",
		Detail: "differs from the original drawn under the expected map: " + note}}
}

// nearest is how far the result's pixel (x, y) is from the expected
// picture: the closest of the expected pixel and its eight neighbours
// (the largest channel difference), or from paper outside the original
// page. Within a pixel: PDFium snaps a picture's edges and grid-fits
// glyphs to whole pixels, which a page drawn under a turn or a scale
// through its matrix and one drawn so by its own content can do a pixel
// apart (a scan's edge, a stem of a letter).
func nearest(res, ref *image.RGBA, x, y int, inside bool) int {
	o := res.PixOffset(x, y)
	if !inside {
		return max(255-int(res.Pix[o]), 255-int(res.Pix[o+1]), 255-int(res.Pix[o+2]))
	}
	b := ref.Bounds()
	best := 256
	for dy := -1; dy <= 1; dy++ {
		for dx := -1; dx <= 1; dx++ {
			if x+dx < 0 || y+dy < 0 || x+dx >= b.Dx() || y+dy >= b.Dy() {
				continue
			}
			p := ref.PixOffset(x+dx, y+dy)
			d := max(absDiff(int(res.Pix[o]), int(ref.Pix[p])), absDiff(int(res.Pix[o+1]), int(ref.Pix[p+1])), absDiff(int(res.Pix[o+2]), int(ref.Pix[p+2])))
			best = min(best, d)
		}
	}
	return best
}

func absDiff(a, b int) int {
	if a > b {
		return a - b
	}
	return b - a
}
