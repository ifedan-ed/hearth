// The highlighter keeps prose as prose: words like "or" and "in" in text
// are not keywords, a #-expression ends where it ends, and statements run
// to their line's end.
import { StringStream } from '@codemirror/language'
import { expect, it } from 'vitest'
import { typst } from './lang'

// tokens runs the tokenizer over src and gives each token's text and style.
function tokens(src: string): [string, string | null][] {
  type Parser = { startState: (n: number) => unknown; token: (s: StringStream, st: unknown) => string | null; blankLine?: (st: unknown) => void }
  // The tokenizer CodeMirror runs (a field its type keeps to itself).
  const p = (typst as unknown as { streamParser: Parser }).streamParser
  const st = p.startState(2)
  const out: [string, string | null][] = []
  for (const line of src.split('\n')) {
    if (!line) { p.blankLine?.(st); continue }
    const s = new StringStream(line, 2, 2)
    while (!s.eol()) {
      const style = p.token(s, st)
      out.push([s.current(), style])
      s.start = s.pos
    }
  }
  return out
}

const style = (ts: [string, string | null][], word: string) => ts.filter(([t]) => t.trim() === word).map(([, s]) => s)

it('keeps words in text as text', () => {
  const ts = tokens('#set page(paper: "a4",\n  footer: context { if true [x] })\n= Title\nText with #emph[one] or two, and in it none.\n#let x = (a: 1)\nMore or less.')
  // Prose runs are plain, whole.
  expect(ts.find(([t]) => t.includes('or two, and in it none.'))?.[1]).toBeNull()
  expect(ts.find(([t]) => t.includes('More or less.'))?.[1]).toBeNull()
  expect(style(ts, 'emph')).toEqual(['function'])
  expect(style(ts, 'one')).toEqual([null])
  expect(style(ts, 'set')).toEqual(['keyword'])
  expect(style(ts, 'let')).toEqual(['keyword'])
  expect(style(ts, '"a4"')).toEqual(['string'])
  expect(ts.find(([t]) => t.startsWith('= Title'))?.[1]).toBe('heading')
})
