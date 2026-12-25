// Package pdfdetect finds what a PDF asks of the person reading it: form
// fields to fill, signature fields to sign, and, in flat documents (no
// fields, or fields that leave the signature out, as the IRS's W-9 does),
// the places that are likely meant for a signature, a date, a printed
// name, initials or a short answer.
//
// It is pure analysis: it is handed what the PDF engine read from the
// document (the fields, the signatures, each page's text lines with their
// boxes, and each page drawn as a picture, from which the drawn rules and
// boxes are found) and answers with a Result. It never opens a file, runs
// a process or writes anything, so it is tested on its own, fast, and the
// engine job that feeds it (internal/pdfops, detect.go) stays a thin
// adapter.
//
// Everything it finds is a suggestion. Nothing is written into the file by
// detection; the screens let the person accept, move, resize or remove
// each one. Suggestions are offered only where someone asks for them:
// Prepare form's Find fields, and the fields a signing request (or the
// Copilot's) places for the sender to confirm. What a document asks of
// its reader (Counts: Fill & Sign's bar, Files' badges, "Needs my
// signature") is its own fields and signature fields alone, as Acrobat
// reads it (Maintainer, 2026-12-08): a printed line is never a required step.
//
// Why the page picture and not the content stream's paths: the engine has
// no tool that lists a page's vector paths, and the picture serves three
// cases with one method: lines drawn as paths, lines typed as underscores
// or dots, and lines in a scanned page. The cost is one render per page at
// a low resolution (RenderDPI), measured in docs/performance.md.
//
// Conservative by design: a suggestion needs both a label ("Signature",
// "Date", "Print name", ...) in a short, label-like line and an empty
// place next to it (a rule, a box, or the empty part of a ruled cell). A
// wrong suggestion on every page is worse than a missed one; the corpus
// test (corpus_test.go) holds precision and recall to the floors recorded
// in docs/decisions.md.
package pdfdetect

import (
	"math"
	"sort"

	"hearth/internal/fault"
)

// Version is the analysis's version. A cached Result made by an older
// version is analysed again (internal/pdfneeds), so improving the rules
// reaches files already seen. 2 (2026-12-05): a scan's pages are no
// longer recognised by the analysis itself; a scan without text says so
// (Result.Unread), so Fill & Sign can offer Recognise text instead of
// showing nothing (results of 1 had neither places nor that mark), and a
// question about one's name is no label. 3 (2026-12-07): only a page
// that is one picture over nearly all of it counts as an unread scan,
// and only when such pages are not a few among a document of text
// (unreadPages), so a chart, a figure or a logo on a page of its own no
// longer offers Recognise text. 4 (2026-12-08): the counts are the
// document's own fields alone (no suggestions, no text field taken for a
// signature by its label), so badges and "Needs my signature" read
// again. 5 (2026-12-09): a signature field says whether it holds a
// certificate signature (DetectedSignature.Digital), so the apps can
// tell a field signed for good from one with only a picture drawn in.
// 6 (2026-12-10): rows of a table of signatures are numbered (Table,
// Row), a block holds one place of each kind, places never overlap one
// another or a field, and "Title and name" names a name's line.
const Version = 6

// RenderDPI is the resolution the engine draws pages at for the rules and
// boxes: 100 dpi makes a 0.5 pt rule about one pixel, still dark enough
// to find, while a Letter page stays under a million pixels.
const RenderDPI = 100

// Rect is a box on a page in points from the top-left corner of the page
// as displayed: [x0, y0, x1, y1], the convention of the engine's form and
// text tools and of the browser's overlays.
type Rect [4]float64

// W is the box's width.
func (r Rect) W() float64 { return r[2] - r[0] }

// H is the box's height.
func (r Rect) H() float64 { return r[3] - r[1] }

// area is the box's area (0 for an empty or inverted box).
func (r Rect) area() float64 { return math.Max(0, r.W()) * math.Max(0, r.H()) }

