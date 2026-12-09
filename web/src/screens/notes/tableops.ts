// The table bar's actions (TableBar.tsx): rows and columns added and
// deleted at the caret, the caret's column aligned, and the table
// deleted, each one ProseMirror command, so one transaction, so one step
// of Undo.
//
// They are prosemirror-tables' own commands with three things added, all
// so that what the editor shows is what the page's file says
// (docs/notes-syntax/README.md, "Tables"; the file is a GitHub table: its
// first row is the headings, every other row cells, and the delimiter
// row's colons each column's alignment):
//   - Deleting the only row or the only column deletes the table (the
//     library refuses instead; a table with no row or column cannot be
//     written, and Google Docs and Apple Notes do the same).
//   - After a row is added or deleted, the first row is made of heading
//     cells and no later row is made of headings only. The library copies
//     the row a new one is added beside, so a row added above the headings
//     came out as cells over a heading row, and deleting the heading row
//     left cells on top: the file would read both differently after a
//     reload.
//   - Every cell carries its column's alignment (the cell's align
//     attribute, which draws it): the library makes new cells with none,
//     so a new row takes its columns' and a new column has none, and the
//     columns kept keep theirs.
// The shared cases in tableops.cases.json hold each action from the
// Markdown in to the Markdown saved: tableops.test.ts runs the commands,
// internal/notes/doc's TestTableActions saves their result.
import { Selection, type Command, type EditorState, type Transaction } from '@tiptap/pm/state'
import {
  addColumnAfter, addColumnBefore, addRowAfter, addRowBefore, deleteColumn, deleteRow, deleteTable,
  isInTable, selectedRect, tableNodeTypes, TableMap,
} from '@tiptap/pm/tables'
import type { Node as PMNode } from '@tiptap/pm/model'

export type Align = 'left' | 'center' | 'right'
export type TableAction = 'rowAbove' | 'rowBelow' | 'columnLeft' | 'columnRight' | 'deleteRow' | 'deleteColumn' | 'deleteTable'
  | 'alignLeft' | 'alignCenter' | 'alignRight'

// actionAlign is the alignment an action sets (the bar shows it pressed).
export const actionAlign: Partial<Record<TableAction, Align>> = { alignLeft: 'left', alignCenter: 'center', alignRight: 'right' }

const base: Partial<Record<TableAction, Command>> = {
  rowAbove: addRowBefore,
  rowBelow: addRowAfter,
  columnLeft: addColumnBefore,
  columnRight: addColumnAfter,
  deleteRow,
  deleteColumn,
  deleteTable,
}

// tableAction is the command for one action at the selection: false
// (nothing done) when the selection is not in a table.
export function tableAction(action: TableAction): Command {
  return (state, dispatch) => {
    if (!isInTable(state)) return false
    const rect = selectedRect(state)
    const all = action === 'deleteRow' ? rect.top === 0 && rect.bottom === rect.map.height
      : action === 'deleteColumn' ? rect.left === 0 && rect.right === rect.map.width : false
    const act = all ? 'deleteTable' : action
    if (!dispatch) return true
    // The columns' alignment as it will be: added columns none, deleted
    // ones gone, the selected ones set (or cleared when pressed again).
    const cols = columnAligns(rect.table, rect.map)
    const to = actionAlign[act]
    if (act === 'columnLeft' || act === 'columnRight') cols.splice(act === 'columnLeft' ? rect.left : rect.right, 0, null)
    else if (act === 'deleteColumn') cols.splice(rect.left, rect.right - rect.left)
    else if (to) {
      const set = cols.slice(rect.left, rect.right).every((a) => a === to) ? null : to
      cols.fill(set, rect.left, rect.right)
    }
    let tr: Transaction | null = to ? state.tr : null
    if (!tr && !base[act]?.(state, (t) => { tr = t })) return false
    const done = tr as Transaction | null
    if (!done) return false
    // The table starts where it did: every action but deleteTable changes
    // only what is inside it.
    if (act !== 'deleteTable') {
      asFile(done, rect.tableStart - 1, cols)
      keepCaretIn(done, rect.tableStart - 1)
    }
    dispatch(done.scrollIntoView())
    return true
  }
}

// columnAligns is each column's alignment: its cell in the first row's
// (the file's delimiter row follows the headings' columns).
function columnAligns(table: PMNode, map: TableMap): (Align | null)[] {
  return Array.from({ length: map.width }, (_, c) => table.nodeAt(map.map[c])?.attrs.align ?? null)
}

// columnAlign is the alignment of the caret's column, or of the selected
// columns when they share one (the table bar shows it pressed).
export function columnAlign(state: EditorState): Align | null {
  if (!isInTable(state)) return null
  const rect = selectedRect(state)
  const cols = columnAligns(rect.table, rect.map).slice(rect.left, rect.right)
  return cols.every((a) => a === cols[0]) ? cols[0] : null
}

// asFile makes the table at pos read as its file will: the first row
// heading cells, a later row of headings only plain cells, and each cell
// its column's alignment (cols, by the column the cell starts in). A
// heading cell in a row that also has plain ones (a table pasted with a
// heading column) is left as it is: only a whole row is the file's.
function asFile(tr: Transaction, pos: number, cols: (Align | null)[]) {
  const table = tr.doc.nodeAt(pos)
  if (!table) return
  const types = tableNodeTypes(table.type.schema)
  const map = TableMap.get(table)
  let rowPos = pos + 1
  table.forEach((row, _, i) => {
    let allHeads = true
    row.forEach((c) => { if (c.type !== types.header_cell) allHeads = false })
    const want = i === 0 ? types.header_cell : allHeads ? types.cell : null
    let cellPos = rowPos + 1
    row.forEach((c) => {
      const type = want ?? c.type
      const align = cols[map.findCell(cellPos - pos - 1).left] ?? null
      // The same size: setting the type or attributes moves nothing after it.
      if (c.type !== type || c.attrs.align !== align) tr.setNodeMarkup(cellPos, type, { ...c.attrs, align }, c.marks)
      cellPos += c.nodeSize
    })
    rowPos += row.nodeSize
  })
}

// keepCaretIn keeps the caret in the table at pos: deleting its last row
// left the caret in the paragraph after it, and the bar went with it.
function keepCaretIn(tr: Transaction, pos: number) {
  const table = tr.doc.nodeAt(pos)
  if (!table) return
  const end = pos + table.nodeSize
  if (tr.selection.from > pos && tr.selection.to < end) return
  // The end of the last cell.
  tr.setSelection(Selection.near(tr.doc.resolve(end - 1), -1))
}

// inTable: the selection is in a table (the bar shows).
export const inTable = (state: EditorState) => isInTable(state)
