// Adding work to a library by identifier, file or hand. One submission
// owns the window until the server replies. Each method keeps its draft.
import { useEffect, useId, useRef, useState, type KeyboardEvent, type Ref } from 'react'
import { ApiError } from '../../api/client'
import { holdPage } from '../../lib/stale'
import '../../ui/sheet.css'
import { Icon } from '../../ui/icons'
import { ask, Button, Dialog, ErrorText, toast } from '../../ui/ui'
import { CitationFields, useCitation } from './RecordEditor'
import { rapi, type Imported, type Library } from './rapi'

const methods = [
  { id: 'ids', label: 'Identifiers', icon: 'link' },
  { id: 'file', label: 'Import a file', icon: 'importIn' },
  { id: 'manual', label: 'By hand', icon: 'pencil' },
] as const
type AddTab = typeof methods[number]['id']

/** The destination stays visible, particularly when adding to a team library. */
export function AddDialog({ library, collection, into, tab: first = 'ids', onClose, onChanged, onOpen }: {
  library: Library; collection: number; into?: string; tab?: AddTab; onClose: () => void; onChanged: () => void; onOpen: (id: number) => void
}) {
  const id = useId()
  const [tab, setTab] = useState<AddTab>(first)
  const [text, setText] = useState('')
  const [copies, setCopies] = useState(false)
  const draft = useCitation()
  const [result, setResult] = useState<Imported | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [working, setWorking] = useState('')
  const [existing, setExisting] = useState(0)
  const writing = useRef(false)
  const active = useRef(true)
  const closing = useRef<Promise<boolean> | null>(null)
  const input = useRef<HTMLTextAreaElement>(null)
  const form = useRef<HTMLFormElement>(null)
  const resultTitle = useRef<HTMLHeadingElement>(null)
  const busy = !!working
  const allowed = tab === 'ids' ? !!text.trim() : tab === 'manual' && !!draft.f.title.trim() && !draft.dateError
  const dirty = draft.dirty || !!text.trim()
  useEffect(() => dirty || busy ? holdPage(() => true, true) : undefined, [dirty, busy])

  useEffect(() => {
    active.current = true
    return () => { active.current = false }
  }, [])
  useEffect(() => {
    if (result) resultTitle.current?.focus()
    else if (!matchMedia('(pointer: coarse)').matches) input.current?.focus()
  }, [result])

  useEffect(() => {
    if (error || existing) form.current?.querySelector('[role="alert"]')?.scrollIntoView({ block: 'center' })
  }, [error, existing])

  const guard = (): true | Promise<boolean> => {
    if (closing.current) return closing.current
    if (!writing.current && !dirty) return true
    const question = writing.current
      ? ask('Close and discard any unsaved drafts? The request will continue.', 'Close')
      : ask('Discard your unsaved reference details?', 'Discard')
    closing.current = question.then((ok) => {
      closing.current = null
      if (ok) active.current = false
      return ok
    })
    return closing.current
  }
  const leave = async (target?: number) => {
    if (!await guard()) return
    if (target) onOpen(target)
    else onClose()
  }

  // At most one request, including an Enter, double tap or second drop
  // before React has disabled the visible controls.
  const submit = async (file?: File) => {
    if (writing.current || result || (file ? tab !== 'file' : !allowed)) return
    writing.current = true
    setError(null)
    setExisting(0)
    setWorking(file ? `Uploading ${file.name}…` : tab === 'manual' ? 'Saving reference…' : 'Looking up references…')
    try {
      if (tab === 'manual') {
        const { csl, tags } = draft.data()
        const saved = await rapi.create(library.id, csl, collection || undefined, tags)
        if (!Number.isSafeInteger(saved?.id) || saved.id < 1) throw new Error('Missing reference')
        onChanged()
        if (closing.current) await closing.current
        if (saved.existing) {
          if (active.current) setExisting(saved.id)
          else toast(`Already in ${library.name}. The existing reference was kept.`)
          return
        }
        toast('Reference added')
        if (active.current) {
          draft.reset()
          if (text.trim()) setTab('ids')
          else onOpen(saved.id)
        }
        return
      }
      const imported = file
        ? await rapi.importFile(library.id, file, collection || undefined, copies, sent => {
          if (active.current) setWorking(sent < file.size
            ? `Uploading ${file.name} · ${Math.floor(sent * 100 / file.size)}%`
            : `Checking references in ${file.name}…`)
        })
        : await rapi.importIDs(library.id, text, collection || undefined)
      if (!Array.isArray(imported?.ids) || !Array.isArray(imported.problems)) throw new Error('Missing result')
      if (imported.added || imported.linked || imported.files || imported.duplicates) onChanged()
      // The reply can arrive behind the Close question. Wait for the
      // answer before opening a record or replacing the form.
      if (closing.current) await closing.current
      if (!active.current) {
        toast(summary(imported))
        return
      }
      // The submitted paste is no longer an unsaved draft. Edit list
      // starts a new draft with only the entries that need attention.
      if (!file) setText('')
      // A single, unambiguous lookup opens straight into its record.
      // An import with duplicates or problems must show the full report.
      if (!file && !draft.dirty && imported.added === 1 && imported.ids.length === 1 &&
          !imported.duplicates && !imported.problems.length && !imported.unchecked) {
        toast('1 reference added')
        onOpen(imported.ids[0])
      } else {
        setResult(imported)
      }
    } catch (e) {
      // A server or transport failure can come after the commit.
      // Keep the draft and refresh the list, without replaying the POST.
      const uncertain = !(e instanceof ApiError) || !e.status || e.status === 408 || e.status >= 500
      if (uncertain && navigator.onLine) onChanged()
      const warning = uncertain ? new ApiError(0, 'unconfirmed',
        'Could not confirm the save. Check the library before adding this again.') : e
      if (closing.current) await closing.current
      if (active.current) setError(warning)
      else toast(warning.message)
    } finally {
      writing.current = false
      if (active.current) setWorking('')
    }
  }

  const choose = (next: AddTab) => {
    if (writing.current) return
    if (result?.retry?.length && next === 'ids') setText(result.retry.join('\n'))
    setError(null)
    setResult(null)
    setExisting(0)
    setTab(next)
  }
  const move = (e: KeyboardEvent<HTMLButtonElement>, index: number) => {
    const next = { ArrowRight: index + 1, ArrowLeft: index - 1, Home: 0, End: methods.length - 1 }[e.key]
    if (next === undefined) return
    e.preventDefault()
    const method = methods[(next + methods.length) % methods.length]
    choose(method.id)
    document.getElementById(id + method.id)?.focus()
  }
  const primary = result
    ? <Button kind="primary" type="button" onClick={() => void leave(result.ids.length === 1 ? result.ids[0] : undefined)}>Done</Button>
    : tab !== 'file' ? <Button kind="primary" type="submit" form={id} aria-keyshortcuts="Control+Enter Meta+Enter" busy={busy} disabled={!allowed}>Add</Button> : null

  return (
    <Dialog open wide desktopBack title="Add references" page="close" action={primary} onClose={onClose} guard={guard}>
      <div className="ref-intake">
        <div className="ref-target" aria-label="Destination" role="group">
          <Icon name="references" size={18} /><span title={library.name}>{library.name}</span>
          {into && <><span className="ref-path" aria-hidden>/</span><Icon name="folder" size={16} /><span title={into}>{into}</span></>}
        </div>
        {result ? (
          <ImportResult heading={resultTitle} result={result} into={into} onOpen={(n) => void leave(n)} />
        ) : (
          <>
            <div className="tabs ref-methods" role="tablist" aria-label="Add by">
              {methods.map((m, i) => (
                <button key={m.id} id={id + m.id} type="button" role="tab" disabled={busy} aria-selected={tab === m.id}
                  aria-controls={id} tabIndex={tab === m.id ? 0 : -1} onClick={() => choose(m.id)} onKeyDown={(e) => move(e, i)}>
                  <Icon name={m.icon} size={18} />{m.label}
                </button>
              ))}
            </div>
            <form ref={form} id={id} role="tabpanel" aria-labelledby={id + tab} className="stack ref-add"
              onSubmit={(e) => { e.preventDefault(); void submit() }}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && (e.metaKey || e.ctrlKey) && !e.nativeEvent.isComposing && tab !== 'file') {
                  e.preventDefault()
                  if (allowed && !busy) form.current?.requestSubmit()
                }
              }}
              onInvalid={(e) => {
                const details = (e.target as HTMLElement).closest('details')
                if (details) details.open = true
              }}>
              {tab === 'ids' ? (
                <div className="field ref-identifiers">
                  <div className="ref-paste-label">
                    <label htmlFor={id + 'text'}>DOI, PMID, PMCID, arXiv or ISBN</label>
                    <span className="muted">One or more</span>
                  </div>
                  <textarea id={id + 'text'} ref={input} value={text} onChange={(e) => setText(e.target.value)} rows={4}
                    readOnly={busy} autoCapitalize="none" spellCheck={false} autoCorrect="off" placeholder="10.1056/NEJMoa2034577" />
                </div>
              ) : tab === 'manual' ? (
                <fieldset className="stack ref-manual" disabled={busy} onChange={() => setExisting(0)}><CitationFields draft={draft} adding /></fieldset>
              ) : (
                <ByFile copies={copies} setCopies={setCopies} busy={busy} send={(f) => void submit(f)} />
              )}
              {existing > 0 && (
                <div role="alert" className="stack">
                  <span>This reference is already in {library.name}. Your changes haven’t been applied.</span>
                  <Button type="button" onClick={() => void leave(existing)}>Open existing reference</Button>
                </div>
              )}
              <ErrorText error={error} />
            </form>
          </>
        )}
        <div className="ref-buttons actions">
          {busy && <div role="status" className="ref-progress"><div className="loading" aria-hidden><span /></div>{working}</div>}
          {result && <Button type="button" onClick={() => choose(tab)}>{result.retry?.length && tab === 'ids' ? 'Edit list' : 'Add more'}</Button>}
          {!result && !busy && <Button type="button" kind="ghost" className="ref-desktop" onClick={() => void leave()}>Cancel</Button>}
          {primary && <div className="ref-desktop">{primary}</div>}
        </div>
      </div>
    </Dialog>
  )
}

