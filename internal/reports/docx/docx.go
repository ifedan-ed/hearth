// Package docx writes a report (internal/reports/spec) as a Word document
// that opens and edits cleanly in Hearth Office, LibreOffice and Word:
// real heading styles (numbered, in the navigation pane), real lists,
// tables of fixed width inside the page with their header row repeated,
// figures and pictures inline in their own shape with numbered captions,
// numbered references in the order they are first cited and the list of
// them on its own page, a title page in the organisation's colour with
// its logo, and page numbers.
//
// Every text is XML character data, never markup, so nothing a model
// writes can add parts, fields or relationships. The measures (fit.go)
// are of the page and fonts the file names, so what Fit passes stays
// inside the page when it is opened.
//
// Written for Hearth (docs/plans/copilot-decks.md, step P6); the plain
// Markdown-to-Word writer of write_document stays internal/officegen's.
package docx

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"hearth/internal/officegen"
	"hearth/internal/reports/spec"
	"hearth/internal/slides/layout"
)

// Look is what a report is written in beyond its words: the organisation's
// colour (six hex digits; headings, the title page's rule and the tables'
// header take it, deepened as far as white paper needs), its logo on the
// title page, and the author and date the title page names.
type Look struct {
	Accent string
	Logo   *spec.Image
	Author string
	Date   time.Time
}

const emuPerPt = 12700

// Write is report r as a .docx. media gives the pictures' bytes by their
// Ref (a figure's PNG, a picture); a block whose picture is not there is
// written as its caption alone, never as a broken picture.
func Write(r spec.Report, look Look, media layout.MediaFunc) ([]byte, error) {
	w := &writer{look: look, media: media, accent: layout.Legible(look.Accent, 16)}
	order, number := spec.Numbering(r)
	w.number = number
	w.titlePage(r)
	for i, s := range r.Sections {
		w.para("Heading1", "", []run{{text: fmt.Sprintf("%d  %s", i+1, s.Heading)}})
		for j, b := range s.Blocks {
			w.block(s, i+1, j, b)
		}
	}
	if len(order) > 0 {
		w.references(r, order)
	}
	w.b.WriteString(`<w:sectPr><w:footerReference w:type="default" r:id="rIdFooter"/><w:pgSz w:w="11906" w:h="16838"/>` +
		`<w:pgMar w:top="1418" w:right="1304" w:bottom="1418" w:left="1304" w:header="709" w:footer="709" w:gutter="0"/><w:titlePg/></w:sectPr>`)
	return w.pack(r)
}

// writer is one report being written.
type writer struct {
	look   Look
	media  layout.MediaFunc
	accent string
	number map[int]int
	b      strings.Builder
	// rels are the document's relationships beyond its styles, numbering
	// and footer; parts the pictures' (name, bytes); lists the numbering
	// instances (true: numbered).
	rels    []string
	parts   [][2]string
	lists   []bool
	tables  int
	figures int
	drawn   int
	mimes   map[string]bool
}

// run is a stretch of text with its marks.
type run struct {
	text         string
	bold, italic bool
	link         string
	colour       string
	size         int // half-points; 0: the style's
}

// titlePage writes the title page: the logo, the title in the accent,
// the subtitle, the author and the date, then a page break.
func (w *writer) titlePage(r spec.Report) {
	w.b.WriteString(`<w:p><w:pPr><w:spacing w:before="2400" w:after="0"/></w:pPr></w:p>`)
	if l := w.look.Logo; l != nil {
		if m, ok := w.media(l.Ref); ok {
			wd, ht := placed(*l)
			// A logo at most 64 pt high and 200 pt wide, in its shape.
			scale := math.Min(1, math.Min(64/ht, 200/wd))
			w.b.WriteString(`<w:p><w:pPr><w:spacing w:after="480"/></w:pPr>` + w.picture(m, wd*scale, ht*scale, "Logo") + `</w:p>`)
		}
	}
	w.para("Title", "", []run{{text: r.Title}})
	if r.Subtitle != "" {
		w.para("Subtitle", "", []run{{text: r.Subtitle}})
	}
	var by []string
	if w.look.Author != "" {
		by = append(by, w.look.Author)
	}
	if !w.look.Date.IsZero() {
		by = append(by, w.look.Date.Format("2 January 2006"))
	}
	if len(by) > 0 {
		w.para("Byline", "", []run{{text: strings.Join(by, " · ")}})
	}
	w.b.WriteString(`<w:p><w:r><w:br w:type="page"/></w:r></w:p>`)
}

