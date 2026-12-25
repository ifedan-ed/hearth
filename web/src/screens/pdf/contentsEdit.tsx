// Changing a PDF's contents (its outline): an entry added at the page in
// view, and each entry renamed, moved up, down, in and out, pointed at
// another page or deleted. Every change is an Edit the toolbar's Undo
// takes back (internal/pdfops more.go, op bookmark). The Contents panel
// shows this list while editing (ContentsPanel.tsx), and the Document
// panel the add field alone for a PDF with no contents yet.
import { useState } from 'react'
import { Button, IconButton } from '../../ui/ui'
import type { Bookmark, PDFOp } from './api'

// Send sends a change, named for the button that shows it busy.
export type Send = (what: string, ops: PDFOp[]) => Promise<boolean>

// AddEntry adds an entry pointing at the page in view.
export function AddEntry({ page, busy, onAdd }: { page: number; busy: boolean; onAdd: (title: string) => Promise<boolean> }) {
  const [title, setTitle] = useState('')
  return (
    <form className="pdf-row pdf-wide" onSubmit={async (e) => { e.preventDefault(); if (title.trim() && (await onAdd(title.trim()))) setTitle('') }}>
      <input className="pdf-input" aria-label={`New contents entry at page ${page}`} placeholder={`Entry for page ${page}`} value={title} maxLength={500} onChange={(e) => setTitle(e.target.value)} />
      <Button type="submit" icon="plus" disabled={!title.trim()} busy={busy}>Add</Button>
    </form>
  )
}

// addOp is the change that adds an entry at a page.
export const addOp = (title: string, page: number): PDFOp => ({ op: 'bookmark', action: 'add', text: title, page })

// EntryList is the outline as the server reads it, each entry with its
// actions behind its own button, so the list stays a list.
export function EntryList({ marks, page, go, send }: { marks: Bookmark[]; page: number; go: (p: number | null) => void; send: Send }) {
  return (
    <ul className="pdf-outline" role="tree" aria-label="Contents">
      {marks.map((b, i) => <EntryRow key={keyOf(b)} b={b} siblings={marks.length} index={i} page={page} go={go} send={send} />)}
    </ul>
  )
}

// An entry is known by its place and its title: one that moved up to
// another's place would show that one's title in its Rename.
const keyOf = (b: Bookmark) => `${b.path.join('.')} ${b.title}`

function EntryRow({ b, index, siblings, page, go, send }: { b: Bookmark; index: number; siblings: number; page: number; go: (p: number | null) => void; send: Send }) {
  const [acting, setActing] = useState(false)
  const [title, setTitle] = useState(b.title)
  const pos = b.path[b.path.length - 1]
  const parent = b.path.slice(0, -1)
  const act = async (ops: PDFOp[]) => { if (await send('mark', ops)) setActing(false) }
  const move = (to: number[], position?: number) => act([{ op: 'bookmark', action: 'move', path: b.path, parent: to, at: position }])
  return (
    <li role="treeitem" aria-expanded={b.children.length ? true : undefined} aria-selected={false}>
      <div className="pdf-outline-row">
        <button type="button" className="pdf-outline-title" onClick={() => go(b.page)}>
          <span>{b.title || 'Untitled'}</span>{b.page && <small className="muted">{b.page}</small>}
        </button>
        <IconButton icon="more" label={`Change ${b.title}`} aria-expanded={acting} onClick={() => setActing(!acting)} />
      </div>
      {acting && (
        <div className="pdf-outline-acts stack">
          <form className="pdf-row" onSubmit={(e) => { e.preventDefault(); if (title.trim()) void act([{ op: 'bookmark', action: 'rename', path: b.path, text: title.trim() }]) }}>
            <input className="pdf-input" aria-label="Title" value={title} maxLength={500} onChange={(e) => setTitle(e.target.value)} />
            <Button type="submit" disabled={!title.trim() || title === b.title}>Rename</Button>
          </form>
          <div className="pdf-row wrap">
            <IconButton icon="arrowUp" label="Move up" disabled={index === 0} onClick={() => void move(parent, pos - 1)} />
            <IconButton icon="arrowDown" label="Move down" disabled={index === siblings - 1} onClick={() => void move(parent, pos + 1)} />
            <IconButton icon="indent" label="Under the one above" disabled={index === 0} onClick={() => void move([...parent, pos - 1])} />
            <IconButton icon="outdent" label="Out one level" disabled={parent.length === 0} onClick={() => void move(parent.slice(0, -1), parent[parent.length - 1] + 1)} />
            <Button onClick={() => void act([{ op: 'bookmark', action: 'page', path: b.path, page }])} disabled={b.page === page}>To page {page}</Button>
            <IconButton icon="trash" label="Delete" onClick={() => void act([{ op: 'bookmark', action: 'delete', path: b.path }])} />
          </div>
        </div>
      )}
      {b.children.length > 0 && (
        <ul role="group">
          {b.children.map((c, i) => <EntryRow key={keyOf(c)} b={c} index={i} siblings={b.children.length} page={page} go={go} send={send} />)}
        </ul>
      )}
    </li>
  )
}
