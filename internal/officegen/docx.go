package officegen

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
)

// A Word document: the body (word/document.xml) written block by block
// from the Markdown, on styles of its own (word/styles.xml: the title,
// four heading levels, quotes, code, lists, a table grid, links) so the
// headings are real headings (the navigation pane, a table of contents)
// and lists real numbered or bulleted lists (word/numbering.xml).

type docxWriter struct {
	src  []byte
	b    strings.Builder
	rels []string
	// lists are the numbering instances, one for each list.
	lists []docxList
}

func docx(title string, doc ast.Node, src []byte) ([]byte, error) {
	w := &docxWriter{src: src}
	if title != "" {
		w.para("Title", "", []span{{text: title}})
	}
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		if h, ok := n.(*ast.Heading); ok && n == doc.FirstChild() && h.Level == 1 && title != "" && strings.EqualFold(plain(h, src), title) {
			continue // the title says it already
		}
		w.block(n, "", 0)
	}
	body := xmlHead + `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ` +
		`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><w:body>` + w.b.String() +
		`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1418" w:right="1304" w:bottom="1418" w:left="1304" w:header="709" w:footer="709" w:gutter="0"/></w:sectPr>` +
		`</w:body></w:document>`
	rels := xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rIdStyles" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
		`<Relationship Id="rIdNumbering" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/numbering" Target="numbering.xml"/>` +
		strings.Join(w.rels, "") + `</Relationships>`
	return pack([][2]string{
		{"[Content_Types].xml", xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
			`<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>` +
			`<Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/>` +
			`<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/></Types>`},
		{"_rels/.rels", rootRels(officeDocRel, "word/document.xml")},
		{"docProps/core.xml", core(title)},
		{"word/document.xml", body},
		{"word/_rels/document.xml.rels", rels},
		{"word/styles.xml", docxStyles},
		{"word/numbering.xml", w.numbering()},
	})
}

// block writes one block. style is the paragraph style of the blocks
// inside a quote; list is the numbering instance and level of a list
// item's paragraphs (0: none).
func (w *docxWriter) block(n ast.Node, style string, depth int) {
	switch v := n.(type) {
	case *ast.Heading:
		w.para("Heading"+strconv.Itoa(min(v.Level, 4)), "", spans(v, w.src))
	case *ast.Paragraph, *ast.TextBlock:
		w.para(orStyle(style, "Normal"), "", spans(v, w.src))
	case *ast.Blockquote:
		for c := v.FirstChild(); c != nil; c = c.NextSibling() {
			w.block(c, "Quote", depth)
		}
	case *ast.FencedCodeBlock, *ast.CodeBlock:
		for _, l := range lines(v, w.src) {
			w.para("Code", "", []span{{text: l, code: true}})
		}
	case *ast.ThematicBreak:
		w.b.WriteString(`<w:p><w:pPr><w:pBdr><w:bottom w:val="single" w:sz="6" w:space="1" w:color="AAAAAA"/></w:pBdr></w:pPr></w:p>`)
	case *ast.List:
		w.list(v, depth)
	case *east.Table:
		w.table(v)
	case *ast.HTMLBlock:
		for _, l := range lines(v, w.src) {
			w.para(orStyle(style, "Normal"), "", []span{{text: l}})
		}
	default:
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			w.block(c, style, depth)
		}
	}
}

func orStyle(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// docxList is one list as word/numbering.xml has it: the level its items
// stand at and the number its first one has.
type docxList struct {
	ordered      bool
	level, start int
}

// list writes a list's items as numbered paragraphs of one numbering
// instance (so each list starts at its own first number), nested lists
// a level further in.
func (w *docxWriter) list(l *ast.List, depth int) {
	lvl := min(depth, 8)
	it := docxList{level: lvl, start: 1}
	if l.IsOrdered() {
		it.ordered, it.start = true, l.Start
	}
	w.lists = append(w.lists, it)
	num := len(w.lists)
	for item := l.FirstChild(); item != nil; item = item.NextSibling() {
		first := true
		for c := item.FirstChild(); c != nil; c = c.NextSibling() {
			switch c.(type) {
			case *ast.Paragraph, *ast.TextBlock:
				numPr := ""
				if first {
					numPr = fmt.Sprintf(`<w:numPr><w:ilvl w:val="%d"/><w:numId w:val="%d"/></w:numPr>`, lvl, num)
				} else {
					numPr = fmt.Sprintf(`<w:ind w:left="%d"/>`, 720*(lvl+1))
				}
				w.para("ListParagraph", numPr, spans(c, w.src))
				first = false
			case *ast.List:
				w.list(c.(*ast.List), depth+1)
			default:
				w.block(c, "", depth+1)
			}
		}
	}
}

// para writes a paragraph of a style with its runs; extra goes in its
// properties (numbering, an indent).
func (w *docxWriter) para(style, extra string, ss []span) {
	w.b.WriteString(`<w:p><w:pPr><w:pStyle w:val="` + style + `"/>` + extra + `</w:pPr>`)
	w.runs(ss)
	w.b.WriteString(`</w:p>`)
}

// runs writes spans as runs; a linked span goes inside a hyperlink with
// its own relationship.
func (w *docxWriter) runs(ss []span) {
	for _, s := range ss {
		if s.br {
			w.b.WriteString(`<w:r><w:br/></w:r>`)
			continue
		}
		if s.text == "" {
			continue
		}
		run := `<w:r>` + runProps(s) + `<w:t xml:space="preserve">` + esc(s.text) + `</w:t></w:r>`
		if s.link != "" && linkable(s.link) {
			id := "rIdLink" + strconv.Itoa(len(w.rels)+1)
			w.rels = append(w.rels, `<Relationship Id="`+id+`" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="`+
				attr(s.link)+`" TargetMode="External"/>`)
			w.b.WriteString(`<w:hyperlink r:id="` + id + `">` + run + `</w:hyperlink>`)
			continue
		}
		w.b.WriteString(run)
	}
}

// linkable: a link the document may hold (the web, mail); others (a
// relative link, javascript:) are written as text alone.
func linkable(u string) bool {
	l := strings.ToLower(u)
	return strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "mailto:")
}

