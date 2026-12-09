// The table bar's actions (tableops.ts) on the editor's own schema, case
// by case from tableops.cases.json: a table as the server reads it from
// the case's Markdown (the first row headings, every cell a paragraph),
// the caret in one cell, the action, and the table it leaves, each cell
// named by where it came from. internal/notes/doc's TestTableActions
// saves the same results and checks the Markdown written.
import { describe, expect, it } from 'vitest'
import { getSchema } from '@tiptap/core'
import { Node as PMNode } from '@tiptap/pm/model'
import { EditorState, TextSelection } from '@tiptap/pm/state'
import { extensionsFor } from './extensions'
import { inTable, tableAction, type TableAction } from './tableops'
import cases from './tableops.cases.json'

type Case = { name: string; size: number[]; caret: number[]; action: string; after: string[][] | null }

const schema = getSchema(extensionsFor(null))

// start is a page with a paragraph, a table of rows x cols cells, each
// holding "r c", and a paragraph; the caret at the start of cell `at`.
function start(rows: number, cols: number, at: [number, number]) {
  const cell = (r: number, c: number) => ({ type: r === 0 ? 'tableHeader' : 'tableCell', content: [{ type: 'paragraph', content: [{ type: 'text', text: `${r} ${c}` }] }] })
  const json = {
    type: 'doc',
    content: [
      { type: 'paragraph', content: [{ type: 'text', text: 'Before' }] },
      { type: 'table', content: Array.from({ length: rows }, (_, r) => ({ type: 'tableRow', content: Array.from({ length: cols }, (_, c) => cell(r, c)) })) },
      { type: 'paragraph', content: [{ type: 'text', text: 'After' }] },
    ],
  }
  const doc = PMNode.fromJSON(schema, json)
  let pos = -1
  doc.descendants((n, p) => {
    if (pos < 0 && n.isText && n.text === `${at[0]} ${at[1]}`) pos = p
    return pos < 0
  })
  return EditorState.create({ doc, selection: TextSelection.create(doc, pos) })
}

// read is the table's cells by their text, and whether its rows are as
// the file says: the first headings, the others cells.
function read(state: EditorState) {
  const table = state.doc.children.find((n) => n.type.name === 'table')
  if (!table) return { cells: null, asFile: true }
  const cells: string[][] = []
  let asFile = true
  table.forEach((row, _, r) => {
    const line: string[] = []
    row.forEach((c) => {
      line.push(c.textContent)
      if (c.type.name !== (r === 0 ? 'tableHeader' : 'tableCell')) asFile = false
    })
    cells.push(line)
  })
  return { cells, asFile }
}

describe('the table bar', () => {
  for (const c of cases.cases as Case[]) {
    it(c.name, () => {
      let state = start(c.size[0], c.size[1], [c.caret[0], c.caret[1]])
      const ok = tableAction(c.action as TableAction)(state, (tr) => { state = state.apply(tr) })
      expect(ok).toBe(true)
      state.doc.check()
      const got = read(state)
      expect(got.cells).toEqual(c.after)
      expect(got.asFile, 'the first row headings, the others cells').toBe(true)
      // The caret stays in the table while there is one, so the bar stays
      // and the next press works on the same place.
      expect(inTable(state)).toBe(c.after !== null)
      // The page around the table is untouched.
      expect(state.doc.firstChild?.textContent).toBe('Before')
    })
  }

  it('does nothing outside a table', () => {
    let state = start(2, 2, [0, 0])
    state = state.apply(state.tr.setSelection(TextSelection.create(state.doc, 1)))
    expect(inTable(state)).toBe(false)
    for (const a of ['rowAbove', 'rowBelow', 'columnLeft', 'columnRight', 'deleteRow', 'deleteColumn', 'deleteTable'] as TableAction[]) {
      expect(tableAction(a)(state, () => { throw new Error('dispatched') })).toBe(false)
    }
  })

  it('is one transaction an action, so one step of Undo', () => {
    let state = start(3, 2, [1, 0])
    let steps = 0
    tableAction('rowAbove')(state, (tr) => { steps++; state = state.apply(tr) })
    expect(steps).toBe(1)
  })
})
