// Columns, values and views, shared by tables (the Tables app and Spaces'
// lists) and Spaces' document libraries: showing a value of any column
// kind, editing one, a form of columns (a new row, a file's properties, a
// list's form), and the dialogs that make columns and views.
// SharePoint's behaviour, Hearth's controls.
import { useEffect, useId, useState, type FormEvent, type KeyboardEvent, type ReactNode } from 'react'
import { api, type Schemas } from '../../api/client'
import { Button, Dialog, ErrorText, Field, IconButton, useAction } from '../../ui/ui'
import { choiceColours, colourNames, colourOf, columnKinds, type Column, type ColumnSettings, type Filter, type SimpleView, type Sort, tapi } from './tapi'
import './picks.css'
import '../../ui/shared.css'

// Names of the people and looked-up items values mention, as the server
// sends them with a list or folder.
export type Names = { people: Record<string, string>; lookups: Record<string, Record<string, string>> }

const dateFmt = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })
const dateTimeFmt = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

// Number formats by their settings, made once: making an Intl.NumberFormat
// costs far more than formatting with one, and the grid formats every
// number cell that scrolls into view.
const numberFmts = new Map<string, Intl.NumberFormat>()
function numberFmt(key: string, opts: Intl.NumberFormatOptions) {
  let f = numberFmts.get(key)
  if (!f) numberFmts.set(key, (f = new Intl.NumberFormat(undefined, opts)))
  return f
}

// formatValue is a value as text: dates in the reader's own format,
// currencies with their sign, yes/no, names for people and lookups.
export function formatValue(col: Pick<Column, 'kind' | 'settings' | 'key'>, v: unknown, names?: Names): string {
  if (v === undefined || v === null || v === '') return ''
  const s = col.settings ?? {}
  switch (col.kind) {
    case 'boolean':
      return v ? 'Yes' : 'No'
    case 'date':
      return typeof v === 'string' ? dateFmt.format(new Date(v + 'T00:00:00')) : ''
    case 'datetime':
      return typeof v === 'string' ? dateTimeFmt.format(new Date(v)) : ''
    case 'currency':
      return typeof v === 'number' ? numberFmt(`c:${s.currency || 'EUR'}`, { style: 'currency', currency: s.currency || 'EUR' }).format(v) : ''
    case 'number':
      return typeof v === 'number' ? numberFmt(`n:${s.decimals ?? 6}`, { maximumFractionDigits: s.decimals ?? 6 }).format(v) : ''
    case 'rating':
      return typeof v === 'number' ? '★'.repeat(v) + '☆'.repeat(5 - v) : ''
    case 'multichoice':
      return Array.isArray(v) ? v.join(', ') : ''
    case 'person': {
      const ids = Array.isArray(v) ? v : [v]
      return ids.map((id) => names?.people[String(id)] ?? (names ? 'Deleted person' : `#${id}`)).join(', ')
    }
    case 'lookup':
      return names?.lookups[col.key]?.[String(v)] ?? `#${v}`
    case 'calculated':
      if (s.resultKind === 'boolean') return v ? 'Yes' : 'No'
      if (s.resultKind === 'number' && typeof v === 'number') return numberFmt('', {}).format(v)
      if (s.resultKind === 'date' && typeof v === 'string' && /^\d{4}-\d\d-\d\d/.test(v)) return dateFmt.format(new Date(v.slice(0, 10) + 'T00:00:00'))
      return String(v)
  }
  return String(v)
}

// ValueView shows a value; addresses and mail are links.
export function ValueView({ col, value, names }: { col: Column; value: unknown; names?: Names }) {
  const text = formatValue(col, value, names)
  if (!text) return null
  if (col.kind === 'url' && typeof value === 'string') return <a href={value} target="_blank" rel="noopener noreferrer">{text}</a>
  if (col.kind === 'email' && typeof value === 'string') return <a href={`mailto:${value}`}>{text}</a>
  if (col.kind === 'phone' && typeof value === 'string') return <a href={`tel:${value.replace(/[^\d+]/g, '')}`}>{text}</a>
  if (col.kind === 'note') return <span className="space-note">{text}</span>
  return <>{text}</>
}