// block writes block j of section n.
func (w *writer) block(s spec.Section, n, j int, b spec.Block) {
	switch b.Kind {
	case spec.KindParagraph:
		w.para("Normal", "", w.cited(b.Text))
	case spec.KindSubheading:
		w.para("Heading2", "", []run{{text: b.Text}})
	case spec.KindBullets, spec.KindNumbered:
		w.lists = append(w.lists, b.Kind == spec.KindNumbered)
		num := len(w.lists)
		for _, it := range b.Items {
			w.para("ListParagraph", fmt.Sprintf(`<w:numPr><w:ilvl w:val="0"/><w:numId w:val="%d"/></w:numPr>`, num), w.cited(it))
		}
	case spec.KindQuote:
		w.para("Quote", "", w.cited(b.Text))
		if b.Attribution != "" {
			w.para("QuoteBy", "", []run{{text: "— " + b.Attribution}})
		}
	case spec.KindTable:
		w.table(b)
	case spec.KindFigure, spec.KindPicture:
		w.figure(b)
	}
}

// table writes a table: its caption above (kept with it), the header row
// in the accent's tint and repeated on every page, rows never split
// across pages, fixed column widths that fill the text width (columns),
// so a long cell wraps inside its column instead of pushing the table off
// the page.
func (w *writer) table(b spec.Block) {
	w.tables++
	w.para("Caption", `<w:keepNext/>`, append([]run{{text: fmt.Sprintf("Table %d. ", w.tables), bold: true}}, w.cited(b.Caption)...))
	widths, _ := columns(b)
	if widths == nil {
		// Checked sections never get here (Fit refuses such a table); an
		// unchecked one still opens, with equal columns.
		widths = make([]float64, len(b.Header))
		for i := range widths {
			widths[i] = textW / float64(len(widths))
		}
	}
	w.b.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="ReportTable"/><w:tblW w:w="` + strconv.Itoa(twips(textW)) + `" w:type="dxa"/>` +
		`<w:tblLayout w:type="fixed"/><w:tblLook w:val="04A0" w:firstRow="1" w:lastRow="0" w:firstColumn="0" w:lastColumn="0" w:noHBand="0" w:noVBand="1"/></w:tblPr><w:tblGrid>`)
	for _, c := range widths {
		w.b.WriteString(`<w:gridCol w:w="` + strconv.Itoa(twips(c)) + `"/>`)
	}
	w.b.WriteString(`</w:tblGrid>`)
	row := func(cells []string, head bool) {
		w.b.WriteString(`<w:tr><w:trPr><w:cantSplit/>`)
		if head {
			w.b.WriteString(`<w:tblHeader/>`)
		}
		w.b.WriteString(`</w:trPr>`)
		for c, width := range widths {
			text := ""
			if c < len(cells) {
				text = cells[c]
			}
			w.b.WriteString(`<w:tc><w:tcPr><w:tcW w:w="` + strconv.Itoa(twips(width)) + `" w:type="dxa"/>`)
			if head {
				w.b.WriteString(`<w:shd w:val="clear" w:color="auto" w:fill="` + tint(w.accent) + `"/>`)
			}
			w.b.WriteString(`</w:tcPr>`)
			runs := w.cited(text)
			if head {
				runs = []run{{text: text, bold: true}}
			}
			w.para("TableText", "", runs)
			w.b.WriteString(`</w:tc>`)
		}
		w.b.WriteString(`</w:tr>`)
	}
	row(b.Header, true)
	for _, r := range b.Rows {
		row(r, false)
	}
	w.b.WriteString(`</w:tbl>`)
	// A table is followed by a paragraph, so two tables never merge and
	// the text after it does not sit on its last border.
	w.b.WriteString(`<w:p><w:pPr><w:spacing w:after="0"/></w:pPr></w:p>`)
}

// figure writes a figure or a picture in its own shape, centred and kept
// with its caption below it; without its picture, the caption alone.
func (w *writer) figure(b spec.Block) {
	w.figures++
	if b.Image != nil {
		if m, ok := w.media(b.Image.Ref); ok {
			wd, ht := placed(*b.Image)
			alt := b.Alt
			if alt == "" {
				alt = figureAlt(b.Figure)
			}
			w.b.WriteString(`<w:p><w:pPr><w:pStyle w:val="Figure"/><w:keepNext/></w:pPr>` + w.picture(m, wd, ht, alt) + `</w:p>`)
		}
	}
	w.para("Caption", "", append([]run{{text: fmt.Sprintf("Figure %d. ", w.figures), bold: true}}, w.cited(b.Caption)...))
}

// figureAlt is a figure's own description (its arguments' alt).
func figureAlt(raw []byte) string {
	var f struct {
		Alt string `json:"alt"`
	}
	_ = json.Unmarshal(raw, &f)
	return f.Alt
}

// picture is an inline picture run of wd by ht points, its bytes added as
// a part of the document.
func (w *writer) picture(m layout.Media, wd, ht float64, alt string) string {
	w.drawn++
	ext := "png"
	if m.Mime == "image/jpeg" {
		ext = "jpeg"
	}
	if w.mimes == nil {
		w.mimes = map[string]bool{}
	}
	w.mimes[ext] = true
	name := fmt.Sprintf("media/image%d.%s", w.drawn, ext)
	id := fmt.Sprintf("rIdImg%d", w.drawn)
	w.parts = append(w.parts, [2]string{"word/" + name, string(m.Data)})
	w.rels = append(w.rels, `<Relationship Id="`+id+`" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="`+name+`"/>`)
	cx, cy := int64(math.Round(wd*emuPerPt)), int64(math.Round(ht*emuPerPt))
	n := strconv.Itoa(w.drawn)
	size := fmt.Sprintf(`cx="%d" cy="%d"`, cx, cy)
	return `<w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0"><wp:extent ` + size + `/><wp:docPr id="` + n + `" name="Picture ` + n + `" descr="` + attr(alt) + `"/>` +
		`<wp:cNvGraphicFramePr><a:graphicFrameLocks noChangeAspect="1"/></wp:cNvGraphicFramePr><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture">` +
		`<pic:pic><pic:nvPicPr><pic:cNvPr id="` + n + `" name="` + name[len("media/"):] + `" descr="` + attr(alt) + `"/><pic:cNvPicPr/></pic:nvPicPr>` +
		`<pic:blipFill><a:blip r:embed="` + id + `"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill>` +
		`<pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext ` + size + `/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr></pic:pic>` +
		`</a:graphicData></a:graphic></wp:inline></w:drawing></w:r>`
}

