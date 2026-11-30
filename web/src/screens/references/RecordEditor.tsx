// Editing a record's citation: the fields a citation style uses most, as
// a form. Authors and editors are one per line, "Family, Given" (an
// organisation on a line without a comma). Fields the form does not show
// (a conference's place, a translator, ...) are kept as they are: the
// form edits a copy of the record's CSL item, not a new one.
import { useState } from 'react'
import { Button, ErrorText, Field, useAction } from '../../ui/ui'
import { rapi, TYPES, yearOf, type Collection, type CSL, type CSLName, type RecordFull } from './rapi'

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
  volume: string; issue: string; page: string; publisher: string; place: string; doi: string; pmid: string; pmcid: string
  url: string; abstract: string; tags: string
}

function formOf(it: CSL | null, tags: string[]): Form {
  const d = it?.issued?.['date-parts']?.[0] ?? []
  return {
    type: it?.type ?? 'article-journal', title: it?.title ?? '', authors: namesText(it?.author), editors: namesText(it?.editor),
    container: it?.['container-title'] ?? '', year: it ? String(yearOf(it) || '') : '', month: d[1] ? String(d[1]) : '', day: d[2] ? String(d[2]) : '',
    volume: it?.volume ?? '', issue: it?.issue ?? '', page: it?.page ?? '', publisher: it?.publisher ?? '', place: it?.['publisher-place'] ?? '',
    doi: it?.DOI ?? '', pmid: it?.PMID ?? '', pmcid: it?.PMCID ?? '', url: it?.URL ?? '', abstract: it?.abstract ?? '', tags: tags.join(', '),
  }
}

/** itemOf applies the form to a copy of the item. */
function itemOf(base: CSL | null, f: Form): CSL {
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
  set('PMID', f.pmid)
  set('PMCID', f.pmcid)
  set('URL', f.url)
  set('abstract', f.abstract)
  const authors = parseNames(f.authors)
  const editors = parseNames(f.editors)
  if (authors.length) it.author = authors
  else delete it.author
  if (editors.length) it.editor = editors
  else delete it.editor
  const y = Number(f.year)
  if (y) {
    const parts: number[] = [y]
    if (Number(f.month)) {
      parts.push(Number(f.month))
      if (Number(f.day)) parts.push(Number(f.day))
    }
    it.issued = { 'date-parts': [parts] }
  } else delete it.issued
  return it
}

export function RecordEditor({ record, lib, collection, onCancel, onSaved }: {
  record?: RecordFull; lib?: number; collection?: number; collections?: Collection[]; onCancel: () => void; onSaved: (r: RecordFull) => void
}) {
  const [f, setF] = useState<Form>(() => formOf(record?.csl ?? null, record?.tags ?? []))
  const up = (k: keyof Form) => (e: { target: { value: string } }) => setF({ ...f, [k]: e.target.value })
  const save = useAction(async () => {
    const it = itemOf(record?.csl ?? null, f)
    const tags = f.tags.split(',').map((t) => t.trim()).filter(Boolean)
    const r = record
      ? await rapi.update(record.id, { csl: it, tags, setTags: true })
      : await rapi.create(lib!, it, collection || undefined, tags)
    onSaved(r)
  })
  const book = f.type === 'book' || f.type === 'chapter' || f.type === 'report' || f.type === 'thesis'
  return (
    <form className="ref-editor" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
      <label className="field">
        <span>Type</span>
        <select value={f.type} onChange={up('type')}>
          {TYPES.map(([v, label]) => <option key={v} value={v}>{label}</option>)}
        </select>
      </label>
      <label className="field"><span>Title</span><textarea value={f.title} onChange={up('title')} rows={3} required /></label>
      <label className="field"><span>Authors, one per line (Family, Given)</span><textarea value={f.authors} onChange={up('authors')} rows={4} /></label>
      {book && <label className="field"><span>Editors</span><textarea value={f.editors} onChange={up('editors')} rows={2} /></label>}
      <Field label={f.type === 'chapter' ? 'Book title' : f.type === 'paper-conference' ? 'Proceedings' : book ? 'Series' : 'Journal'} value={f.container} onChange={up('container')} />
      <div className="ref-editor-row">
        <Field label="Year" value={f.year} onChange={up('year')} inputMode="numeric" />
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
      <Field label="DOI" value={f.doi} onChange={up('doi')} />
      <div className="ref-editor-row">
        <Field label="PMID" value={f.pmid} onChange={up('pmid')} inputMode="numeric" />
        <Field label="PMCID" value={f.pmcid} onChange={up('pmcid')} />
      </div>
      <Field label="Web address" value={f.url} onChange={up('url')} type="url" />
      <label className="field"><span>Abstract</span><textarea value={f.abstract} onChange={up('abstract')} rows={5} /></label>
      <Field label="Tags, separated by commas" value={f.tags} onChange={up('tags')} />
      <ErrorText error={save.error} />
      <div className="actions">
        <Button kind="ghost" type="button" onClick={onCancel}>Cancel</Button>
        <Button kind="primary" type="submit" busy={save.busy} disabled={!f.title.trim()}>{record ? 'Save' : 'Add'}</Button>
      </div>
    </form>
  )
}
