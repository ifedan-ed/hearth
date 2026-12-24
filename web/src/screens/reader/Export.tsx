// Exporting highlights: as a Markdown, CSV or JSON file (made on the
// server, internal/reader marks.go Export), or as a new page in Notes in
// a section one picks. Of one file (file) or of every file (file 0).
import { offered } from '../../lib/boot'
import { useEffect, useState } from 'react'
import { api } from '../../api/client'
import { navigate } from '../../lib/router'
import { Button, Dialog, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { readerApi } from './api'

type Notebook = { id: number; name: string; canEdit: boolean; sections: { id: number; name: string }[] }

export function Export({ file }: { file: number }) {
  const [notes, setNotes] = useState(false)
  return (
    <div className="reader-export" role="group" aria-label="Export highlights">
      <span className="reader-panel-head">Export</span>
      <div className="reader-export-row">
        {(['md', 'csv', 'json'] as const).map((f) => (
          <a key={f} className="btn btn-secondary" href={readerApi.exportUrl(file, f)} download>{f === 'md' ? 'Markdown' : f.toUpperCase()}</a>
        ))}
        {offered('notes') && <Button icon="notes" onClick={() => setNotes(true)}>To Notes</Button>}
      </div>
      {notes && <ToNotes file={file} onClose={() => setNotes(false)} />}
    </div>
  )
}

// ToNotes picks the section the new page goes in.
function ToNotes({ file, onClose }: { file: number; onClose: () => void }) {
  const [books, setBooks] = useState<Notebook[] | null>(null)
  const [section, setSection] = useState(0)
  const load = useAction(async () => {
    const r = await api<{ notebooks: Notebook[] }>('GET', '/notes/notebooks')
    const mine = r.notebooks.filter((n) => n.canEdit && n.sections.length)
    setBooks(mine)
    setSection(mine[0]?.sections[0]?.id ?? 0)
  })
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => { void load.run() }, [])
  const send = useAction(async () => {
    await readerApi.toNotes(file, section)
    toast('Saved in Notes')
    onClose()
  })
  return (
    <Dialog open title="Highlights to Notes" onClose={onClose}>
      <div className="stack">
        {!books && !load.error && <Loading />}
        {books && books.length === 0 && <p className="muted">No notebook to write in</p>}
        {books && books.length > 0 && (
          <div className="field">
            <label htmlFor="reader-notes-section">Section</label>
            <select id="reader-notes-section" value={section} onChange={(e) => setSection(Number(e.target.value))}>
              {books.map((b) => (
                <optgroup key={b.id} label={b.name}>
                  {b.sections.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
                </optgroup>
              ))}
            </select>
          </div>
        )}
        <ErrorText error={load.error || send.error} />
        <div className="actions">
          {books?.length === 0 && <Button onClick={() => navigate('/notes')}>Notes</Button>}
          <Button onClick={onClose}>Cancel</Button>
          <Button kind="primary" busy={send.busy} disabled={!section} onClick={() => void send.run()}>Save</Button>
        </div>
      </div>
    </Dialog>
  )
}
