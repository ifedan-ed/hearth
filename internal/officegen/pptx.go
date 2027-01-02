package officegen

import (
	"archive/zip"
	"bytes"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
)

// A presentation, built on the blank one every new presentation in
// Hearth starts from (its theme, master and layouts kept as they are):
//
//   - a title slide: the text's opening "#" heading (else the document's
//     title), with the short paragraph right after it, or the first
//     paragraph before any heading, as its subtitle;
//   - a "Title and Content" slide for every heading of level 1 to 3
//     after that, its lists as bullets (numbered lists numbered) at
//     their depth, its paragraphs and code lines as text; deeper
//     headings are bold lines of the body. A heading with nothing under
//     it (a part of the talk whose points are the headings below it) is
//     a "Section Header" slide;
//   - text before any heading, after the title slide's, on a slide under
//     the document's title;
//   - each table a real table on a slide of its own;
//   - a paragraph that opens with "Notes:" or "Speaker notes:" (and the
//     list right after one that says nothing more) as the slide's
//     speaker notes, not on the slide.
//
// Every body is measured against its box (fit.go): it is shrunk a step
// when that is enough, else split over further slides of the same title
// ("(continued)"), so no slide's text runs off its bottom; a table goes
// on over further slides with its header row repeated.

// slidePara is one paragraph of a slide's body.
type slidePara struct {
	lvl    int
	bullet bool
	// num is the item's number in a numbered list (0: a bullet or none).
	num int
	// cont: the rest of a list item cut where a slide ended (fit.go),
	// set at the item's text without a bullet of its own.
	cont bool
	ss   []span
}

// slide is a slide's title and body, or its table (header row first).
type slide struct {
	title string
	body  []slidePara
	table [][]string
	// notes are the speaker notes' paragraphs.
	notes []string
	// scale is the body's font scale (fit.go; 0 or 100000: full size).
	scale int
}

// deck is a presentation as planned from the Markdown: the title
// slide's text and notes, then the other slides.
type deck struct {
	title, subtitle string
	notes           []string
	slides          []slide
}

func pptx(title string, doc ast.Node, src []byte) ([]byte, error) {
	d := plan(title, doc, src)
	var out []slide
	for _, s := range d.slides {
		if s.table != nil {
			out = append(out, splitTable(s)...)
		} else {
			out = append(out, fit(s)...)
		}
	}
	d.slides = out
	return buildPptx(title, d)
}

// maxSubtitle is the longest paragraph taken as the title slide's
// subtitle (characters); a longer one is the opening of a slide.
const maxSubtitle = 200

// notesLead is how a paragraph of speaker notes opens; "Note:" alone opens
// a remark for the slide.
var notesLead = regexp.MustCompile(`(?i)^\s*(speaker\s+notes?|notes)\s*:\s*`)

// plan reads the Markdown's blocks into the title slide and the slides.
func plan(title string, doc ast.Node, src []byte) deck {
	d := deck{title: title}
	n := doc.FirstChild()
	if h, ok := n.(*ast.Heading); ok && h.Level == 1 {
		if t := plain(h, src); t != "" {
			d.title = t
		}
		n = n.NextSibling()
	}
	// The subtitle: a short paragraph right after the opening heading,
	// or the first paragraph of a text with no heading before it.
	if p, ok := n.(*ast.Paragraph); ok {
		ss := spans(p, src)
		if t := spanText(ss); !notesLead.MatchString(t) && utf8.RuneCountInString(t) <= maxSubtitle {
			d.subtitle, n = t, n.NextSibling()
		}
	}
	var cur *slide
	start := func(t string) {
		d.slides = append(d.slides, slide{title: t})
		cur = &d.slides[len(d.slides)-1]
	}
	// notesTo is where speaker notes go: the slide being written, or the
	// title slide before any.
	notesTo := func(t string) {
		if t = strings.TrimSpace(t); t == "" {
			return
		}
		if cur == nil {
			d.notes = append(d.notes, t)
		} else {
			cur.notes = append(cur.notes, t)
		}
	}
	add := func(p slidePara) {
		if cur == nil || cur.table != nil {
			// Text before any heading goes under the document's title;
			// text after a table on a slide of its own.
			t := d.title
			if cur != nil {
				t = continued(cur.title)
			}
			start(t)
		}
		cur.body = append(cur.body, p)
	}
	notesNext := false // a bare "Notes:" takes the list after it
	for ; n != nil; n = n.NextSibling() {
		if notesNext {
			notesNext = false
			if l, ok := n.(*ast.List); ok {
				for item := l.FirstChild(); item != nil; item = item.NextSibling() {
					notesTo(plain(item, src))
				}
				continue
			}
		}
		if t, ok := notesOf(n, src); ok {
			notesTo(t)
			notesNext = strings.TrimSpace(t) == ""
			continue
		}
		switch v := n.(type) {
		case *east.Table:
			t := d.title
			if cur != nil {
				t = cur.title
				if len(cur.body) > 0 || cur.table != nil {
					t = continued(t)
				}
			}
			if cur == nil || len(cur.body) > 0 || cur.table != nil {
				start(t)
			}
			cur.table = tableRows(v, src)
			continue
		case *ast.Heading:
			if v.Level <= 3 {
				start(plain(v, src))
				continue
			}
		}
		slideBlocks(n, src, 0, false, add)
	}
	return d
}

