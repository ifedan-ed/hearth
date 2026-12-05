// The diagnostics' underlines (diagmarks.ts): a problem typst reports at a
// point gets an underline of one character, never an empty one, which
// CodeMirror refuses by throwing and which took the editor down when a
// "#" was typed at the end of the text.
import { EditorState } from '@codemirror/state'
import type { DecorationSet } from '@codemirror/view'
import { expect, it } from 'vitest'
import { decorate } from './diagmarks'
import type { Diagnostic } from './protocol'

const diag = (line: number, column: number, endLine = line, endColumn = column): Diagnostic =>
  ({ file: '/main.typ', line, column, endLine, endColumn, severity: 'error', message: 'expected expression' })

// marks lists the underlines' places (line tints are points, left out).
function marks(set: DecorationSet): [number, number][] {
  const out: [number, number][] = []
  set.between(0, 1e9, (from, to) => { if (to > from) out.push([from, to]) })
  return out
}

it('underlines a point problem at the end of the text by the character before it', () => {
  // "#" typed at the end: typst says "expected expression" just after it,
  // which is where the document ends.
  const state = EditorState.create({ doc: '= Methods\nWe measured.\n#' })
  const end = state.doc.length
  const set = decorate(state, [diag(3, 2)])
  expect(marks(set)).toEqual([[end - 1, end]])
})

it('underlines a point problem inside the text by the character after it', () => {
  const state = EditorState.create({ doc: '#let = 1\nmore' })
  expect(marks(decorate(state, [diag(1, 6)]))).toEqual([[5, 6]])
})

it('keeps a problem with a stretch as it is', () => {
  const state = EditorState.create({ doc: '#headi\n' })
  expect(marks(decorate(state, [diag(1, 2, 1, 7)]))).toEqual([[1, 6]])
})

it('tints the line alone in an empty document', () => {
  const state = EditorState.create({ doc: '' })
  const set = decorate(state, [diag(1, 1)])
  expect(marks(set)).toEqual([])
  expect(set.size).toBe(1)
})