// inter is the overlap of two boxes (possibly empty).
func (r Rect) inter(o Rect) Rect {
	return Rect{math.Max(r[0], o[0]), math.Max(r[1], o[1]), math.Min(r[2], o[2]), math.Min(r[3], o[3])}
}

// overlapOf is the share of r's area that o covers.
func (r Rect) overlapOf(o Rect) float64 {
	a := r.area()
	if a == 0 {
		return 0
	}
	return r.inter(o).area() / a
}

// Line is one line of text as the engine reads it (a run of words on one
// baseline), or a line put together from recognised words on a scan.
type Line struct {
	Text string `json:"text"`
	Rect Rect   `json:"rect"`
}

// Page is what the engine read of one page.
type Page struct {
	Number int
	Width  float64
	Height float64
	Lines  []Line
	// Shapes are the lines and boxes found in the page's picture
	// (FindRules).
	Shapes
	// Scan: one picture covers nearly the whole page and something is
	// drawn on it (a scanner's or a phone's page, not a blank sheet; a
	// chart, a figure or a logo covers far less).
	Scan bool
	// OCR: the page is a scan and its lines are the words text
	// recognition laid over it (Recognise text), not text the page was
	// made with: their boxes are less exact.
	OCR bool
	// Picture, when given, lets places already written in be left out.
	Picture *Picture
	// stop is Input.Stop.
	stop Stop
}

// DetectedField is a form field (AcroForm) as the document defines it.
type DetectedField struct {
	Name string `json:"name"`
	// Type: text, checkbox, radio, combo, list, signature, button.
	Type     string `json:"type"`
	Page     int    `json:"page"`
	Box      Rect   `json:"box"`
	Required bool   `json:"required"`
	Filled   bool   `json:"filled"`
	ReadOnly bool   `json:"readOnly,omitempty"`
}

// ErrSigned refuses to sign a signature field that is signed already,
// with a certificate or by hand (a picture in it, which makes the field
// read-only): Fill & Sign's sign_field and Signing's self-sign say the
// same.
var ErrSigned = fault.Conflict("field_signed", "This box is already signed")

// DetectedSignature is a signature field, empty or signed.
type DetectedSignature struct {
	Field  string `json:"field"`
	Page   int    `json:"page"`
	Box    Rect   `json:"box"`
	Signed bool   `json:"signed"`
	// Digital: it holds a certificate signature (or a document
	// timestamp), so it cannot be signed again (signing-sign refuses it
	// with field_signed). Signed without Digital is a picture drawn in
	// by hand, which a certificate signature may still go over.
	Digital bool `json:"digital,omitempty"`
	// Signer is who signed, from the signature's certificate.
	Signer string `json:"signer,omitempty"`
	// Table and Row: an empty field that is a row's signature in a
	// table of signatures (numberRows), as DetectedSuggestion's.
	Table int `json:"table,omitempty"`
	Row   int `json:"row,omitempty"`
}

// Kinds of suggestion.
const (
	KindSignature = "signature"
	KindDate      = "date"
	KindInitials  = "initials"
	KindName      = "name"
	KindText      = "text"
)

// DetectedSuggestion is a likely place to sign or fill in a flat part of the
// document.
type DetectedSuggestion struct {
	Kind string `json:"kind" enum:"signature,date,initials,name,text"`
	Page int    `json:"page"`
	// Box is the empty place to write in.
	Box Rect `json:"box"`
	// Confidence is from 0 to 1; only suggestions at MinConfidence or more
	// are kept.
	Confidence float64 `json:"confidence"`
	// Label is the text that named the place ("Signature of U.S. person").
	Label string `json:"label"`
	// Role is the party the place belongs to when the layout names one
	// ("Tenant", "Landlord", "Witness", "Signer 1"); empty otherwise.
	Role string `json:"role,omitempty"`
	// Block numbers the signature blocks: places close together (a
	// signature with its date and printed name) share one, from 1.
	Block int `json:"block"`
	// Table numbers the tables of signatures in the document (from 1;
	// 0: the place is in none) and Row is the place's row in its table,
	// from 1, top to bottom (numberRows). A signing request gives the
	// rows to its signers in order (web/src/screens/pdf/needs.ts,
	// autoFields), so an author list of 13 rows and 3 signers gives one
	// row to each, never every row to one signer.
	Table int `json:"table,omitempty"`
	Row   int `json:"row,omitempty"`
}