/** The choice for duplicate records is above the drop zone because
 * choosing or dropping a file starts the import immediately. */
function ByFile({ copies, setCopies, busy, send }: {
  copies: boolean; setCopies: (next: boolean) => void; busy: boolean; send: (f: File) => void
}) {
  const input = useRef<HTMLInputElement>(null)
  const [over, setOver] = useState(false)
  const [warning, setWarning] = useState('')
  const choose = (files: FileList | null) => {
    if (!files?.length || busy) return
    if (files.length > 1) return setWarning('One file at a time')
    if (files[0].size > 50 * 1024 * 1024) return setWarning('The file is larger than 50 MB')
    if (!files[0].size) return setWarning('This file is empty')
    setWarning('')
    send(files[0])
  }
  return (
    <>
      <label className="field">
        <span>References already in the library</span>
        <select value={copies ? 'copy' : 'use'} disabled={busy} onChange={(e) => setCopies(e.target.value === 'copy')}>
          <option value="use">Use the library's reference</option>
          <option value="copy">Import as copies to merge</option>
        </select>
      </label>
      <div className={`ref-drop${over ? ' over' : ''}`}
        onDragOver={(e) => { e.preventDefault(); if (!busy) setOver(true) }}
        onDragLeave={(e) => { if (!(e.relatedTarget instanceof Node && e.currentTarget.contains(e.relatedTarget))) setOver(false) }}
        onDrop={(e) => { e.preventDefault(); setOver(false); choose(e.dataTransfer.files) }}>
        <Icon name="upload" size={28} />
        <Button type="button" kind="primary" busy={busy} onClick={() => input.current?.click()}>Choose a file</Button>
        <span className="ref-desktop muted">Drop a file</span>
        <input ref={input} type="file" hidden disabled={busy} accept=".ris,.bib,.bibtex,.json,.rdf,.xml,.nbib,.enw,.ciw,.csv,.txt,.zip"
          onChange={(e) => { choose(e.target.files); e.target.value = '' }} />
      </div>
      {warning && <p className="field-error" role="alert">{warning}</p>}
      <p className="ref-formats-note">RIS, BibTeX, CSL JSON, Zotero RDF or ZIP, EndNote, PubMed, MEDLINE, Web of Science, CSV · Up to 50 MB</p>
    </>
  )
}

