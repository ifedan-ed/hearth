// Where text stands on the pages, for jumping between the pages and the
// source (docs/typst-v2.md, step 6). The renderer can write the document
// as SVG with each run of text in it (typst.ts's selectable text layer);
// the worker writes that SVG as a string, never into a page, and this
// reads from it only the runs' boxes and their text. The preview itself
// stays pictures. Pure functions, so they are tested on their own.
import type { Mark, Page, Run } from './protocol'

// A 2D affine matrix [a, b, c, d, e, f], as SVG's.
type M = [number, number, number, number, number, number]
const id: M = [1, 0, 0, 1, 0, 0]
const mul = (m: M, n: M): M => [
  m[0] * n[0] + m[2] * n[1], m[1] * n[0] + m[3] * n[1], m[0] * n[2] + m[2] * n[3], m[1] * n[2] + m[3] * n[3],
  m[0] * n[4] + m[2] * n[5] + m[4], m[1] * n[4] + m[3] * n[5] + m[5],
]
const apply = (m: M, x: number, y: number) => [m[0] * x + m[2] * y + m[4], m[1] * x + m[3] * y + m[5]]

// transform reads an SVG transform list (translate, scale, matrix).
function transform(t: string): M {
  let m = id
  for (const [, fn, args] of t.matchAll(/(translate|scale|matrix)\(([^)]*)\)/g)) {
    const n = args.split(/[\s,]+/).filter(Boolean).map(Number)
    if (fn === 'translate') m = mul(m, [1, 0, 0, 1, n[0] ?? 0, n[1] ?? 0])
    else if (fn === 'scale') m = mul(m, [n[0], 0, 0, n[1] ?? n[0], 0, 0])
    else if (n.length === 6) m = mul(m, n as M)
  }
  return m
}

const attr = (s: string, name: string) => new RegExp(`\\b${name}="([^"]*)"`).exec(s)?.[1]
const unescape = (s: string) => s.replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&amp;/g, '&')

// runsOf reads the runs of text of every page from the renderer's SVG.
export function runsOf(svg: string): Run[][] {
  const pages: Run[][] = []
  const stack: { tag: string; m: M }[] = []
  let m: M = id
  let page = -1
  let pageOrigin: number[] = [0, 0]
  let box: { x: number; y: number; w: number; h: number } | null = null
  let text = ''
  const tag = /<(\/?)([\w:]+)([^>]*?)(\/?)>|([^<]+)/g
  for (let t; (t = tag.exec(svg)); ) {
    if (t[5] !== undefined) {
      if (box) text += t[5]
      continue
    }
    const [, close, name, rest, self] = t
    if (close) {
      const top = stack.pop()
      if (name === 'h5:div' && box && text.trim()) {
        pages[page]?.push({ ...box, text: unescape(text).replace(/\s+/g, ' ').trim() })
        box = null
      }
      if (top) m = top.m
      continue
    }
    if (self) continue
    stack.push({ tag: name, m })
    const tr = attr(rest, 'transform')
    if (tr) m = mul(m, transform(tr))
    if (name === 'g' && /class="typst-page"/.test(rest)) {
      page = pages.push([]) - 1
      pageOrigin = apply(m, 0, 0)
    } else if (name === 'foreignObject' && page >= 0) {
      const x = Number(attr(rest, 'x') ?? 0), y = Number(attr(rest, 'y') ?? 0)
      const w = Number(attr(rest, 'width') ?? 0), h = Number(attr(rest, 'height') ?? 0)
      const [x0, y0] = apply(m, x, y)
      const [x1, y1] = apply(m, x + w, y + h)
      box = { x: Math.min(x0, x1) - pageOrigin[0], y: Math.min(y0, y1) - pageOrigin[1], w: Math.abs(x1 - x0), h: Math.abs(y1 - y0) }
      text = ''
    }
  }
  return pages
}

// runAt is the run at a point of a page (in points), or the nearest one
// on its line, or null.
export function runAt(runs: Run[], x: number, y: number): Run | null {
  let best: Run | null = null
  let bd = Infinity
  for (const r of runs) {
    const dx = x < r.x ? r.x - x : x > r.x + r.w ? x - r.x - r.w : 0
    const dy = y < r.y ? r.y - y : y > r.y + r.h ? y - r.y - r.h : 0
    const d = dy * 4 + dx
    if (d < bd) {
      bd = d
      best = r
    }
  }
  return bd < 40 ? best : null
}

// plain is a line of source as its text reads once set: markup marks and
// code taken away, so it can be found among the runs.
export function plain(line: string): string {
  return line.replace(/^\s*(=+|[-+]|\d+\.|\/)\s+/, '').replace(/#[a-z][\w.-]*(\([^)]*\))?/g, ' ').replace(/[*_`$\[\]]/g, '').replace(/\s+/g, ' ').trim()
}

// scrollToMark brings a mark into the preview's view (el, its box).
export function scrollToMark(el: HTMLElement, mark: Mark, pages: Page[]) {
  const c = el.querySelectorAll<HTMLElement>('.ty-page')[mark.page]
  if (!c) return
  const top = c.offsetTop + mark.run.y * c.clientWidth / (pages[mark.page]?.w || 1)
  if (top < el.scrollTop || top > el.scrollTop + el.clientHeight - 40) el.scrollTo({ top: top - el.clientHeight / 3, behavior: 'smooth' })
}

// pick is a click on a page's runs: what stands there is found and shown
// in the editor, which found opens when it is not (a click while viewing).
type Shower = { current: { reveal: (text: string) => void } | null }
export function pick(runs: Run[] | undefined, x: number, y: number, editor: Shower, found: (run: Run) => void) {
  const run = runAt(runs ?? [], x, y)
  if (!run) return
  found(run)
  const reveal = (tries: number) => {
    if (editor.current) editor.current.reveal(run.text)
    else if (tries > 0) setTimeout(() => reveal(tries - 1), 100)
  }
  reveal(50)
}

// runFor finds the run that best matches a line of source (the longest
// run whose text the line holds), with its page.
export function runFor(pages: Run[][], line: string): { page: number; run: Run } | null {
  const want = plain(line)
  if (want.length < 2) return null
  let best: { page: number; run: Run } | null = null
  pages.forEach((runs, page) => {
    for (const r of runs) {
      if (r.text.length >= 2 && (want.includes(r.text) || r.text.includes(want)) && (!best || r.text.length > best.run.text.length)) best = { page, run: r }
    }
  })
  return best
}