// MinConfidence is the floor below which a candidate is dropped, chosen
// by measurement on the corpus (docs/decisions.md).
const MinConfidence = 0.6

// Input is everything the engine read.
type Input struct {
	Pages      int
	XFA        string
	Fields     []DetectedField
	Signatures []DetectedSignature
	// Analysed are the pages read for suggestions (all of them, or the
	// first and last of a long document).
	Analysed []Page
	// Stop, when given, ends the search for suggestions early; Cut says it
	// had ended already while the pages were read. The document's own
	// fields and signatures are in the Result all the same.
	Stop Stop
	Cut  bool
}

// Result is the analysis of one document.
type Result struct {
	Version int `json:"version"`
	Pages   int `json:"pages"`
	// XFA: "dynamic" (the workspace shows it read-only), "static", or "".
	XFA         string               `json:"xfa,omitempty"`
	Fields      []DetectedField      `json:"fields"`
	Signatures  []DetectedSignature  `json:"signatures"`
	Suggestions []DetectedSuggestion `json:"suggestions"`
	// Partial: not every page was read for suggestions: a long document's
	// middle ones, or those left when the analysis had had its time.
	Partial bool `json:"partial,omitempty"`
	// Recognised lists the scanned pages whose text came from text
	// recognition (a layer Recognise text laid over them).
	Recognised []int `json:"recognised,omitempty"`
	// Unread lists the scanned pages with no text: their places can be
	// suggested only once Recognise text has run.
	Unread []int `json:"unread,omitempty"`
}

// DetectedCounts is what the bar and the Files badge say.
type DetectedCounts struct {
	// Fill: the document's fields not filled in.
	Fill int `json:"fill"`
	// Sign: the document's empty signature fields.
	Sign int `json:"sign"`
}

// Counts sums what is left to do: the document's own fields and
// signature fields, never the suggestions (a printed line is not a field
// the document asks for).
func (r Result) Counts() DetectedCounts {
	var c DetectedCounts
	for _, f := range r.Fields {
		if f.ReadOnly || f.Filled || f.Type == "signature" || f.Type == "button" {
			continue
		}
		// A group of radio buttons is one answer, but the engine lists
		// each button; counted once per name.
		c.Fill++
	}
	c.Fill -= duplicateRadios(r.Fields)
	for _, s := range r.Signatures {
		if !s.Signed {
			c.Sign++
		}
	}
	return c
}

// duplicateRadios is how many unfilled radio buttons share a name with an
// earlier one (so a group counts once).
func duplicateRadios(fs []DetectedField) int {
	seen := map[string]bool{}
	n := 0
	for _, f := range fs {
		if f.Type != "radio" || f.Filled || f.ReadOnly {
			continue
		}
		if seen[f.Name] {
			n++
		}
		seen[f.Name] = true
	}
	return n
}

// Analyse turns what the engine read into a Result.
func Analyse(in Input) Result {
	res := Result{Version: Version, Pages: in.Pages, XFA: in.XFA, Fields: in.Fields, Signatures: in.Signatures, Suggestions: []DetectedSuggestion{}}
	if res.Fields == nil {
		res.Fields = []DetectedField{}
	}
	if res.Signatures == nil {
		res.Signatures = []DetectedSignature{}
	}
	res.Partial = in.Cut || len(in.Analysed) < in.Pages
	res.Unread = unreadPages(in.Analysed)
	// Widgets already in the file: a place over one is never suggested
	// (the field is already there); a label beside one names that field.
	taken := map[int][]Rect{}
	fields := map[int][]DetectedField{}
	for _, f := range res.Fields {
		taken[f.Page] = append(taken[f.Page], f.Box)
		fields[f.Page] = append(fields[f.Page], f)
	}
	for _, s := range in.Signatures {
		taken[s.Page] = append(taken[s.Page], s.Box)
	}
	for _, p := range in.Analysed {
		if p.OCR {
			res.Recognised = append(res.Recognised, p.Number)
		}
		p.stop = in.Stop
		res.Suggestions = append(res.Suggestions, suggest(p, fields[p.Number], taken[p.Number])...)
		res.Partial = res.Partial || in.Stop.now()
	}
	numberRows(res.Suggestions, res.Signatures)
	numberBlocks(res.Suggestions)
	return res
}

