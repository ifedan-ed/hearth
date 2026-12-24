// Places in rendered text as character offsets: a highlight in an EPUB
// chapter is kept as its start and end in the chapter's text (the
// server's cleaned HTML is the same every time, so the offsets find the
// same words again), and read aloud walks a PDF page's text layer or a
// chapter the same way. Offsets count the text nodes' characters in
// document order, which wrapping parts of them in <mark> does not change.

// TextMap lists a root's text nodes with where each starts. With breaks,
// each <br> counts as a line break in the text (a PDF's text layer ends
// its lines with them; read aloud needs the words apart), though it is no
// node a place can be in.
export class TextMap {
  readonly nodes: Text[] = []
  readonly starts: number[] = []
  readonly text: string

  constructor(readonly root: Node, breaks = false) {
    const walk = document.createTreeWalker(root, breaks ? NodeFilter.SHOW_TEXT | NodeFilter.SHOW_ELEMENT : NodeFilter.SHOW_TEXT)
    let at = 0
    const parts: string[] = []
    for (let n = walk.nextNode(); n; n = walk.nextNode()) {
      if (n.nodeType === Node.ELEMENT_NODE) {
        if ((n as Element).tagName === 'BR') {
          parts.push('\n')
          at += 1
        }
        continue
      }
      const t = n as Text
      this.nodes.push(t)
      this.starts.push(at)
      parts.push(t.data)
      at += t.data.length
    }
    this.text = parts.join('')
  }

  // offsetOf is the offset of a point (a node and an offset in it), or -1
  // when it is outside the root.
  offsetOf(node: Node, offset: number): number {
    if (node.nodeType === Node.TEXT_NODE) {
      const i = this.nodes.indexOf(node as Text)
      return i < 0 ? -1 : this.starts[i] + offset
    }
    if (!this.root.contains(node)) return -1
    // A point between children: the offset of the first text after it.
    const r = document.createRange()
    r.setStart(node, offset)
    for (let i = 0; i < this.nodes.length; i++) {
      const c = r.comparePoint(this.nodes[i], 0)
      if (c >= 0) return this.starts[i]
    }
    return this.text.length
  }

  // pointAt is the text node and offset of an offset.
  pointAt(offset: number, end = false): [Text, number] | null {
    if (!this.nodes.length) return null
    let lo = 0
    let hi = this.nodes.length - 1
    while (lo < hi) {
      const mid = (lo + hi + 1) >> 1
      if (this.starts[mid] < offset || (!end && this.starts[mid] === offset)) lo = mid
      else hi = mid - 1
    }
    const n = this.nodes[lo]
    return [n, Math.max(0, Math.min(n.data.length, offset - this.starts[lo]))]
  }

  // range is a DOM range over [start, end).
  range(start: number, end: number): Range | null {
    const a = this.pointAt(start)
    const b = this.pointAt(end, true)
    if (!a || !b) return null
    const r = document.createRange()
    r.setStart(a[0], a[1])
    r.setEnd(b[0], b[1])
    return r
  }

  // offsets of a selection range inside the root, or null.
  offsets(r: Range): { start: number; end: number } | null {
    const start = this.offsetOf(r.startContainer, r.startOffset)
    const end = this.offsetOf(r.endContainer, r.endOffset)
    if (start < 0 || end <= start) return null
    return { start, end }
  }
}

// wrap puts [start, end) of root's text in <mark> elements (one per text
// node it crosses), each made by make.
export function wrap(root: Node, start: number, end: number, make: () => HTMLElement): HTMLElement[] {
  const map = new TextMap(root)
  const made: HTMLElement[] = []
  for (let i = 0; i < map.nodes.length; i++) {
    let node = map.nodes[i]
    const s = map.starts[i]
    const e = s + node.data.length
    if (e <= start || s >= end || !node.data.length) continue
    // Split off the parts outside the range.
    if (start > s) node = node.splitText(start - s)
    const len = Math.min(end, e) - Math.max(start, s)
    if (len < node.data.length) node.splitText(len)
    // White space between blocks is not worth a mark.
    if (!node.data.trim() && node.parentElement && /^(UL|OL|TABLE|TBODY|TR|DL)$/.test(node.parentElement.tagName)) continue
    const m = make()
    node.parentNode!.insertBefore(m, node)
    m.appendChild(node)
    made.push(m)
  }
  return made
}

