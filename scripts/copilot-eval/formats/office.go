package formats

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The office formats are zip packages of XML. Each part is written with a
// fixed time, so the same document always gives the same bytes.

var zipTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

type part struct {
	name, body string
	// store: kept uncompressed (OpenDocument's mimetype must be).
	store bool
}

func pack(parts []part) []byte {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, p := range parts {
		m := zip.Deflate
		if p.store {
			m = zip.Store
		}
		w, err := z.CreateHeader(&zip.FileHeader{Name: p.name, Method: m, Modified: zipTime})
		if err != nil {
			panic(err) // writing to memory cannot fail
		}
		_, _ = w.Write([]byte(p.body))
	}
	if err := z.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// Meta is a document's properties (Word's and OpenDocument's "author",
// "title", "modified"), which an index may read as who and when.
type Meta struct {
	Title, Author string
	Date          time.Time
}

const xmlHead = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

// DOCX is a Word document: a heading style for headings, tables as
// tables, and the properties in docProps/core.xml.
func DOCX(m Meta, blocks []Block) []byte {
	var body strings.Builder
	run := func(t string) string {
		return `<w:r><w:t xml:space="preserve">` + xmlEscape(t) + `</w:t></w:r>`
	}
	for _, b := range blocks {
		switch b.Kind {
		case "heading":
			body.WriteString(`<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr>` + run(b.Text) + `</w:p>`)
		case "table":
			body.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="0" w:type="auto"/></w:tblPr>`)
			for _, r := range b.Rows {
				body.WriteString(`<w:tr>`)
				for _, c := range r {
					body.WriteString(`<w:tc><w:p>` + run(c) + `</w:p></w:tc>`)
				}
				body.WriteString(`</w:tr>`)
			}
			body.WriteString(`</w:tbl><w:p/>`)
		default:
			body.WriteString(`<w:p>` + run(b.Text) + `</w:p>`)
		}
	}
	return pack([]part{
		{name: "[Content_Types].xml", body: xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
			`<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>` +
			`<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>` +
			`</Types>`},
		{name: "_rels/.rels", body: xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
			`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>` +
			`</Relationships>`},
		{name: "word/_rels/document.xml.rels", body: xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
			`</Relationships>`},
		{name: "word/styles.xml", body: xmlHead + `<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
			`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style>` +
			`<w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:basedOn w:val="Normal"/><w:pPr><w:outlineLvl w:val="0"/></w:pPr><w:rPr><w:b/><w:sz w:val="32"/></w:rPr></w:style>` +
			`<w:style w:type="table" w:styleId="TableGrid"><w:name w:val="Table Grid"/><w:tblPr><w:tblBorders>` +
			`<w:top w:val="single" w:sz="4"/><w:left w:val="single" w:sz="4"/><w:bottom w:val="single" w:sz="4"/><w:right w:val="single" w:sz="4"/>` +
			`<w:insideH w:val="single" w:sz="4"/><w:insideV w:val="single" w:sz="4"/></w:tblBorders></w:tblPr></w:style>` +
			`</w:styles>`},
		{name: "word/document.xml", body: xmlHead + `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
			body.String() + `<w:sectPr><w:pgSz w:w="11906" w:h="16838"/></w:sectPr></w:body></w:document>`},
		{name: "docProps/core.xml", body: xmlHead + `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" ` +
			`xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">` +
			`<dc:title>` + xmlEscape(m.Title) + `</dc:title><dc:creator>` + xmlEscape(m.Author) + `</dc:creator>` +
			`<dcterms:modified xsi:type="dcterms:W3CDTF">` + m.Date.UTC().Format(time.RFC3339) + `</dcterms:modified>` +
			`</cp:coreProperties>`},
	})
}

// odfPackage is an OpenDocument package of the given type with its
// content.xml and meta.xml.
func odfPackage(mime string, m Meta, content string) []byte {
	return pack([]part{
		{name: "mimetype", body: mime, store: true},
		{name: "META-INF/manifest.xml", body: xmlHead + `<manifest:manifest xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0" manifest:version="1.3">` +
			`<manifest:file-entry manifest:full-path="/" manifest:media-type="` + mime + `"/>` +
			`<manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml"/>` +
			`<manifest:file-entry manifest:full-path="meta.xml" manifest:media-type="text/xml"/>` +
			`</manifest:manifest>`},
		{name: "meta.xml", body: xmlHead + `<office:document-meta xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" ` +
			`xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:meta="urn:oasis:names:tc:opendocument:xmlns:meta:1.0" office:version="1.3"><office:meta>` +
			`<dc:title>` + xmlEscape(m.Title) + `</dc:title><dc:creator>` + xmlEscape(m.Author) + `</dc:creator>` +
			`<dc:date>` + m.Date.UTC().Format("2006-01-02T15:04:05") + `</dc:date></office:meta></office:document-meta>`},
		{name: "content.xml", body: xmlHead + content},
	})
}

const odfNS = `xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" ` +
	`xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" office:version="1.3"`

