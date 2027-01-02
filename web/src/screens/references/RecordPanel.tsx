// The open record in the right sidebar, as Files shows a file's details:
// the citation (Info, edited in place), its notes (Markdown) and its files
// (PDFs linked from Files, opened in the PDF workspace). A linked file
// that the person cannot open in Files (a team member's private file) is
// named as not shared with them.
import { lazy, Suspense, useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { holdPage } from '../../lib/stale'
import { useLinkedFile } from '../files/useLinkedFile'
import { iconOf } from '../files/paths'
import { Icon } from '../../ui/icons'
import { AppSidebar } from '../../ui/layout'
import { Markdown } from '../../ui/markdown'
import { NoAccess } from '../../shell/noaccess'
import { Copy } from '../../ui/copy'
import { ask, Button, ErrorText, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { RecordEditor } from './RecordEditor'
import { containerLabel, nameText, rapi, typeName, type Collection, type RecordFull } from './rapi'
import '../../ui/shared.css'

// The picker is fetched when a file is first linked.
const PickFiles = lazy(() => import('../files/pick').then((m) => ({ default: m.PickFiles })))

type Tab = 'info' | 'notes' | 'files'

/** mayLeave asks before an edit or a note not saved yet is left. */
const mayLeave = async (unsaved: boolean) => !unsaved || ask('Discard your unsaved changes to this reference?', 'Discard')

export default function RecordPanel({ id, lib, collections, canEdit, unsaved, onDirty, onClose, onChanged }: {
  id: number; lib: number; collections: Collection[]; canEdit: boolean; onClose: () => void; onChanged: () => void
  // unsaved: an edit or a note here is not saved (the list asks before it
  // opens another record or closes this one); onDirty says so.
  unsaved: boolean; onDirty: (dirty: boolean) => void
}) {
  const [rec, setRec] = useState<RecordFull | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [tab, setTab] = useState<Tab>('info')
  const [editing, setEditing] = useState(false)

  useEffect(() => {
    let live = true
    rapi.item(id).then((r) => { if (live) setRec(r) }, (e) => { if (live) setError(e) })
    return () => { live = false }
  }, [id])
  const reload = async () => setRec(await rapi.item(id))
  useEffect(() => (unsaved ? holdPage(() => true, true) : undefined), [unsaved])

  const it = rec?.csl
  const sub = it ? [typeName(it.type), it.issued?.['date-parts']?.[0]?.[0]].filter(Boolean).join(', ') : undefined
  return (
    <AppSidebar label="Reference" title={it?.title || (rec ? '(no title)' : 'Reference')} subtitle={sub}
      figure={<Icon name="references" size={28} />} onClose={onClose}
      tabs={[{ id: 'info', label: 'Info', icon: 'info' }, { id: 'notes', label: `Notes${rec?.notes.length ? ' ' + rec.notes.length : ''}`, icon: 'note' },
        { id: 'files', label: `Files${rec?.files.length ? ' ' + rec.files.length : ''}`, icon: 'pdf' }]}
      tab={tab} onTab={(t) => void mayLeave(unsaved).then((yes) => {
        if (!yes) return
        setTab(t as Tab)
        setEditing(false)
      })}>
      {rec && <ErrorText error={error} />}
      {!rec ? error ? <NoAccess what="reference" error={error} /> : <Loading /> : tab === 'info' ? (
        editing ? <RecordEditor record={rec} onDirty={onDirty} onCancel={() => setEditing(false)}
          onSaved={(r) => { setRec(r); setEditing(false); onChanged() }} />
          : <Info rec={rec} collections={collections} canEdit={canEdit} onEdit={() => setEditing(true)} />
      ) : tab === 'notes' ? (
        <Notes rec={rec} canEdit={canEdit} unsaved={unsaved} onDirty={onDirty} onChanged={() => { void reload(); onChanged() }} />
      ) : (
        <Files rec={rec} lib={lib} canEdit={canEdit} onChanged={() => { void reload(); onChanged() }} />
      )}
    </AppSidebar>
  )
}

function Info({ rec, collections, canEdit, onEdit }: { rec: RecordFull; collections: Collection[]; canEdit: boolean; onEdit: () => void }) {
  const it = rec.csl
  const doi = it.DOI
  const facts: [string, string, string?][] = []
  const add = (label: string, v: string | undefined, href?: string) => { if (v) facts.push([label, v, href]) }
  add(containerLabel(it.type), it['container-title'] || it['container-title-short'])
  add('Volume', it.volume)
  add('Issue', it.issue)
  add('Pages', it.page)
  add('Publisher', [it.publisher, it['publisher-place']].filter(Boolean).join(', '))
  add('DOI', doi, doi ? 'https://doi.org/' + doi : undefined)
  add('ISBN', it.ISBN)
  add('PMID', it.PMID, it.PMID ? 'https://pubmed.ncbi.nlm.nih.gov/' + it.PMID + '/' : undefined)
  add('PMCID', it.PMCID, it.PMCID ? 'https://pmc.ncbi.nlm.nih.gov/articles/' + it.PMCID + '/' : undefined)
  add('Web address', it.URL, it.URL)
  add('Checked', checked[rec.check.state] && checked[rec.check.state] + rec.check.source)
  const names = it.author?.length ? it.author : it.editor ?? []
  const inColls = collections.filter((c) => rec.collections.includes(c.id))
  return (
    <div className="ref-info">
      {canEdit && <div className="ref-info-actions"><Button icon="pencil" onClick={onEdit}>Edit</Button></div>}
      {names.length > 0 && (
        <p className="ref-authors">{names.map(nameText).join(', ')}</p>
      )}
      <dl className="ref-facts">
        {facts.map(([label, v, href]) => (
          <div key={label}>
            <dt>{label}</dt>
            <dd>{href && /^https?:/.test(href) ? <a href={href} target="_blank" rel="noopener noreferrer">{v}</a> : v}</dd>
          </div>
        ))}
      </dl>
      {Object.keys(rec.extra ?? {}).length > 0 && (
        <details className="ref-more-fields">
          <summary>More fields</summary>
          <dl className="ref-facts">
            {Object.entries(rec.extra ?? {}).map(([k, v]) => <div key={k}><dt>{k}</dt><dd>{v}</dd></div>)}
          </dl>
        </details>
      )}
      {it.abstract && <section className="ref-abstract"><h3>Abstract</h3><p>{it.abstract}</p></section>}
      {rec.tags.length > 0 && <div className="ref-chips" aria-label="Tags">{rec.tags.map((t) => <span key={t} className="ref-chip"><Icon name="tag" size={14} />{t}</span>)}</div>}
      {inColls.length > 0 && <div className="ref-chips" aria-label="Collections">{inColls.map((c) => <span key={c.id} className="ref-chip"><Icon name="folder" size={14} />{c.name}</span>)}</div>}
      <div className="ref-uri"><span className="muted">Item address</span><Copy value={rec.uri} label="Copy item address" /></div>
    </div>
  )
}

/** checked is how a record was checked at its source, before the
 * source's name; nothing for one not checked yet or with no identifier. */
const checked: Record<string, string> = {
  verified: 'At ', found: 'DOI found by title at ', mismatch: "Identifier doesn't match title: ", not_found: 'Not found at ', unreachable: 'Not reached yet: ',
}

function Notes({ rec, canEdit, unsaved, onDirty, onChanged }: {
  rec: RecordFull; canEdit: boolean; unsaved: boolean; onDirty: (dirty: boolean) => void; onChanged: () => void
}) {
  // was: the note as its edit began; clash: someone else changed it since.
  const [draft, setDraft] = useState<{ id: number; body: string; was?: string; clash?: boolean } | null>(null)
  const dirty = !!draft && draft.body !== (rec.notes.find((n) => n.id === draft.id)?.body ?? '')
  useEffect(() => {
    onDirty(dirty)
    return () => onDirty(false)
  }, [dirty, onDirty])
  const save = useAction(async () => {
    if (!draft) return
    if (draft.id) {
      // Changed by someone else meanwhile: theirs is shown, and the next
      // Save is a choice.
      const now = (await rapi.item(rec.id)).notes.find((n) => n.id === draft.id)
      if (now && now.body !== draft.was) {
        setDraft({ ...draft, was: now.body, clash: true })
        onChanged()
        throw new ApiError(409, 'changed', 'Someone else changed this note. Their text is above; Save again replaces it')
      }
      await rapi.editNote(draft.id, draft.body)
    } else await rapi.addNote(rec.id, draft.body)
    setDraft(null)
    onChanged()
  })
  const remove = useAction(async (id: number) => {
    if (!(await ask('Delete this note?', 'Delete'))) return
    await rapi.deleteNote(id)
    onChanged()
  })
  return (
    <div className="ref-notes">
      <ErrorText error={remove.error} />
      {rec.notes.map((n) => draft?.id === n.id && !draft.clash ? null : (
        <article key={n.id} className="ref-note">
          <Markdown text={n.body} />
          {canEdit && <div className="ref-note-actions">
            <IconButton icon="pencil" label="Edit note" onClick={() => void mayLeave(unsaved).then((yes) => { if (yes) setDraft({ id: n.id, body: n.body, was: n.body }) })} />
            <IconButton icon="trash" label="Delete note" onClick={() => void remove.run(n.id)} />
          </div>}
        </article>
      ))}
      {rec.notes.length === 0 && !draft && <p className="muted">No notes</p>}
      {draft ? (
        <div className="ref-note-edit">
          <textarea value={draft.body} onChange={(e) => setDraft({ ...draft, body: e.target.value })} rows={8} aria-label="Note" autoFocus />
          <ErrorText error={save.error} />
          <div className="actions">
            <Button kind="ghost" onClick={() => setDraft(null)}>Cancel</Button>
            <Button kind="primary" busy={save.busy} disabled={!draft.body.trim()} onClick={() => void save.run()}>Save</Button>
          </div>
        </div>
      ) : canEdit && <Button icon="plus" onClick={() => setDraft({ id: 0, body: '' })}>Add note</Button>}
    </div>
  )
}

function Files({ rec, canEdit, onChanged }: { rec: RecordFull; lib: number; canEdit: boolean; onChanged: () => void }) {
  const [picking, setPicking] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const linked = useLinkedFile()
  const unlink = useAction(async (id: number) => {
    await rapi.unlinkFile(id)
    toast('File unlinked; it stays in Files')
    onChanged()
  })
  return (
    <div className="ref-files">
      {linked.viewer}
      <ErrorText error={error ?? unlink.error} />
      {rec.files.length === 0 && <p className="muted">No files</p>}
      <ul className="ref-file-list">
        {rec.files.map((f) => (
          <li key={f.id}>
            {f.visible ? (
              <button type="button" className="ref-file" onClick={() => void linked.open(f.fileId)}>
                <Icon name={iconOf(f.mime ?? '')} size={20} /><span>{f.name}</span>
              </button>
            ) : (
              <span className="ref-file dim"><Icon name="lock" size={20} /><span>A file not shared with you</span></span>
            )}
            {canEdit && <IconButton icon="x" label="Unlink file" onClick={() => void unlink.run(f.id)} />}
          </li>
        ))}
      </ul>
      {canEdit && <Button icon="link" onClick={() => setPicking(true)}>Link a file</Button>}
      {picking && (
        <Suspense fallback={null}><PickFiles title="Link a file" action="Link" accept={(it) => !it.isDir} onClose={() => setPicking(false)}
          onPick={async ([it]) => {
            setPicking(false)
            try {
              await rapi.linkFile(rec.id, it.path)
              onChanged()
            } catch (e) {
              setError(e)
            }
          }} /></Suspense>
      )}
    </div>
  )
}
