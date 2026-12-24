// Unit tests for the readers' text sums: offsets that survive wrapping,
// the pieces read aloud, progress through a book, and a PDF page's
// reading order (two and three columns, side notes, footnotes, single
// columns and tables of contents left as they are), which pictures a
// dark page keeps natural, and which of a page's matches a search's
// result shows.
import { describe, expect, it } from 'vitest'
import { epubPercent, pdfPercent, sentences } from './api'
import { isPrint } from './keep'
import { LayerText } from './layer'
import { readingOrder, type Box } from './order'
import { foundAround, foundNth, locate, passageIn, pickFound, TextMap, wrap } from './text'

describe('passageIn', () => {
  it('finds the passage a link carries, not the same words elsewhere, whatever stands between them', () => {
    const text = 'A lantern by day.At midnight the\n  kestrels tore the lantern\u00a0(ours) from the mast.'
    const found = passageIn(text, 'midnight the kestrels tore the lantern (ours) from', 'kestrels lantern')!
    expect(found.map((f) => text.slice(f.start, f.end))).toEqual(['kestrels', 'lantern'])
    expect(found[1].start).toBe(text.lastIndexOf('lantern'))
    expect(passageIn(text, 'words of another edition', 'lantern')).toBeNull()
  })
})

describe('TextMap and wrap', () => {
  it('finds the same words after marks are wrapped round them', () => {
    const root = document.createElement('div')
    root.append(Object.assign(document.createElement('p'), { textContent: 'It was a dark night.' }))
    root.append(Object.assign(document.createElement('p'), { textContent: 'The end.' }))
    const map = new TextMap(root)
    expect(map.text).toBe('It was a dark night.The end.')
    const r = map.range(9, 13)!
    expect(r.toString()).toBe('dark')
    expect(map.offsets(r)).toEqual({ start: 9, end: 13 })
    // A mark across both paragraphs: one <mark> per text node.
    const made = wrap(root, 14, 23, () => document.createElement('mark'))
    expect(made.map((m) => m.textContent)).toEqual(['night.', 'The'])
    const again = new TextMap(root)
    expect(again.text).toBe(map.text)
    expect(again.range(9, 13)!.toString()).toBe('dark')
    expect(again.offsets(again.range(14, 23)!)).toEqual({ start: 14, end: 23 })
  })

  it('counts line breaks when asked (a PDF text layer)', () => {
    const root = document.createElement('div')
    root.append('first', document.createElement('br'), 'second')
    expect(new TextMap(root).text).toBe('firstsecond')
    const map = new TextMap(root, true)
    expect(map.text).toBe('first\nsecond')
    expect(map.range(6, 12)!.toString()).toBe('second')
  })
})

describe('sentences', () => {
  it('cuts text into sentences, joining short ones and keeping offsets true', () => {
    const text = '  Call me Ishmael. Some years ago, never mind how long precisely, I thought I would sail about a little. Yes! No. And see the watery part of the world.'
    const out = sentences(text)
    for (const p of out) expect(text.slice(p.start, p.end)).toBe(p.text)
    expect(out[0].text).toBe('Call me Ishmael. Some years ago, never mind how long precisely, I thought I would sail about a little.')
    expect(out.at(-1)!.text).toBe('Yes! No. And see the watery part of the world.')
  })

  it('cuts very long sentences and drops pieces without words', () => {
    const long = ('word, '.repeat(300) + 'end.') + ' ... '
    const out = sentences(long)
    expect(out.length).toBeGreaterThan(2)
    for (const p of out) expect(p.text.length).toBeLessThanOrEqual(700)
    expect(out.every((p) => /\w/.test(p.text))).toBe(true)
  })
})

describe('progress', () => {
  it('weighs chapters by size', () => {
    expect(epubPercent([100, 300], { chapter: 0, at: 0 })).toBe(0)
    expect(epubPercent([100, 300], { chapter: 1, at: 0 })).toBe(25)
    expect(epubPercent([100, 300], { chapter: 1, at: 1 })).toBe(100)
    expect(pdfPercent(10, { page: 6, at: 0.5 })).toBeCloseTo(55)
  })
})

