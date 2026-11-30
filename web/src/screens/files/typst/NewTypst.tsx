// Files' New menu's new Typst document: a
// name and where to start from (blank, a letter, a report or a CV). The
// templates are plain .typ files (typst/templates in the repository,
// compiled by the server's tests too), ready to fill in.
import { useState, type FormEvent } from 'react'
import type { NewFileDialogProps } from '../../../shell/modules'
import { Button, Dialog, ErrorText, Field } from '../../../ui/ui'
import { filesApi } from '../fapi'
import { join } from '../paths'
import '../../../ui/shared.css'

// The templates' text is its own chunk, fetched when Create is pressed
// (templates.ts): the viewer every .typ file opens in does not carry it.
export const templates = [
  { id: 'blank', label: 'Blank', name: 'Document' },
  { id: 'letter', label: 'Letter', name: 'Letter' },
  { id: 'report', label: 'Report', name: 'Report' },
  { id: 'cv', label: 'CV', name: 'CV' },
] as const

export function NewTypst({ folder, onDone, onClose }: NewFileDialogProps) {
  const [template, setTemplate] = useState<(typeof templates)[number]>(templates[0])
  const [name, setName] = useState<string>(templates[0].name)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const pick = (t: (typeof templates)[number]) => {
    // The name follows the template until the person types their own.
    if (templates.some((x) => x.name === name)) setName(t.name)
    setTemplate(t)
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      const file = name.trim().replace(/\.typ$/i, '') + '.typ'
      const text = (await import('./templates')).templateText[template.id]
      onDone(await filesApi.create(join(folder, file), new Blob([text], { type: 'text/plain' })))
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog open title="New Typst document" onClose={onClose}>
      <form className="stack" onSubmit={submit}>
        <div className="segmented ty-templates" role="radiogroup" aria-label="Template">
          {templates.map((t) => (
            <button key={t.id} type="button" role="radio" aria-checked={t.id === template.id} aria-selected={t.id === template.id} onClick={() => pick(t)}>{t.label}</button>
          ))}
        </div>
        <Field label="Name" value={name} required maxLength={240} autoFocus onChange={(e) => setName(e.target.value)} onFocus={(e) => e.target.select()} />
        <p className="muted">{(name.trim() || template.name).replace(/\.typ$/i, '')}.typ</p>
        <ErrorText error={error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy}>Create</Button>
        </div>
      </form>
    </Dialog>
  )
}
