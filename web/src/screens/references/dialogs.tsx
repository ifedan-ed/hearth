// References' dialogs: adding references (by identifiers pasted in bulk,
// from a file another reference manager exported, or by hand), naming a
// collection, picking collections (one, or several to search in), and
// exporting.
import { useMemo, useRef, useState, type DragEvent } from 'react'
import { navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { Button, Dialog, ErrorText, Field, useAction } from '../../ui/ui'
import { RecordEditor } from './RecordEditor'
import { placePath } from './ReferencesScreen'
import { collectionTree, rapi, type Collection, type Imported } from './rapi'

type AddTab = 'ids' | 'file' | 'manual'

export function AddDialog({ lib, collection, collections, tab: first = 'ids', onClose, onDone }: {
  lib: number; collection: number; collections: Collection[]; tab?: AddTab; onClose: () => void; onDone: (added: number[]) => void
}) {
  const into = collections.find((c) => c.id === collection)?.name
  const [tab, setTab] = useState<AddTab>(first)
  const [result, setResult] = useState<Imported | null>(null)
  return (
    <Dialog open wide title="Add references" onClose={onClose}>
      <div className="ref-tabs" role="tablist">
        {([['ids', 'Identifiers'], ['file', 'Import a file'], ['manual', 'By hand']] as [AddTab, string][]).map(([id, label]) => (
          <button key={id} type="button" role="tab" aria-selected={tab === id} onClick={() => { setTab(id); setResult(null) }}>{label}</button>
        ))}
      </div>
      {result ? <ImportResult lib={lib} result={result} into={into} onDone={() => onDone(result.ids)} />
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
  // A reference already in the library: use the library's (put into the
  // collection imported into), or import a copy to merge later.
  const [copies, setCopies] = useState(false)
  const send = useAction(async (f: File) => onResult(await rapi.importFile(lib, f, collection || undefined, copies)))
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
        <p>RIS, BibTeX, CSL JSON, Zotero RDF, EndNote, PubMed, MEDLINE, Web of Science or CSV</p>
        <Button kind="primary" busy={send.busy} onClick={() => input.current?.click()}>Choose a file</Button>
        <input ref={input} type="file" hidden accept=".ris,.bib,.bibtex,.json,.rdf,.xml,.nbib,.enw,.ciw,.csv,.txt,.zip"
          onChange={(e) => { const f = e.target.files?.[0]; if (f) void send.run(f); e.target.value = '' }} />
      </div>
      <label className="field">
        <span>References already in the library</span>
        <select value={copies ? 'copy' : 'use'} onChange={(e) => setCopies(e.target.value === 'copy')}>
          <option value="use">Use the library's reference</option>
          <option value="copy">Import as copies to merge</option>
        </select>
      </label>
      <ErrorText error={send.error} />
    </div>
  )
}

const why: Record<string, string> = { doi: 'same DOI', pmid: 'same PMID', isbn: 'same ISBN', title: 'same title, year and author' }

/** ImportResult says what an import did, naming every reference that was
 * already in the library and the record it matched: nothing is dropped
 * unseen. */
function ImportResult({ lib, result, into, onDone }: { lib: number; result: Imported; into?: string; onDone: () => void }) {
  const there = result.duplicates
  return (
    <div className="ref-result" role="status">
      <p><strong>{result.added === 1 ? '1 reference added' : `${result.added.toLocaleString()} references added`}</strong></p>
      {there > 0 && (
        <details>
          <summary>{there === 1 ? '1 was already in the library' : `${there.toLocaleString()} were already in the library`}
            {result.linked > 0 && into ? `, added to ${into}` : ''}</summary>
          <ul className="ref-existing">
            {result.existing.map((m, i) => (
              <li key={i}>
                <button type="button" className="ref-link" onClick={() => navigate(placePath({ lib, record: m.id }))}>{m.title || '(no title)'}</button>
                <span className="muted"> · {why[m.reason] ?? m.reason}</span>
              </li>
            ))}
            {there > result.existing.length && <li className="muted">and {(there - result.existing.length).toLocaleString()} more</li>}
          </ul>
        </details>
      )}
      {result.files > 0 && <p>{result.files === 1 ? '1 file saved to References in Files' : `${result.files} files saved to References in Files`}</p>}
      {result.unchecked > 0 && <p>{result.unchecked === 1 ? '1 to be checked at its source later' : `${result.unchecked.toLocaleString()} to be checked at their sources later`}</p>}
      {result.problems.length > 0 && (
        <details>
          <summary>{result.problems.length === 1 ? '1 problem' : `${result.problems.length} problems`}</summary>
          <ul>{result.problems.map((p, i) => <li key={i}>{p}</li>)}</ul>
        </details>
      )}
      <div className="actions"><Button kind="primary" onClick={onDone} autoFocus>Done</Button></div>
    </div>
  )
}

/** CollectionPicker picks one collection from the tree (Add to
 * collection; Move to, with top as the first choice and a collection and
 * those under it left out). */
export function CollectionPicker({ title, collections, top, without, onClose, onPick }: {
  title: string; collections: Collection[]; top?: string; without?: number; onClose: () => void; onPick: (id: number) => Promise<void>
}) {
  const [error, setError] = useState<unknown>(null)
  const rows = useMemo(() => collectionTree(collections).filter((r) => !without || (r.c.id !== without && !r.parents.includes(without))), [collections, without])
  return (
    <Dialog open title={title} onClose={onClose}>
      <ErrorText error={error} />
      {rows.length === 0 && !top ? <p className="muted">Make a collection first.</p> : (
        <ul className="ref-pick">
          {top && <li><button type="button" onClick={() => onPick(0).catch(setError)}><Icon name="references" size={20} />{top}</button></li>}
          {rows.map(({ c, depth }) => (
            <li key={c.id} className={`ref-pick-depth-${Math.min(depth, 6)}`}>
              <button type="button" onClick={() => onPick(c.id).catch(setError)}><Icon name="folder" size={20} />{c.name}</button>
            </li>
          ))}
        </ul>
      )}
    </Dialog>
  )
}

/** ScopeDialog chooses the collections a search covers, with real check
 * boxes; a collection ticked covers those under it too. */
export function ScopeDialog({ collections, chosen, onClose, onPick }: {
  collections: Collection[]; chosen: number[]; onClose: () => void; onPick: (ids: number[]) => void
}) {
  const rows = useMemo(() => collectionTree(collections), [collections])
  const [on, setOn] = useState<number[]>(chosen)
  const flip = (id: number) => setOn(on.includes(id) ? on.filter((x) => x !== id) : [...on, id])
  return (
    <Dialog open title="Search in" onClose={onClose}>
      <fieldset className="ref-scope-list">
        <legend className="sr-only">Collections</legend>
        {rows.map(({ c, depth, parents }) => {
          const covered = parents.some((p) => on.includes(p))
          return (
            <label key={c.id} className={`ref-pick-depth-${Math.min(depth, 6)}`}>
              <input type="checkbox" checked={on.includes(c.id) || covered} disabled={covered} onChange={() => flip(c.id)} />
              <Icon name="folder" size={20} />{c.name}
            </label>
          )
        })}
      </fieldset>
      <div className="actions">
        <Button kind="ghost" onClick={onClose}>Cancel</Button>
        <Button kind="primary" onClick={() => onPick(on.filter((id) => !rows.find((r) => r.c.id === id)?.parents.some((p) => on.includes(p))))}>Search</Button>
      </div>
    </Dialog>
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
