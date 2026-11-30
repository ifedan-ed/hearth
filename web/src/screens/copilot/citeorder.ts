// An answer's citations numbered in the order a reader meets them, as
// Perplexity and ChatGPT do: the first source cited is [1], the next new
// one [2], and marks side by side read upwards ("[1] [2]", never
// "[2] [1]").
//
// The chat numbers its sources once, as the tools find them, and the
// model writes those numbers; they stay what is stored, because the model
// reads its earlier answers again on every turn. Each answer is renumbered
// where it is read: here for the chat, and on the server for documents
// made from it (internal/copilot/citeorder, the same rules in Go, tested
// on the same cases: citeorder.cases.json).
//
// What counts as a mark is what ui/markdown draws as a chip: "[3]" outside
// code, not a link "[3](...)", not a definition "[3]: ..." where a line
// starts, and not a reference whose definition the text holds. "[1, 4]" is renumbered too, as text.
//
// It runs on every frame a live answer grows (Thread.tsx, on what
// stream/ready.ts lets through), so it is one pass of a few regular
// expressions, and an answer with no "[" costs a single indexOf.

import type { ChatSource } from './capi'
import { external } from './reveal'

type Mark = { start: number; end: number; nums: number[] }

/** numbered is text renumbered, with the sources it cites under their new numbers, in order. */
export function numbered(text: string, sources: Map<number, ChatSource>): { text: string; shown: ChatSource[] } {
  const r = renumber(text, (n) => sources.has(n))
  return { text: r.text, shown: r.order.map((n, i) => ({ ...sources.get(n)!, n: i + 1 })) }
}

const MARK = /\[(\d{1,3}(?:[ \t]*,[ \t]*\d{1,3})*)\]/g
const DEF = /^ {0,3}\[(\d{1,3})\]:/gm
const FENCE = /^ {0,3}(`{3,}|~{3,})/

/**
 * renumber is text with its citations numbered in reading order, and
 * order: the number as written of each source shown (order[0] is the
 * source now shown as [1]). Numbers known does not hold are left as they
 * are and take no place in the order.
 */
export function renumber(text: string, known: (n: number) => boolean): { text: string; order: number[] } {
  if (!text.includes('[')) return { text, order: [] }
  const marks = find(text, known)
  if (!marks.length) return { text, order: [] }
  const shown = new Map<number, number>()
  const order: number[] = []
  for (const m of marks) {
    for (const n of m.nums) {
      if (!shown.has(n) && known(n)) {
        order.push(n)
        shown.set(n, order.length)
      }
    }
  }
  // Each mark's new numbers, upwards and once each.
  const label = marks.map((m) => [...new Set(m.nums.map((n) => shown.get(n) ?? n))].sort((a, b) => a - b))
  // Marks side by side (only spaces or tabs between) are one run, put in
  // order by their first number; the spaces between stay where they were.
  let out = ''
  let at = 0
  for (let i = 0; i < marks.length;) {
    let j = i + 1
    while (j < marks.length && /^[ \t]*$/.test(text.slice(marks[j - 1].end, marks[j].start))) j++
    const run = label.slice(i, j).sort((a, b) => a[0] - b[0])
    for (let k = i; k < j; k++) {
      out += text.slice(at, marks[k].start) + '[' + run[k - i].join(', ') + ']'
      at = marks[k].end
    }
    i = j
  }
  return { text: out + text.slice(at), order }
}

// find lists the citation marks of text, in order: those outside code,
// not a link and not a defined reference, with at least one known number.
function find(text: string, known: (n: number) => boolean): Mark[] {
  const defined = new Set<number>()
  for (const m of text.matchAll(DEF)) defined.add(Number(m[1]))
  const out: Mark[] = []
  for (const [from, to] of prose(text)) {
    for (const m of text.slice(from, to).matchAll(MARK)) {
      const s = from + m.index, e = s + m[0].length
      // A link "[3](...)"; a definition "[3]: ..." (only where a line
      // starts: "page 2 [1]: ..." in a sentence is a citation); escaped.
      if (text[e] === '(' || (text[e] === ':' && /^ {0,3}$/.test(text.slice(text.lastIndexOf('\n', s - 1) + 1, s))) || text[s - 1] === '\\') continue
      const nums = m[1].split(',').map((f) => Number(f.trim()))
      if (!nums.some(known) || (nums.length === 1 && defined.has(nums[0]))) continue
      out.push({ start: s, end: e, nums })
    }
  }
  return out
}

// prose is the text's stretches outside code: fenced blocks (to their
// closing fence, or the end) and inline code spans are left out.
function prose(text: string): [number, number][] {
  const out: [number, number][] = []
  let from = 0
  let fence = ''
  for (let pos = 0; pos <= text.length;) {
    let end = text.indexOf('\n', pos)
    if (end < 0) end = text.length
    const line = text.slice(pos, end)
    const m = FENCE.exec(line)
    if (m) {
      if (!fence) {
        out.push(...inline(text, from, pos))
        fence = m[1]
      } else if (m[1][0] === fence[0] && m[1].length >= fence.length && !line.slice(m[0].length).trim()) {
        fence = ''
        from = end
      }
    }
    pos = end + 1
  }
  if (!fence) out.push(...inline(text, from, text.length))
  return out
}

// inline splits text[from, to) around its inline code spans: a run of
// backticks to the next run of the same length.
function inline(text: string, from: number, to: number): [number, number][] {
  const out: [number, number][] = []
  let start = from
  for (let i = from; i < to;) {
    if (text[i] !== '`') { i++; continue }
    const n = ticks(text, i, to)
    let close = -1
    for (let j = i + n; j < to;) {
      if (text[j] !== '`') { j++; continue }
      const k = ticks(text, j, to)
      if (k === n) { close = j + k; break }
      j += k
    }
    if (close < 0) { i += n; continue }
    out.push([start, i])
    start = i = close
  }
  out.push([start, to])
  return out
}

// ticks is how many backticks start at i.
function ticks(text: string, i: number, to: number): number {
  let n = 0
  while (i + n < to && text[i + n] === '`') n++
  return n
}

/**
 * references is an answer's sources as plain text, for Copy answer: a
 * "Sources" line, then one numbered line per source in the answer's
 * numbers ("[1] Title, place <address>"), each address whole (Hearth's
 * own made absolute with origin), so the copy opens its sources wherever
 * it is pasted. Saved files list them the same way, as Markdown
 * (internal/copilot/tools/documents, Compose). Empty without sources.
 */
export function references(shown: ChatSource[], origin: string): string {
  if (!shown.length) return ''
  const line = (s: ChatSource) => {
    const at = !s.link ? '' : external(s.link) ? s.link : origin + s.link
    return `[${s.n}] ${s.title}${s.detail ? ', ' + s.detail : ''}${at ? ' <' + at + '>' : ''}`
  }
  return 'Sources\n' + shown.map(line).join('\n')
}