// unreadPages are the scanned pages without text whose places Recognise
// text would let the analysis find: pages that are one picture over
// nearly all of the page (Page.Scan) and have no text at all. A page of
// vector drawings or a smaller picture is a chart or a figure, never a
// scan. And a document with text on most of the pages read is a
// document of text: its few page-sized pictures (a full-page photo, a
// scanned chart) are pictures in it, not pages to recognise (the owner
// met such an offer on a lab report full of text and charts,
// 2026-12-07). A scan with one typed page, or a recognised scan with
// pages left over, keeps its unread pages.
func unreadPages(pages []Page) []int {
	var unread []int
	text := 0
	for _, p := range pages {
		switch {
		case len(p.Lines) > 0:
			text++
		case p.Scan:
			unread = append(unread, p.Number)
		}
	}
	if 2*text > len(pages) {
		return nil
	}
	return unread
}

// numberBlocks gives places close together on a page one block number,
// in reading order, and lets a block's role reach its places that have
// none (the date beside "Tenant's signature" belongs to the tenant). A
// block holds one place of each kind (one signature, one date, one
// name): in a table of signatures the next row's name is close to this
// row's places too, and belongs to a block of its own, as a row of a
// table (numberRows, run first) is one block and nothing outside it
// joins it. A place on the same band ("Signature ___ Date ___") is
// joined first.
func numberBlocks(ss []DetectedSuggestion) {
	sort.SliceStable(ss, func(i, j int) bool { return readingLess(ss[i], ss[j]) })
	block := 0
	// kinds: the kinds each block has already.
	kinds := map[int]map[string]bool{}
	for i := range ss {
		pick := -1
		for j := i - 1; j >= 0 && ss[j].Page == ss[i].Page; j-- {
			b := ss[j].Block
			if !near(ss[j].Box, ss[i].Box) || kinds[b][ss[i].Kind] || ss[j].Table != ss[i].Table || ss[j].Row != ss[i].Row ||
				!(ss[i].Role == "" || ss[j].Role == "" || ss[i].Role == ss[j].Role) {
				continue
			}
			if sameBand(ss[j].Box, ss[i].Box) {
				pick = b
				break
			}
			if pick < 0 {
				pick = b
			}
		}
		if pick < 0 {
			block++
			pick = block
			kinds[pick] = map[string]bool{}
		}
		ss[i].Block = pick
		kinds[pick][ss[i].Kind] = true
	}
	roles := map[int]string{}
	for _, s := range ss {
		if s.Role != "" && roles[s.Block] == "" {
			roles[s.Block] = s.Role
		}
	}
	for i := range ss {
		if ss[i].Role == "" {
			ss[i].Role = roles[ss[i].Block]
		}
	}
}

// sameBand says whether two places stand on one line of the page (their
// bottoms within a few points).
func sameBand(a, b Rect) bool { return math.Abs(a[3]-b[3]) < 8 }

// minTableRows is the fewest rows that make a table of signatures; two
// signature lines one under the other are two parties' blocks.
const minTableRows = 3

