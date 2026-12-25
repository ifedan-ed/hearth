package pdfdetect

// Finding the empty place a label names. A label alone is never enough:
// "Signature" in a sentence, a heading or a footer is not a place to
// sign. A suggestion needs a label-like line and, next to it, room to
// write that the layout marks out: a rule after the label on its line
// ("Signature ________", drawn or typed as underscores or dots), a rule
// above it with the label as its caption (contracts' signature lines),
// the empty rest of a ruled cell the label sits in (the W-9's "Signature
// of U.S. person"), or a drawn box. Two weaker signs count only for the
// clearest words: empty space under a signature label, and nothing after
// a label that ends in a colon ("Full name (block capitals):"); a date
// or name found that way is kept only beside a signature place.

import (
	"math"
	"sort"
	"strings"
)

// height is how tall a place of each kind is made above its rule.
var height = map[string]float64{KindSignature: 30, KindInitials: 20, KindDate: 16, KindName: 16, KindText: 16}

// minWidth and maxWidth bound a place of each kind.
var (
	minWidth = map[string]float64{KindSignature: 60, KindInitials: 16, KindDate: 40, KindName: 60, KindText: 50}
	maxWidth = map[string]float64{KindSignature: 260, KindInitials: 80, KindDate: 180, KindName: 260, KindText: 260}
)

// How much each sign of a place counts (added to the label's own weight,
// strongLabel or weakLabel); the sums are measured against MinConfidence
// on the corpus (docs/decisions.md).
const (
	strongLabel   = 0.4
	weakLabel     = 0.3
	signRule      = 0.3  // a rule or filler after the label on its line
	signBox       = 0.3  // a drawn box beside the label
	signCaption   = 0.25 // a rule just above the label
	signBoxBelow  = 0.25 // a box just below the label, or the rest of the box it heads
	signCell      = 0.2  // the empty rest of a ruled cell
	signSpace     = 0.2  // empty space under a signature label
	signColon     = 0.1  // nothing after a label ending in a colon
	shortLine     = 0.1  // three words or fewer
	endsColon     = 0.05 // the label ends in a colon
	beside        = 0.1  // a date or name in a signature's block
	recognised    = 0.05 // taken off for text read from a scan
	maxHeading    = 15   // points: a taller line is a heading, not a label
	tentativeDrop = 0.1  // how far under MinConfidence a date or name may be and still be kept beside a signature
)

// candidate is one possible place for a label, with how much the layout
// supports it.
type candidate struct {
	box   Rect
	score float64
}

// maxPlaces is the most places suggested on one page (a sheet for a
// whole school to sign has a few hundred).
const maxPlaces = 1000

