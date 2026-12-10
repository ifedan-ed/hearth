// A small PDF writer for the reader's tests: pages of plain text in
// Helvetica, each with its own size and turn (/Rotate), made in the test
// itself so a 1,000-page book needs no fixture in git. Text is drawn with
// Tj, one line at a time, so pdf.js's text layer has a span per line.

// PageSpec is one page: its size in points, its /Rotate, and its lines;
// with right, a second column of lines beside them (a two-column page).
export type PageSpec = { w: number; h: number; rotate?: 0 | 90 | 180 | 270; lines: string[]; right?: string[] }

const esc = (s: string) => s.replace(/[\\()]/g, (c) => '\\' + c)

// Bookmark is an outline entry: its title, the page (1-based) it opens
// and the entries under it. Titles are Latin-1 (PDFDocEncoding agrees
// with it there), so accents can be tested.
export type Bookmark = { title: string; page: number; children?: Bookmark[] }

// LinkSpec is a link on a page (1-based): its rectangle in PDF points
// (from the bottom left), and where it goes: a page (an explicit
// destination), a named destination (name; goto: through a GoTo action
// rather than /Dest), a web address, or a named action (NextPage...).
export type LinkSpec = { page: number; rect: [number, number, number, number]; to: { page: number } | { name: string; goto?: boolean } | { url: string } | { action: string } }

// Extra is what a PDF carries beyond its pages and outline: links on its
// pages and named destinations (name to page, 1-based, at its top).
export type Extra = { links?: LinkSpec[]; names?: Record<string, number> }

const countAll = (bs: Bookmark[]): number => bs.reduce((n, b) => n + 1 + countAll(b.children ?? []), 0)

// makePdf writes the pages as a PDF file, with an outline, links and
// named destinations when given.
export function makePdf(pages: PageSpec[], outline: Bookmark[] = [], extra: Extra = {}): Buffer {
  const objs: string[] = []
  // 1: catalog, 2: pages, 3: the font; then per page its page and content;
  // then the outline and its entries; then the links; then the names.
  const kids = pages.map((_, i) => `${4 + i * 2} 0 R`).join(' ')
  const out0 = 4 + pages.length * 2
  const links = extra.links ?? []
  const link0 = out0 + (outline.length ? 1 + countAll(outline) : 0)
  const names = Object.entries(extra.names ?? {}).sort(([a], [b]) => (a < b ? -1 : 1))
  const namesObj = link0 + links.length
  const at = (page: number) => `[${4 + (page - 1) * 2} 0 R /XYZ 0 ${pages[page - 1].h} 0]`
  objs.push(`<< /Type /Catalog /Pages 2 0 R${outline.length ? ` /Outlines ${out0} 0 R /PageMode /UseOutlines` : ''}${names.length ? ` /Names << /Dests ${namesObj} 0 R >>` : ''} >>`)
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
    const annots = links.map((l, k) => (l.page === i + 1 ? `${link0 + k} 0 R` : '')).filter(Boolean)
    objs.push(`<< /Type /Page /Parent 2 0 R /MediaBox [0 0 ${p.w} ${p.h}] /Rotate ${p.rotate ?? 0} /Resources << /Font << /F1 3 0 R >> >> /Contents ${5 + i * 2} 0 R${annots.length ? ` /Annots [${annots.join(' ')}]` : ''} >>`)
    objs.push(`<< /Length ${Buffer.byteLength(body, 'latin1')} >>\nstream\n${body}\nendstream`)
  })
  if (outline.length) {
    // The entries in reading order, each given its object number (the
    // outline's root is out0), then written with their links: parent,
    // siblings, first and last child and the count of entries under them.
    type Placed = { b: Bookmark; num: number; parent: number; prev?: number; next?: number; kids: Placed[] }
    let next = out0 + 1
    const place = (list: Bookmark[], parent: number): Placed[] => {
      const placed = list.map((b) => ({ b, num: next++, parent, kids: [] as Placed[] }) as Placed)
      placed.forEach((p, i) => {
        p.prev = placed[i - 1]?.num
        p.next = placed[i + 1]?.num
        p.kids = p.b.children?.length ? place(p.b.children, p.num) : []
      })
      return placed
    }
    const top = place(outline, out0)
    const count = (ps: Placed[]): number => ps.reduce((n, p) => n + 1 + count(p.kids), 0)
    const all: Placed[] = []
    const walk = (ps: Placed[]) => ps.forEach((p) => { all.push(p); walk(p.kids) })
    walk(top)
    // Written in object-number order (the numbers were given in a
    // breadth-first way per list, so sort).
    all.sort((a, b) => a.num - b.num)
    objs.push(`<< /Type /Outlines /First ${top[0].num} 0 R /Last ${top[top.length - 1].num} 0 R /Count ${count(top)} >>`)
    for (const p of all) {
      const links = `${p.prev ? ` /Prev ${p.prev} 0 R` : ''}${p.next ? ` /Next ${p.next} 0 R` : ''}`
      const kids = p.kids.length ? ` /First ${p.kids[0].num} 0 R /Last ${p.kids[p.kids.length - 1].num} 0 R /Count -${count(p.kids)}` : ''
      objs.push(`<< /Title (${esc(p.b.title)}) /Parent ${p.parent} 0 R${links}${kids} /Dest [${4 + (p.b.page - 1) * 2} 0 R /XYZ 0 ${pages[p.b.page - 1].h} 0] >>`)
    }
  }
  for (const l of links) {
    const t = l.to
    const go = 'page' in t ? `/Dest ${at(t.page)}` : 'name' in t ? (t.goto ? `/A << /S /GoTo /D (${esc(t.name)}) >>` : `/Dest (${esc(t.name)})`)
      : 'url' in t ? `/A << /S /URI /URI (${esc(t.url)}) >>` : `/A << /S /Named /N /${t.action} >>`
    objs.push(`<< /Type /Annot /Subtype /Link /Rect [${l.rect.join(' ')}] /Border [0 0 0] ${go} >>`)
  }
  if (names.length) objs.push(`<< /Names [${names.map(([n, p]) => `(${esc(n)}) ${at(p)}`).join(' ')}] >>`)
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
  for (const l of links) {
    const t = l.to
    const go = 'page' in t ? `/Dest ${at(t.page)}` : 'name' in t ? (t.goto ? `/A << /S /GoTo /D (${esc(t.name)}) >>` : `/Dest (${esc(t.name)})`)
      : 'url' in t ? `/A << /S /URI /URI (${esc(t.url)}) >>` : `/A << /S /Named /N /${t.action} >>`
    objs.push(`<< /Type /Annot /Subtype /Link /Rect [${l.rect.join(' ')}] /Border [0 0 0] ${go} >>`)
  }
  if (names.length) objs.push(`<< /Names [${names.map(([n, p]) => `(${esc(n)}) ${at(p)}`).join(' ')}] >>`)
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

