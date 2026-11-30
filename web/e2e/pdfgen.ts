// A small PDF writer for the reader's tests: pages of plain text in
// Helvetica, each with its own size and turn (/Rotate), made in the test
// itself so a 1,000-page book needs no fixture in git. Text is drawn with
// Tj, one line at a time, so pdf.js's text layer has a span per line.

// PageSpec is one page: its size in points, its /Rotate, and its lines;
// with right, a second column of lines beside them (a two-column page).
export type PageSpec = { w: number; h: number; rotate?: 0 | 90 | 180 | 270; lines: string[]; right?: string[] }

const esc = (s: string) => s.replace(/[\\()]/g, (c) => '\\' + c)

// Bookmark is an outline entry: its title and the page (1-based) it opens.
export type Bookmark = { title: string; page: number }

// makePdf writes the pages as a PDF file, with an outline when given.
export function makePdf(pages: PageSpec[], outline: Bookmark[] = []): Buffer {
  const objs: string[] = []
  // 1: catalog, 2: pages, 3: the font; then per page its page and content;
  // then the outline and its entries.
  const kids = pages.map((_, i) => `${4 + i * 2} 0 R`).join(' ')
  const out0 = 4 + pages.length * 2
  objs.push(`<< /Type /Catalog /Pages 2 0 R${outline.length ? ` /Outlines ${out0} 0 R /PageMode /UseOutlines` : ''} >>`)
  objs.push(`<< /Type /Pages /Kids [${kids}] /Count ${pages.length} >>`)
  objs.push('<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>')
  pages.forEach((p, i) => {
    const lead = 14
    let y = p.h - 60
    const column = (lines: string[], x: number) => {
      y = p.h - 60
      return lines.map((l) => {
        const out = `BT /F1 11 Tf ${x} ${y} Td (${esc(l)}) Tj ET`
        y -= lead
        return out
      })
    }
    const body = [...column(p.lines, 50), ...column(p.right ?? [], p.w / 2 + 15)].join('\n')
    objs.push(`<< /Type /Page /Parent 2 0 R /MediaBox [0 0 ${p.w} ${p.h}] /Rotate ${p.rotate ?? 0} /Resources << /Font << /F1 3 0 R >> >> /Contents ${5 + i * 2} 0 R >>`)
    objs.push(`<< /Length ${Buffer.byteLength(body, 'latin1')} >>\nstream\n${body}\nendstream`)
  })
  if (outline.length) {
    const first = out0 + 1
    objs.push(`<< /Type /Outlines /First ${first} 0 R /Last ${first + outline.length - 1} 0 R /Count ${outline.length} >>`)
    outline.forEach((b, i) => {
      const me = first + i
      const links = `${i > 0 ? ` /Prev ${me - 1} 0 R` : ''}${i < outline.length - 1 ? ` /Next ${me + 1} 0 R` : ''}`
      objs.push(`<< /Title (${esc(b.title)}) /Parent ${out0} 0 R${links} /Dest [${4 + (b.page - 1) * 2} 0 R /XYZ 0 ${pages[b.page - 1].h} 0] >>`)
    })
  }
  let out = '%PDF-1.7\n'
  const offsets: number[] = []
  objs.forEach((o, i) => {
    offsets.push(Buffer.byteLength(out, 'latin1'))
    out += `${i + 1} 0 obj\n${o}\nendobj\n`
  })
  const xref = Buffer.byteLength(out, 'latin1')
  out += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n`
  for (const off of offsets) out += `${String(off).padStart(10, '0')} 00000 n \n`
  out += `trailer\n<< /Size ${objs.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`
  return Buffer.from(out, 'latin1')
}

// bookPages are n A4 pages of numbered lines ("Page 12, line 3 ...").
export function bookPages(n: number, lines = 40): PageSpec[] {
  return Array.from({ length: n }, (_, i) => ({
    w: 595, h: 842,
    lines: Array.from({ length: lines }, (_, j) => `Page ${i + 1}, line ${j + 1}: the quick brown fox jumps over the lazy dog.`),
  }))
}