// notesOf reads a block of speaker notes: a paragraph, or a quote, that
// opens with "Notes:"; the text after it (maybe empty: a list follows).
func notesOf(n ast.Node, src []byte) (string, bool) {
	if q, ok := n.(*ast.Blockquote); ok && q.FirstChild() != nil {
		if t, ok := notesOf(q.FirstChild(), src); ok {
			for c := q.FirstChild().NextSibling(); c != nil; c = c.NextSibling() {
				t += "\n" + plain(c, src)
			}
			return t, true
		}
		return "", false
	}
	p, ok := n.(*ast.Paragraph)
	if !ok {
		return "", false
	}
	t := spanText(spans(p, src))
	m := notesLead.FindStringIndex(t)
	if m == nil {
		return "", false
	}
	return t[m[1]:], true
}

// slideBlocks turns a block into slide paragraphs.
func slideBlocks(n ast.Node, src []byte, depth int, quote bool, add func(slidePara)) {
	italic := func(ss []span) []span {
		if quote {
			for i := range ss {
				ss[i].italic = true
			}
		}
		return ss
	}
	switch v := n.(type) {
	case *ast.Heading:
		ss := spans(v, src)
		for i := range ss {
			ss[i].bold = true
		}
		add(slidePara{ss: ss})
	case *ast.Paragraph, *ast.TextBlock:
		add(slidePara{lvl: min(depth, 4), bullet: depth > 0, ss: italic(spans(v, src))})
	case *ast.List:
		num := 0
		if v.IsOrdered() {
			num = max(v.Start, 1)
		}
		for item := v.FirstChild(); item != nil; item = item.NextSibling() {
			first := true
			for c := item.FirstChild(); c != nil; c = c.NextSibling() {
				switch c.(type) {
				case *ast.Paragraph, *ast.TextBlock:
					p := slidePara{lvl: min(depth, 4), bullet: first, cont: !first, ss: italic(spans(c, src))}
					if first && num > 0 {
						p.num = num
					}
					add(p)
					first = false
				default:
					slideBlocks(c, src, depth+1, quote, add)
				}
			}
			if num > 0 {
				num++
			}
		}
	case *ast.Blockquote:
		for c := v.FirstChild(); c != nil; c = c.NextSibling() {
			slideBlocks(c, src, depth, true, add)
		}
	case *ast.FencedCodeBlock, *ast.CodeBlock:
		for _, l := range lines(v, src) {
			add(slidePara{ss: []span{{text: l, code: true}}})
		}
	case *east.Table:
		// A table inside a list or a quote: its rows as text (tables at
		// the top level become real tables, pptx).
		for _, cells := range tableRows(v, src) {
			add(slidePara{lvl: min(depth, 4), ss: []span{{text: strings.Join(cells, "  |  ")}}})
		}
	case *ast.ThematicBreak:
	default:
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			slideBlocks(c, src, depth, quote, add)
		}
	}
}