// readNumber reads a number as people type and spreadsheets copy it: with
// a currency or a percent sign ("€ 12", "12 %"), in brackets for minus
// ("(500.00)"), with thousands set apart ("1,234.50", "12,34,567",
// "1.234.567,8", "1 234") and with a decimal comma ("12,5"). One comma
// before three digits sets thousands apart, one point never does. After
// it letters are a currency ("12 EUR", "12 kr"), never "5k". What is
// none of these is no number, never a guess.
export function readNumber(text: string): number | undefined {
  const brackets = /^[^\d(]*\([^()]*\)\D*$/.test(text)
  const plain = text.replace(/\s/g, '').replace('\u2212', '-')
  if (!/\d\P{L}*(F?[A-Z]{3}|kr|zł|Kč|Ft|lei|[đ元円원])?\P{L}*$/u.test(plain)) return undefined
  const t = plain.replace(/^\(?\p{L}+\.?/u, '').replace(/^[^\d.,+-]+|[^\d.,]+$/g, '')
  const m = /^([+-]?)([\d.,]*\d[\d.,]*)(e[+-]?\d+)?$/i.exec(t)
  if (!m || (brackets && m[1])) return undefined
  let d = m[2]
  if (/^[1-9]\d{0,2}(,\d{2,3})*,\d{3}(\.\d*)?$/.test(d)) d = d.replaceAll(',', '')
  else if (/^[1-9]\d{0,2}(\.\d{3})+,\d*$/.test(d) || /^[1-9]\d{0,2}(\.\d{3}){2,}$/.test(d)) d = d.replaceAll('.', '').replace(',', '.')
  else if (/^\d*,\d*$/.test(d)) d = d.replace(',', '.')
  const n = Number((brackets ? '-' : m[1]) + d + (m[3] ?? ''))
  return Number.isFinite(n) ? n : undefined
}

// toLocal turns a stored datetime into a datetime-local field's value, for both grid cells and the record editor.
export function toLocal(v: unknown) {
  if (typeof v !== 'string' || !v) return ''
  const d = new Date(v)
  if (Number.isNaN(d.getTime())) return ''
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}

// ValueInput edits one value of a column, sending what the server keeps:
// numbers as numbers, people and lookups as ids, dates as YYYY-MM-DD.
export function ValueInput({ col, value, onChange, names, lookupItems }: {
  col: Column
  value: unknown
  onChange: (v: unknown) => void
  names?: Names
  // The items one may pick for a lookup column (id -> title).
  lookupItems?: Record<string, string>
}) {
  const id = useId()
  const s = col.settings ?? {}
  const label = (
    <label htmlFor={id}>{col.title}{col.required && <span aria-hidden> *</span>}</label>
  )
  const wrap = (input: ReactNode) => <div className="field">{label}{input}</div>
  switch (col.kind) {
    case 'note':
      return wrap(<textarea id={id} className="space-textarea" rows={4} value={(value as string) ?? ''} required={col.required} onChange={(e) => onChange(e.target.value)} />)
    case 'number':
    case 'currency':
      return wrap(<input id={id} type="number" step={s.decimals !== undefined ? 1 / 10 ** s.decimals : col.kind === 'currency' ? 0.01 : 'any'}
        min={s.min} max={s.max} required={col.required} value={value === undefined || value === null ? '' : String(value)}
        onChange={(e) => onChange(e.target.value === '' ? null : Number(e.target.value))} />)
    case 'rating':
      return (
        <fieldset className="choice">
          <legend>{col.title}</legend>
          {[1, 2, 3, 4, 5].map((n) => (
            <label key={n}><input type="radio" name={id} checked={value === n} onChange={() => onChange(n)} />{n}</label>
          ))}
          {!col.required && <label><input type="radio" name={id} checked={value === undefined || value === null} onChange={() => onChange(null)} />None</label>}
        </fieldset>
      )
    case 'boolean':
      return (
        <label className="check-row"><input type="checkbox" checked={!!value} onChange={(e) => onChange(e.target.checked)} />{col.title}</label>
      )
    case 'date':
      return wrap(<input id={id} type="date" required={col.required} value={(value as string) ?? ''} onChange={(e) => onChange(e.target.value || null)} />)
    case 'datetime':
      return wrap(<input id={id} type="datetime-local" required={col.required} value={toLocal(value)}
        onChange={(e) => onChange(e.target.value ? new Date(e.target.value).toISOString() : null)} />)
    case 'choice':
      return wrap(
        <select id={id} required={col.required} value={(value as string) ?? ''} onChange={(e) => onChange(e.target.value || null)}>
          <option value="">{col.required ? 'Pick one' : 'None'}</option>
          {(s.choices ?? []).map((c) => <option key={c}>{c}</option>)}
        </select>,
      )
    case 'multichoice': {
      const set = new Set(Array.isArray(value) ? (value as string[]) : [])
      return (
        <fieldset className="choice">
          <legend>{col.title}</legend>
          {(s.choices ?? []).map((c) => (
            <label key={c}><input type="checkbox" checked={set.has(c)} onChange={(e) => {
              const next = new Set(set)
              if (e.target.checked) next.add(c)
              else next.delete(c)
              onChange([...next])
            }} />{c}</label>
          ))}
        </fieldset>
      )
    }
    case 'person':
      return <PersonInput col={col} value={value} onChange={onChange} names={names} />
    case 'lookup':
      return wrap(<LookupInput id={id} col={col} value={value} onChange={onChange} names={names} items={lookupItems} />)
    case 'calculated':
      return null
    case 'url':
      return wrap(<input id={id} type="url" required={col.required} value={(value as string) ?? ''} onChange={(e) => onChange(e.target.value)} placeholder="https://" />)
    case 'email':
      return wrap(<input id={id} type="email" required={col.required} value={(value as string) ?? ''} onChange={(e) => onChange(e.target.value)} />)
    case 'phone':
      return wrap(<input id={id} type="tel" required={col.required} value={(value as string) ?? ''} onChange={(e) => onChange(e.target.value)} />)
  }
  return wrap(<input id={id} required={col.required} maxLength={s.maxLength || 255} value={(value as string) ?? ''} onChange={(e) => onChange(e.target.value)} />)
}

// LookupInput picks a row of the looked-up table: items when the form
// brought them, else the first 500 of that table, as a form offers. The
// names a grid holds are only those its rows use already; the value set
// keeps its name from there.
function LookupInput({ id, col, value, onChange, names, items }: {
  id: string; col: Column; value: unknown; onChange: (v: unknown) => void; names?: Names; items?: Record<string, string>
}) {
  const from = col.settings?.lookupListId, by = col.settings?.lookupColumn || 'title'
  const [rows, setRows] = useState<[string, string][]>([])
  useEffect(() => {
    if (items || !from) return
    let live = true
    tapi.rows(from, { sort: [{ column: by }] }, { limit: 500 }).then((p) => {
      if (live) setRows(p.rows.map((r) => [String(r.id), typeof r.data[by] === 'string' ? r.data[by] : '']))
    }, () => { /* the names held are offered */ })
    return () => { live = false }
  }, [items, from, by])
  const now = value === undefined || value === null ? '' : String(value)
  const offered = items ? Object.entries(items) : rows.length ? rows : Object.entries(names?.lookups[col.key] ?? {})
  const known = !now || offered.some(([k]) => k === now)
  return (
    <select id={id} required={col.required} value={now} onChange={(e) => onChange(e.target.value ? Number(e.target.value) : null)}>
      <option value="">None</option>
      {!known && <option value={now}>{names?.lookups[col.key]?.[now] || `#${now}`}</option>}
      {offered.map(([k, t]) => <option key={k} value={k}>{t || `#${k}`}</option>)}
    </select>
  )
}

type Person = Schemas['Person']

// PersonInput picks one person, or several where the column allows,
// found by name (as the Teams screen finds them).
function PersonInput({ col, value, onChange, names }: { col: Column; value: unknown; onChange: (v: unknown) => void; names?: Names }) {
  const id = useId()
  const multiple = !!col.settings?.multiple
  const ids: number[] = Array.isArray(value) ? (value as number[]) : typeof value === 'number' ? [value] : []
  const [known, setKnown] = useState<Record<string, string>>({})
  const [q, setQ] = useState('')
  const [found, setFound] = useState<Person[]>([])
  useEffect(() => {
    if (q.trim().length < 1) {
      setFound([])
      return
    }
    // An answer to words typed before is dropped.
    let live = true
    const show = (people: Person[]) => { if (live) setFound(people) }
    const t = setTimeout(() => {
      api<Schemas['PeopleOutputBody']>('GET', `/people?q=${encodeURIComponent(q)}`).then((r) => show(r.people ?? []), () => show([]))
    }, 200)
    return () => { live = false; clearTimeout(t) }
  }, [q])
  const name = (n: number) => known[n] ?? names?.people[String(n)] ?? (names ? 'Deleted person' : `#${n}`)
  const pick = (p: Person) => {
    setKnown((k) => ({ ...k, [p.id]: p.displayName || p.username }))
    // Kept where the names came from too: a filter's chip names the person.
    if (names) names.people[p.id] = p.displayName || p.username
    setQ('')
    setFound([])
    onChange(multiple ? [...new Set([...ids, p.id])] : p.id)
  }
  // Enter takes the one meant, the arrows walk the names found.
  const keys = (e: KeyboardEvent<HTMLElement>) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key]
    const typed = e.target instanceof HTMLInputElement
    const one = typed && e.key === 'Enter' && (found.length === 1 ? found[0] : found.find((p) => [p.displayName, p.username].includes(q.trim())))
    if (one) pick(one)
    else if (step && found.length) {
      const all = [...e.currentTarget.querySelectorAll<HTMLElement>('input, [role=option]')]
      all[all.indexOf(e.target as HTMLElement) + step]?.focus()
    } else return
    e.preventDefault()
    e.stopPropagation()
  }
  const drop = (n: number) => onChange(multiple ? ids.filter((x) => x !== n) : null)
  return (
    <div className="field" onKeyDown={keys}>
      <label htmlFor={id}>{col.title}{col.required && <span aria-hidden> *</span>}</label>
      {ids.length > 0 && (
        <div className="chips">
          {ids.map((n) => <span key={n} className="chip">{name(n)}<IconButton icon="x" label={`Remove ${name(n)}`} type="button" onClick={() => drop(n)} /></span>)}
        </div>
      )}
      {(multiple || ids.length === 0) && <input id={id} value={q} onChange={(e) => setQ(e.target.value)} placeholder="Find a person"
        ref={(x) => x?.setCustomValidity(q.trim() && 'Pick a person from the list')} autoComplete="off" />}
      {found.length > 0 && (
        <ul className="space-picks" role="listbox" aria-label={`People for ${col.title}`}>
          {found.map((p) => (
            <li key={p.id}><button type="button" role="option" aria-selected={false} onClick={() => pick(p)}>{p.displayName || p.username}<span className="muted"> {p.username}</span></button></li>
          ))}
        </ul>
      )}
    </div>
  )
}

