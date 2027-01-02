// Citing from the References library in a Typst document (docs/typst-v2.md,
// step 2). The document's folder keeps a bibliography file written by
// Hearth from a library or one collection (internal/typstbib); this dialog
// sets that up the first time (library, collection, style) and afterwards
// searches the library and PubMed in one box, as Office's Citations tab
// does: a paper picked from PubMed is added to the library (and the
// collection) first. Picking inserts @key at the caret; the file is
// written again and the preview reads it again.
//
// Typst's own styles are used by name; one of Hearth's bundled CSL styles
// that typst does not have is copied into the folder as a .csl file and
// named by path, which typst reads as any CSL file.
import { useEffect, useId, useMemo, useState, type ReactNode, type RefObject } from 'react'
import { api, ApiError, type Schemas } from '../../../api/client'
import { Button, Dialog, ErrorText, Field, Loading, useAction } from '../../../ui/ui'
import { rapi, type Collection, type Library, type Paper, type Row } from '../../references/rapi'
import { filesApi } from '../fapi'
import type { EditorHandle } from './Editor'
import type { Previewer } from './preview'

export type Bib = Schemas['Bib']

// STYLES are typst's built-in styles offered first, by name (each checked
// against typst 0.14.2; typst has some eighty, all usable by hand).
export const STYLES: [string, string][] = [
  ['american-medical-association', 'AMA'], ['vancouver', 'Vancouver'], ['apa', 'APA'], ['ieee', 'IEEE'],
  ['nature', 'Nature'], ['the-lancet', 'The Lancet'], ['bmj', 'BMJ'], ['cell', 'Cell'],
  ['chicago-author-date', 'Chicago (author-date)'], ['chicago-notes', 'Chicago (notes)'], ['harvard-cite-them-right', 'Harvard'],
  ['mla', 'MLA'], ['elsevier-vancouver', 'Elsevier (Vancouver)'], ['elsevier-harvard', 'Elsevier (Harvard)'],
  ['springer-vancouver', 'Springer (Vancouver)'], ['springer-basic', 'Springer (author-date)'], ['biomed-central', 'BioMed Central'],
  ['frontiers', 'Frontiers'], ['american-chemical-society', 'ACS'], ['american-physics-society', 'APS'],
  ['association-for-computing-machinery', 'ACM'], ['council-of-science-editors', 'CSE'], ['annual-reviews', 'Annual Reviews'],
]

export const bibApi = {
  refresh: async (document: number) => (await api<{ bibliographies: Bib[] }>('POST', '/typst/bibliographies/refresh', { document })).bibliographies,
  link: (document: number, library: number, collection: number, name: string) =>
    api<Bib>('POST', '/typst/bibliographies', { document, library, collection: collection || undefined, name }),
}

// refreshBibliographies brings the document's kept bibliographies up to
// date (when someone starts editing) and has the preview read them again.
export async function refreshBibliographies(doc: number, previewer: Previewer, text: () => string) {
  const bibs = await bibApi.refresh(doc).catch(() => [] as Bib[])
  if (bibs.length) previewer.reread(bibs.map((b) => b.name), text())
}

// The #bibliography call for a kept file in a style.
function bibliographyLine(file: string, style: string): string {
  return `#bibliography(${JSON.stringify(file)}, style: ${JSON.stringify(style)})`
}