// BigSpec is a long PDF for the speed and stress tests (pdf-measure.spec.ts):
// pages of numbered lines in Helvetica, written piece by piece so that
// 4,500 pages or 300 MB never stand in one string.
//   lines, size: the lines on a page and their type size (84 lines at 8
//     points fill an A4 page as a dense book does);
//   picture: a grey picture of w by h pixels on every page, each its own
//     (uncompressed, so w * h bytes a page);
//   chapters: an outline with a chapter every so many pages and five
//     sections under each;
//   lastWord: a word written on the last page only, to search for;
//   sizes: the pages' sizes and turns in rotation (A4 upright otherwise).
export type BigSpec = {
  pages: number
  lines?: number
  size?: number
  picture?: { w: number; h: number }
  chapters?: number
  lastWord?: string
  sizes?: { w: number; h: number; rotate?: 0 | 90 | 180 | 270 }[]
}

// bigPdf writes spec's PDF. The same spec gives the same bytes.
export function bigPdf(spec: BigSpec): Buffer {
  const chunks: Buffer[] = []
  const offsets: number[] = []
  let at = 0
  const put = (b: Buffer | string) => {
    const buf = typeof b === 'string' ? Buffer.from(b, 'latin1') : b
    chunks.push(buf)
    at += buf.length
  }
  // obj writes object num: a dictionary, or one with a stream after it.
  const obj = (num: number, dict: string, stream?: Buffer) => {
    offsets[num] = at
    if (!stream) { put(`${num} 0 obj\n${dict}\nendobj\n`); return }
    put(`${num} 0 obj\n${dict}\nstream\n`)
    put(stream)
    put('\nendstream\nendobj\n')
  }
  const per = spec.picture ? 3 : 2
  const n = spec.pages
  const lines = spec.lines ?? 40
  const size = spec.size ?? 11
  const lead = size + 1
  const pageNum = (i: number) => 4 + i * per
  const sizeOf = (i: number) => spec.sizes?.[i % spec.sizes.length] ?? { w: 595, h: 842 }
  put('%PDF-1.7\n%\xe2\xe3\xcf\xd3\n')
  obj(3, '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>')
  for (let i = 0; i < n; i++) {
    const p = sizeOf(i)
    const rows: string[] = []
    let y = p.h - 50
    const fit = Math.min(lines, Math.floor((p.h - 90) / lead))
    for (let j = 0; j < fit; j++) {
      const text = j === 0 && i === n - 1 && spec.lastWord
        ? `Page ${i + 1}, the last: ${spec.lastWord}.`
        : `Page ${i + 1}, line ${j + 1}: the quick brown fox jumps over the lazy dog; number ${i * lines + j} of the book.`
      rows.push(`BT /F1 ${size} Tf 40 ${y} Td (${esc(text)}) Tj ET`)
      y -= lead
    }
    let xobj = ''
    if (spec.picture) {
      const { w, h } = spec.picture
      // A band of greys that differs page by page, a row at a time.
      const px = Buffer.alloc(w * h)
      for (let r = 0; r < h; r++) px.fill(64 + ((r * 3 + i * 17) % 160), r * w, (r + 1) * w)
      obj(pageNum(i) + 2, `<< /Type /XObject /Subtype /Image /Width ${w} /Height ${h} /ColorSpace /DeviceGray /BitsPerComponent 8 /Length ${px.length} >>`, px)
      // In the page's lower right corner, clear of most of the text.
      rows.push(`q 200 0 0 ${Math.round((200 * h) / w)} ${p.w - 240} 40 cm /Im1 Do Q`)
      xobj = ` /XObject << /Im1 ${pageNum(i) + 2} 0 R >>`
    }
    const body = Buffer.from(rows.join('\n'), 'latin1')
    obj(pageNum(i), `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 ${p.w} ${p.h}] /Rotate ${p.rotate ?? 0} /Resources << /Font << /F1 3 0 R >>${xobj} >> /Contents ${pageNum(i) + 1} 0 R >>`)
    obj(pageNum(i) + 1, `<< /Length ${body.length} >>`, body)
  }
  let next = 4 + n * per
  let outlines = ''
  if (spec.chapters) {
    const root = next++
    const dest = (page: number) => `[${pageNum(page - 1)} 0 R /XYZ 0 ${sizeOf(page - 1).h} 0]`
    const count = Math.ceil(n / spec.chapters)
    const step = Math.max(1, Math.floor(spec.chapters / 5))
    // Each chapter's object and its sections' are numbered first, then written.
    const chapters = Array.from({ length: count }, (_, c) => {
      const first = c * spec.chapters! + 1
      const num = next++
      const sections = Array.from({ length: 5 }, (_, k) => first + k * step).filter((page, k) => k === 0 || (page <= n && page > first)).map((page) => ({ page, num: next++ }))
      return { first, num, sections }
    })
    chapters.forEach((c, i) => {
      const sib = `${i > 0 ? ` /Prev ${chapters[i - 1].num} 0 R` : ''}${i < count - 1 ? ` /Next ${chapters[i + 1].num} 0 R` : ''}`
      const s = c.sections
      obj(c.num, `<< /Title (Chapter ${i + 1}) /Parent ${root} 0 R${sib} /First ${s[0].num} 0 R /Last ${s[s.length - 1].num} 0 R /Count -${s.length} /Dest ${dest(c.first)} >>`)
      s.forEach((sec, k) => obj(sec.num, `<< /Title (Section ${i + 1}.${k + 1}) /Parent ${c.num} 0 R${k > 0 ? ` /Prev ${s[k - 1].num} 0 R` : ''}${k < s.length - 1 ? ` /Next ${s[k + 1].num} 0 R` : ''} /Dest ${dest(sec.page)} >>`))
    })
    obj(root, `<< /Type /Outlines /First ${chapters[0].num} 0 R /Last ${chapters[count - 1].num} 0 R /Count ${count} >>`)
    outlines = ` /Outlines ${root} 0 R`
  }
  obj(2, `<< /Type /Pages /Kids [${Array.from({ length: n }, (_, i) => `${pageNum(i)} 0 R`).join(' ')}] /Count ${n} >>`)
  obj(1, `<< /Type /Catalog /Pages 2 0 R${outlines} >>`)
  const xref = at
  let table = `xref\n0 ${next}\n0000000000 65535 f \n`
  for (let k = 1; k < next; k++) table += `${String(offsets[k]).padStart(10, '0')} 00000 n \n`
  put(table)
  put(`trailer\n<< /Size ${next} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`)
  return Buffer.concat(chunks)
}
