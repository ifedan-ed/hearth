// Editing a record's citation: the fields a citation style uses most, as
// a form. Authors and editors are one per line, "Family, Given" (an
// organisation on a line without a comma). Fields the form does not show
// (a conference's place, a translator, ...) are kept as they are: the
// form edits a copy of the record's CSL item, not a new one.
import { useEffect, useState } from 'react'
import { Button, ErrorText, Field, useAction } from '../../ui/ui'
import { containerLabel, rapi, TYPES, yearOf, type CSL, type CSLName, type RecordFull } from './rapi'

// The suffixes a name may end in ("Smith, John, Jr."), as the importer
// knows them (internal/bibfmt/names.go).
const suffix = /^(jr\.?|sr\.?|ii|iii|iv|v|2nd|3rd)$/i
const familyText = (n: CSLName) => [n['non-dropping-particle'], n.family].filter(Boolean).join(' ')
const nameLine = (n: CSLName) => n.literal || [familyText(n), [n.given, n['dropping-particle']].filter(Boolean).join(' '), n.suffix].filter(Boolean).join(', ')

/** namesText writes names one per line, "Family, Given". */
export function namesText(names: CSLName[] | undefined): string {
  return (names ?? []).map(nameLine).join('\n')
}

/** parseNames reads names written one per line. A line left as it was
 * keeps its name's own parts (was), and a changed one its particle. */
export function parseNames(text: string, was: CSLName[] = []): CSLName[] {
  return text.split('\n').map((l) => l.trim()).filter(Boolean).map((l) => {
    const same = was.find((n) => nameLine(n).trim() === l)
    if (same) return same
    const [family, ...rest] = l.split(',').map((p) => p.trim())
    if (!rest.length) return { literal: l }
    const end = rest.length > 1 && suffix.test(rest[rest.length - 1]) ? { suffix: rest.pop() } : {}
    const kin = was.find((n) => n.family && familyText(n) === family)
    const own = kin?.['non-dropping-particle'] ? { 'non-dropping-particle': kin['non-dropping-particle'], family: kin.family } : { family }
    return { ...own, given: rest.join(', '), ...end }
  })
}

/** tagsOf reads tags written with commas between them. One of the
 * record's own that has a comma in it, still standing whole, is one tag. */
export function tagsOf(text: string, was: string[]): string[] {
  const plain = (t: string) => t.split(',').map((p) => p.trim()).join(',')
  const whole = was.filter((t) => t.includes(','))
  let rest = `,${plain(text)},`
  whole.forEach((t, i) => { rest = rest.replace(`,${plain(t)},`, () => `,\u0000${i},`) })
  return rest.split(',').filter(Boolean).map((t) => (t[0] === '\u0000' ? whole[Number(t.slice(1))] : t))
}

type Form = {
  type: string; title: string; authors: string; editors: string; container: string; year: string; month: string; day: string
  volume: string; issue: string; page: string; publisher: string; place: string; doi: string; isbn: string; pmid: string; pmcid: string
  url: string; abstract: string; tags: string
}

/** formOf is the form as it opens on an item. */
export function formOf(it: CSL | null, tags: string[]): Form {
  const d = it?.issued?.['date-parts']?.[0] ?? []
  return {
    type: it?.type ?? 'article-journal', title: it?.title ?? '', authors: namesText(it?.author), editors: namesText(it?.editor),
    container: it?.['container-title'] ?? '', year: it ? String(yearOf(it) || '') : '', month: d[1] ? String(d[1]) : '', day: d[2] ? String(d[2]) : '',
    volume: it?.volume ?? '', issue: it?.issue ?? '', page: it?.page ?? '', publisher: it?.publisher ?? '', place: it?.['publisher-place'] ?? '',
    doi: it?.DOI ?? '', isbn: it?.ISBN ?? '', pmid: it?.PMID ?? '', pmcid: it?.PMCID ?? '', url: it?.URL ?? '', abstract: it?.abstract ?? '', tags: tags.join(', '),
  }
}

/** itemOf applies what was changed in the form to a copy of the item. */
export function itemOf(base: CSL | null, f: Form, initial: Form): CSL {
  const it: CSL = { ...(base ?? { type: f.type }) }
  if (f.type !== initial.type) it.type = f.type
  const set = (k: keyof CSL, field: keyof Form) => {
    if (f[field] === initial[field]) return
    const t = f[field].trim()
    if (t) (it as Record<string, unknown>)[k] = t
    else delete (it as Record<string, unknown>)[k]
  }
  set('title', 'title')
  set('container-title', 'container')
  set('volume', 'volume')
  set('issue', 'issue')
  set('page', 'page')
  set('publisher', 'publisher')
  set('publisher-place', 'place')
  set('DOI', 'doi')
  set('ISBN', 'isbn')
  set('PMID', 'pmid')
  set('PMCID', 'pmcid')
  set('URL', 'url')
  set('abstract', 'abstract')
  // Free-text names and a single date can represent only part of CSL.
  // Leave particles, suffixes and date ranges intact on unrelated edits.
  if (f.authors !== initial.authors) {
    const authors = parseNames(f.authors, base?.author)
    if (authors.length) it.author = authors
    else delete it.author
  }
  if (f.editors !== initial.editors) {
    const editors = parseNames(f.editors, base?.editor)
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
  // data is the form's changes laid over an item (now: the record as it
  // is at the save, which someone else may have changed since it opened).
  const data = (now?: RecordFull) => {
    const was = record?.tags ?? []
    const tags = tagsOf(f.tags, was)
    return {
      csl: itemOf(now?.csl ?? null, f, initial),
      tags: [...(now?.tags ?? []).filter((t) => tags.includes(t) || !was.includes(t)), ...tags.filter((t) => !was.includes(t) && !now?.tags.includes(t))],
      setTags: f.tags !== initial.tags,
    }
  }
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
export function RecordEditor({ record, onCancel, onSaved, onDirty }: {
  record: RecordFull; onCancel: () => void; onSaved: (r: RecordFull) => void
  // onDirty: whether something here would be lost by leaving.
  onDirty: (dirty: boolean) => void
}) {
  const draft = useCitation(record)
  useEffect(() => {
    onDirty(draft.dirty)
    return () => onDirty(false)
  }, [draft.dirty, onDirty])
  const save = useAction(async () => onSaved(await rapi.update(record.id, draft.data(await rapi.item(record.id)))))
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