// tableRows are a table's cells as text, the header row first.
func tableRows(t *east.Table, src []byte) [][]string {
	var rows [][]string
	for r := t.FirstChild(); r != nil; r = r.NextSibling() {
		var cells []string
		for c := r.FirstChild(); c != nil; c = c.NextSibling() {
			cells = append(cells, plain(c, src))
		}
		rows = append(rows, cells)
	}
	return rows
}

func spanText(ss []span) string {
	var b strings.Builder
	for _, s := range ss {
		if s.br {
			b.WriteByte(' ')
		} else {
			b.WriteString(s.text)
		}
	}
	return strings.TrimSpace(b.String())
}

// Where a table sits on a 16:9 slide of the blank presentation: below
// the title, across the content area (EMU), and the height it may take
// (to the content area's foot, points).
const (
	tableX, tableY, tableW = 838200, 1825625, 10515600
	rowH                   = 370840
	tableRoom              = 4351338 / 12700.0
	// cellSize is the cells' text size (points); cellPad the cell's
	// insets, left and right (points).
	cellSize, cellPad = 18, 14.4
)

// rowHeight is a table row's height in points: the cells' tallest text
// at the cells' size, never under rowH.
func rowHeight(cells []string, cols int, header bool) float64 {
	width := (float64(tableW)/12700/float64(cols)*margin - cellPad) / cellSize * 1000
	lines := 1
	for _, c := range cells {
		lines = max(lines, lineCount(words([]span{{text: c, bold: header}}), width))
	}
	return max(float64(rowH)/12700, float64(lines)*cellSize*1.117+7.2)
}

// splitTable puts a table's rows on as many slides as they need, each
// with the header row, measured by the rows' wrapped text.
func splitTable(s slide) []slide {
	rows := s.table
	cols := 0
	for _, r := range rows {
		cols = max(cols, len(r))
	}
	if cols == 0 || len(rows) < 2 {
		return []slide{s}
	}
	head := rowHeight(rows[0], cols, true)
	var out []slide
	cur := [][]string{rows[0]}
	h := head
	for _, r := range rows[1:] {
		rh := rowHeight(r, cols, false)
		if len(cur) > 1 && h+rh > tableRoom*margin {
			out = append(out, slide{title: s.title, table: cur})
			cur, h = [][]string{rows[0]}, head
		}
		cur = append(cur, r)
		h += rh
	}
	out = append(out, slide{title: s.title, table: cur})
	for i := range out {
		if i == 0 {
			out[i].notes = s.notes
		} else {
			out[i].title = continued(s.title)
		}
	}
	return out
}

// The blank presentation's parts this replaces: its one slide and that
// slide's notes go, and its thumbnail (a picture of the blank, which
// file browsers would show for the deck); the package's lists of parts
// and relationships are written again.
var (
	dropPart    = regexp.MustCompile(`^(ppt/(slides|notesSlides)/|docProps/thumbnail\.)`)
	slideIDList = regexp.MustCompile(`<p:sldIdLst>.*?</p:sldIdLst>`)
	slideRel    = regexp.MustCompile(`<Relationship [^>]*relationships/slide"[^>]*/>`)
	thumbRel    = regexp.MustCompile(`<Relationship [^>]*metadata/thumbnail"[^>]*/>`)
	slideType   = regexp.MustCompile(`\s*<Override PartName="/ppt/(slides|notesSlides)/[^"]*"[^>]*/>`)
)