// suggest finds the suggestions on one page. fields are the page's form
// fields (a label beside one names it: nothing is suggested for that
// label); taken are the boxes of its fields and signature fields, which
// no place may cover.
func suggest(p Page, fields []DetectedField, taken []Rect) []DetectedSuggestion {
	if len(p.Lines) > maxMarks || len(taken) > maxMarks {
		return nil
	}
	lines := mergeLines(p.Lines)
	var sure, tentative []DetectedSuggestion
	for i, l := range lines {
		if p.stop.now() {
			return nil
		}
		if l.Rect.H() > maxHeading || len(sure)+len(tentative) >= maxPlaces {
			continue
		}
		labs := findLabels(l.Text)
		for k, lab := range labs {
			// A date label that begins its line may be the end of a label
			// wrapped onto two ("3. Requested Lease Start" over "Date"):
			// read with the line it continues, it is an answer of its own,
			// never the date of signing (whose place would be taken from
			// the box above, the one the first line names).
			if lab.kind == KindDate && lab.start == 0 {
				if above := continued(lines, i); above != "" && !signingDate(normalise(above), "") {
					continue
				}
			}
			next := len([]rune(l.Text))
			if k+1 < len(labs) {
				next = labs[k+1].start
			}
			m := measure(p, l, lab, next, k+1 < len(labs))
			// A label beside a field names that field: nothing to suggest.
			// Only this label's own part of the line counts: the field
			// after "Date:" is not the place of the "Signature:" before it.
			if servedField(l, m, fields, isCaption(p.Rules, p.Cells, lines, i)) {
				continue
			}
			best, found := bestPlace(p, lines, i, lab, m, len(fields) == 0, taken)
			if !found {
				continue
			}
			conf := best.score + weakLabel
			if lab.strong {
				conf = best.score + strongLabel
			}
			// The label's own part of the line: from the line's start (or
			// the end of the label before it) to the next label.
			from := 0
			if k > 0 {
				from = labs[k-1].end
			}
			seg := segment(l.Text, from, next)
			if len(strings.Fields(normalise(seg))) <= 3 {
				conf += shortLine
			}
			if strings.HasSuffix(strings.TrimRight(seg, " _.…"), ":") {
				conf += endsColon
			}
			if p.OCR {
				conf -= recognised
			}
			conf = math.Min(1, math.Round(conf*100)/100)
			s := DetectedSuggestion{Kind: lab.kind, Page: p.Number, Box: round(best.box), Confidence: conf,
				Label: strings.TrimSpace(strings.Trim(seg, " _.…:")), Role: roleNear(lines, i, best.box)}
			switch {
			case conf >= MinConfidence:
				sure = append(sure, s)
			case conf >= MinConfidence-tentativeDrop && s.Kind != KindSignature:
				tentative = append(tentative, s)
			}
		}
	}
	// A date or a name that is not quite sure on its own is kept when it
	// sits in a signature's block.
	for _, t := range tentative {
		for _, s := range sure {
			if s.Kind == KindSignature && near(s.Box, t.Box) {
				t.Confidence = math.Min(1, math.Round((t.Confidence+beside)*100)/100)
				sure = append(sure, t)
				break
			}
		}
	}
	return dedupe(sure)
}

// segment is the part of a line from character start to character end.
func segment(text string, start, end int) string {
	rs := []rune(text)
	a, b := max(0, min(start, len(rs))), max(0, min(end, len(rs)))
	if a >= b {
		return ""
	}
	return string(rs[a:b])
}

// span is where a label sits on its line, estimated from the line's box
// and text (the engine gives a line's box, not each character's).
type span struct {
	// inLine are the rules inside the line (gaps with no characters).
	inLine []Rect
	// slack is how far before the label's estimated end a rule may start:
	// an estimate over typed underscores or dots is rougher.
	slack float64
	// kwStart and kwEnd bound the label's keyword ("Signature");
	// labelEnd is where the label's own words end ("Signature of U.S.
	// person"); segEnd is where this label's part of the line ends (the
	// next label's start, or the line's end).
	kwStart, kwEnd, labelEnd, segEnd float64
	// end and next are the label's last character and its part's end, as
	// character offsets into the line's text.
	end, next int
	// more: another label follows on the line, so this label's places
	// end at segEnd.
	more bool
}

// measure estimates where the label lab of line l sits (its part of the
// line ends at character next).
func measure(p Page, l Line, lab label, next int, more bool) span {
	m := span{slack: 6, end: lab.end, next: next, more: more}
	// Rules inside the line are gaps with no characters, unless the line
	// types its lines as underscores or dots: then they are characters
	// too, and counted as such.
	if !strings.Contains(l.Text, "___") && !strings.Contains(l.Text, "...") && !strings.Contains(l.Text, "……") {
		m.inLine = rulesIn(p.Rules, l.Rect)
	} else {
		m.slack = 16
	}
	x := func(c int) float64 { return charX(l.Rect, widthShare(l.Text, c), m.inLine) }
	m.kwStart, m.kwEnd, m.segEnd = x(lab.start), x(lab.end), x(next)
	m.labelEnd = x(lab.start + len([]rune(strings.TrimRight(segment(l.Text, lab.start, next), " \t_.…"))))
	return m
}