// numberRows finds tables of signatures: three or more bands, one under
// the other at an even step, each with exactly one place to sign (a
// suggestion or an empty signature field) in the same column, as an
// author list or an attendance sheet has them. Every place on such a
// band gets the table's number and the band's row. Bands of a page are
// read top to bottom; a band that breaks the step or the column ends
// the table.
func numberRows(ss []DetectedSuggestion, sigs []DetectedSignature) {
	type item struct {
		box Rect
		sig bool
		set func(table, row int)
		// fit keeps a suggested place within its row: no taller than
		// the table's step, so the first row's place (nothing above
		// cut it) is the size of the others'. A field the document
		// already has keeps its own size (nil).
		fit func(h float64)
	}
	pages := map[int][]item{}
	for i := range ss {
		s := &ss[i]
		pages[s.Page] = append(pages[s.Page], item{s.Box, s.Kind == KindSignature, func(t, r int) { s.Table, s.Row = t, r }, func(h float64) {
			if s.Box.H() > h {
				s.Box[1] = s.Box[3] - h
			}
		}})
	}
	for i := range sigs {
		s := &sigs[i]
		if s.Signed || s.Page < 1 {
			continue
		}
		pages[s.Page] = append(pages[s.Page], item{s.Box, true, func(t, r int) { s.Table, s.Row = t, r }, nil})
	}
	order := make([]int, 0, len(pages))
	for p := range pages {
		order = append(order, p)
	}
	sort.Ints(order)
	table := 0
	for _, p := range order {
		items := pages[p]
		sort.SliceStable(items, func(i, j int) bool { return items[i].box[3] < items[j].box[3] })
		// bands: items whose bottoms are within a few points of the
		// band's first.
		type band struct {
			items []item
			sign  Rect
			signs int
		}
		var bands []band
		for _, it := range items {
			if n := len(bands); n > 0 && sameBand(bands[n-1].items[0].box, it.box) {
				bands[n-1].items = append(bands[n-1].items, it)
			} else {
				bands = append(bands, band{items: []item{it}})
			}
			b := &bands[len(bands)-1]
			if it.sig {
				b.signs++
				b.sign = it.box
			}
		}
		// runs of rows: consecutive bands with one signature each, in
		// one column, at an even step.
		mark := func(run []band) {
			if len(run) < minTableRows {
				return
			}
			table++
			// The rows' step, less the point places are kept apart by.
			room := run[1].sign[3] - run[0].sign[3] - 1
			for r, b := range run {
				for _, it := range b.items {
					it.set(table, r+1)
					if it.fit != nil && room >= 10 {
						it.fit(room)
					}
				}
			}
		}
		var run []band
		step := 0.0
		for _, b := range bands {
			if b.signs != 1 {
				mark(run)
				run, step = nil, 0
				continue
			}
			if n := len(run); n > 0 {
				prev := run[n-1].sign
				d := b.sign[3] - prev[3]
				column := min(prev[2], b.sign[2])-max(prev[0], b.sign[0]) > 0.5*min(prev.W(), b.sign.W())
				even := step == 0 || math.Abs(d-step) <= 0.25*step
				if !column || !even || d > 80 {
					mark(run)
					run, step = nil, 0
				} else if step == 0 {
					step = d
				}
			}
			run = append(run, b)
		}
		mark(run)
	}
}

// readingLess orders by page, then top to bottom in bands of a few
// points, then left to right.
func readingLess(a, b DetectedSuggestion) bool {
	if a.Page != b.Page {
		return a.Page < b.Page
	}
	if math.Abs(a.Box[3]-b.Box[3]) > 6 {
		return a.Box[3] < b.Box[3]
	}
	return a.Box[0] < b.Box[0]
}

// near says whether two places belong to one signature block: within 70
// points vertically and in the same column (overlapping horizontally, or
// side by side on one band).
func near(a, b Rect) bool {
	vgap := math.Max(0, math.Max(a[1], b[1])-math.Min(a[3], b[3]))
	if vgap > 70 {
		return false
	}
	hover := math.Min(a[2], b[2]) - math.Max(a[0], b[0])
	sameBand := math.Abs(a[3]-b[3]) < 8
	return hover > -10 || (sameBand && math.Max(a[0], b[0])-math.Min(a[2], b[2]) < 200)
}