// speaking shows the piece being read aloud with the CSS Custom Highlight
// API (no change to the page's DOM); browsers without it show nothing.
export function showSpeaking(ranges: Range[]) {
  show('reader-speaking', ranges)
}

// showFound shows the words a search result went to, the same way.
export function showFound(ranges: Range[]) {
  show('reader-found', ranges)
}

function show(name: string, ranges: Range[]) {
  const reg = (globalThis.CSS as unknown as { highlights?: Map<string, unknown> } | undefined)?.highlights
  const H = (globalThis as unknown as { Highlight?: new (...r: Range[]) => unknown }).Highlight
  if (!reg || !H) return
  if (ranges.length) reg.set(name, new H(...ranges))
  else reg.delete(name)
}

// locate is where a search's result is in text: its marked words looked
// for near the offset the server gave (the server and the browser may
// count a stray white space differently), else the offset itself. Of the
// matches near it, the one nearest the offset: a word that comes twice in
// a few lines is two results, and each must show its own.
export function locate(text: string, words: string, offset: number, length: number): { start: number; end: number } {
  const re = wordsPattern(words)
  if (re) {
    const from = Math.max(0, offset - 300)
    let best: { start: number; end: number } | null = null
    for (const m of text.slice(from, offset + length + 300).matchAll(new RegExp(re.source, 'giu'))) {
      const start = from + m.index
      if (!best || Math.abs(start - offset) < Math.abs(best.start - offset)) best = { start, end: start + m[0].length }
    }
    if (best) return best
  }
  return { start: offset, end: offset + length }
}

// A result's words on a PDF's page. The page's text in the browser
// (pdf.js's text layer) is not the text the result was found in (the
// content index's, or pdf.js's text content joined otherwise), so its
// offset says nothing here. What both share are the words: the words
// around the match in the result (its text before and after the marked
// words) are compared with the words around each match on the page, and
// the closest wins. Where two matches stand in the same words (a repeated
// line), the result's place among the page's results (nth) decides.

// foundAround is the words a result shows before and after its marked
// words, without the "…" that says they were cut.
export function foundAround(text: string, marks: [number, number][] | null): { before: string; after: string } {
  const m = marks?.[0]
  if (!m) return { before: '', after: '' }
  return { before: text.slice(0, m[0]).replace(/^…/, ''), after: text.slice(m[1]).replace(/…$/, '') }
}

// foundNth is the place, from 0, of result i among the results before it
// on the same page (or in the same chapter) with the same words.
export function foundNth(found: { chapter: number; page?: number; text: string; marks: [number, number][] | null }[], i: number): number {
  const f = found[i]
  if (!f) return 0
  const key = (w: string) => w.toLowerCase().replace(/\s+/g, ' ').trim()
  const words = key(markedWords(f.text, f.marks))
  let n = 0
  for (let j = 0; j < i; j++) {
    const g = found[j]
    if (g.page === f.page && g.chapter === f.chapter && key(markedWords(g.text, g.marks)) === words) n++
  }
  return n
}

// pickFound is where the words are in text for a result with these words
// around them (foundAround) and this place among its page's results
// (foundNth); null when the words are not in text at all.
export function pickFound(text: string, words: string, around: { before: string; after: string }, nth: number): { start: number; end: number } | null {
  const re = wordsPattern(words)
  if (!re) return null
  const all = [...text.matchAll(new RegExp(re.source, 'giu'))].map((m) => ({ start: m.index, end: m.index + m[0].length }))
  if (all.length <= 1) return all[0] ?? null
  // Letters and digits only, in lower case: white space, hyphens and line
  // ends are where the two texts differ.
  const plain = (s: string) => s.toLowerCase().replace(/[^\p{L}\p{N}]+/gu, '')
  const span = 160
  const before = plain(around.before).slice(-span)
  const after = plain(around.after).slice(0, span)
  let best = -1
  let picked = 0
  all.forEach((m, i) => {
    const b = plain(text.slice(Math.max(0, m.start - 2 * span), m.start)).slice(-span)
    const a = plain(text.slice(m.end, m.end + 2 * span)).slice(0, span)
    // How many letters before and after agree, read outwards.
    let k = 0
    while (k < b.length && k < before.length && b[b.length - 1 - k] === before[before.length - 1 - k]) k++
    let j = 0
    while (j < a.length && j < after.length && a[j] === after[j]) j++
    const score = k + j
    // A tie goes to the match whose place is nearer nth.
    if (score > best || (score === best && Math.abs(i - nth) < Math.abs(picked - nth))) {
      best = score
      picked = i
    }
  })
  return all[picked]
}