// bestPlace looks for the place the label lab in lines[i] names (m: where
// it sits) and returns the best supported one. No place covers a field
// in taken (a field already in the document is never suggested again),
// and the places found on the label's line stay in its own part of the
// line: a rule or a blank after the next label is that label's.
//
// flat: the page has no form fields, so the weakest sign (empty space
// under a signature label) is safe to use; on a form the empty space
// next to a field is the field's surroundings.
func bestPlace(p Page, lines []Line, i int, lab label, m span, flat bool, taken []Rect) (candidate, bool) {
	l := lines[i]
	h := l.Rect.H()
	kwStart, kwEnd, segEnd, labelEnd := m.kwStart, m.kwEnd, m.segEnd, m.labelEnd
	want := height[lab.kind]
	strongSig := lab.strong && lab.kind == KindSignature
	// ours says whether a rule starting at x lies in this label's part of
	// the line (before the next label, give or take the estimate's error).
	ours := func(x float64) bool { return !m.more || x < segEnd-m.slack/2 }
	var cs []candidate
	for _, r := range p.Rules {
		mid := (r[1] + r[3]) / 2
		switch {
		// A rule after the label on its line: "Signature ________".
		case mid >= l.Rect[1]+0.4*h && mid <= l.Rect[3]+0.6*h+2 && r[0] >= kwEnd-m.slack && r[0]-kwEnd <= 72 && ours(r[0]):
			x1 := r[2]
			if m.more {
				x1 = math.Min(x1, segEnd-2)
			}
			cs = append(cs, candidate{Rect{math.Max(r[0], kwEnd+2), r[1] - want, x1, r[1]}, signRule})
		// A rule just above the label, which is its caption: the
		// signature line of a contract.
		// (Not when the label heads a ruled cell, whose top that rule is:
		// the place is then inside the cell, below the label.)
		case r[3] <= l.Rect[1]+2 && r[3] >= l.Rect[1]-16 && r[0] <= kwStart+30 && r[2] >= kwStart+math.Min(kwEnd-kwStart, 40) && !headsCell(p.Cells, l.Rect):
			cs = append(cs, candidate{Rect{r[0], r[1] - want, r[2], r[1]}, signCaption})
		// A rule under the label, the bottom of the cell it sits in: the
		// place is the cell's empty part to the right of the label, or
		// below it when the cell is tall.
		case r[1] >= l.Rect[3]-1 && r[1] <= l.Rect[3]+30 && r[0] <= kwStart+8 && r[2] >= kwEnd+minWidth[lab.kind]:
			cs = append(cs, candidate{Rect{labelEnd + 4, math.Min(l.Rect[1]-2, r[1]-want), r[2], r[1]}, signCell})
			if r[1]-l.Rect[3] >= 14 {
				cs = append(cs, candidate{Rect{kwStart, l.Rect[3] + 1, r[2], r[1]}, signCell})
			}
		}
	}
	// Underscores or dots typed after the label, on its line: the place
	// is the run's own box (dotted), from its first to its last mark,
	// not the rest of the line.
	if a, b, ok := fillerRun(l.Text, m.end, m.next); ok {
		x0 := charX(l.Rect, widthShare(l.Text, a), m.inLine)
		x1 := charX(l.Rect, widthShare(l.Text, b), m.inLine)
		// The run drawn on the page (found in its picture as a dotted
		// rule) gives its exact ends where the estimate is rough.
		if r, ok := ruleUnder(p.Rules, l.Rect, x0, x1); ok {
			x0, x1 = math.Max(r[0], kwEnd+2), r[2]
		}
		cs = append(cs, candidate{Rect{x0, l.Rect[3] - want, x1, l.Rect[3] + 2}, signRule})
	}
	for _, b := range p.Boxes {
		vover := math.Min(b[3], l.Rect[3]) - math.Max(b[1], l.Rect[1])
		switch {
		// A box to the right of the label: "Initials [  ]".
		case b[0] >= kwEnd-2 && b[0]-kwEnd <= 60 && vover > -4 && ours(b[0]):
			cs = append(cs, candidate{b, signBox})
		// A box just below the label.
		case b[1] >= l.Rect[3]-2 && b[1]-l.Rect[3] <= 16 && b[0] <= kwStart+20 && b[2] > kwStart:
			cs = append(cs, candidate{b, signBoxBelow})
		// The label inside a box at its top: the rest of the box.
		case b[0] <= kwStart+2 && b[2] >= kwEnd-2 && b[1] <= l.Rect[1]+2 && l.Rect[1]-b[1] <= 12 && b[3]-l.Rect[3] >= 14:
			cs = append(cs, candidate{Rect{b[0], l.Rect[3] + 1, b[2], b[3]}, signBoxBelow})
		}
	}
	// The weaker signs, for the clearest words only.
	if strongSig && flat {
		cs = append(cs, candidate{Rect{kwStart, l.Rect[3] + 1, kwStart + maxWidth[KindSignature], l.Rect[3] + 1 + 2*want}, signSpace})
	}
	if seg := strings.TrimRight(segment(l.Text, lab.start, m.next), " "); strings.HasSuffix(seg, ":") && m.next == len([]rune(l.Text)) {
		// The place starts after the whole label, colon included.
		end := charX(l.Rect, widthShare(l.Text, lab.start+len([]rune(seg))), m.inLine)
		cs = append(cs, candidate{Rect{end + 4, l.Rect[3] - want, end + 4 + maxWidth[lab.kind], l.Rect[3] + 2}, signColon})
	}
	var best candidate
	found := false
	for _, c := range cs {
		if p.stop.now() {
			return best, false
		}
		if p.Width > 0 {
			// Never past the page's margin.
			c.box[2] = math.Min(c.box[2], p.Width-18)
		}
		box, ok := fit(c.box, lines, i, lab.kind, p.Shapes, c.score == signSpace)
		if !ok || overTaken(box, taken) {
			continue
		}
		// One that only grazes a field is cut clear of it.
		if box, ok = clearOf(box, taken, lab.kind); !ok {
			continue
		}
		c.box = box
		// Between equally supported places, the roomier (a cell's space
		// under its label rather than the sliver beside it).
		if !found || c.score > best.score || (c.score == best.score && box.area() > best.box.area()) {
			best, found = c, true
		}
	}
	// The best place already written in (signed, dated): the label is
	// done, and no weaker place is offered instead.
	if found && p.Picture != nil && p.Picture.written(best.box, lines) {
		return best, false
	}
	return best, found
}