// Pages as boxes for the reading order: lines of a column at x0..x1,
// 14 units apart from y, each a box 10 high, named for the checks.
type Named = { name: string; box: Box }
const lines = (prefix: string, x0: number, x1: number, y: number, n: number): Named[] =>
  Array.from({ length: n }, (_, i) => ({ name: `${prefix}${i + 1}`, box: { x0, y0: y + i * 14, x1, y1: y + i * 14 + 10 } }))
// interleave lists lines as a file that draws across the page would:
// the first of each column, then the second of each, and so on.
const interleave = (...cols: Named[][]): Named[] => {
  const out: Named[] = []
  for (let i = 0; i < Math.max(...cols.map((c) => c.length)); i++) for (const c of cols) if (c[i]) out.push(c[i])
  return out
}
const read = (page: Named[]) => readingOrder(page.map((p) => p.box)).map((i) => page[i].name)
const names = (...lists: Named[][]) => lists.flat().map((p) => p.name)

describe('readingOrder', () => {
  it('reads two columns drawn across the page column by column, the title first', () => {
    const title = { name: 'title', box: { x0: 150, y0: 20, x1: 460, y1: 36 } }
    const left = lines('L', 50, 295, 60, 30)
    const right = lines('R', 315, 560, 60, 30)
    expect(read([title, ...interleave(left, right)])).toEqual(names([title], left, right))
    // Drawn in order already: unchanged.
    expect(read([title, ...left, ...right])).toEqual(names([title], left, right))
  })

  it('reads three columns left to right, a short last line and a heading in a column included', () => {
    const a = lines('A', 40, 200, 50, 20)
    const b = lines('B', 215, 375, 50, 20)
    const c = lines('C', 390, 550, 50, 12)
    // The middle column's paragraph ends short, then a heading.
    b[8].box.x1 = 260
    b[9].box.x1 = 300
    expect(read(interleave(a, b, c))).toEqual(names(a, b, c))
  })

  it('reads a single column with side notes: the body, then the notes', () => {
    const body = lines('P', 50, 400, 40, 25)
    const notes = [...lines('N', 430, 560, 82, 3), ...lines('M', 430, 560, 250, 2)]
    const page = [...body.slice(0, 4), notes[0], body[4], notes[1], body[5], notes[2], ...body.slice(6, 15), notes[3], body[15], notes[4], ...body.slice(16)]
    expect(read(page)).toEqual(names(body, notes))
  })

  it('keeps footnotes: across the page after both columns, under a column at its end', () => {
    const left = lines('L', 50, 295, 40, 20)
    const right = lines('R', 315, 560, 40, 24)
    // A footnote under the left column, smaller, after a gap.
    const leftNote = lines('n', 50, 295, 330, 2).map((p) => ({ ...p, box: { ...p.box, y1: p.box.y0 + 7 } }))
    const across = lines('F', 50, 560, 400, 2)
    expect(read([...interleave(left, right), ...leftNote, ...across])).toEqual(names(left, leftNote, right, across))
  })

  it('leaves single-column text as it is: indents, short lines, a heading, a list', () => {
    const page = lines('S', 50, 560, 40, 40)
    page[0].box.x0 = 75
    page[9].box.x1 = 210
    page[10].box.x1 = 160
    for (const i of [20, 21, 22, 23]) {
      page[i].box.x0 = 80
      page[i].box.x1 = 240 + i
    }
    expect(read(page)).toEqual(names(page))
  })

  it('reads a table of contents row by row, its page numbers with their titles', () => {
    const rows: Named[] = []
    for (let i = 0; i < 12; i++) {
      rows.push({ name: `t${i}`, box: { x0: 60, y0: 40 + i * 20, x1: 200 + (i % 3) * 40, y1: 50 + i * 20 } })
      rows.push({ name: `p${i}`, box: { x0: 530, y0: 40 + i * 20, x1: 545, y1: 50 + i * 20 } })
    }
    expect(read(rows)).toEqual(rows.map((r) => r.name))
  })

  it('orders a dense page fast', () => {
    const left = lines('L', 50, 295, 40, 60).flatMap((p) => [0, 1, 2, 3, 4, 5, 6, 7].map((k) => ({ name: `${p.name}.${k}`, box: { ...p.box, x0: p.box.x0 + k * 30, x1: p.box.x0 + k * 30 + 27 } })))
    const right = left.map((p) => ({ name: 'R' + p.name, box: { ...p.box, x0: p.box.x0 + 265, x1: p.box.x1 + 265 } }))
    const page = interleave(left, right)
    const t = performance.now()
    for (let i = 0; i < 10; i++) read(page)
    const ms = (performance.now() - t) / 10
    expect(read(page)).toEqual(names(left, right))
    expect(ms).toBeLessThan(15)
  })
})

