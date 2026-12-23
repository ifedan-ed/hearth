// Notes' two small choices, loaded when one is asked for: a notebook's or
// section's colour, and the section a page goes to.
import { useState } from 'react'
import { ApiError } from '../../api/client'
import { Icon } from '../../ui/icons'
import { Button, Dialog, ErrorText, toast } from '../../ui/ui'
import type { Notebook } from './napi'

const palette = ['', '#0070ad', '#2e7d32', '#c62828', '#6a1b9a', '#ef6c00', '#00838f', '#5d4037']

export function ColourDialog({ color, onPick, onClose }: { color: string; onPick: (color: string) => Promise<void>; onClose: () => void }) {
  return (
    <Dialog open title="Colour" onClose={onClose}>
      <div className="note-colors" role="radiogroup" aria-label="Colour">
        {palette.map((c) => (
          <button key={c || 'none'} type="button" role="radio" aria-checked={color === c} aria-label={c || 'No colour'} className="note-color"
            style={{ background: c || 'var(--surface-3)' }} onClick={async () => {
              try {
                await onPick(c)
                onClose()
              } catch (e) {
                toast(e instanceof ApiError ? e.message : 'Could not change it')
              }
            }} />
        ))}
      </div>
    </Dialog>
  )
}

// SectionPicker lists every section one may add pages to.
export function SectionPicker({ books, title, action, onPick, onClose }: { books: Notebook[]; title: string; action: string; onPick: (id: number) => Promise<void>; onClose: () => void }) {
  const [sel, setSel] = useState(0)
  const [error, setError] = useState<unknown>(null)
  return (
    <Dialog open title={title} onClose={onClose}>
      <div className="note-picker" role="listbox" aria-label="Sections">
        {books.filter((b) => b.canEdit).map((b) => (
          <div key={b.id}>
            <div className="note-picker-book"><Icon name="notebook" size={18} /> {b.name}</div>
            {b.sections.map((s) => (
              <button key={s.id} type="button" role="option" aria-selected={sel === s.id} className={sel === s.id ? 'on' : ''} onClick={() => setSel(s.id)}>{s.name}</button>
            ))}
          </div>
        ))}
      </div>
      <ErrorText error={error} />
      <div className="actions">
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="primary" disabled={!sel} onClick={async () => {
          try {
            await onPick(sel)
            onClose()
          } catch (e) {
            setError(e)
          }
        }}>{action}</Button>
      </div>
    </Dialog>
  )
}
