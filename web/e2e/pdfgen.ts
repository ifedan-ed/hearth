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

// TickField is a check box of tickForm: its name, its rectangle in PDF
// points (from the bottom left), and how the file holds it: 'merged', one
// object that is both the field and its widget, or 'kid', a field whose
// only widget is a kid without a name (the two shapes word processors'
// PDF export mixes in one form).
export type TickField = { name: string; rect: Rect4; shape: 'merged' | 'kid' }
type Rect4 = [number, number, number, number]

// TickPair is one check box field with a kid per answer, each kid's on
// state named by its answer (/Yes, /No): ticking one clears the other.
export type TickPair = { name: string; kids: { state: string; rect: Rect4 }[] }

// tickRows is a page of Yes/No questions laid out as a rental application
// exported from a word processor lays them: each row's labels above it, a
// box glyph (ZapfDingbats) printed in the page's text under every check
// box, the words Yes and No beside them, and a text field after each
// pair. Military Yes is a kid, No merged; Medical Resident both merged.
export const tickRows: { fields: TickField[]; pair: TickPair; texts: { name: string; rect: Rect4 }[]; lines: { x: number; y: number; size: number; text: string; dingbat?: boolean }[] } = {
  fields: [
    { name: '04', rect: [58.2, 456.27, 70.53, 468.6], shape: 'kid' },
    { name: '05', rect: [98.78, 456.27, 111.11, 468.6], shape: 'merged' },
    { name: '06', rect: [365.91, 456.42, 378.24, 468.75], shape: 'merged' },
    { name: '07', rect: [411.8, 456.56, 424.13, 468.89], shape: 'merged' },
    { name: '08', rect: [46.85, 415.91, 59.18, 428.24], shape: 'kid' },
    { name: '09', rect: [87.65, 415.69, 99.98, 428.02], shape: 'merged' },
    { name: '10', rect: [205.33, 416.0, 217.66, 428.3], shape: 'kid' },
    { name: '11', rect: [253.26, 416.0, 265.58, 428.3], shape: 'kid' },
  ],
  // Medical Fellow: one field whose two kids are Yes and No, as a form
  // made in Acrobat holds a Yes/No pair.
  pair: { name: 'Fellow', kids: [{ state: 'Yes', rect: [366.06, 415.9, 378.38, 428.2] }, { state: 'No', rect: [411.73, 415.9, 424.06, 428.2] }] },
  texts: [
    { name: 'Lease expires', rect: [149.64, 450.48, 359.16, 474.72] },
    { name: 'End of programme', rect: [451.2, 450.48, 579.72, 474.72] },
  ],
  lines: [
    { x: 42, y: 480, size: 10, text: 'Are you in the Military?' },
    { x: 180, y: 480, size: 10, text: 'Expiration Date of Current Lease?' },
    { x: 366, y: 480, size: 10, text: 'Medical Resident?' },
    { x: 458, y: 480, size: 10, text: 'End of MR Program (year)' },
    { x: 58.2, y: 458, size: 14, text: 'q', dingbat: true }, { x: 73, y: 458, size: 10, text: 'Yes' },
    { x: 98.8, y: 458, size: 14, text: 'q', dingbat: true }, { x: 114, y: 458, size: 10, text: 'No' },
    { x: 366, y: 458, size: 14, text: 'q', dingbat: true }, { x: 382, y: 458, size: 10, text: 'Yes' },
    { x: 411.8, y: 458, size: 14, text: 'q', dingbat: true }, { x: 427, y: 458, size: 10, text: 'No' },
    { x: 40, y: 439, size: 10, text: 'Are you a Smoker?' },
    { x: 132, y: 439, size: 10, text: 'Enrolled in a rental program?' },
    { x: 46.9, y: 418, size: 14, text: 'q', dingbat: true }, { x: 62, y: 418, size: 10, text: 'Yes' },
    { x: 87.7, y: 418, size: 14, text: 'q', dingbat: true }, { x: 103, y: 418, size: 10, text: 'No' },
    { x: 205.3, y: 418, size: 14, text: 'q', dingbat: true }, { x: 220, y: 418, size: 10, text: 'Yes' },
    { x: 253.3, y: 418, size: 14, text: 'q', dingbat: true }, { x: 269, y: 418, size: 10, text: 'No' },
    { x: 370, y: 439, size: 10, text: 'Medical Fellow?' },
    { x: 382, y: 418, size: 10, text: 'Yes' }, { x: 427, y: 418, size: 10, text: 'No' },
  ],
}