// ruleUnder finds the rule drawn along a line's baseline under most of
// the span x0 to x1 (a typed run of dots or underscores, as the page's
// picture shows it): the one covering the most of the span, if it covers
// at least half of it.
func ruleUnder(rules []Rect, l Rect, x0, x1 float64) (Rect, bool) {
	var best Rect
	most := 0.0
	for _, r := range rules {
		mid := (r[1] + r[3]) / 2
		if mid < l[1]+0.4*l.H() || mid > l[3]+0.6*l.H()+2 {
			continue
		}
		if over := math.Min(r[2], x1) - math.Max(r[0], x0); over > most {
			best, most = r, over
		}
	}
	return best, most >= 0.5*(x1-x0)
}

// headsCell says whether a label sits at the top of a drawn cell (a box
// with sides): the rule above it is the cell's top, and the place is in
// the cell. Open lines (a contract's signature line over its caption,
// another line below for the printed name) are not cells.
func headsCell(cells []Rect, l Rect) bool {
	for _, b := range cells {
		if b[0] <= l[0]+2 && b[2] >= l[2]-2 && b[1] <= l[1]+2 && l[1]-b[1] <= 12 && b[3] >= l[3] {
			return true
		}
	}
	return false
}

// rulesIn are the rules lying inside a line's box at its baseline: gaps
// in a line the engine reads as one ("Signature: ____ Date: ____").
func rulesIn(rules []Rect, l Rect) []Rect {
	var out []Rect
	for _, r := range rules {
		mid := (r[1] + r[3]) / 2
		if r[0] > l[0]+4 && r[2] <= l[2]+2 && mid >= l[1] && mid <= l[3]+l.H()*0.6+2 {
			out = append(out, r)
		}
	}
	return out
}

// charX estimates where the character at share s of a line sits: the
// line's width shared evenly among its characters, leaving out the gaps
// a rule fills (rules inside the line carry no characters).
func charX(l Rect, s float64, gaps []Rect) float64 {
	gapW := 0.0
	for _, g := range gaps {
		gapW += g.W()
	}
	x := l[0] + s*math.Max(0, l.W()-gapW)
	for _, g := range gaps {
		if g[0] < x+0.5 {
			x += g.W()
		}
	}
	return x
}