describe('LayerText', () => {
  // layer makes a pdf.js-like text layer: one span per piece, a <br>
  // after each line, each span placed where its box says.
  const layer = (pieces: { text: string; box: Box | null; br?: boolean }[]) => {
    const root = document.createElement('div')
    for (const p of pieces) {
      const s = document.createElement('span')
      s.textContent = p.text
      const b = p.box ?? { x0: 0, y0: 0, x1: 0, y1: 0 }
      s.getBoundingClientRect = () => ({ left: b.x0, top: b.y0, right: b.x1, bottom: b.y1, width: b.x1 - b.x0, height: b.y1 - b.y0, x: b.x0, y: b.y0, toJSON: () => ({}) })
      root.append(s)
      if (p.br) root.append(document.createElement('br'))
    }
    document.body.append(root)
    return root
  }

  it('gives a two-column layer drawn across the page in column order, ranges per run', () => {
    const L = (i: number): Box => ({ x0: 50, y0: 40 + i * 14, x1: 295, y1: 50 + i * 14 })
    const R = (i: number): Box => ({ x0: 315, y0: 40 + i * 14, x1: 560, y1: 50 + i * 14 })
    const root = layer([
      { text: 'One left', box: L(0) }, { text: ' ', box: null }, { text: 'One right', box: R(0), br: true },
      { text: 'two left. Three', box: L(1) }, { text: ' ', box: null }, { text: 'two right.', box: R(1), br: true },
      { text: 'left.', box: L(2), br: true },
    ])
    const map = new LayerText(root)
    expect(map.reordered).toBe(true)
    expect(map.text).toBe('One left \ntwo left. Three \nleft.\nOne right\ntwo right.')
    // "Three left." spans two pieces that are apart in the layer: two ranges.
    const at = map.text.indexOf('Three')
    const rs = map.ranges(at, map.text.indexOf('left.', at) + 5)
    expect(rs.map((r) => r.toString())).toEqual(['Three ', 'left.'])
    // A point in a piece, and a tap near one, find their place.
    const right = root.querySelectorAll('span')[2].firstChild!
    expect(map.offsetOf(right, 4)).toBe(map.text.indexOf('One right') + 4)
    expect(map.offsetAt(400, 62)).toBe(map.text.indexOf('two right.'))
    expect(map.offsetAt(400, 300)).toBe(-1)
    root.remove()
  })

  it('keeps a layer already in reading order as the layer reads', () => {
    const root = layer([
      { text: 'A first line', box: { x0: 50, y0: 40, x1: 400, y1: 50 }, br: true },
      { text: 'and a sec-', box: { x0: 50, y0: 54, x1: 400, y1: 64 }, br: true },
      { text: 'ond.', box: { x0: 50, y0: 68, x1: 120, y1: 78 } },
    ])
    const map = new LayerText(root)
    expect(map.reordered).toBe(false)
    expect(map.text).toBe(new TextMap(root, true).text)
    root.remove()
  })
})

