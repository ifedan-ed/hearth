// Editing a record's citation: the fields a citation style uses most, as
// a form. Authors and editors are one per line, "Family, Given" (an
// organisation on a line without a comma). Fields the form does not show
// (a conference's place, a translator, ...) are kept as they are: the
// form edits a copy of the record's CSL item, not a new one.
import { useState } from 'react'
import { Button, ErrorText, Field, useAction } from '../../ui/ui'
import { containerLabel, rapi, TYPES, yearOf, type CSL, type CSLName, type RecordFull } from './rapi'

/** namesText writes names one per line, "Family, Given". */
export function namesText(names: CSLName[] | undefined): string {
  return (names ?? []).map((n) => (n.literal ? n.literal : [n.family, n.given].filter(Boolean).join(', '))).join('\n')
}

/** parseNames reads names written one per line. */
export function parseNames(text: string): CSLName[] {
  return text.split('\n').map((l) => l.trim()).filter(Boolean).map((l) => {
    const i = l.indexOf(',')
    if (i < 0) return { literal: l }
    return { family: l.slice(0, i).trim(), given: l.slice(i + 1).trim() }
  })
}

type Form = {
  type: string; title: string; authors: string; editors: string; container: string; year: string; month: string; day: string
  volume: string; issue: string; page: string; publisher: string; place: string; doi: string; isbn: string; pmid: string; pmcid: string
  url: string; abstract: string; tags: string
}

function formOf(it: CSL | null, tags: string[]): Form {
  const d = it?.issued?.['date-parts']?.[0] ?? []
  return {
    type: it?.type ?? 'article-journal', title: it?.title ?? '', authors: namesText(it?.author), editors: namesText(it?.editor),
    container: it?.['container-title'] ?? '', year: it ? String(yearOf(it) || '') : '', month: d[1] ? String(d[1]) : '', day: d[2] ? String(d[2]) : '',
    volume: it?.volume ?? '', issue: it?.issue ?? '', page: it?.page ?? '', publisher: it?.publisher ?? '', place: it?.['publisher-place'] ?? '',
    doi: it?.DOI ?? '', isbn: it?.ISBN ?? '', pmid: it?.PMID ?? '', pmcid: it?.PMCID ?? '', url: it?.URL ?? '', abstract: it?.abstract ?? '', tags: tags.join(', '),
  }
}

/** itemOf applies the form to a copy of the item. */
function itemOf(base: CSL | null, f: Form, initial: Form): CSL {
  const it: CSL = { ...(base ?? { type: f.type }), type: f.type }
  const set = (k: keyof CSL, v: string) => {
    const t = v.trim()
    if (t) (it as Record<string, unknown>)[k] = t
    else delete (it as Record<string, unknown>)[k]
  }
  set('title', f.title)
  set('container-title', f.container)
  set('volume', f.volume)
  set('issue', f.issue)
  set('page', f.page)
  set('publisher', f.publisher)
  set('publisher-place', f.place)
  set('DOI', f.doi)
  set('ISBN', f.isbn)
  set('PMID', f.pmid)
  set('PMCID', f.pmcid)
  set('URL', f.url)
  set('abstract', f.abstract)
  // Free-text names and a single date can represent only part of CSL.
  // Leave particles, suffixes and date ranges intact on unrelated edits.
  if (f.authors !== initial.authors) {
    const authors = parseNames(f.authors)
    if (authors.length) it.author = authors
    else delete it.author
  }
  if (f.editors !== initial.editors) {
    const editors = parseNames(f.editors)
    if (editors.length) it.editor = editors
    else delete it.editor
  }
  if (f.year !== initial.year || f.month !== initial.month || f.day !== initial.day) {
    const y = Number(f.year)
    if (y) {
      const parts: number[] = [y]
      if (Number(f.month)) {
        parts.push(Number(f.month))
        if (Number(f.day)) parts.push(Number(f.day))
      }
      it.issued = { 'date-parts': [parts] }
    } else delete it.issued
  }
  return it
}

function dateMessage(f: Form, initial: Form): string {
  if (f.year === initial.year && f.month === initial.month && f.day === initial.day) return ''
  const year = f.year.trim()
  const month = f.month.trim()
  const day = f.day.trim()
  if (!year && !month && !day) return ''
  if (!/^-?\d{1,4}$/.test(year) || !Number(year)) return 'Enter a year to complete the publication date.'
  if (!month && !day) return ''
  if (!/^\d{1,2}$/.test(month) || Number(month) < 1 || Number(month) > 12) return 'Enter a month from 1 to 12.'
  if (!day) return ''
  const date = new Date(0)
  date.setUTCFullYear(Number(year), Number(month), 0)
  const max = date.getUTCDate()
  return /^\d{1,2}$/.test(day) && Number(day) >= 1 && Number(day) <= max ? '' : `Enter a day from 1 to ${max}.`
}