// attr is text as an attribute's value.
func attr(s string) string { return strings.ReplaceAll(esc(s), `"`, "&quot;") }

func runProps(s span) string {
	var p strings.Builder
	if s.link != "" && linkable(s.link) {
		p.WriteString(`<w:rStyle w:val="Hyperlink"/>`)
	}
	if s.code {
		p.WriteString(`<w:rFonts w:ascii="Consolas" w:hAnsi="Consolas" w:cs="Consolas"/>`)
	}
	if s.bold {
		p.WriteString(`<w:b/>`)
	}
	if s.italic {
		p.WriteString(`<w:i/>`)
	}
	if s.strike {
		p.WriteString(`<w:strike/>`)
	}
	if p.Len() == 0 {
		return ""
	}
	return `<w:rPr>` + p.String() + `</w:rPr>`
}

// table writes a table on the grid style, its header row bold and
// repeated on each page.
func (w *docxWriter) table(t *east.Table) {
	cols := 0
	for r := t.FirstChild(); r != nil; r = r.NextSibling() {
		cols = max(cols, r.ChildCount())
	}
	if cols == 0 {
		return
	}
	w.b.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="5000" w:type="pct"/></w:tblPr><w:tblGrid>`)
	for range cols {
		w.b.WriteString(fmt.Sprintf(`<w:gridCol w:w="%d"/>`, 9298/cols))
	}
	w.b.WriteString(`</w:tblGrid>`)
	for r := t.FirstChild(); r != nil; r = r.NextSibling() {
		_, head := r.(*east.TableHeader)
		w.b.WriteString(`<w:tr>`)
		if head {
			w.b.WriteString(`<w:trPr><w:tblHeader/></w:trPr>`)
		}
		n := 0
		for c := r.FirstChild(); c != nil; c = c.NextSibling() {
			ss := spans(c, w.src)
			if head {
				for i := range ss {
					ss[i].bold = true
				}
			}
			jc := ""
			if cell, ok := c.(*east.TableCell); ok {
				switch cell.Alignment {
				case east.AlignRight:
					jc = `<w:jc w:val="right"/>`
				case east.AlignCenter:
					jc = `<w:jc w:val="center"/>`
				}
			}
			w.b.WriteString(`<w:tc><w:p><w:pPr><w:spacing w:after="0"/>` + jc + `</w:pPr>`)
			w.runs(ss)
			w.b.WriteString(`</w:p></w:tc>`)
			n++
		}
		for ; n < cols; n++ {
			w.b.WriteString(`<w:tc><w:p/></w:tc>`)
		}
		w.b.WriteString(`</w:tr>`)
	}
	w.b.WriteString(`</w:tbl><w:p/>`)
}

// numbering is word/numbering.xml: two kinds of list (bullets, numbers)
// and one instance per list written.
func (w *docxWriter) numbering() string {
	var b strings.Builder
	b.WriteString(xmlHead + `<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">`)
	bullets := []string{"•", "◦", "▪"}
	for abs, ordered := range []bool{false, true} {
		b.WriteString(fmt.Sprintf(`<w:abstractNum w:abstractNumId="%d"><w:multiLevelType w:val="hybridMultilevel"/>`, abs))
		for lvl := range 9 {
			ind := fmt.Sprintf(`<w:pPr><w:ind w:left="%d" w:hanging="360"/></w:pPr>`, 720*(lvl+1))
			if ordered {
				format := []string{"decimal", "lowerLetter", "lowerRoman"}[lvl%3]
				b.WriteString(fmt.Sprintf(`<w:lvl w:ilvl="%d"><w:start w:val="1"/><w:numFmt w:val="%s"/><w:lvlText w:val="%%%d."/><w:lvlJc w:val="left"/>%s</w:lvl>`,
					lvl, format, lvl+1, ind))
			} else {
				b.WriteString(fmt.Sprintf(`<w:lvl w:ilvl="%d"><w:start w:val="1"/><w:numFmt w:val="bullet"/><w:lvlText w:val="%s"/><w:lvlJc w:val="left"/>%s</w:lvl>`,
					lvl, bullets[lvl%3], ind))
			}
		}
		b.WriteString(`</w:abstractNum>`)
	}
	for i, l := range w.lists {
		abs := 0
		if l.ordered {
			abs = 1
		}
		// Each instance starts its own level at its own first number.
		b.WriteString(fmt.Sprintf(`<w:num w:numId="%d"><w:abstractNumId w:val="%d"/><w:lvlOverride w:ilvl="%d"><w:startOverride w:val="%d"/></w:lvlOverride></w:num>`, i+1, abs, l.level, l.start))
	}
	b.WriteString(`</w:numbering>`)
	return b.String()
}