export function Cite({ onClose, doc, folder, editor, previewer }: {
  onClose: () => void
  doc: number
  // The document's folder, where a CSL style is copied.
  folder: string
  editor: RefObject<EditorHandle | null>
  previewer: Previewer
}) {
  const open = true
  // A citation goes in at the caret; the preview reads the file again.
  const onCite = (key: string, bib: Bib) => {
    editor.current?.insert('@' + key)
    previewer.reread([bib.name], editor.current?.text() ?? '')
  }
  // Set up: the #bibliography line at the end when the document has none.
  const onSetUp = (bib: Bib, style: string) => {
    const ed = editor.current
    if (ed && !/#bibliography\(/.test(ed.text())) ed.append(`\n\n${bibliographyLine(bib.name, style)}\n`)
    previewer.reread([bib.name], ed?.text() ?? '')
  }
  const [bibs, setBibs] = useState<Bib[] | null>(null)
  const load = useAction(async () => setBibs(await bibApi.refresh(doc)))
  useEffect(() => {
    if (open) void load.run()
    // Again each time the dialog opens: the library may have changed.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, doc])
  const bib = bibs?.find((b) => b.readable) ?? null
  return (
    <Dialog open={open} title="Cite" onClose={onClose} wide>
      {load.error ? <ErrorText error={load.error} /> : bibs === null ? <Loading /> : bib ? (
        <Search bib={bib} onPick={(key, b) => { onCite(key, b); onClose() }} doc={doc} />
      ) : (
        <SetUp doc={doc} folder={folder} onDone={(b, style) => { setBibs([b]); onSetUp(b, style) }} />
      )}
    </Dialog>
  )
}

// SetUp links the folder's bibliography to a library or a collection.
function SetUp({ doc, folder, onDone }: { doc: number; folder: string; onDone: (b: Bib, style: string) => void }) {
  const [libs, setLibs] = useState<Library[] | null>(null)
  const [failed, setFailed] = useState<unknown>(null)
  const [lib, setLib] = useState(0)
  const [colls, setColls] = useState<Collection[]>([])
  const [coll, setColl] = useState(0)
  const [name, setName] = useState('references.bib')
  const [style, setStyle] = useState(STYLES[0][0])
  const [csl, setCsl] = useState<{ id: string; file: string; title: string; parent?: string }[]>([])
  useEffect(() => {
    void rapi.libraries().then((ls) => {
      setLibs(ls)
      setLib(ls.find((l) => !l.team)?.id ?? ls[0]?.id ?? 0)
    }, setFailed)
    // Hearth's bundled CSL styles, for the ones typst does not have.
    void import('../../../lib/cite/engine').then((m) => m.styles()).then(setCsl)
  }, [])
  useEffect(() => {
    setColl(0)
    setColls([])
    if (!lib) return
    let live = true
    rapi.view(lib).then((v) => { if (live) setColls(v.collections) }, (e: unknown) => { if (live) setFailed(e) })
    return () => { live = false }
  }, [lib])
  const go = useAction(async () => {
    let chosen = style
    const c = csl.find((s) => s.id === style)
    if (c) {
      // A dependent style names its parent, which typst cannot follow:
      // the parent's file is copied under the chosen style's name.
      const parent = c.parent ? csl.find((s) => s.id === c.parent) ?? c : c
      const got = await fetch('/csl/styles/' + parent.file)
      if (!got.ok) throw new Error('The style could not be read')
      const text = await got.text()
      const fileName = c.file.replace(/^.*\//, '')
      await filesApi.create(`${folder.replace(/\/$/, '')}/${fileName}`, new Blob([text], { type: 'application/xml' })).catch((e) => {
        if (!(e instanceof ApiError && e.code === 'exists')) throw e
      })
      chosen = fileName
    }
    onDone(await bibApi.link(doc, lib, coll, name), chosen)
  })
  if (!libs) return failed ? <ErrorText error={failed} /> : <Loading />
  const typstNames = new Set(STYLES.map((s) => s[0]))
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); void go.run() }}>
      <Choice label="Library" value={lib} onChange={(v) => setLib(Number(v))}>
          {libs.map((l) => <option key={l.id} value={l.id}>{l.name}</option>)}
      </Choice>
      <Choice label="Collection" value={coll} onChange={(v) => setColl(Number(v))}>
          <option value={0}>Whole library</option>
          {colls.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
      </Choice>
      <Choice label="Style" value={style} onChange={(v) => setStyle(v)}>
          <optgroup label="Typst">
            {STYLES.map(([id, t]) => <option key={id} value={id}>{t}</option>)}
          </optgroup>
          <optgroup label="CSL">
            {csl.filter((s) => !typstNames.has(s.file.replace(/\.csl$/, '').replace(/^.*\//, ''))).map((s) => <option key={s.id} value={s.id}>{s.title}</option>)}
          </optgroup>
      </Choice>
      <Field label="File" value={name} onChange={(e) => setName(e.target.value)} />
      <ErrorText error={go.error ?? failed} />
      <div className="actions">
        <Button kind="primary" busy={go.busy} disabled={!lib}>Use this library</Button>
      </div>
    </form>
  )
}

// Search looks in the linked library and PubMed together.
function Search({ bib, doc, onPick }: { bib: Bib; doc: number; onPick: (key: string, b: Bib) => void }) {
  const [q, setQ] = useState('')
  const [mine, setMine] = useState<Row[]>([])
  const [found, setFound] = useState<Paper[]>([])
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    const t = q.trim()
    if (t.length < 2) {
      setMine([])
      setFound([])
      setBusy(false)
      return
    }
    let live = true
    // A pause in typing before asking (PubMed is paced for everyone).
    const timer = setTimeout(() => {
      setBusy(true)
      void Promise.all([
        rapi.items(bib.library, { q: t }).catch(() => [] as Row[]),
        rapi.pubmed({ q: t, limit: 10 }).then((r) => r.papers ?? []).catch(() => [] as Paper[]),
      ]).then(([a, b]) => {
        if (!live) return
        setMine(a.slice(0, 20))
        setFound(b)
        setBusy(false)
      })
    }, 300)
    return () => { live = false; clearTimeout(timer) }
  }, [q, bib.library])
  const pick = useAction(async (row: { id?: number; pmid?: string }) => {
    let id = row.id
    if (!id && row.pmid) {
      const added = await rapi.addPubMed(bib.library, [row.pmid], bib.collection || undefined)
      id = added[0]?.id
    } else if (id && bib.collection && !(String(id) in bib.keys)) {
      await rapi.batch(bib.library, { ids: [id], addTo: bib.collection })
    }
    const now = (await bibApi.refresh(doc)).find((b) => b.id === bib.id) ?? bib
    const key = id ? now.keys[String(id)] : undefined
    if (!key) throw new ApiError(422, 'not_added', 'That reference could not be added to the bibliography.')
    onPick(key, now)
  })
  const inLibrary = useMemo(() => new Set(mine.map((r) => r.pmid).filter(Boolean)), [mine])
  return (
    <div className="stack ty-cite">
      <Field label="Search" type="search" autoFocus value={q} onChange={(e) => setQ(e.target.value)} />
      <ErrorText error={pick.error} />
      {busy && <Loading />}
      {mine.length > 0 && (
        <section aria-label="In your library">
          <h3 className="ty-cite-head">Library</h3>
          <ul className="ty-cite-list">
            {mine.map((r) => (
              <li key={r.id}>
                <button type="button" disabled={pick.busy} onClick={() => void pick.run({ id: r.id })}>
                  <span className="ty-cite-title">{r.title}</span>
                  <span className="ty-cite-meta">{[r.authors, r.year].filter(Boolean).join(', ')}</span>
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}
      {found.filter((p) => !inLibrary.has(p.pmid)).length > 0 && (
        <section aria-label="PubMed">
          <h3 className="ty-cite-head">PubMed</h3>
          <ul className="ty-cite-list">
            {found.filter((p) => !inLibrary.has(p.pmid)).map((p) => (
              <li key={p.pmid}>
                <button type="button" disabled={pick.busy} onClick={() => void pick.run({ pmid: p.pmid })}>
                  <span className="ty-cite-title">{p.title}</span>
                  <span className="ty-cite-meta">{[p.authors.slice(0, 3).join(', '), p.journal, p.year].filter(Boolean).join(' · ')}</span>
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  )
}

// Choice is a labelled select laid out as the shared Field.
function Choice({ label, value, onChange, children }: { label: string; value: string | number; onChange: (v: string) => void; children: ReactNode }) {
  const id = useId()
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <select id={id} value={value} onChange={(e) => onChange(e.target.value)}>{children}</select>
    </div>
  )
}