// passageIn is where a passage a search found (a link's near) is in a
// chapter's text, and in it each of the words found; null when it is not
// there (the book has changed since). Letters and digits only are
// compared, in their order: the index holds the text with its white space
// and line ends laid out otherwise.
export function passageIn(text: string, near: string, words: string): { start: number; end: number }[] | null {
  const parts = near.match(/[\p{L}\p{M}\p{N}]+/gu)
  const m = parts && new RegExp(parts.join('[^\\p{L}\\p{N}]*'), 'iu').exec(text)
  if (!m) return null
  const found = words.split(/\s+/).flatMap((w) => {
    const re = wordsPattern(w)
    return re ? [...m[0].matchAll(new RegExp(re.source, 'giu'))].map((x) => ({ start: m.index + x.index, end: m.index + x.index + x[0].length })) : []
  })
  return found.length ? found.sort((a, b) => a.start - b.start) : [{ start: m.index, end: m.index + m[0].length }]
}

// markedWords are the words a result's marks pick out of its text.
export function markedWords(text: string, marks: [number, number][] | null): string {
  const m = marks?.[0]
  return m ? text.slice(m[0], m[1]) : ''
}

// wordsPattern matches words as typed, whatever the case and the white
// space (line ends) between them.
export function wordsPattern(words: string): RegExp | null {
  const parts = words.trim().split(/\s+/).filter(Boolean).map((w) => w.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'))
  return parts.length ? new RegExp(parts.join('[\\s\\u00ad-]*\\s*'), 'iu') : null
}

// caretAt is the text node and offset under a point on screen (a tap), or
// null: caretPositionFromPoint where there is one, else WebKit's
// caretRangeFromPoint.
export function caretAt(x: number, y: number): { node: Node; offset: number } | null {
  const d = document as Document & {
    caretPositionFromPoint?: (x: number, y: number) => { offsetNode: Node; offset: number } | null
    caretRangeFromPoint?: (x: number, y: number) => Range | null
  }
  if (d.caretPositionFromPoint) {
    const p = d.caretPositionFromPoint(x, y)
    return p ? { node: p.offsetNode, offset: p.offset } : null
  }
  const r = d.caretRangeFromPoint?.(x, y)
  return r ? { node: r.startContainer, offset: r.startOffset } : null
}

// firstShown is the offset of the first character whose line is at or
// below y on screen (the top of the reading column): where one is in a
// chapter, kept as text so it survives another text size, column width,
// device or a picture loading above it, which a fraction of the height
// does not. Two binary searches (the text node, then the character in
// it), a few dozen rectangles read at most. -1 when nothing is below y.
// With x, the book is set in pages side by side (Reading settings,
// Pages): the first character whose box ends right of x.
export function firstShown(map: TextMap, y: number, x?: number): number {
  const n = map.nodes.length
  if (!n) return -1
  const r = document.createRange()
  const bottom = (node: Text, a: number, b: number) => {
    r.setStart(node, a)
    r.setEnd(node, b)
    const rects = r.getClientRects()
    if (!rects.length) return -Infinity
    const last = rects[rects.length - 1]
    return x === undefined ? last.bottom : last.right
  }
  const edge = x === undefined ? y : x
  // A node with no box (white space between list items or blocks,
  // which the browser draws as nothing) says nothing of where it is: the
  // next node with a box stands for it, or the search would run past the
  // place.
  const at = (i: number): number => {
    for (let j = i; j < n; j++) {
      const t = map.nodes[j]
      const b = bottom(t, 0, t.data.length)
      if (b !== -Infinity) return b
    }
    return Infinity
  }
  // The first node that ends below y.
  let lo = 0
  let hi = n
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (at(mid) > edge) hi = mid
    else lo = mid + 1
  }
  // Then the first of them with a box.
  while (lo < n && bottom(map.nodes[lo], 0, map.nodes[lo].data.length) === -Infinity) lo++
  if (lo >= n) return -1
  // In it, the first character that ends below y.
  const t = map.nodes[lo]
  let a = 0
  let b = t.data.length
  while (a < b) {
    const mid = (a + b) >> 1
    if (bottom(t, mid, mid + 1) > edge) b = mid
    else a = mid + 1
  }
  return map.starts[lo] + Math.min(a, Math.max(0, t.data.length - 1))
}