const why: Record<string, string> = { doi: 'same DOI', pmid: 'same PMID', isbn: 'same ISBN', title: 'same title, year and author' }

function summary(r: Imported) {
  if (r.added) return r.added === 1 ? '1 reference added' : `${r.added.toLocaleString()} references added`
  if (r.duplicates && !r.problems.length) return r.duplicates === 1 ? 'Already in the library' : 'All references already in the library'
  return 'No references added'
}

/** Do not discard duplicates silently. Their titles open the matching
 * records directly. Hold large lists until the person expands them. */
function ImportResult({ heading, result, into, onOpen }: {
  heading: Ref<HTMLHeadingElement>; result: Imported; into?: string; onOpen: (id: number) => void
}) {
  const there = result.duplicates
  const [expanded, setExpanded] = useState(false)
  const problems = result.retry?.length ?? result.problems.length
  const recent = result.recent ?? []
  return (
    <div className="ref-result stack">
      <div className="ref-outcome" role="status">
        <span className={problems && !result.added ? 'ref-attention' : 'ref-success'}>
          <Icon name={problems && !result.added ? 'alert' : 'check'} size={22} />
        </span>
        <h3 ref={heading} tabIndex={-1}>{summary(result)}</h3>
      </div>
      {recent.length > 0 && (
        <ul className="ref-added" aria-label="Added references">
          {recent.map((item) => (
            <li key={item.id}>
              <button type="button" className="ref-link" onClick={() => onOpen(item.id)}>
                <Icon name="doc" size={18} /><span>{item.title || '(no title)'}</span>
              </button>
            </li>
          ))}
          {result.added > recent.length && <li className="muted">and {(result.added - recent.length).toLocaleString()} more</li>}
        </ul>
      )}
      {there > 0 && (
        <details onToggle={(e) => setExpanded(e.currentTarget.open)}>
          <summary>{there === 1 ? '1 was already in the library' : `${there.toLocaleString()} were already in the library`}
            {result.linked > 0 && into ? `, added to ${into}` : ''}</summary>
          {expanded && <ul className="ref-existing">
            {result.existing.map((m, i) => (
              <li key={i}>
                <button type="button" className="ref-link" onClick={() => onOpen(m.id)}>{m.title || '(no title)'}</button>
                <span className="muted"> · {why[m.reason] ?? m.reason}</span>
              </li>
            ))}
            {there > result.existing.length && <li className="muted">and {(there - result.existing.length).toLocaleString()} more</li>}
          </ul>}
        </details>
      )}
      {result.files > 0 && <p>{result.files === 1 ? '1 file saved to References in Files' : `${result.files} files saved to References in Files`}</p>}
      {result.unchecked > 0 && <p>{result.unchecked === 1 ? '1 to be checked at its source later' : `${result.unchecked.toLocaleString()} to be checked at their sources later`}</p>}
      {problems > 0 && (
        <details open className="ref-issues">
          <summary>{problems === 1 ? '1 problem' : `${problems} problems`}</summary>
          <ul>{result.problems.map((p, i) => <li key={i}>{p}</li>)}</ul>
          {problems > result.problems.length && <p className="muted">Showing the first {result.problems.length}. Edit list includes all {problems}.</p>}
        </details>
      )}
    </div>
  )
}