// fillerRun finds the underscores or dots typed after a label (between
// characters end and next; at least five, with nothing but spaces, tabs
// and a colon around them) and answers the run's first character and the
// one after its last, as offsets into the line's text.
func fillerRun(text string, end, next int) (int, int, bool) {
	rs := []rune(text)
	a, b, n := -1, -1, 0
	for k := max(0, end); k < min(next, len(rs)); k++ {
		switch rs[k] {
		case '_', '.', '…':
			if a < 0 {
				a = k
			}
			b = k + 1
			n++
		case ' ', '\t', ':':
		default:
			return 0, 0, false
		}
	}
	return a, b, n >= 5
}

// fit makes a place keep clear of the page's text and column lines: it
// stops before the first text or vertical line to its right, starts below
// the nearest text above, and is refused if text sits inside it or it
// ends up too small. below: the place hangs under its label, so text
// near its top (a note in brackets under "Signature") moves its top down
// and text or a line further down ends it, rather than refusing it.
func fit(b Rect, lines []Line, self int, kind string, sh Shapes, below bool) (Rect, bool) {
	if below {
		// A place hanging under its label ends at the first line drawn
		// across it (the frame of its section).
		for _, r := range sh.Rules {
			if r[1] > b[1]+20 && r[1] < b[3] && r[0] < b[2] && r[2] > b[0] {
				b[3] = r[1] - 2
			}
		}
	}
	for _, v := range sh.VRules {
		// A column's or cell's side crosses most of the place's height;
		// a letter's stem from the line above only touches its top.
		if v[0] > b[0]+2 && v[0] < b[2] && math.Min(v[3], b[3])-math.Max(v[1], b[1]) > 0.6*b.H() {
			b[2] = v[0] - 2
		}
	}
	for j, o := range lines {
		if j == self || filler(o.Text) {
			continue
		}
		in := b.inter(o.Rect)
		if in.W() <= 0 || in.H() <= 0 {
			continue
		}
		oh := o.Rect.H()
		switch {
		// Text to the right, on the place's band: the place stops there.
		case o.Rect[0] > b[0]+minWidth[kind] && in.H() > 0.3*oh:
			b[2] = o.Rect[0] - 4
		// Text above, overlapping the place's top: the place starts
		// below it.
		case o.Rect[3] < b[3]-8 && (o.Rect[1] < b[1]+4 || (below && o.Rect[1] < b[1]+30)):
			b[1] = o.Rect[3] + 1
		// Text further down a place hanging under its label: the place
		// ends above it.
		case below && o.Rect[1] > b[1]+20:
			b[3] = o.Rect[1] - 2
		// Text inside the place: not empty, so not a place.
		case in.area() > 0.15*o.Rect.area():
			return b, false
		}
	}
	b[2] = math.Min(b[2], b[0]+maxWidth[kind])
	if b.W() < minWidth[kind] || b.H() < 10 {
		return b, false
	}
	if b.H() > 2*height[kind] {
		b[1] = b[3] - 2*height[kind]
	}
	return b, true
}

// filler says whether a line is only underscores, dots or dashes (the
// line to write on, typed as characters), which a place may cover.
func filler(s string) bool {
	return strings.TrimFunc(s, func(r rune) bool { return r == '_' || r == '.' || r == '…' || r == '-' || r == ' ' }) == ""
}

// roleNear finds the party a place belongs to: named in its label, or in
// a short line above the place in the same column (a block headed
// "TENANT" or "For the Landlord:"), or just left of it on its band.
// Lines that are labels of other places ("Spouse's signature") are not
// headings and are passed over.
func roleNear(lines []Line, i int, place Rect) string {
	if r := roleIn(lines[i].Text); r != "" {
		return r
	}
	type near struct {
		d    float64
		role string
	}
	var ns []near
	for j, o := range lines {
		// Where the line stands first: reading what it says costs far more.
		above := place[1] - o.Rect[3]
		hover := math.Min(o.Rect[2], place[2]) - math.Max(o.Rect[0], place[0])
		aligned := math.Abs(o.Rect[0]-lines[i].Rect[0]) < 10
		left := place[0] - o.Rect[2]
		var d float64
		switch {
		case above >= -2 && above <= 90 && (hover > 0 || aligned) && o.Rect[0] < place[2]:
			d = above
		case left >= 0 && left <= 150 && math.Abs(o.Rect[3]-place[3]) < 20:
			d = left
		default:
			continue
		}
		if j == i || len(strings.Fields(o.Text)) > 6 || len(findLabels(o.Text)) > 0 {
			continue
		}
		if r := roleIn(o.Text); r != "" {
			ns = append(ns, near{d, r})
		}
	}
	if len(ns) == 0 {
		return ""
	}
	sort.Slice(ns, func(a, b int) bool { return ns[a].d < ns[b].d })
	return ns[0].role
}