describe('isPrint', () => {
  // pixels makes n RGBA points, `light` of them paper white, the rest c.
  const pixels = (n: number, light: number, c: [number, number, number]) => {
    const px = new Uint8ClampedArray(n * 4)
    for (let i = 0; i < n; i++) px.set(i < light ? [250, 250, 248, 255] : [...c, 255], i * 4)
    return px
  }
  it('takes a page of print or a drawing on white for print', () => {
    expect(isPrint(pixels(100, 90, [20, 20, 20]))).toBe(true)
    expect(isPrint(pixels(100, 75, [200, 30, 30]))).toBe(true)
  })
  it('keeps photos, dark pictures and colourful light ones natural', () => {
    expect(isPrint(pixels(100, 10, [108, 123, 58]))).toBe(false)
    expect(isPrint(pixels(100, 0, [40, 40, 40]))).toBe(false)
    // A pale but coloured sky is no paper.
    expect(isPrint(pixels(100, 0, [200, 225, 250]))).toBe(false)
    expect(isPrint(new Uint8ClampedArray(0))).toBe(false)
  })
})

describe('the match a result shows', () => {
  // A PDF page as pdf.js's text layer has it: the narwhal three times.
  const page = 'Page 4 of the book.\nA grey narwhal swims past.\nThe sea is calm.\nA spotted narwhal swims past.\nThe sea is calm.\nA grey narwhal swims past.\n'
  const at = (w: string, n = 0) => { let i = -1; for (let k = 0; k <= n; k++) i = page.indexOf(w, i + 1); return i }
  // result is a result as Find lists it: words around the marked ones.
  const result = (text: string, page = 4) => {
    const i = text.toLowerCase().indexOf('narwhal')
    return { chapter: 0, page, offset: 0, length: 7, text, marks: [[i, i + 7]] as [number, number][] }
  }

  it('picks the match whose words around it are the result\'s', () => {
    // The index's text joins the lines with spaces and is cut ("…").
    const r = result('…is calm. A spotted narwhal swims past. The sea…')
    expect(pickFound(page, 'narwhal', foundAround(r.text, r.marks), 0)).toEqual({ start: at('narwhal', 1), end: at('narwhal', 1) + 7 })
    // Case and line ends do not matter.
    const q = result('the book. A GREY NARWHAL swims past. The sea is calm.')
    expect(pickFound(page, 'narwhal', foundAround(q.text, q.marks), 0)!.start).toBe(at('narwhal', 0))
  })

  it('takes a repeated line by its place among the page\'s results', () => {
    const found = [result('A grey narwhal swims past.'), result('A spotted narwhal swims past.'), result('A grey narwhal swims past.'), result('A narwhal elsewhere.', 9)]
    expect(found.map((_, i) => foundNth(found, i))).toEqual([0, 1, 2, 0])
    // The first and third are the same words: their places tell them apart.
    expect(pickFound(page, 'narwhal', foundAround(found[0].text, found[0].marks), 0)!.start).toBe(at('narwhal', 0))
    expect(pickFound(page, 'narwhal', foundAround(found[2].text, found[2].marks), 2)!.start).toBe(at('narwhal', 2))
    // Words that are on the page once, or not at all.
    expect(pickFound(page, 'calm', { before: '', after: '' }, 1)!.start).toBe(at('calm', 1))
    expect(pickFound(page, 'walrus', { before: '', after: '' }, 0)).toBeNull()
    expect(pickFound('A narwhal.', 'narwhal', { before: 'x', after: 'y' }, 3)).toEqual({ start: 2, end: 9 })
  })

  it('in a book, takes the match at the server\'s offset, not the first near it', () => {
    const text = 'One narwhal here. Another narwhal there. A third narwhal.'
    const second = text.indexOf('narwhal', 5)
    expect(locate(text, 'narwhal', second, 7)).toEqual({ start: second, end: second + 7 })
    // A stray white space counted differently: still the nearest.
    expect(locate(text, 'narwhal', second + 1, 7).start).toBe(second)
    expect(locate(text, 'narwhal', 0, 7).start).toBe(4)
  })
})
