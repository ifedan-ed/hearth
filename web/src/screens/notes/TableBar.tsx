// The table bar: under the formatting toolbar, only while the caret is in
// a table (as Google Docs and Apple Notes offer a table's actions only
// there), so a table is changed without writing Markdown. Rows and
// columns are added beside the caret's cell or deleted with it, the
// caret's column is aligned left, centre or right (the file's colons;
// the column's alignment shows pressed, and pressing it again clears it),
// and the table can be deleted; each press is one step of Undo
// (tableops.ts makes each one transaction; the co-editing history is cut
// before and after it, so a press is never merged with typing or with the
// next press).
import type { Editor } from '@tiptap/core'
import { useEditorState } from '@tiptap/react'
import { yUndoPluginKey } from '@tiptap/y-tiptap'
import { Icon, type IconName } from '../../ui/icons'
import { actionAlign, columnAlign, tableAction, type TableAction } from './tableops'
import './tablebar.css'

type Item = { action: TableAction; icon: IconName; label: string }

// Rows, columns, the column's alignment, then the table: the groups a
// person looks for.
const groups: Item[][] = [
  [
    { action: 'rowAbove', icon: 'tableRowAbove', label: 'Add row above' },
    { action: 'rowBelow', icon: 'tableRowBelow', label: 'Add row below' },
    { action: 'deleteRow', icon: 'tableRowDelete', label: 'Delete row' },
  ],
  [
    { action: 'columnLeft', icon: 'tableColumnLeft', label: 'Add column left' },
    { action: 'columnRight', icon: 'tableColumnRight', label: 'Add column right' },
    { action: 'deleteColumn', icon: 'tableColumnDelete', label: 'Delete column' },
  ],
  [
    { action: 'alignLeft', icon: 'alignLeft', label: 'Align left' },
    { action: 'alignCenter', icon: 'alignCenter', label: 'Align centre' },
    { action: 'alignRight', icon: 'alignRight', label: 'Align right' },
  ],
  [{ action: 'deleteTable', icon: 'tableDelete', label: 'Delete table' }],
]

// cutHistory ends the co-editing history's current step (Yjs merges
// changes made within half a second into one step of Undo).
function cutHistory(editor: Editor) {
  yUndoPluginKey.getState(editor.state)?.undoManager?.stopCapturing()
}

export function TableBar({ editor }: { editor: Editor }) {
  const align = useEditorState({ editor, selector: ({ editor: e }) => columnAlign(e.state) })
  const run = (action: TableAction) => {
    cutHistory(editor)
    tableAction(action)(editor.state, editor.view.dispatch)
    cutHistory(editor)
    editor.view.focus()
  }
  return (
    <div className="note-tablebar" role="toolbar" aria-label="Table">
      {groups.map((g, i) => (
        <span key={i} className="note-tool-group">
          {g.map((b) => {
            const to = actionAlign[b.action]
            // The press keeps the caret where it is (the toolbar's way):
            // the editor never loses the focus, so on a phone the
            // keyboard stays and the bar does not move.
            return (
              <button key={b.action} type="button" className={`icon-btn${to && to === align ? ' on' : ''}`} aria-label={b.label} title={b.label}
                aria-pressed={to ? to === align : undefined} onMouseDown={(e) => e.preventDefault()} onClick={() => run(b.action)}>
                <Icon name={b.icon} size={20} />
              </button>
            )
          })}
        </span>
      ))}
    </div>
  )
}