// isCaption says whether lines[i] is the caption under a line to write
// on: a rule just above it with empty space above the rule. Such a label
// names what is above it; the field just below belongs to the next
// label. A rule that is the bottom of a drawn box (a signature box above
// "Date signed") makes no caption: the label starts what follows.
func isCaption(rules, cells []Rect, lines []Line, i int) bool {
	l := lines[i].Rect
	for _, r := range rules {
		if r[3] > l[1]+2 || r[3] < l[1]-16 || r[2] < l[0] || r[0] > l[2] || closesCell(cells, r) {
			continue
		}
		above := Rect{math.Max(r[0], l[0]), r[1] - 20, math.Min(r[2], l[2]), r[1]}
		clear := true
		for j, o := range lines {
			if j != i && !filler(o.Text) && above.inter(o.Rect).area() > 0 {
				clear = false
				break
			}
		}
		if clear {
			return true
		}
	}
	return false
}

// closesCell says whether a rule is the bottom side of a drawn cell.
func closesCell(cells []Rect, r Rect) bool {
	for _, c := range cells {
		if math.Abs(c[3]-r[1]) < 4 && c[0] < r[2] && c[2] > r[0] {
			return true
		}
	}
	return false
}

// servedField says whether a field is the one a label names: right
// after the label's words on its band and before the next label on the
// line (the field after "Date:" is the date's, not the place of the
// "Signature:" before it), just above the label's words (the label as
// its caption) or, unless the label is a caption, just below them. Only
// the label's own words are measured, so a field over the column beside
// them (the "Highest degree" box of the row above) is not its field.
func servedField(l Line, m span, fields []DetectedField, caption bool) bool {
	words := Rect{m.kwStart, l.Rect[1], math.Max(m.kwEnd, m.labelEnd), l.Rect[3]}
	limit := l.Rect[2] + 80
	if m.more {
		limit = m.segEnd
	}
	for _, f := range fields {
		b := f.Box
		vover := math.Min(b[3], words[3]) - math.Max(b[1], words[1])
		hover := math.Min(b[2], words[2]) - math.Max(b[0], words[0])
		under := hover > 0.5*math.Min(words.W(), b.W())
		switch {
		case vover > 0.3*l.Rect.H() && b[0] >= words[2]-6 && b[0] < limit:
			return true
		case !caption && under && b[1] >= words[3]-3 && b[1]-words[3] <= 14:
			return true
		case under && b[3] <= words[1]+3 && words[1]-b[3] <= 12:
			return true
		}
	}
	return false
}

// overTaken says whether a place lies over an existing field.
func overTaken(b Rect, taken []Rect) bool {
	for _, t := range taken {
		if b.overlapOf(t) > 0.3 || t.overlapOf(b) > 0.3 {
			return true
		}
	}
	return false
}