// references writes the reference list on a page of its own: each cited
// source in the order first cited, with its detail and a link that opens
// it.
func (w *writer) references(r spec.Report, order []int) {
	w.b.WriteString(`<w:p><w:r><w:br w:type="page"/></w:r></w:p>`)
	w.para("Heading1", "", []run{{text: "References"}})
	by := map[int]spec.Source{}
	for _, s := range r.Sources {
		by[s.Number] = s
	}
	for i, k := range order {
		s := by[k]
		runs := []run{{text: fmt.Sprintf("[%d]\t", i+1)}, {text: strings.TrimSuffix(s.Title, ".") + "."}}
		if s.Detail != "" {
			runs = append(runs, run{text: " " + strings.TrimSuffix(s.Detail, ".") + "."})
		}
		if linkable(s.Link) {
			runs = append(runs, run{text: " "}, run{text: s.Link, link: s.Link})
		}
		w.para("Reference", "", runs)
	}
}

// cited is text as runs, its citations in the report's numbers.
func (w *writer) cited(text string) []run {
	return []run{{text: spec.Renumber(text, w.number)}}
}

// para writes a paragraph of style with its runs; extra goes in its
// properties.
func (w *writer) para(style, extra string, runs []run) {
	w.b.WriteString(`<w:p><w:pPr><w:pStyle w:val="` + style + `"/>` + extra + `</w:pPr>`)
	for _, r := range runs {
		if r.text == "" {
			continue
		}
		var p strings.Builder
		if r.link != "" {
			p.WriteString(`<w:rStyle w:val="Hyperlink"/>`)
		}
		if r.bold {
			p.WriteString(`<w:b/>`)
		}
		if r.italic {
			p.WriteString(`<w:i/>`)
		}
		props := ""
		if p.Len() > 0 {
			props = `<w:rPr>` + p.String() + `</w:rPr>`
		}
		var text strings.Builder
		for i, part := range strings.Split(r.text, "\t") {
			if i > 0 {
				text.WriteString(`<w:tab/>`)
			}
			if part != "" {
				text.WriteString(`<w:t xml:space="preserve">` + esc(part) + `</w:t>`)
			}
		}
		out := `<w:r>` + props + text.String() + `</w:r>`
		if r.link != "" {
			id := "rIdLink" + strconv.Itoa(len(w.rels)+1)
			w.rels = append(w.rels, `<Relationship Id="`+id+`" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="`+
				attr(r.link)+`" TargetMode="External"/>`)
			out = `<w:hyperlink r:id="` + id + `">` + out + `</w:hyperlink>`
		}
		w.b.WriteString(out)
	}
	w.b.WriteString(`</w:p>`)
}

