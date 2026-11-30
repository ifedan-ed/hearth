// Import notes from another app: an export file, or (Nextcloud Notes) a
// folder already in Files. Each import makes new notebooks; nothing that
// is there is changed. The upload shows its progress, then the reading
// step; the dialog ends on what was imported and what could not be.
import { useEffect, useState, type FormEvent } from 'react'
import { Button, Dialog, ErrorText, Field } from '../../ui/ui'
import { napi, type Imported } from './napi'
import './import.css'

const kinds = [
  { id: 'joplin', name: 'Joplin (.jex)', accept: '.jex', file: true },
  { id: 'evernote', name: 'Evernote (.enex)', accept: '.enex', file: true },
  { id: 'onenote', name: 'OneNote (.onepkg, .one, .zip, .mht)', accept: '.onepkg,.one,.zip,.mht,.mhtml', file: true },
  { id: 'markdown', name: 'Markdown or Nextcloud Notes (.zip)', accept: '.zip', file: true },
  { id: 'folder', name: 'Nextcloud Notes folder in Files', accept: '', file: false },
] as const

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`

export function ImportDialog({ open, onClose, onDone }: { open: boolean; onClose: () => void; onDone?: (r: Imported) => void }) {
  const [kind, setKind] = useState<(typeof kinds)[number]['id']>('joplin')
  const [file, setFile] = useState<File | null>(null)
  const [name, setName] = useState('')
  const [folder, setFolder] = useState('/Notes')
  const [busy, setBusy] = useState(false)
  const [sent, setSent] = useState(0)
  const [error, setError] = useState<unknown>(null)
  const [result, setResult] = useState<Imported | null>(null)
  useEffect(() => { if (open) { setFile(null); setError(null); setBusy(false); setResult(null); setSent(0) } }, [open])
  const k = kinds.find((x) => x.id === kind)!
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    setSent(0)
    try {
      const fallback = file ? file.name.replace(/\.[^.]+$/, '') : 'Imported'
      const r = k.file ? await napi.importFile(kind, name.trim() || fallback, file!, setSent) : await napi.importFolder(folder, name.trim() || 'Nextcloud Notes')
      onDone?.(r)
      setResult(r)
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  if (result) {
    return (
      <Dialog open={open} title="Import notes" onClose={onClose}>
        <div className="stack note-import-result">
          <p role="status">Imported {plural(result.pages, 'page', 'pages')} in {plural(result.sections, 'section', 'sections')}</p>
          {result.skipped.length > 0 && (
            <section className="stack" aria-label="Not imported">
              <h3>Not imported</h3>
              <ul>{result.skipped.map((s, i) => <li key={i}>{s}</li>)}</ul>
            </section>
          )}
          <div className="actions">
            <Button kind="primary" onClick={onClose}>Done</Button>
          </div>
        </div>
      </Dialog>
    )
  }
  const uploading = busy && file !== null && sent < file.size
  return (
    <Dialog open={open} title="Import notes" onClose={onClose}>
      <form className="stack" onSubmit={submit}>
        <label className="field">
          <span>From</span>
          <select value={kind} onChange={(e) => { setKind(e.target.value as typeof kind); setFile(null) }} aria-label="From" disabled={busy}>
            {kinds.map((x) => <option key={x.id} value={x.id}>{x.name}</option>)}
          </select>
        </label>
        {k.file ? (
          <label className="field">
            <span>Export file</span>
            <input type="file" accept={k.accept} required disabled={busy} onChange={(e) => setFile(e.target.files?.[0] ?? null)} aria-label="Export file" />
          </label>
        ) : (
          <Field label="Folder" value={folder} onChange={(e) => setFolder(e.target.value)} required disabled={busy} />
        )}
        {kind !== 'joplin' && <Field label="Notebook name" value={name} onChange={(e) => setName(e.target.value)} placeholder={file ? file.name.replace(/\.[^.]+$/, '') : 'Imported'} maxLength={120} disabled={busy} />}
        {busy && file && (
          <div className="note-import-progress">
            {/* While the server reads the file there is no measure: the bar runs without a value. */}
            <progress max={file.size || 1} value={uploading ? sent : undefined} aria-label={uploading ? 'Uploading' : 'Importing'} />
            <span className="muted">{uploading ? `Uploading ${Math.floor((sent / (file.size || 1)) * 100)}%` : 'Importing'}</span>
          </div>
        )}
        <ErrorText error={error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy} disabled={k.file && !file}>Import</Button>
        </div>
      </form>
    </Dialog>
  )
}
