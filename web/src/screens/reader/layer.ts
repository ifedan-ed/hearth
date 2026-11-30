// A PDF page's text layer (pdf.js's one span per piece of text, a <br>
// after each line) as read aloud reads it: the pieces in reading order
// (order.ts), their words as one text, and the way back from places in
// that text to the page (ranges for the sentence being read, a tapped
// point to where to start).
//
// The text layer itself stays in the file's order, so selecting text and
// highlights behave as pdf.js made them; only read aloud walks it in
// reading order. A sentence that runs from the foot of one column to the
// head of the next is several ranges, one per run of pieces that sit
// together in the layer.
import { readingOrder, type Box } from './order'

export class LayerText {
  // nodes are the pieces' text nodes in reading order, starts where each
  // begins in text, and dom each one's place in the layer's own order.
  readonly nodes: Text[] = []
  readonly starts: number[] = []
  readonly text: string
  // boxes are the pieces' places in the layer (pixels from its top left
  // corner, so scrolling leaves them true), for the piece under a tap.
  readonly boxes: (Box | null)[] = []
  // reordered says whether reading order differs from the layer's.
  readonly reordered: boolean
  private readonly dom: number[] = []
  private readonly index = new Map<Text, number>()

  constructor(readonly root: HTMLElement) {
    // The pieces in the layer's order, each with whether a line break
    // follows it.
    type Piece = { node: Text; br: boolean; box: Box | null }
    const pieces: Piece[] = []
    const origin = root.getBoundingClientRect()
    const walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT | NodeFilter.SHOW_ELEMENT)
    for (let n = walk.nextNode(); n; n = walk.nextNode()) {
      if (n.nodeType === Node.ELEMENT_NODE) {
        if ((n as Element).tagName === 'BR' && pieces.length) pieces[pieces.length - 1].br = true
        continue
      }
      const t = n as Text
      if (!t.data) continue
      // A piece with no letters (pdf.js's spaces) takes no place of its
      // own: it stays after the piece before it.
      let box: Box | null = null
      if (t.data.trim() && t.parentElement) {
        const r = t.parentElement.getBoundingClientRect()
        // pdf.js turns a piece that does not run along the page by its
        // --rotate.
        const turned = !!t.parentElement.style.getPropertyValue('--rotate')
        if (r.width > 0 && r.height > 0) box = { x0: r.left - origin.left, y0: r.top - origin.top, x1: r.right - origin.left, y1: r.bottom - origin.top, turned }
      }
      pieces.push({ node: t, br: false, box })
    }
    // Order the placed pieces; each unplaced one follows its predecessor.
    const placed = pieces.map((p, i) => (p.box ? i : -1)).filter((i) => i >= 0)
    const sorted = readingOrder(placed.map((i) => pieces[i].box!)).map((k) => placed[k])
    const seq: number[] = []
    const lead: number[] = []
    for (let i = 0; i < pieces.length && !pieces[i].box; i++) lead.push(i)
    seq.push(...lead)
    for (const i of sorted) {
      seq.push(i)
      for (let j = i + 1; j < pieces.length && !pieces[j].box; j++) seq.push(j)
    }
    this.reordered = seq.some((v, k) => v !== k)
    // The text: pieces that sit together in the layer join as pdf.js put
    // them; a line break after a line's end, and between pieces brought
    // together from apart.
    const parts: string[] = []
    let at = 0
    seq.forEach((i, k) => {
      const p = pieces[i]
      if (k > 0) {
        const prev = seq[k - 1]
        const sep = prev === i - 1 ? (pieces[prev].br ? '\n' : '') : '\n'
        parts.push(sep)
        at += sep.length
      }
      this.index.set(p.node, this.nodes.length)
      this.nodes.push(p.node)
      this.starts.push(at)
      this.dom.push(i)
      this.boxes.push(p.box)
      parts.push(p.node.data)
      at += p.node.data.length
    })
    this.text = parts.join('')
  }

  // ranges are the DOM ranges over [start, end) of the text: one per run
  // of pieces that are neighbours in the layer.
  ranges(start: number, end: number): Range[] {
    const out: Range[] = []
    const first = this.find(start)
    const last = this.find(Math.max(start, end - 1))
    if (first < 0 || last < 0) return out
    let from = first
    for (let k = first; k <= last; k++) {
      if (k === last || this.dom[k + 1] !== this.dom[k] + 1) {
        const r = document.createRange()
        const a = this.nodes[from]
        const b = this.nodes[k]
        r.setStart(a, from === first ? clamp(start - this.starts[from], a.data.length) : 0)
        r.setEnd(b, k === last ? clamp(end - this.starts[k], b.data.length) : b.data.length)
        if (!r.collapsed) out.push(r)
        from = k + 1
      }
    }
    return out
  }

  // offsetOf is the offset in the text of a point in the layer (a text
  // node and an offset in it, as a caret from a tap gives), or -1.
  offsetOf(node: Node, offset: number): number {
    const k = node.nodeType === Node.TEXT_NODE ? this.index.get(node as Text) : undefined
    if (k !== undefined) return this.starts[k] + Math.min(offset, (node as Text).data.length)
    return -1
  }

  // offsetAt is the offset of the piece under a point on screen (client
  // pixels), or the nearest one within reach, or -1: a tap between words
  // or lines still finds its sentence.
  offsetAt(clientX: number, clientY: number, reach = 24): number {
    const origin = this.root.getBoundingClientRect()
    const x = clientX - origin.left
    const y = clientY - origin.top
    let best = -1
    let far = reach
    this.boxes.forEach((b, k) => {
      if (!b) return
      const dx = x < b.x0 ? b.x0 - x : x > b.x1 ? x - b.x1 : 0
      const dy = y < b.y0 ? b.y0 - y : y > b.y1 ? y - b.y1 : 0
      const d = Math.hypot(dx, dy)
      if (d < far) {
        far = d
        best = k
      }
    })
    return best < 0 ? -1 : this.starts[best]
  }

  // find is the piece holding offset (the last one starting at or
  // before it), or -1 with no pieces.
  private find(offset: number): number {
    let lo = 0
    let hi = this.starts.length - 1
    if (hi < 0) return -1
    while (lo < hi) {
      const mid = (lo + hi + 1) >> 1
      if (this.starts[mid] <= offset) lo = mid
      else hi = mid - 1
    }
    return lo
  }
}

function clamp(v: number, max: number): number {
  return Math.max(0, Math.min(max, v))
}

// layers keeps each drawn text layer's LayerText: reading its pieces'
// places costs a layout read per piece, so it is done once per drawing
// (a new zoom draws a new layer).
const layers = new WeakMap<HTMLElement, LayerText>()

// layerText is the text layer's LayerText, made on first use.
export function layerText(root: HTMLElement): LayerText {
  let t = layers.get(root)
  if (!t) {
    t = new LayerText(root)
    layers.set(root, t)
  }
  return t
}
