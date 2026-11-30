// References' dialogs: adding references (by identifiers pasted in bulk,
// from a file another reference manager exported, or by hand), naming a
// collection, and exporting.
import { useRef, useState, type DragEvent } from 'react'
import { Icon } from '../../ui/icons'
import { Button, Dialog, ErrorText, Field, useAction } from '../../ui/ui'
import { RecordEditor } from './RecordEditor'
import { rapi, type Collection, type Imported } from './rapi'

type AddTab = 'ids' | 'file' | 'manual'

export function AddDialog({ lib, collection, tab: first = 'ids', onClose, onDone }: {
  lib: number; collection: number; tab?: AddTab; onClose: () => void; onDone: (added: number[]) => void
}) {
  const [tab, setTab] = useState<AddTab>(first)
  const [result, setResult] = useState<Imported | null>(null)
  return (
    <Dialog open wide title="Add references" onClose={onClose}>
      <div className="ref-tabs" role="tablist">
        {([['ids', 'Identifiers'], ['file', 'Import a file'], ['manual', 'By hand']] as [AddTab, string][]).map(([id, label]) => (
          <button key={id} type="button" role="tab" aria-selected={tab === id} onClick={() => { setTab(id); setResult(null) }}>{label}</button>
        ))}
      </div>
      {result ? <ImportResult result={result} onDone={() => onDone(result.ids)} />
        : tab === 'ids' ? <ByIDs lib={lib} collection={collection} onResult={setResult} />
          : tab === 'file' ? <ByFile lib={lib} collection={collection} onResult={setResult} />
            : <RecordEditor lib={lib} collection={collection} onCancel={onClose} onSaved={(r) => onDone([r.id])} />}
    </Dialog>
  )
}

function ByIDs({ lib, collection, onResult }: { lib: number; collection: number; onResult: (r: Imported) => void }) {
  const [text, setText] = useState('')
  const add = useAction(async () => onResult(await rapi.importIDs(lib, text, collection || undefined)))
  return (
    <form className="ref-add" onSubmit={(e) => { e.preventDefault(); void add.run() }}>
      <label className="field">
        <span>PMIDs, PMCIDs or DOIs</span>
        <textarea value={text} onChange={(e) => setText(e.target.value)} rows={8} placeholder={'31194879\nPMC3531190\n10.1056/NEJMoa2034577'} autoFocus />
      </label>
      <ErrorText error={add.error} />
      <div className="actions"><Button kind="primary" type="submit" busy={add.busy} disabled={!text.trim()}>Add</Button></div>
    </form>
  )
}

function ByFile({ lib, collection, onResult }: { lib: number; collection: number; onResult: (r: Imported) => void }) {
  const input = useRef<HTMLInputElement>(null)
  const [over, setOver] = useState(false)
  const send = useAction(async (f: File) => onResult(await rapi.importFile(lib, f, collection || undefined)))
  const drop = (e: DragEvent) => {
    e.preventDefault()
    setOver(false)
    const f = e.dataTransfer.files[0]
    if (f) void send.run(f)
  }
  return (
    <div className="ref-add">
      <div className={`ref-drop${over ? ' over' : ''}`} onDragOver={(e) => { e.preventDefault(); setOver(true) }} onDragLeave={() => setOver(false)} onDrop={drop}>
        <Icon name="importIn" size={32} />
        <p>RIS, BibTeX, BibLaTeX, CSL JSON, Zotero RDF, EndNote XML, PubMed or MEDLINE</p>
        <Button kind="primary" busy={send.busy} onClick={() => input.current?.click()}>Choose a file</Button>
        <input ref={input} type="file" hidden accept=".ris,.bib,.bibtex,.json,.rdf,.xml,.nbib,.txt,.zip"
          onChange={(e) => { const f = e.target.files?.[0]; if (f) void send.run(f); e.target.value = '' }} />
      </div>
      <ErrorText error={send.error} />
    </div>
  )
}

function ImportResult({ result, onDone }: { result: Imported; onDone: () => void }) {
  return (
    <div className="ref-result" role="status">
      <p><strong>{result.added === 1 ? '1 reference added' : `${result.added.toLocaleString()} references added`}</strong></p>
      {result.duplicates > 0 && <p>{result.duplicates === 1 ? '1 was already in the library' : `${result.duplicates} were already in the library`}</p>}
      {result.files > 0 && <p>{result.files === 1 ? '1 file saved to References in Files' : `${result.files} files saved to References in Files`}</p>}
      {result.problems.length > 0 && (
        <details>
          <summary>{result.problems.length === 1 ? '1 not added' : `${result.problems.length} not added`}</summary>
          <ul>{result.problems.map((p, i) => <li key={i}>{p}</li>)}</ul>
        </details>
      )}
      <div className="actions"><Button kind="primary" onClick={onDone} autoFocus>Done</Button></div>
    </div>
  )
}

export function CollectionDialog({ lib, parent, edit, onClose, onDone }: {
  lib: number; parent?: number; edit?: Collection; onClose: () => void; onDone: (c: Collection | null) => void
}) {
  const [name, setName] = useState(edit?.name ?? '')
  const save = useAction(async () => {
    if (edit) {
      await rapi.updateCollection(edit.id, name, edit.parent || undefined)
      onDone(null)
    } else onDone(await rapi.createCollection(lib, name, parent))
  })
  return (
    <Dialog open title={edit ? 'Rename collection' : 'New collection'} onClose={onClose}>
      <form onSubmit={(e) => { e.preventDefault(); void save.run() }}>
        <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} maxLength={200} autoFocus required />
        <ErrorText error={save.error} />
        <div className="actions">
          <Button kind="ghost" type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={save.busy} disabled={!name.trim()}>{edit ? 'Rename' : 'Create'}</Button>
        </div>
      </form>
    </Dialog>
  )
}

const FORMATS: [string, string][] = [
  ['ris', 'RIS'], ['bibtex', 'BibTeX'], ['biblatex', 'BibLaTeX'], ['csljson', 'CSL JSON'], ['endnotexml', 'EndNote XML'], ['zoterordf', 'Zotero RDF'],
]

export function ExportDialog({ lib, collection, ids, onClose }: { lib: number; collection: number; ids?: number[]; onClose: () => void }) {
  const [format, setFormat] = useState('ris')
  const what = ids?.length ? (ids.length === 1 ? '1 reference' : `${ids.length} references`) : collection ? 'This collection' : 'The whole library'
  return (
    <Dialog open title="Export" onClose={onClose}>
      <p className="muted">{what}</p>
      <fieldset className="ref-formats">
        <legend className="sr-only">Format</legend>
        {FORMATS.map(([v, label]) => (
          <label key={v}><input type="radio" name="format" value={v} checked={format === v} onChange={() => setFormat(v)} />{label}</label>
        ))}
      </fieldset>
      <div className="actions">
        <Button kind="ghost" onClick={onClose}>Cancel</Button>
        <a className="btn btn-primary" href={rapi.exportURL(lib, format, { collection: ids?.length ? undefined : collection, ids })} download onClick={onClose}>Export</a>
      </div>
    </Dialog>
  )
}
