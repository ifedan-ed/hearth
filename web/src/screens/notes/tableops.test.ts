// The table bar's actions (tableops.ts) on the editor's own schema, case
// by case from tableops.cases.json: a table as the server reads it from
// the case's Markdown (the first row headings, every cell a paragraph,
// each its column's alignment), the caret in one cell, the action, and
// the table it leaves, each cell named by where it came from and carrying
// its column's alignment. internal/notes/doc's TestTableActions
// saves the same results and checks the Markdown written.
import { describe, expect, it } from 'vitest'
import { getSchema } from '@tiptap/core'
import { Node as PMNode } from '@tiptap/pm/model'
import { EditorState, TextSelection } from '@tiptap/pm/state'
import { CellSelection, TableMap } from '@tiptap/pm/tables'
import { extensionsFor } from './extensions'
import { columnAlign, inTable, tableAction, type TableAction } from './tableops'
import cases from './tableops.cases.json'

type Case = { name: string; size: number[]; caret: number[]; action: string; align?: string[]; after: string[][] | null; alignAfter?: string[] }

const schema = getSchema(extensionsFor(null))

// start is a page with a paragraph, a table of rows x cols cells, each
// holding "r c" and aligned as its column in align, and a paragraph; the
// caret at the start of cell `at`.
function start(rows: number, cols: number, at: [number, number], align: string[] = []) {
  const cell = (r: number, c: number) => ({ type: r === 0 ? 'tableHeader' : 'tableCell', attrs: { align: align[c] || null }, content: [{ type: 'paragraph', content: [{ type: 'text', text: `${r} ${c}` }] }] })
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

// read is the table's cells by their text, each row's cells' alignment
// ("" for none), and whether its rows are as the file says: the first
// headings, the others cells.
function read(state: EditorState) {
  const table = state.doc.children.find((n) => n.type.name === 'table')
  if (!table) return { cells: null, aligns: null, asFile: true }
  const cells: string[][] = []
  const aligns: string[][] = []
  let asFile = true
  table.forEach((row, _, r) => {
    const line: string[] = []
    const al: string[] = []
    row.forEach((c) => {
      line.push(c.textContent)
      al.push(c.attrs.align ?? '')
      if (c.type.name !== (r === 0 ? 'tableHeader' : 'tableCell')) asFile = false
    })
    cells.push(line)
    aligns.push(al)
  })
  return { cells, aligns, asFile }
}

describe('the table bar', () => {
  for (const c of cases.cases as Case[]) {
    it(c.name, () => {
      let state = start(c.size[0], c.size[1], [c.caret[0], c.caret[1]], c.align)
      const ok = tableAction(c.action as TableAction)(state, (tr) => { state = state.apply(tr) })
      expect(ok).toBe(true)
      state.doc.check()
      const got = read(state)
      expect(got.cells).toEqual(c.after)
      expect(got.asFile, 'the first row headings, the others cells').toBe(true)
      // Every cell carries its column's alignment.
      const want = c.after?.map((row) => row.map((_, j) => c.alignAfter?.[j] ?? ''))
      expect(got.aligns).toEqual(want ?? null)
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
    for (const a of ['rowAbove', 'rowBelow', 'columnLeft', 'columnRight', 'deleteRow', 'deleteColumn', 'deleteTable', 'alignLeft', 'alignCenter', 'alignRight'] as TableAction[]) {
      expect(tableAction(a)(state, () => { throw new Error('dispatched') })).toBe(false)
    }
  })

  it('is one transaction an action, so one step of Undo', () => {
    for (const a of ['rowAbove', 'alignCenter'] as TableAction[]) {
      let state = start(3, 2, [1, 0])
      let steps = 0
      tableAction(a)(state, (tr) => { steps++; state = state.apply(tr) })
      expect(steps).toBe(1)
    }
  })

  it("shows the caret column's alignment, and the selected columns' when they share one", () => {
    const align = ['', 'right', 'right']
    expect(columnAlign(start(3, 3, [2, 1], align))).toBe('right')
    expect(columnAlign(start(3, 3, [2, 0], align))).toBe(null)
    // Cells selected across columns: their cells' positions from the map.
    const across = (from: number, to: number) => {
      const state = start(3, 3, [1, 0], align)
      const inside = state.doc.child(0).nodeSize + 1 // the table's first cell
      const map = TableMap.get(state.doc.child(1))
      const sel = CellSelection.create(state.doc, inside + map.map[3 + from], inside + map.map[3 + to])
      return columnAlign(state.apply(state.tr.setSelection(sel)))
    }
    expect(across(1, 2)).toBe('right')
    expect(across(0, 1)).toBe(null)
  })
})
