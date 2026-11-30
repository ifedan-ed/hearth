// The New menu's new document, spreadsheet and presentation: a name, and
// a shared template when the admins uploaded any of this kind. The file is
// made (blank, in the admins' default format, or from the template) and
// then opens in the editor.
import { useEffect, useState, type FormEvent } from 'react'
import { currentBoot } from '../../lib/boot'
import { useData } from '../../lib/data'
import type { NewFileDialogProps } from '../../shell/modules'
import { Button, Dialog, ErrorText, Field } from '../../ui/ui'
import { officeApi, type Kind } from './api'
import './office.css'

const titles: Record<Kind, string> = { document: 'New document', spreadsheet: 'New spreadsheet', presentation: 'New presentation' }
const names: Record<Kind, string> = { document: 'Document', spreadsheet: 'Spreadsheet', presentation: 'Presentation' }
const ext: Record<Kind, [string, string]> = { document: ['docx', 'odt'], spreadsheet: ['xlsx', 'ods'], presentation: ['pptx', 'odp'] }

function New({ kind, folder, onDone, onClose }: NewFileDialogProps & { kind: Kind }) {
  const [name, setName] = useState(names[kind])
  const [template, setTemplate] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const templates = useData(() => officeApi.templates())
  const mine = (templates.data?.templates ?? []).filter((t) => t.kind === kind)
  const format = currentBoot()?.office?.format === 'odf' ? 1 : 0
  const chosen = mine.find((t) => t.id === template)
  useEffect(() => setError(null), [name, template])
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    try {
      onDone(await officeApi.create(folder, kind, name.trim(), template || undefined))
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog open title={titles[kind]} onClose={onClose}>
      <form className="stack office-new" onSubmit={submit}>
        <Field label="Name" value={name} required maxLength={240} autoFocus onChange={(e) => setName(e.target.value)}
          onFocus={(e) => e.target.select()} />
        {mine.length > 0 && (
          <div className="field">
            <label htmlFor="office-template">Template</label>
            <select id="office-template" value={template} onChange={(e) => setTemplate(Number(e.target.value))}>
              <option value={0}>Blank</option>
              {mine.map((t) => <option key={t.id} value={t.id}>{t.name}</option>)}
            </select>
          </div>
        )}
        <p className="muted">{name.trim() || names[kind]}.{chosen ? chosen.ext : ext[kind][format]}</p>
        <ErrorText error={error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy}>Create</Button>
        </div>
      </form>
    </Dialog>
  )
}

export const NewDocument = (p: NewFileDialogProps) => <New kind="document" {...p} />
export const NewSpreadsheet = (p: NewFileDialogProps) => <New kind="spreadsheet" {...p} />
export const NewPresentation = (p: NewFileDialogProps) => <New kind="presentation" {...p} />