// dedupe keeps one place where two labels found the same one ("Sign
// Here" and "Signature of U.S. person" both name the W-9's line): the
// more confident. Of two places that only touch (a signature's room
// reaching up into the date line above it), the less confident is cut
// clear of the other, or left out when too little of it is left: places
// never overlap, so no two fields are stacked on the page.
func dedupe(ss []DetectedSuggestion) []DetectedSuggestion {
	sort.SliceStable(ss, func(i, j int) bool { return ss[i].Confidence > ss[j].Confidence })
	var out []DetectedSuggestion
	for _, s := range ss {
		dup := false
		for _, o := range out {
			if s.Box.overlapOf(o.Box) > 0.4 || o.Box.overlapOf(s.Box) > 0.4 {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		boxes := make([]Rect, len(out))
		for i, o := range out {
			boxes[i] = o.Box
		}
		if b, ok := clearOf(s.Box, boxes, s.Kind); ok {
			s.Box = round(b)
			out = append(out, s)
		}
	}
	return out
}

// clearOf cuts a place clear of the boxes it overlaps: a box above it
// moves its top down, a box below moves its bottom up, a box beside it
// ends it before that box (its line stays where it was). Refused when
// what is left is too small for its kind.
func clearOf(b Rect, others []Rect, kind string) (Rect, bool) {
	for _, o := range others {
		in := b.inter(o)
		if in.W() <= 0.5 || in.H() <= 0.5 {
			continue
		}
		switch {
		case in.W() >= in.H() && (o[1]+o[3])/2 < (b[1]+b[3])/2:
			b[1] = o[3] + 1
		case in.W() >= in.H():
			b[3] = o[1] - 1
		case (o[0]+o[2])/2 > (b[0]+b[2])/2:
			b[2] = o[0] - 2
		default:
			b[0] = o[2] + 2
		}
	}
	if b.W() < minWidth[kind] || b.H() < 10 {
		return b, false
	}
	return b, true
}

// mergeLines joins runs of text on one baseline that the engine split
// (at a change of font, mostly) into the visual lines a reader sees, so
// "Signature of" and "U.S. person" read as one label. Runs further apart
// than about a space stay separate: "Signature" and "Date" across a row,
// or two columns of signature blocks, are separate labels.
func mergeLines(ls []Line) []Line {
	sorted := append([]Line(nil), ls...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i].Rect, sorted[j].Rect
		if math.Abs((a[1]+a[3])/2-(b[1]+b[3])/2) > math.Min(a.H(), b.H())/2 {
			return a[1] < b[1]
		}
		return a[0] < b[0]
	})
	var out []Line
	for _, l := range sorted {
		if strings.TrimSpace(l.Text) == "" {
			continue
		}
		if n := len(out); n > 0 {
			o := &out[n-1]
			h := math.Min(o.Rect.H(), l.Rect.H())
			vover := math.Min(o.Rect[3], l.Rect[3]) - math.Max(o.Rect[1], l.Rect[1])
			gap := l.Rect[0] - o.Rect[2]
			if vover > 0.5*h && gap >= -2 && gap <= math.Max(0.5*h, 3) {
				o.Text = strings.TrimRight(o.Text, " ") + " " + strings.TrimLeft(l.Text, " ")
				o.Rect = Rect{math.Min(o.Rect[0], l.Rect[0]), math.Min(o.Rect[1], l.Rect[1]), math.Max(o.Rect[2], l.Rect[2]), math.Max(o.Rect[3], l.Rect[3])}
				continue
			}
		}
		out = append(out, l)
	}
	return out
}

// round keeps boxes to a tenth of a point (the JSON stays small and the
// tests stable).
func round(r Rect) Rect {
	for i := range r {
		r[i] = math.Round(r[i]*10) / 10
	}
	return r
}

// continued is the text of the line that line i continues: the line just
// above it, starting at its left edge or up to a numbering's width
// before it ("3. Requested Lease Start" over "Date"), no further than a line's
// spacing away, with no label of its own and not ended by a colon or a
// full stop (a label wrapped onto a second line: "Requested Lease Start"
// over "Date"). "" when line i stands alone.
func continued(lines []Line, i int) string {
	l := lines[i]
	h := l.Rect.H()
	for j, o := range lines {
		if j == i || o.Rect[0] > l.Rect[0]+3 || l.Rect[0]-o.Rect[0] > 20 || o.Rect[2] <= l.Rect[0] {
			continue
		}
		gap := l.Rect[1] - o.Rect[3]
		if o.Rect[1] >= l.Rect[1] || gap > 0.6*h || gap < -0.5*h {
			continue
		}
		t := strings.TrimSpace(o.Text)
		if t == "" || strings.HasSuffix(t, ":") || strings.HasSuffix(t, ".") || len(findLabels(t)) > 0 || len(strings.Fields(t)) > 6 {
			continue
		}
		return t
	}
	return ""
}