// pack is the document's package.
func (w *writer) pack(r spec.Report) ([]byte, error) {
	const ns = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
		`xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" ` +
		`xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"`
	defaults := ""
	for _, ext := range []string{"png", "jpeg"} {
		if w.mimes[ext] {
			defaults += `<Default Extension="` + ext + `" ContentType="image/` + ext + `"/>`
		}
	}
	const ct = "application/vnd.openxmlformats-officedocument.wordprocessingml."
	parts := [][2]string{
		{"[Content_Types].xml", xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` + defaults +
			`<Override PartName="/word/document.xml" ContentType="` + ct + `document.main+xml"/>` +
			`<Override PartName="/word/styles.xml" ContentType="` + ct + `styles+xml"/>` +
			`<Override PartName="/word/numbering.xml" ContentType="` + ct + `numbering+xml"/>` +
			`<Override PartName="/word/settings.xml" ContentType="` + ct + `settings+xml"/>` +
			`<Override PartName="/word/footer1.xml" ContentType="` + ct + `footer+xml"/>` +
			`<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/></Types>`},
		{"_rels/.rels", xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
			`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/></Relationships>`},
		{"docProps/core.xml", w.core(r.Title)},
		{"word/document.xml", xmlHead + `<w:document ` + ns + `><w:body>` + w.b.String() + `</w:body></w:document>`},
		{"word/_rels/document.xml.rels", xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rIdStyles" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
			`<Relationship Id="rIdNumbering" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/numbering" Target="numbering.xml"/>` +
			`<Relationship Id="rIdSettings" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/settings" Target="settings.xml"/>` +
			`<Relationship Id="rIdFooter" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/footer" Target="footer1.xml"/>` +
			strings.Join(w.rels, "") + `</Relationships>`},
		{"word/styles.xml", styles(w.accent)},
		{"word/numbering.xml", w.numbering()},
		{"word/settings.xml", xmlHead + `<w:settings xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:defaultTabStop w:val="567"/>` +
			`<w:characterSpacingControl w:val="doNotCompress"/><w:compat><w:compatSetting w:name="compatibilityMode" w:uri="http://schemas.microsoft.com/office/word" w:val="15"/></w:compat></w:settings>`},
		{"word/footer1.xml", footer(r.Title)},
	}
	parts = append(parts, w.parts...)
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, p := range parts {
		f, err := z.Create(p[0])
		if err != nil {
			return nil, err
		}
		if _, err := f.Write([]byte(p[1])); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// core is the document's properties: its title and author.
func (w *writer) core(title string) string {
	at := ""
	if !w.look.Date.IsZero() {
		d := w.look.Date.UTC().Format("2006-01-02T15:04:05Z")
		at = `<dcterms:created xsi:type="dcterms:W3CDTF">` + d + `</dcterms:created><dcterms:modified xsi:type="dcterms:W3CDTF">` + d + `</dcterms:modified>`
	}
	return xmlHead + `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/" ` +
		`xmlns:dcterms="http://purl.org/dc/terms/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><dc:title>` + esc(title) + `</dc:title><dc:creator>` +
		esc(w.look.Author) + `</dc:creator>` + at + `</cp:coreProperties>`
}

// footer is every page's footer but the title page's: the report's title
// and the page number.
func footer(title string) string {
	return xmlHead + `<w:ftr xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:p><w:pPr><w:pStyle w:val="Footer"/>` +
		`<w:tabs><w:tab w:val="right" w:pos="` + strconv.Itoa(twips(textW)) + `"/></w:tabs></w:pPr><w:r><w:t xml:space="preserve">` + esc(title) + `</w:t></w:r><w:r><w:tab/></w:r>` +
		`<w:r><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:instrText xml:space="preserve"> PAGE </w:instrText></w:r><w:r><w:fldChar w:fldCharType="separate"/></w:r>` +
		`<w:r><w:t>2</w:t></w:r><w:r><w:fldChar w:fldCharType="end"/></w:r></w:p></w:ftr>`
}

// numbering is word/numbering.xml: bullets and numbers, one instance per
// list so each numbered list starts at 1.
func (w *writer) numbering() string {
	var b strings.Builder
	b.WriteString(xmlHead + `<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">`)
	b.WriteString(`<w:abstractNum w:abstractNumId="0"><w:multiLevelType w:val="singleLevel"/><w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="bullet"/>` +
		`<w:lvlText w:val="•"/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="567" w:hanging="283"/></w:pPr></w:lvl></w:abstractNum>`)
	b.WriteString(`<w:abstractNum w:abstractNumId="1"><w:multiLevelType w:val="singleLevel"/><w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/>` +
		`<w:lvlText w:val="%1."/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="567" w:hanging="340"/></w:pPr></w:lvl></w:abstractNum>`)
	for i, numbered := range w.lists {
		abs := 0
		if numbered {
			abs = 1
		}
		fmt.Fprintf(&b, `<w:num w:numId="%d"><w:abstractNumId w:val="%d"/><w:lvlOverride w:ilvl="0"><w:startOverride w:val="1"/></w:lvlOverride></w:num>`, i+1, abs)
	}
	b.WriteString(`</w:numbering>`)
	return b.String()
}

// styles are the report's styles: Calibri 11 pt body at 1.15 lines,
// headings in the accent kept with what follows, the title page's, the
// caption, the quote, list, table and reference styles. A paragraph's
// properties stand in the schema's order (borders, tabs, spacing, indents,
// alignment), which a strict reader asks for.
func styles(accent string) string {
	heading := func(id, name string, level, halfPoints, before int) string {
		return `<w:style w:type="paragraph" w:styleId="` + id + `"><w:name w:val="` + name + `"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/>` +
			`<w:pPr><w:keepNext/><w:keepLines/><w:spacing w:before="` + strconv.Itoa(before) + `" w:after="120"/><w:outlineLvl w:val="` + strconv.Itoa(level) + `"/></w:pPr>` +
			`<w:rPr><w:b/><w:color w:val="` + accent + `"/><w:sz w:val="` + strconv.Itoa(halfPoints) + `"/><w:szCs w:val="` + strconv.Itoa(halfPoints) + `"/></w:rPr></w:style>`
	}
	para := func(id, name, ppr, rpr string) string {
		return `<w:style w:type="paragraph" w:styleId="` + id + `"><w:name w:val="` + name + `"/><w:basedOn w:val="Normal"/><w:qFormat/><w:pPr>` + ppr + `</w:pPr><w:rPr>` + rpr + `</w:rPr></w:style>`
	}
	return xmlHead + `<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
		`<w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Calibri" w:hAnsi="Calibri" w:eastAsia="Calibri" w:cs="Calibri"/><w:color w:val="1E293B"/><w:sz w:val="22"/><w:szCs w:val="22"/><w:lang w:val="en-GB"/></w:rPr></w:rPrDefault>` +
		`<w:pPrDefault><w:pPr><w:spacing w:after="160" w:line="276" w:lineRule="auto"/></w:pPr></w:pPrDefault></w:docDefaults>` +
		`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:qFormat/><w:pPr><w:widowControl/></w:pPr></w:style>` +
		para("Title", "Title", `<w:pBdr><w:bottom w:val="single" w:sz="18" w:space="12" w:color="`+accent+`"/></w:pBdr><w:spacing w:after="240" w:line="240" w:lineRule="auto"/>`,
			`<w:b/><w:color w:val="`+accent+`"/><w:sz w:val="56"/><w:szCs w:val="56"/>`) +
		para("Subtitle", "Subtitle", `<w:spacing w:before="120" w:after="480"/>`, `<w:color w:val="475569"/><w:sz w:val="30"/><w:szCs w:val="30"/>`) +
		para("Byline", "Byline", `<w:spacing w:after="0"/>`, `<w:color w:val="475569"/>`) +
		heading("Heading1", "heading 1", 0, 32, 360) + heading("Heading2", "heading 2", 1, 26, 240) +
		para("Caption", "caption", `<w:spacing w:before="80" w:after="240"/>`, `<w:color w:val="475569"/><w:sz w:val="19"/><w:szCs w:val="19"/>`) +
		para("Figure", "Figure", `<w:spacing w:before="120" w:after="0"/><w:jc w:val="center"/>`, ``) +
		para("Quote", "Quote", `<w:pBdr><w:left w:val="single" w:sz="18" w:space="10" w:color="`+accent+`"/></w:pBdr><w:spacing w:after="80"/><w:ind w:left="400" w:right="400"/>`,
			`<w:i/><w:color w:val="334155"/>`) +
		para("QuoteBy", "Quote attribution", `<w:ind w:left="400"/>`, `<w:color w:val="475569"/><w:sz w:val="20"/><w:szCs w:val="20"/>`) +
		para("ListParagraph", "List Paragraph", `<w:spacing w:after="80"/><w:contextualSpacing/>`, ``) +
		para("TableText", "Table text", `<w:spacing w:before="40" w:after="40" w:line="240" w:lineRule="auto"/>`, `<w:sz w:val="20"/><w:szCs w:val="20"/>`) +
		para("Reference", "Reference", `<w:tabs><w:tab w:val="left" w:pos="567"/></w:tabs><w:spacing w:after="100"/><w:ind w:left="567" w:hanging="567"/>`, `<w:sz w:val="20"/><w:szCs w:val="20"/>`) +
		para("Footer", "footer", `<w:spacing w:after="0"/>`, `<w:color w:val="64748B"/><w:sz w:val="18"/><w:szCs w:val="18"/>`) +
		`<w:style w:type="character" w:styleId="Hyperlink"><w:name w:val="Hyperlink"/><w:rPr><w:color w:val="` + accent + `"/><w:u w:val="single"/></w:rPr></w:style>` +
		`<w:style w:type="table" w:styleId="ReportTable"><w:name w:val="Report table"/><w:tblPr><w:tblBorders>` +
		`<w:top w:val="single" w:sz="4" w:space="0" w:color="CBD5E1"/><w:left w:val="single" w:sz="4" w:space="0" w:color="CBD5E1"/>` +
		`<w:bottom w:val="single" w:sz="4" w:space="0" w:color="CBD5E1"/><w:right w:val="single" w:sz="4" w:space="0" w:color="CBD5E1"/>` +
		`<w:insideH w:val="single" w:sz="4" w:space="0" w:color="CBD5E1"/><w:insideV w:val="single" w:sz="4" w:space="0" w:color="CBD5E1"/>` +
		`</w:tblBorders><w:tblCellMar><w:left w:w="100" w:type="dxa"/><w:right w:w="100" w:type="dxa"/></w:tblCellMar></w:tblPr></w:style>` +
		`</w:styles>`
}

// tint is a very light shade of colour, a table header's ground: dark
// text on it always reads.
func tint(colour string) string {
	c, err := strconv.ParseUint(colour, 16, 32)
	if err != nil || len(colour) != 6 {
		return "F1F5F9"
	}
	mix := func(shift uint) uint64 { v := (c >> shift) & 0xFF; return v + (255-v)*88/100 }
	return fmt.Sprintf("%02X%02X%02X", mix(16), mix(8), mix(0))
}

func twips(points float64) int { return int(math.Round(points * 20)) }

const xmlHead = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

// esc is text as XML character data (officegen's: characters XML
// forbids dropped).
func esc(s string) string { return officegen.XMLText(s) }

func attr(s string) string { return strings.ReplaceAll(esc(s), `"`, "&quot;") }

// linkable: a link the document may hold (the web, mail).
func linkable(u string) bool {
	l := strings.ToLower(u)
	return strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "mailto:")
}