// ValuesForm edits the values of several columns; submit sends only what
// changed for an existing item, or everything for a new one.
export function ValuesForm({ columns, values, names, lookupItems, onSubmit, submitLabel, busy, error, intro }: {
  columns: Column[]
  values: Record<string, unknown>
  names?: Names
  lookupItems?: Record<string, Record<string, string>>
  onSubmit: (changed: Record<string, unknown>) => void
  submitLabel: string
  busy?: boolean
  error?: unknown
  intro?: ReactNode
}) {
  const [draft, setDraft] = useState<Record<string, unknown>>(values)
  useEffect(() => setDraft(values), [values])
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const changed: Record<string, unknown> = {}
    for (const c of columns) {
      if (c.kind === 'calculated') continue
      if (JSON.stringify(draft[c.key] ?? null) !== JSON.stringify(values[c.key] ?? null)) changed[c.key] = draft[c.key] ?? null
    }
    onSubmit(changed)
  }
  return (
    <form className="stack" onSubmit={submit}>
      {intro}
      {columns.filter((c) => c.kind !== 'calculated').map((c) => (
        <ValueInput key={c.key} col={c} value={draft[c.key]} names={names} lookupItems={lookupItems?.[c.key]}
          onChange={(v) => setDraft((d) => ({ ...d, [c.key]: v }))} />
      ))}
      <ErrorText error={error} />
      <div className="actions"><Button kind="primary" type="submit" busy={busy}>{submitLabel}</Button></div>
    </form>
  )
}

