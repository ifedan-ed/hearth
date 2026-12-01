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
// count a stray white space differently), else the offset itself.
export function locate(text: string, words: string, offset: number, length: number): { start: number; end: number } {
  const re = wordsPattern(words)
  if (re) {
    const from = Math.max(0, offset - 300)
    const m = re.exec(text.slice(from, offset + length + 300))
    if (m) return { start: from + m.index, end: from + m.index + m[0].length }
  }
  return { start: offset, end: offset + length }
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