// makeTickForm writes tickRows as a one-page Letter PDF with an
// AcroForm: each check box has /N and /D appearances /Yes and /Off (/AS
// /Off), a ZapfDingbats check as its caption, and no /DA of its own, as
// the exported form has.
export function makeTickForm(): Buffer {
  const objs: string[] = []
  const add = (s: string) => { objs.push(s); return objs.length }
  const ref = (n: number) => `${n} 0 R`
  const stream = (dict: string, body: string) => `<< ${dict} /Length ${Buffer.byteLength(body, 'latin1')} >>\nstream\n${body}\nendstream`
  // 1 catalog, 2 pages, 3 page, 4 AcroForm, 5 Helvetica, 6 ZapfDingbats:
  // numbers fixed first, filled in below.
  for (let i = 0; i < 6; i++) add('null')
  const box = 'q 1 g 0 0 12.33 12.33 re f 0.5 0.5 11.33 11.33 re s Q'
  const down = 'q 0.75 g 0 0 12.33 12.33 re f 0.5 0.5 11.33 11.33 re s Q'
  const tick = 'q 1 1 10.33 10.33 re W n BT /ZaDb 8.58 Tf 2.53 3.26 Td (4) Tj ET Q'
  const form = (body: string, font: boolean) => add(stream(`/Type /XObject /Subtype /Form /BBox [0 0 12.33 12.33]${font ? ' /Resources << /Font << /ZaDb 6 0 R >> >>' : ''}`, body))
  const on = { n: ref(form(`${box}\n${tick}`, true)), off: ref(form(box, false)), dn: ref(form(`${down}\n${tick}`, true)), doff: ref(form(down, false)) }
  const ap = (state: string) => `/AP << /N << /${state} ${on.n} /Off ${on.off} >> /D << /${state} ${on.dn} /Off ${on.doff} >> >>`
  const widget = (rect: Rect4, state = 'Yes') => `/Type /Annot /Subtype /Widget /F 4 /P 3 0 R /Rect [${rect.join(' ')}] /MK << /BC [0] /BG [1] /CA (4) >> ${ap(state)} /AS /Off`
  const fields: number[] = []
  const annots: number[] = []
  for (const f of tickRows.fields) {
    if (f.shape === 'merged') {
      const n = add(`<< ${widget(f.rect)} /FT /Btn /T (${f.name}) >>`)
      fields.push(n); annots.push(n)
    } else {
      const parent = objs.length + 2
      const kid = add(`<< ${widget(f.rect)} /Parent ${ref(parent)} >>`)
      add(`<< /FT /Btn /T (${f.name}) /Kids [${ref(kid)}] >>`)
      fields.push(parent); annots.push(kid)
    }
  }
  {
    const parent = objs.length + tickRows.pair.kids.length + 1
    const kids = tickRows.pair.kids.map((k) => add(`<< ${widget(k.rect, k.state)} /Parent ${ref(parent)} >>`))
    add(`<< /FT /Btn /T (${tickRows.pair.name}) /Kids [${kids.map(ref).join(' ')}] >>`)
    fields.push(parent); annots.push(...kids)
  }
  for (const t of tickRows.texts) {
    const w = t.rect[2] - t.rect[0], h = t.rect[3] - t.rect[1]
    const n = add(`<< /Type /Annot /Subtype /Widget /F 4 /P 3 0 R /FT /Tx /T (${t.name}) /TU (${t.name}) /Q 1 /DA (/Helv 0 Tf 0 g) /Rect [${t.rect.join(' ')}] /AP << /N ${ref(add(stream(`/Type /XObject /Subtype /Form /BBox [0 0 ${w} ${h}]`, '/Tx BMC EMC')))} >> >>`)
    fields.push(n); annots.push(n)
  }
  const body = tickRows.lines.map((l) => `BT /${l.dingbat ? 'F2' : 'F1'} ${l.size} Tf ${l.x} ${l.y} Td (${esc(l.text)}) Tj ET`).join('\n')
  const contents = add(stream('', body))
  objs[0] = '<< /Type /Catalog /Pages 2 0 R /AcroForm 4 0 R >>'
  objs[1] = '<< /Type /Pages /Kids [3 0 R] /Count 1 >>'
  objs[2] = `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 5 0 R /F2 6 0 R >> >> /Contents ${ref(contents)} /Annots [${annots.map(ref).join(' ')}] >>`
  objs[3] = `<< /Fields [${fields.map(ref).join(' ')}] /DA (/Helv 0 Tf 0 g) /DR << /Font << /Helv 5 0 R /ZaDb 6 0 R >> >> >>`
  objs[4] = '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>'
  objs[5] = '<< /Type /Font /Subtype /Type1 /BaseFont /ZapfDingbats >>'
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