const (
	relsHead  = xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`
	relPrefix = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
	pmlTypes  = "application/vnd.openxmlformats-officedocument.presentationml."
)

func buildPptx(title string, d deck) ([]byte, error) {
	f, err := Blank("pptx")
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		return nil, err
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, err
	}
	all := append([]slide{{title: d.title, notes: d.notes}}, d.slides...)
	var ids, rels, types strings.Builder
	for i, s := range all {
		n := strconv.Itoa(i + 1)
		ids.WriteString(`<p:sldId id="` + strconv.Itoa(256+i) + `" r:id="rIdSlide` + n + `"/>`)
		rels.WriteString(`<Relationship Id="rIdSlide` + n + `" Type="` + relPrefix + `slide" Target="slides/slide` + n + `.xml"/>`)
		types.WriteString(`<Override PartName="/ppt/slides/slide` + n + `.xml" ContentType="` + pmlTypes + `slide+xml"/>`)
		if len(s.notes) > 0 {
			types.WriteString(`<Override PartName="/ppt/notesSlides/notesSlide` + n + `.xml" ContentType="` + pmlTypes + `notesSlide+xml"/>`)
		}
	}
	var parts [][2]string
	for _, zf := range z.File {
		if dropPart.MatchString(zf.Name) || strings.HasSuffix(zf.Name, "/") {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return nil, err
		}
		// The blank's parts open with a byte order mark; it is legal, but
		// a file written fresh needs none.
		s := strings.TrimPrefix(string(b), "\ufeff")
		switch zf.Name {
		case "[Content_Types].xml":
			s = slideType.ReplaceAllString(s, "")
			s = strings.Replace(s, "</Types>", types.String()+"</Types>", 1)
		case "_rels/.rels":
			s = thumbRel.ReplaceAllString(s, "")
		case "ppt/presentation.xml":
			s = slideIDList.ReplaceAllLiteralString(s, "<p:sldIdLst>"+ids.String()+"</p:sldIdLst>")
		case "ppt/_rels/presentation.xml.rels":
			s = slideRel.ReplaceAllString(s, "")
			s = strings.Replace(s, "</Relationships>", rels.String()+"</Relationships>", 1)
		case "docProps/core.xml":
			s = core(title)
		case "docProps/app.xml":
			s = xmlHead + `<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties"><Application>Hearth</Application>` +
				`<PresentationFormat>Widescreen</PresentationFormat><Slides>` + strconv.Itoa(len(all)) + `</Slides><Notes>` + strconv.Itoa(notesCount(all)) + `</Notes></Properties>`
		}
		parts = append(parts, [2]string{zf.Name, s})
	}
	for i, s := range all {
		n := strconv.Itoa(i + 1)
		layout, body := "slideLayout2.xml", bodyShape(s.body, s.scale)
		switch {
		case i == 0:
			// No subtitle, no subtitle box: an empty one shows the
			// editor's "Slide subtitle" prompt on the title slide.
			layout, body = "slideLayout1.xml", ""
			if d.subtitle != "" {
				body = subtitleShape(d.subtitle)
			}
		case s.table != nil:
			body = tableShape(s.table)
		case len(s.body) == 0:
			// A heading with nothing under it opens a part of the talk.
			layout = "slideLayout3.xml"
		}
		slideRels := relsHead + `<Relationship Id="rId1" Type="` + relPrefix + `slideLayout" Target="../slideLayouts/` + layout + `"/>`
		if len(s.notes) > 0 {
			slideRels += `<Relationship Id="rId2" Type="` + relPrefix + `notesSlide" Target="../notesSlides/notesSlide` + n + `.xml"/>`
			parts = append(parts,
				[2]string{"ppt/notesSlides/notesSlide" + n + ".xml", notesXML(s.notes)},
				[2]string{"ppt/notesSlides/_rels/notesSlide" + n + ".xml.rels", relsHead +
					`<Relationship Id="rId1" Type="` + relPrefix + `notesMaster" Target="../notesMasters/notesMaster1.xml"/>` +
					`<Relationship Id="rId2" Type="` + relPrefix + `slide" Target="../slides/slide` + n + `.xml"/></Relationships>`})
		}
		parts = append(parts,
			[2]string{"ppt/slides/slide" + n + ".xml", slideXML(titleShape(s.title, i == 0) + body)},
			[2]string{"ppt/slides/_rels/slide" + n + ".xml.rels", slideRels + `</Relationships>`})
	}
	return pack(parts)
}

func notesCount(ss []slide) int {
	n := 0
	for _, s := range ss {
		if len(s.notes) > 0 {
			n++
		}
	}
	return n
}

