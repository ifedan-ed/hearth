// The table bar's actions (TableBar.tsx): rows and columns added and
// deleted at the caret, and the table deleted, each one ProseMirror
// command, so one transaction, so one step of Undo.
//
// They are prosemirror-tables' own commands with two things added, both
// so that what the editor shows is what the page's file says
// (docs/notes-syntax/README.md, "Tables"; the file is a GitHub table: its
// first row is the headings, every other row cells):
//   - Deleting the only row or the only column deletes the table (the
//     library refuses instead; a table with no row or column cannot be
//     written, and Google Docs and Apple Notes do the same).
//   - After a row is added or deleted, the first row is made of heading
//     cells and no later row is made of headings only. The library copies
//     the row a new one is added beside, so a row added above the headings
//     came out as cells over a heading row, and deleting the heading row
//     left cells on top: the file would read both differently after a
//     reload.
// The shared cases in tableops.cases.json hold each action from the
// Markdown in to the Markdown saved: tableops.test.ts runs the commands,
// internal/notes/doc's TestTableActions saves their result.
import { Selection, type Command, type EditorState, type Transaction } from '@tiptap/pm/state'
import {
  addColumnAfter, addColumnBefore, addRowAfter, addRowBefore, deleteColumn, deleteRow, deleteTable,
  isInTable, selectedRect, tableNodeTypes,
} from '@tiptap/pm/tables'

export type TableAction = 'rowAbove' | 'rowBelow' | 'columnLeft' | 'columnRight' | 'deleteRow' | 'deleteColumn' | 'deleteTable'

const base: Record<TableAction, Command> = {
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
    let tr: Transaction | null = null
    if (!base[act](state, (t) => { tr = t })) return false
    const done = tr as Transaction | null
    if (!done) return false
    // The table starts where it did: every action but deleteTable changes
    // only what is inside it.
    if (act !== 'deleteTable') {
      headingsAsFile(done, rect.tableStart - 1)
      keepCaretIn(done, rect.tableStart - 1)
    }
    dispatch(done.scrollIntoView())
    return true
  }
}

// headingsAsFile makes the table at pos read as its file will: the first
// row heading cells, and a later row of headings only plain cells. A
// heading cell in a row that also has plain ones (a table pasted with a
// heading column) is left as it is: only a whole row is the file's.
function headingsAsFile(tr: Transaction, pos: number) {
  const table = tr.doc.nodeAt(pos)
  if (!table) return
  const types = tableNodeTypes(table.type.schema)
  let rowPos = pos + 1
  table.forEach((row, _, i) => {
    let allHeads = true
    row.forEach((c) => { if (c.type !== types.header_cell) allHeads = false })
    const want = i === 0 ? types.header_cell : allHeads ? types.cell : null
    if (want) {
      let cellPos = rowPos + 1
      row.forEach((c) => {
        // The same size: setting the type moves nothing after it.
        if (c.type !== want) tr.setNodeMarkup(cellPos, want, c.attrs, c.marks)
        cellPos += c.nodeSize
      })
    }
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