// docxStyles are the document's styles: Calibri 11 pt text, headings in
// the theme's dark blue, a quiet quote and code, the grid table.
var docxStyles = xmlHead + `<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
	`<w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Calibri" w:hAnsi="Calibri" w:eastAsia="Calibri" w:cs="Calibri"/><w:sz w:val="22"/><w:szCs w:val="22"/><w:lang w:val="en-GB"/></w:rPr></w:rPrDefault>` +
	`<w:pPrDefault><w:pPr><w:spacing w:after="160" w:line="276" w:lineRule="auto"/></w:pPr></w:pPrDefault></w:docDefaults>` +
	`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:qFormat/></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Title"><w:name w:val="Title"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/>` +
	`<w:pPr><w:spacing w:after="240"/></w:pPr><w:rPr><w:color w:val="1F3864"/><w:sz w:val="52"/><w:szCs w:val="52"/></w:rPr></w:style>` +
	headingStyle(1, 32, 360) + headingStyle(2, 26, 280) + headingStyle(3, 24, 240) + headingStyle(4, 22, 200) +
	`<w:style w:type="paragraph" w:styleId="Quote"><w:name w:val="Quote"/><w:basedOn w:val="Normal"/><w:qFormat/>` +
	`<w:pPr><w:pBdr><w:left w:val="single" w:sz="12" w:space="8" w:color="BBBBBB"/></w:pBdr><w:ind w:left="360"/></w:pPr><w:rPr><w:i/><w:color w:val="555555"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Code"><w:name w:val="Code"/><w:basedOn w:val="Normal"/>` +
	`<w:pPr><w:shd w:val="clear" w:color="auto" w:fill="F3F3F3"/><w:spacing w:after="0" w:line="240" w:lineRule="auto"/></w:pPr>` +
	`<w:rPr><w:rFonts w:ascii="Consolas" w:hAnsi="Consolas" w:cs="Consolas"/><w:sz w:val="19"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="ListParagraph"><w:name w:val="List Paragraph"/><w:basedOn w:val="Normal"/><w:qFormat/>` +
	`<w:pPr><w:spacing w:after="60"/><w:contextualSpacing/></w:pPr></w:style>` +
	`<w:style w:type="character" w:styleId="Hyperlink"><w:name w:val="Hyperlink"/><w:rPr><w:color w:val="1F5FBF"/><w:u w:val="single"/></w:rPr></w:style>` +
	`<w:style w:type="table" w:styleId="TableGrid"><w:name w:val="Table Grid"/><w:tblPr><w:tblBorders>` +
	`<w:top w:val="single" w:sz="4" w:space="0" w:color="BFBFBF"/><w:left w:val="single" w:sz="4" w:space="0" w:color="BFBFBF"/>` +
	`<w:bottom w:val="single" w:sz="4" w:space="0" w:color="BFBFBF"/><w:right w:val="single" w:sz="4" w:space="0" w:color="BFBFBF"/>` +
	`<w:insideH w:val="single" w:sz="4" w:space="0" w:color="BFBFBF"/><w:insideV w:val="single" w:sz="4" w:space="0" w:color="BFBFBF"/>` +
	`</w:tblBorders><w:tblCellMar><w:left w:w="100" w:type="dxa"/><w:right w:w="100" w:type="dxa"/></w:tblCellMar></w:tblPr></w:style>` +
	`</w:styles>`

func headingStyle(level, halfPoints, before int) string {
	n := strconv.Itoa(level)
	return `<w:style w:type="paragraph" w:styleId="Heading` + n + `"><w:name w:val="heading ` + n + `"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/>` +
		`<w:pPr><w:keepNext/><w:spacing w:before="` + strconv.Itoa(before) + `" w:after="120"/><w:outlineLvl w:val="` + strconv.Itoa(level-1) + `"/></w:pPr>` +
		`<w:rPr><w:b/><w:color w:val="1F3864"/><w:sz w:val="` + strconv.Itoa(halfPoints) + `"/><w:szCs w:val="` + strconv.Itoa(halfPoints) + `"/></w:rPr></w:style>`
}