const pmlNS = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
	`xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"`

const groupHead = `<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr>` +
	`<p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>`

func slideXML(shapes string) string {
	return xmlHead + `<p:sld ` + pmlNS + `><p:cSld><p:spTree>` + groupHead +
		shapes + `</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sld>`
}

// notesXML is a notes page: the slide's picture and the notes, a
// paragraph each line.
func notesXML(notes []string) string {
	var paras strings.Builder
	for _, n := range notes {
		for _, l := range strings.Split(n, "\n") {
			paras.WriteString(`<a:p>` + pptRuns([]span{{text: l}}) + `</a:p>`)
		}
	}
	return xmlHead + `<p:notes ` + pmlNS + `><p:cSld><p:spTree>` + groupHead +
		`<p:sp><p:nvSpPr><p:cNvPr id="2" name="Slide Image Placeholder 1"/><p:cNvSpPr><a:spLocks noGrp="1" noRot="1" noChangeAspect="1"/></p:cNvSpPr>` +
		`<p:nvPr><p:ph type="sldImg"/></p:nvPr></p:nvSpPr><p:spPr/></p:sp>` +
		placeholder(3, "Notes Placeholder 2", `<p:ph type="body" idx="1"/>`, paras.String(), "") +
		`</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:notes>`
}

// placeholder is a shape filling one of the layout's placeholders;
// bodyPr its text body's properties (empty: the layout's).
func placeholder(id int, name, ph, paras, bodyPr string) string {
	if bodyPr == "" {
		bodyPr = `<a:bodyPr/>`
	}
	return `<p:sp><p:nvSpPr><p:cNvPr id="` + strconv.Itoa(id) + `" name="` + name + `"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr>` + ph +
		`</p:nvPr></p:nvSpPr><p:spPr/><p:txBody>` + bodyPr + `<a:lstStyle/>` + paras + `</p:txBody></p:sp>`
}

// autofit is a body that shrinks its text to fit; scale, when under
// full size, is the shrinking worked out here (fit.go), written so that
// every engine draws it shrunk without working it out again.
func autofit(scale int) string {
	if scale > 0 && scale < 100000 {
		return `<a:bodyPr><a:normAutofit fontScale="` + strconv.Itoa(scale) + `"/></a:bodyPr>`
	}
	return `<a:bodyPr><a:normAutofit/></a:bodyPr>`
}

func titleShape(t string, first bool) string {
	ph := `<p:ph type="title"/>`
	if first {
		ph = `<p:ph type="ctrTitle"/>`
	}
	return placeholder(2, "Title 1", ph, `<a:p>`+pptRuns([]span{{text: t}})+`</a:p>`, "")
}

func subtitleShape(t string) string {
	return placeholder(3, "Subtitle 2", `<p:ph type="subTitle" idx="1"/>`, `<a:p>`+pptRuns([]span{{text: t}})+`</a:p>`, autofit(0))
}

// bodyShape is a slide's body at its font scale.
func bodyShape(ps []slidePara, scale int) string {
	if len(ps) == 0 {
		return ""
	}
	var b strings.Builder
	for _, p := range ps {
		switch {
		case p.bullet && p.num > 0:
			b.WriteString(`<a:p><a:pPr marL="` + strconv.Itoa(457200*(p.lvl+1)) + `" lvl="` + strconv.Itoa(p.lvl) + `" indent="-457200">` +
				`<a:buFont typeface="+mj-lt"/><a:buAutoNum type="arabicPeriod" startAt="` + strconv.Itoa(p.num) + `"/></a:pPr>`)
		case p.bullet:
			b.WriteString(`<a:p><a:pPr lvl="` + strconv.Itoa(p.lvl) + `"/>`)
		case p.cont:
			// The rest of an item: at the item's text, no bullet.
			b.WriteString(`<a:p><a:pPr marL="` + strconv.Itoa(228600+457200*p.lvl) + `" lvl="` + strconv.Itoa(p.lvl) + `" indent="0"><a:buNone/></a:pPr>`)
		default:
			// Text that is not a list item has no bullet, indented to
			// its list's depth.
			b.WriteString(`<a:p><a:pPr marL="` + strconv.Itoa(457200*p.lvl) + `" lvl="` + strconv.Itoa(p.lvl) + `" indent="0"><a:buNone/></a:pPr>`)
		}
		b.WriteString(pptRuns(p.ss) + `</a:p>`)
	}
	return placeholder(3, "Content Placeholder 2", `<p:ph idx="1"/>`, b.String(), autofit(scale))
}