// ColumnsAt is where a dialog saves columns and views: the API path
// they hang under (a table's, or a space's shared routes with the list or
// library named in the body), and the table itself (left out of a
// lookup's choices).
export type ColumnsAt = { path: string; body?: { listId?: number; libraryId?: number }; self?: number }

// ColumnDialog makes a column (of a table or a library) or changes one.
export function ColumnDialog({ open, onClose, at, column, lists, onSaved }: {
  open: boolean
  onClose: () => void
  at: ColumnsAt
  column?: Column
  // The space's lists, for a lookup's source.
  lists: { id: number; title: string }[]
  onSaved: () => void
}) {
  const [title, setTitle] = useState('')
  const [kind, setKind] = useState<Column['kind']>('text')
  const [required, setRequired] = useState(false)
  const [set, setSet] = useState<ColumnSettings>({})
  const [choices, setChoices] = useState('')
  useEffect(() => {
    if (!open) return
    setTitle(column?.title ?? '')
    setKind(column?.kind ?? 'text')
    setRequired(column?.required ?? false)
    setSet(column?.settings ?? {})
    setChoices((column?.settings?.choices ?? []).join('\n'))
  }, [open, column])
  const save = useAction(async () => {
    const settings: ColumnSettings = { ...set }
    if (kind === 'choice' || kind === 'multichoice') settings.choices = choices.split('\n').map((c) => c.trim()).filter(Boolean)
    if (column) await api('PUT', `${at.path}/columns/${column.id}`, { title, required, settings, position: column.position })
    else await api('POST', `${at.path}/columns`, { ...at.body, title, kind, required, settings })
    onSaved()
    onClose()
  })
  const num = (k: 'min' | 'max' | 'decimals', v: string) => setSet((x) => ({ ...x, [k]: v === '' ? undefined : Number(v) }))
  return (
    <Dialog open={open} title={column ? 'Edit column' : 'Add column'} onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
        <Field label="Name" required maxLength={100} value={title} onChange={(e) => setTitle(e.target.value)} autoFocus />
        <div className="field">
          <label htmlFor="col-kind">Type</label>
          <select id="col-kind" value={kind} disabled={!!column} onChange={(e) => { setKind(e.target.value as Column['kind']); setSet({}) }}>
            {columnKinds.filter((k) => k.kind !== 'lookup' || column || lists.some((l) => l.id !== at.self))
              .map((k) => <option key={k.kind} value={k.kind}>{k.name}</option>)}
          </select>
        </div>
        {(kind === 'choice' || kind === 'multichoice') && (
          <div className="field">
            <label htmlFor="col-choices">Choices, one per line</label>
            <textarea id="col-choices" className="space-textarea" rows={4} value={choices} onChange={(e) => setChoices(e.target.value)} required />
          </div>
        )}
        {(kind === 'choice' || kind === 'multichoice') && (
          <ChoiceColours choices={choices.split('\n').map((c) => c.trim()).filter(Boolean)} settings={set}
            onChange={(colors) => setSet((x) => ({ ...x, colors }))} />
        )}
        {(kind === 'number' || kind === 'currency') && (
          <div className="field-row">
            <Field label="Minimum" type="number" value={set.min ?? ''} onChange={(e) => num('min', e.target.value)} />
            <Field label="Maximum" type="number" value={set.max ?? ''} onChange={(e) => num('max', e.target.value)} />
            <Field label="Decimals" type="number" min={0} max={6} value={set.decimals ?? ''} onChange={(e) => num('decimals', e.target.value)} />
          </div>
        )}
        {kind === 'currency' && (
          <Field label="Currency (ISO code)" required pattern="[A-Z]{3}" maxLength={3} value={set.currency ?? ''} onChange={(e) => setSet((x) => ({ ...x, currency: e.target.value.toUpperCase() }))} />
        )}
        {(kind === 'text' || kind === 'note') && (
          <Field label="Longest value (characters)" type="number" min={1} max={10000} value={set.maxLength || ''} onChange={(e) => setSet((x) => ({ ...x, maxLength: e.target.value ? Number(e.target.value) : undefined }))} />
        )}
        {kind === 'person' && (
          <label className="check-row"><input type="checkbox" checked={!!set.multiple} onChange={(e) => setSet((x) => ({ ...x, multiple: e.target.checked }))} />Allow several people</label>
        )}
        {kind === 'lookup' && (
          <div className="field">
            <label htmlFor="col-lookup">Get information from</label>
            <select id="col-lookup" required value={set.lookupListId ?? ''} disabled={!!column} onChange={(e) => setSet((x) => ({ ...x, lookupListId: Number(e.target.value), lookupColumn: 'title' }))}>
              <option value="">Pick a list</option>
              {lists.filter((l) => l.id !== at.self).map((l) => <option key={l.id} value={l.id}>{l.title}</option>)}
            </select>
          </div>
        )}
        {kind === 'calculated' && (
          <>
            <div className="field">
              <label htmlFor="col-formula">Formula</label>
              <textarea id="col-formula" className="space-textarea mono" rows={3} required value={set.formula ?? ''} placeholder="[Price] * [Quantity]"
                onChange={(e) => setSet((x) => ({ ...x, formula: e.target.value }))} />
            </div>
            <div className="field">
              <label htmlFor="col-result">The result is</label>
              <select id="col-result" value={set.resultKind ?? 'text'} onChange={(e) => setSet((x) => ({ ...x, resultKind: e.target.value as ColumnSettings['resultKind'] }))}>
                <option value="text">Text</option><option value="number">Number</option><option value="boolean">Yes/No</option><option value="date">Date</option>
              </select>
            </div>
          </>
        )}
        {kind !== 'calculated' && kind !== 'boolean' && (
          <label className="check-row"><input type="checkbox" checked={required} onChange={(e) => setRequired(e.target.checked)} />Require that this column has information</label>
        )}
        <ErrorText error={save.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>{column ? 'Save' : 'Add'}</Button></div>
      </form>
    </Dialog>
  )
}

const ops: { op: Filter['op']; name: string }[] = [
  { op: 'eq', name: 'is equal to' }, { op: 'ne', name: 'is not equal to' }, { op: 'lt', name: 'is less than' },
  { op: 'gt', name: 'is greater than' }, { op: 'le', name: 'is at most' }, { op: 'ge', name: 'is at least' },
  { op: 'contains', name: 'contains' }, { op: 'empty', name: 'is empty' }, { op: 'notempty', name: 'is not empty' },
]

// ViewDialog makes or changes a view: its columns, filters (all must
// hold; [Me] and [Today] as values), sort and grouping.
export function ViewDialog({ open, onClose, at, view, columns, builtIns, onSaved }: {
  open: boolean
  onClose: () => void
  at: ColumnsAt
  view?: SimpleView
  columns: Column[]
  builtIns: Record<string, string>
  onSaved: (v: SimpleView) => void
}) {
  const [title, setTitle] = useState('')
  const [shown, setShown] = useState<string[]>([])
  const [filters, setFilters] = useState<Filter[]>([])
  const [sortCol, setSortCol] = useState('')
  const [desc, setDesc] = useState(false)
  const [group, setGroup] = useState('')
  const [isDefault, setIsDefault] = useState(false)
  useEffect(() => {
    if (!open) return
    setTitle(view?.title ?? '')
    setShown(view?.columns ?? [...Object.keys(builtIns).slice(0, 1), ...columns.map((c) => c.key)])
    setFilters(view?.filters ?? [])
    setSortCol(view?.sort?.[0]?.column ?? '')
    setDesc(view?.sort?.[0]?.desc ?? false)
    setGroup(view?.groupBy ?? '')
    setIsDefault(view?.isDefault ?? false)
  }, [open, view, columns, builtIns])
  const all = [...Object.entries(builtIns).map(([key, title]) => ({ key, title, kind: 'builtin' })), ...columns.map((c) => ({ key: c.key, title: c.title, kind: c.kind }))]
  const queryable = all.filter((c) => c.kind !== 'calculated')
  const save = useAction(async () => {
    const body = { ...at.body, title, columns: shown, filters, sort: resorted(view?.sort ?? [], sortCol, desc), groupBy: group, isDefault }
    const v = view ? await api<SimpleView>('PUT', `${at.path}/views/${view.id}`, body) : await api<SimpleView>('POST', `${at.path}/views`, body)
    onSaved(v)
    onClose()
  })
  const del = useAction(async () => {
    if (!view) return
    await api('DELETE', `${at.path}/views/${view.id}`)
    onSaved({ ...view, id: 0 })
    onClose()
  })
  return (
    <Dialog open={open} title={view ? 'Edit view' : 'Create view'} onClose={onClose} wide>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
        <Field label="View name" required maxLength={100} value={title} onChange={(e) => setTitle(e.target.value)} autoFocus />
        <fieldset className="choice">
          <legend>Columns</legend>
          {all.map((c) => (
            <label key={c.key}><input type="checkbox" checked={shown.includes(c.key)} onChange={(e) => setShown((s) => e.target.checked ? [...s, c.key] : s.filter((k) => k !== c.key))} />{c.title}</label>
          ))}
        </fieldset>
        <div className="stack space-filters">
          <span className="setting-label">Show items when</span>
          {filters.map((f, i) => (
            <div className="field-row space-filter" key={i}>
              <select aria-label="Column" value={f.column} onChange={(e) => setFilters((fs) => fs.map((x, j) => j === i ? { ...x, column: e.target.value } : x))}>
                {queryable.map((c) => <option key={c.key} value={c.key}>{c.title}</option>)}
              </select>
              <select aria-label="Condition" value={f.op} onChange={(e) => setFilters((fs) => fs.map((x, j) => j === i ? { ...x, op: e.target.value as Filter['op'] } : x))}>
                {ops.map((o) => <option key={o.op} value={o.op}>{o.name}</option>)}
              </select>
              {f.op !== 'empty' && f.op !== 'notempty' && (
                <input aria-label="Value" className="grow" value={f.value ?? ''} placeholder="[Me], [Today] or a value" onChange={(e) => setFilters((fs) => fs.map((x, j) => j === i ? { ...x, value: e.target.value } : x))} />
              )}
              <IconButton icon="x" label="Remove condition" type="button" onClick={() => setFilters((fs) => fs.filter((_, j) => j !== i))} />
            </div>
          ))}
          <div><Button type="button" icon="plus" kind="ghost" onClick={() => setFilters((fs) => [...fs, { column: queryable[0]?.key ?? 'title', op: 'eq', value: '' }])}>Add a condition</Button></div>
        </div>
        <div className="field-row">
          <div className="field">
            <label htmlFor="view-sort">Sort by</label>
            <select id="view-sort" value={sortCol} onChange={(e) => setSortCol(e.target.value)}>
              <option value="">None</option>
              {queryable.map((c) => <option key={c.key} value={c.key}>{c.title}</option>)}
            </select>
          </div>
          <label className="check-row"><input type="checkbox" checked={desc} onChange={(e) => setDesc(e.target.checked)} />Descending</label>
          <div className="field">
            <label htmlFor="view-group">Group by</label>
            <select id="view-group" value={group} onChange={(e) => setGroup(e.target.value)}>
              <option value="">None</option>
              {queryable.map((c) => <option key={c.key} value={c.key}>{c.title}</option>)}
            </select>
          </div>
        </div>
        <label className="check-row"><input type="checkbox" checked={isDefault} onChange={(e) => setIsDefault(e.target.checked)} />Make this the default view</label>
        <ErrorText error={save.error ?? del.error} />
        <div className="actions">
          {view && <Button type="button" kind="danger" onClick={() => void del.run()} busy={del.busy}>Delete view</Button>}
          <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
        </div>
      </form>
    </Dialog>
  )
}

// resorted is a view's sorts with the first one as the dialog has it: the
// others, which it does not show, stay after it. Without a first there are
// none.
export function resorted(sorts: Sort[], column: string, desc: boolean): Sort[] {
  return column ? [{ column, desc }, ...sorts.slice(1).filter((s) => s.column !== column)] : []
}

// groupItems splits rows by a column's shown value, in their order.
export function groupItems<T>(rows: T[], key: string, value: (row: T) => string): { name: string; rows: T[] }[] {
  if (!key) return [{ name: '', rows }]
  const out: { name: string; rows: T[] }[] = []
  for (const r of rows) {
    const name = value(r)
    const last = out[out.length - 1]
    if (last && last.name === name) last.rows.push(r)
    else out.push({ name, rows: [r] })
  }
  return out
}

// ChoiceColours picks each choice's colour: the palette's for its place
// until one is picked (Microsoft Lists colours its choices the same way).
function ChoiceColours({ choices, settings, onChange }: { choices: string[]; settings: ColumnSettings; onChange: (c: Record<string, string>) => void }) {
  if (!choices.length) return null
  const shown = { settings: { ...settings, choices } }
  return (
    <fieldset className="tc-colours">
      <legend>Colours</legend>
      {choices.map((ch) => (
        <div key={ch} className="tc-colour-row">
          <span className="tg-chip" data-colour={colourOf(shown, ch)}>{ch}</span>
          <select aria-label={`Colour of ${ch}`} value={colourOf(shown, ch)}
            onChange={(e) => onChange({ ...settings.colors, [ch]: e.target.value })}>
            {choiceColours.map((c) => <option key={c} value={c}>{colourNames[c]}</option>)}
          </select>
        </div>
      ))}
    </fieldset>
  )
}
