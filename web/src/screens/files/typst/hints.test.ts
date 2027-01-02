import { CompletionContext } from '@codemirror/autocomplete'
import { EditorState } from '@codemirror/state'
import { expect, test } from 'vitest'
import { complete } from './hints'

const source = complete({ keys: async () => [], files: async () => [] })
// offered are the names the editor offers at the end of a text.
const offered = async (doc: string) =>
  (await source(new CompletionContext(EditorState.create({ doc }), doc.length, false)))?.options.map((o) => o.label) ?? []

test('after # only names typst knows there are offered', async () => {
  const names = await offered('#')
  for (const n of ['line', 'raw', 'bool', 'range', 'rgb', 'table', 'calc', 'underline']) expect(names, n).toContain(n)
  for (const n of ['abs', 'pow', 'sin', 'frac', 'cell', 'item', 'entry', 'styled', 'sequence', 'counter-update', 'data-cell', 'target', 'hsl']) expect(names, n).not.toContain(n)
})

test('in maths its own names are offered too', async () => {
  const names = await offered('$ fra')
  expect(names).toContain('frac')
  expect(names).not.toContain('styled')
})

test('the parameters are those of the name at the top', async () => {
  expect(await offered('#line(')).toEqual(['start', 'end', 'length', 'angle', 'stroke'])
  expect(await offered('#raw(')).toContain('lang')
  expect(await offered('#image(')).toContain('width')
})

test('plain sentences get no names', async () => {
  for (const text of ['This is ok', 'We ate in', 'He said (it was all', '#text(red)[We must le', 'It costs \\$5 or le']) expect(await offered(text), text).toEqual([])
  for (const text of ['#let x = le', '#{ le', '$ al']) expect((await offered(text)).length, text).toBeGreaterThan(0)
})