// tableShape is a table as a slide's graphic frame: the header row bold,
// columns of equal width, the theme's own table style (Medium Style 2,
// accent 1).
func tableShape(rows [][]string) string {
	cols := 0
	for _, r := range rows {
		cols = max(cols, len(r))
	}
	if cols == 0 {
		return ""
	}
	colW := tableW / cols
	var b strings.Builder
	b.WriteString(`<p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="4" name="Table 3"/><p:cNvGraphicFramePr><a:graphicFrameLocks noGrp="1"/></p:cNvGraphicFramePr><p:nvPr/></p:nvGraphicFramePr>`)
	b.WriteString(`<p:xfrm><a:off x="` + strconv.Itoa(tableX) + `" y="` + strconv.Itoa(tableY) + `"/><a:ext cx="` + strconv.Itoa(colW*cols) + `" cy="` + strconv.Itoa(rowH*len(rows)) + `"/></p:xfrm>`)
	b.WriteString(`<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/table"><a:tbl><a:tblPr firstRow="1" bandRow="1">` +
		`<a:tableStyleId>{5C22544A-7EE6-4342-B048-85BDC9FD1C3A}</a:tableStyleId></a:tblPr><a:tblGrid>`)
	for range cols {
		b.WriteString(`<a:gridCol w="` + strconv.Itoa(colW) + `"/>`)
	}
	b.WriteString(`</a:tblGrid>`)
	for i, r := range rows {
		b.WriteString(`<a:tr h="` + strconv.Itoa(rowH) + `">`)
		for c := range cols {
			t := ""
			if c < len(r) {
				t = r[c]
			}
			// Cells at the body's own size (18 pt); a table style alone
			// leaves them at the engine's small default.
			run := strings.ReplaceAll(pptRuns([]span{{text: t, bold: i == 0}}), `<a:rPr lang="en-GB"`, `<a:rPr lang="en-GB" sz="1800"`)
			run = strings.ReplaceAll(run, `<a:endParaRPr lang="en-GB"`, `<a:endParaRPr lang="en-GB" sz="1800"`)
			b.WriteString(`<a:tc><a:txBody><a:bodyPr/><a:lstStyle/><a:p>` + run + `</a:p></a:txBody><a:tcPr/></a:tc>`)
		}
		b.WriteString(`</a:tr>`)
	}
	b.WriteString(`</a:tbl></a:graphicData></a:graphic></p:graphicFrame>`)
	return b.String()
}

// pptRuns writes spans as a paragraph's runs; links are kept as their
// text (a slide's link needs a relationship of its own, and decks made
// from answers rarely want them).
func pptRuns(ss []span) string {
	var b strings.Builder
	for _, s := range ss {
		if s.br {
			b.WriteString(`<a:br><a:rPr lang="en-GB"/></a:br>`)
			continue
		}
		if s.text == "" {
			continue
		}
		b.WriteString(`<a:r><a:rPr lang="en-GB"`)
		if s.bold {
			b.WriteString(` b="1"`)
		}
		if s.italic {
			b.WriteString(` i="1"`)
		}
		if s.strike {
			b.WriteString(` strike="sngStrike"`)
		}
		b.WriteString(` dirty="0"`)
		if s.code {
			b.WriteString(`><a:latin typeface="Consolas"/><a:cs typeface="Consolas"/></a:rPr>`)
		} else {
			b.WriteString(`/>`)
		}
		b.WriteString(`<a:t>` + esc(s.text) + `</a:t></a:r>`)
	}
	if b.Len() == 0 {
		return `<a:endParaRPr lang="en-GB" dirty="0"/>`
	}
	return b.String()
}
