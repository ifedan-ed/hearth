import { useEffect, useState } from 'react'
import type { Editor } from '@tiptap/core'
import { Button, Dialog } from '../../ui/ui'
import { napi, type PageRef } from './napi'

// LinkDialog finds a page and links to it: the selection becomes the
// link, or the page's title is written as one. The link is made by the
// page's id; the server writes it into the file by name ([[Page]], the
// shortest name that is unique where it is), so the name is always one
// that resolves.
export default function LinkDialog({ editor, self, onClose }: { editor: Editor; self: string; onClose: () => void }) {
  const [q, setQ] = useState('')
  const [hits, setHits] = useState<PageRef[]>([])
  useEffect(() => {
    let live = true
    const t = setTimeout(() => {
      const run = q.trim() ? napi.search(q) : napi.recent()
      void run.then((r) => { if (live) setHits(r.filter((x) => x.id !== self)) }, () => {})
    }, 150)
    return () => { live = false; clearTimeout(t) }
  }, [q, self])
  const pick = (r: PageRef) => {
    const href = 'note:' + r.id
    const { empty } = editor.state.selection
    if (empty) editor.chain().focus().insertContent({ type: 'text', text: r.title, marks: [{ type: 'link', attrs: { href } }] }).insertContent({ type: 'text', text: ' ' }).run()
    else editor.chain().focus().setLink({ href }).run()
    onClose()
  }
  return (
    <Dialog open title="Link to a page" onClose={onClose}>
      <input className="input" autoFocus placeholder="Search pages" aria-label="Search pages" value={q} onChange={(e) => setQ(e.target.value)} />
      <ul className="note-link-hits">
        {hits.map((h) => (
          <li key={h.id}><button type="button" onClick={() => pick(h)}><strong>{h.title}</strong><span className="muted">{h.notebook} › {h.section}</span></button></li>
        ))}
        {hits.length === 0 && <li className="muted">No pages found</li>}
      </ul>
      <div className="actions"><Button onClick={onClose}>Cancel</Button></div>
    </Dialog>
  )
}