// ODT is an OpenDocument text.
func ODT(m Meta, blocks []Block) []byte {
	var body strings.Builder
	for _, b := range blocks {
		switch b.Kind {
		case "heading":
			body.WriteString(`<text:h text:outline-level="1">` + xmlEscape(b.Text) + `</text:h>`)
		case "table":
			body.WriteString(odfTable("Table", b.Rows))
		default:
			body.WriteString(`<text:p>` + xmlEscape(b.Text) + `</text:p>`)
		}
	}
	return odfPackage("application/vnd.oasis.opendocument.text", m,
		`<office:document-content `+odfNS+`><office:body><office:text>`+body.String()+`</office:text></office:body></office:document-content>`)
}

func odfTable(name string, rows [][]string) string {
	var b strings.Builder
	b.WriteString(`<table:table table:name="` + xmlEscape(name) + `">`)
	for _, r := range rows {
		b.WriteString(`<table:table-row>`)
		for _, c := range r {
			if n, err := strconv.ParseFloat(c, 64); err == nil {
				b.WriteString(fmt.Sprintf(`<table:table-cell office:value-type="float" office:value="%s"><text:p>%s</text:p></table:table-cell>`, strconv.FormatFloat(n, 'f', -1, 64), xmlEscape(c)))
				continue
			}
			b.WriteString(`<table:table-cell office:value-type="string"><text:p>` + xmlEscape(c) + `</text:p></table:table-cell>`)
		}
		b.WriteString(`</table:table-row>`)
	}
	b.WriteString(`</table:table>`)
	return b.String()
}

// Sheet is one sheet of a spreadsheet.
type Sheet struct {
	Name string
	Rows [][]string
}

// ODS is an OpenDocument spreadsheet.
func ODS(m Meta, sheets []Sheet) []byte {
	var body strings.Builder
	for _, s := range sheets {
		body.WriteString(odfTable(s.Name, s.Rows))
	}
	return odfPackage("application/vnd.oasis.opendocument.spreadsheet", m,
		`<office:document-content `+odfNS+`><office:body><office:spreadsheet>`+body.String()+`</office:spreadsheet></office:body></office:document-content>`)
}

// XLSX is an Excel workbook: numbers as numbers, text as inline strings
// (valid, and what many exporters write).
func XLSX(m Meta, sheets []Sheet) []byte {
	parts := []part{}
	var types, wbSheets, rels strings.Builder
	for i, s := range sheets {
		n := strconv.Itoa(i + 1)
		types.WriteString(`<Override PartName="/xl/worksheets/sheet` + n + `.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`)
		wbSheets.WriteString(`<sheet name="` + xmlEscape(s.Name) + `" sheetId="` + n + `" r:id="rId` + n + `"/>`)
		rels.WriteString(`<Relationship Id="rId` + n + `" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet` + n + `.xml"/>`)
		var data strings.Builder
		for r, row := range s.Rows {
			data.WriteString(`<row r="` + strconv.Itoa(r+1) + `">`)
			for c, v := range row {
				ref := colName(c) + strconv.Itoa(r+1)
				if _, err := strconv.ParseFloat(v, 64); err == nil {
					data.WriteString(`<c r="` + ref + `"><v>` + v + `</v></c>`)
					continue
				}
				data.WriteString(`<c r="` + ref + `" t="inlineStr"><is><t xml:space="preserve">` + xmlEscape(v) + `</t></is></c>`)
			}
			data.WriteString(`</row>`)
		}
		parts = append(parts, part{name: "xl/worksheets/sheet" + n + ".xml", body: xmlHead +
			`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` + data.String() + `</sheetData></worksheet>`})
	}
	head := []part{
		{name: "[Content_Types].xml", body: xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
			types.String() +
			`<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>` +
			`</Types>`},
		{name: "_rels/.rels", body: xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
			`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>` +
			`</Relationships>`},
		{name: "xl/workbook.xml", body: xmlHead + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` +
			`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>` + wbSheets.String() + `</sheets></workbook>`},
		{name: "xl/_rels/workbook.xml.rels", body: xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			rels.String() + `</Relationships>`},
		{name: "docProps/core.xml", body: xmlHead + `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" ` +
			`xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">` +
			`<dc:title>` + xmlEscape(m.Title) + `</dc:title><dc:creator>` + xmlEscape(m.Author) + `</dc:creator>` +
			`<dcterms:modified xsi:type="dcterms:W3CDTF">` + m.Date.UTC().Format(time.RFC3339) + `</dcterms:modified>` +
			`</cp:coreProperties>`},
	}
	return pack(append(head, parts...))
}

// colName is a spreadsheet column's letters (0: A, 26: AA).
func colName(i int) string {
	s := ""
	for i++; i > 0; i = (i - 1) / 26 {
		s = string(rune('A'+(i-1)%26)) + s
	}
	return s
}

// SheetText is a spreadsheet's text as PlainText gives a table: each
// sheet's name, then its rows with tabs.
func SheetText(title string, sheets []Sheet) string {
	var b strings.Builder
	if title != "" {
		b.WriteString(title + "\n\n")
	}
	for _, s := range sheets {
		b.WriteString(s.Name + "\n")
		for _, r := range s.Rows {
			b.WriteString(strings.Join(r, "\t") + "\n")
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String()) + "\n"
}
