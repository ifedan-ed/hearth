// Edit: the one Edit mode's panel (docs/decisions.md, "One Edit mode").
// While it is open, a click on the page's text edits it in place
// (textedit/), on a picture selects it (moved and resized by its
// handles), on an empty spot adds text there (EditMode.tsx). The panel
// holds what a click cannot: Add a picture, the selected picture's
// actions, and find and replace across the document. On a phone it is
// the sheet at the foot of the screen, and new text is typed here.
import { useEffect, useRef, useState } from 'react'
import { Button, ErrorText, Field } from '../../ui/ui'
import { PickFiles } from '../files/pick'
import { folderOf, pdfApi } from './api'
import type { EditMode, NewText } from './EditMode'
import { isPicture } from './Pick'
import { cssFamily } from './pictures'
import { PanelHead, type PanelProps } from './Workspace'

export default function EditPanel({ info, page, mode, setMode, apply, editMode, onClose }: PanelProps) {
  const [find, setFind] = useState('')
  const [replace, setReplace] = useState('')
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  // Which file picker is open: a picture to add, or one to replace with.
  const [picking, setPicking] = useState<'add' | 'replace' | null>(null)
  useEffect(() => {
    if (mode !== 'edit') void setMode('edit')
  }, [])
  const sel = editMode.selected
  const t = editMode.newText
  const a = editMode.actions
  return (
    <div className="pdf-panel-body">
      <PanelHead title="Edit" onClose={onClose} />
      {info.readOnlyReason && <p className="pdf-note">{info.readOnlyReason}</p>}
      {t && editMode.phone && <PhoneText t={t} editMode={editMode} />}
      {sel && (
        <section aria-label={`Picture ${sel.pic.image}`}>
          <h3>Picture {sel.pic.image}</h3>
          {sel.crop ? (
            <div className="pdf-actions-grid">
              <Button kind="primary" icon="check" onClick={a.applyCrop}>Apply crop</Button>
              <Button icon="x" onClick={a.cancelCrop}>Cancel</Button>
            </div>
          ) : (
            <div className="pdf-actions-grid">
              <Button icon="image" disabled={sel.saving} onClick={() => setPicking('replace')}>Replace</Button>
              <Button icon="crop" disabled={sel.saving} onClick={a.startCrop}>Crop</Button>
              {sel.pic.has_editor_crop && <Button icon="crop" disabled={sel.saving} onClick={() => void a.removeCrop()}>Uncrop</Button>}
              <Button icon="rotate" disabled={sel.saving} onClick={() => void a.turn()}>Turn right</Button>
              <Button icon="flipH" disabled={sel.saving} onClick={() => void a.flip()}>Flip</Button>
              <Button icon="trash" disabled={sel.saving} onClick={() => void a.remove()}>Delete</Button>
            </div>
          )}
        </section>
      )}
      {!sel && !(t && editMode.phone) && (
        <div className="actions start">
          <Button icon="image" onClick={() => setPicking('add')}>Add a picture</Button>
        </div>
      )}
      <h3>Find and replace</h3>
      <form className="stack" onSubmit={async (e) => {
        e.preventDefault()
        setBusy(true)
        setError(null)
        await apply((etag, agreed) => pdfApi.edit(info.id, etag, [{ op: 'replace', find, text: replace }], agreed)).catch(setError)
        setBusy(false)
      }}>
        <Field label="Find" value={find} onChange={(e) => setFind(e.target.value)} />
        <Field label="Replace with" value={replace} onChange={(e) => setReplace(e.target.value)} />
        <ErrorText error={error} />
        <Button kind="primary" type="submit" busy={busy} disabled={!find}>Replace all</Button>
      </form>
      {picking && (
        <PickFiles title={picking === 'add' ? 'Picture to add' : 'Replace with'} action={picking === 'add' ? 'Add' : 'Replace'} accept={isPicture}
          start={folderOf(info.path)} onClose={() => setPicking(null)}
          onPick={([it]) => {
            setPicking(null)
            if (picking === 'add') void a.addPicture(page, it.id)
            else void a.replace(it.id)
          }} />
      )}
    </div>
  )
}

// PhoneText is new text typed in the sheet on a phone: the page's own
// field would be the page's small size, and the keyboard would cover it.
// (On a computer the field is on the page, where the text will be.)
function PhoneText({ t, editMode }: { t: NewText; editMode: EditMode }) {
  const field = useRef<HTMLTextAreaElement>(null)
  useEffect(() => { field.current?.focus({ preventScroll: true }) }, [])
  return (
    <form className="stack" aria-label={`New text on page ${t.page}`} onSubmit={(e) => { e.preventDefault(); void editMode.commitText() }}>
      <label className="pdf-label">
        <span>New text</span>
        <textarea ref={field} className="pdf-newtext-sheet" rows={2} value={t.text} style={{ fontFamily: cssFamily[t.style.font] }}
          onChange={(e) => editMode.setNewText((n) => (n ? { ...n, text: e.target.value } : n))} />
      </label>
      <div className="actions">
        <Button kind="ghost" onClick={() => editMode.setNewText(null)}>Cancel</Button>
        <Button kind="primary" type="submit" disabled={!t.text.trim()}>Add</Button>
      </div>
    </form>
  )
}