/** The add window owns its draft, so a visit to another tab cannot
 * throw away fields. Existing records keep all their original CSL data. */
export function useCitation(record?: RecordFull) {
  const [initial] = useState(() => formOf(record?.csl ?? null, record?.tags ?? []))
  const [f, setF] = useState(initial)
  const up = (k: keyof Form) => (e: { target: { value: string } }) => setF({ ...f, [k]: e.target.value })
  const dirty = (Object.keys(f) as (keyof Form)[]).some((key) => f[key] !== initial[key])
  const data = () => ({
    csl: itemOf(record?.csl ?? null, f, initial),
    tags: f.tags.split(',').map((t) => t.trim()).filter(Boolean),
  })
  return { f, up, dirty, data, dateError: dateMessage(f, initial), reset: () => setF(initial) }
}

/** A short first page when adding by hand. The record sidebar keeps
 * every field in view when editing a saved reference. */
export function CitationFields({ draft, adding }: { draft: ReturnType<typeof useCitation>; adding?: boolean }) {
  const { f, up } = draft
  const book = ['book', 'chapter', 'report', 'thesis'].includes(f.type)
  const online = f.type === 'webpage' || f.type === 'software'
  const address = <Field label="Web address" value={f.url} onChange={up('url')} type="url" />
  const doi = <Field label="DOI" value={f.doi} onChange={up('doi')} />
  const extra = (
    <>
      {book && <label className="field"><span>Editors</span><textarea value={f.editors} onChange={up('editors')} rows={2} /></label>}
      <div className="ref-editor-row">
        <Field label="Month" value={f.month} onChange={up('month')} inputMode="numeric" />
        <Field label="Day" value={f.day} onChange={up('day')} inputMode="numeric" />
      </div>
      <div className="ref-editor-row">
        <Field label="Volume" value={f.volume} onChange={up('volume')} />
        <Field label="Issue" value={f.issue} onChange={up('issue')} />
        <Field label="Pages" value={f.page} onChange={up('page')} />
      </div>
      {book && <div className="ref-editor-row">
        <Field label="Publisher" value={f.publisher} onChange={up('publisher')} />
        <Field label="Place" value={f.place} onChange={up('place')} />
      </div>}
      {(book || online) && doi}
      <div className="ref-editor-row">
        <Field label="PMID" value={f.pmid} onChange={up('pmid')} inputMode="numeric" />
        <Field label="PMCID" value={f.pmcid} onChange={up('pmcid')} />
      </div>
      {!online && address}
      <label className="field"><span>Abstract</span><textarea value={f.abstract} onChange={up('abstract')} rows={5} /></label>
      <Field label="Tags, separated by commas" value={f.tags} onChange={up('tags')} />
    </>
  )
  return (
    <>
      <div className="ref-editor-type">
        <label className="field">
          <span>Type</span>
          <select value={f.type} onChange={up('type')}>
            {TYPES.map(([v, label]) => <option key={v} value={v}>{label}</option>)}
          </select>
        </label>
        <Field label="Year" value={f.year} onChange={up('year')} inputMode="numeric" />
      </div>
      {draft.dateError && <p className="field-error" role="alert">{draft.dateError}</p>}
      <label className="field"><span>Title</span><textarea value={f.title} onChange={up('title')} rows={2} required /></label>
      <label className="field"><span>Authors <span className="muted"> · Family, Given · one per line</span></span><textarea value={f.authors} onChange={up('authors')} rows={adding ? 2 : 4} /></label>
      <div className={adding ? 'ref-add-publication' : 'stack'}>
        <Field label={containerLabel(f.type)} value={f.container} onChange={up('container')} />
        {book ? <Field label="ISBN" value={f.isbn} onChange={up('isbn')} />
          : online ? address : doi}
      </div>
      {adding ? (
        <details className="ref-extra">
          <summary>More details</summary>
          <div className="stack">{extra}</div>
        </details>
      ) : extra}
    </>
  )
}

/** Edit a saved reference in the sidebar. */
export function RecordEditor({ record, onCancel, onSaved }: {
  record: RecordFull; onCancel: () => void; onSaved: (r: RecordFull) => void
}) {
  const draft = useCitation(record)
  const save = useAction(async () => onSaved(await rapi.update(record.id, { ...draft.data(), setTags: true })))
  return (
    <form className="ref-editor" onSubmit={(e) => { e.preventDefault(); if (!save.busy && !draft.dateError && draft.f.title.trim()) void save.run() }}>
      <CitationFields draft={draft} />
      <ErrorText error={save.error} />
      <div className="actions">
        <Button kind="ghost" type="button" onClick={onCancel}>Cancel</Button>
        <Button kind="primary" type="submit" busy={save.busy} disabled={!draft.f.title.trim() || !!draft.dateError}>Save</Button>
      </div>
    </form>
  )
}
