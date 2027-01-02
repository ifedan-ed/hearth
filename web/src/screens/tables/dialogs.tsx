// The table's small dialogs: its filters, its sorts, a new view's name and
// the columns shown. Loaded after the grid is shown (late.ts).
import { useState } from 'react'
import { Button, Dialog, Field, IconButton } from '../../ui/ui'
import { readNumber, ValueInput, type Names } from './columns'
import { columnKinds, filled, filterOps, isPerson, rowBuiltIns, type Column, type Filter, type Sort, type Where } from './tapi'

// FilterDialog edits the filters: each a column, a condition and a value
// ([Me] and [Today] stand for the reader and the day), all or any of them.
export function FilterDialog({ where, columns, names, onClose, onApply }: { where: Where; columns: Column[]; names: Names; onClose: () => void; onApply: (w: Where) => void }) {
  const [w, setW] = useState<Where>(where)
  const queryable = [...columns.filter((c) => c.kind !== 'calculated').map((c) => ({ key: c.key, title: c.title })),
    ...Object.entries(rowBuiltIns).map(([key, title]) => ({ key, title }))]
  const set = (k: number, f: Partial<Filter>) => setW((x) => ({ ...x, filters: x.filters.map((y, j) => (j === k ? { ...y, ...f } : y)) }))
  return (
    <Dialog open title="Filter" onClose={onClose} wide>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); onApply(numbers(filled(w, columns), columns)); onClose() }}>
        {w.filters.length > 1 && (
          <div className="field">
            <label htmlFor="tv-match">Show rows that match</label>
            <select id="tv-match" value={w.match} onChange={(e) => setW((x) => ({ ...x, match: e.target.value as Where['match'] }))}>
              <option value="all">All of these</option><option value="any">Any of these</option>
            </select>
          </div>
        )}
        {w.filters.map((f, k) => (
          <div className="field-row tv-filter" key={k}>
            <select aria-label="Column" value={f.column} onChange={(e) => set(k, { column: e.target.value })}>
              {queryable.map((c) => <option key={c.key} value={c.key}>{c.title}</option>)}
            </select>
            <select aria-label="Condition" value={f.op} onChange={(e) => set(k, { op: e.target.value as Filter['op'] })}>
              {filterOps.map((o) => <option key={o.op} value={o.op}>{o.name}</option>)}
            </select>
            {f.op !== 'empty' && f.op !== 'notempty' && (
              <FilterValue column={columns.find((c) => c.key === f.column)} names={names} person={isPerson(f.column, columns)} value={f.value ?? ''} onChange={(v) => set(k, { value: v })} />
            )}
            <IconButton icon="x" label="Remove filter" type="button" onClick={() => setW((x) => ({ ...x, filters: x.filters.filter((_, j) => j !== k) }))} />
          </div>
        ))}
        <div><Button type="button" kind="ghost" icon="plus" onClick={() => setW((x) => ({ ...x, filters: [...x.filters, { column: queryable[0]?.key ?? 'title', op: 'eq', value: '' }] }))}>Add filter</Button></div>
        <div className="actions">
          <Button type="button" kind="ghost" onClick={() => { onApply({ match: 'all', filters: [] }); onClose() }}>Clear</Button>
          <Button kind="primary" type="submit">Apply</Button>
        </div>
      </form>
    </Dialog>
  )
}

// numbers are the filters with each number as a cell reads it (2,5 is 2.5).
const numbers = (w: Where, columns: Column[]): Where => ({ ...w, filters: w.filters.map((f) => {
  const n = ['number', 'currency', 'rating'].includes(columns.find((c) => c.key === f.column)?.kind ?? '') ? readNumber(f.value ?? '') : undefined
  return n === undefined ? f : { ...f, value: String(n) }
}) })

function FilterValue({ column, names, person, value, onChange }: { column?: Column; names: Names; person: boolean; value: string; onChange: (v: string) => void }) {
  if (column?.kind === 'choice' || column?.kind === 'multichoice') {
    return (
      <select aria-label="Value" value={value} onChange={(e) => onChange(e.target.value)}>
        <option value="">Pick one</option>
        {(column.settings?.choices ?? []).map((c) => <option key={c}>{c}</option>)}
      </select>
    )
  }
  if (column?.kind === 'boolean') {
    return <select aria-label="Value" value={value || 'true'} onChange={(e) => onChange(e.target.value)}><option value="true">Yes</option><option value="false">No</option></select>
  }
  // A person by name; "Me" is whoever looks at the view.
  if (person) {
    const me = value === '[Me]'
    return (
      <div className="grow stack">
        <select aria-label="Value" value={me ? value : ''} onChange={(e) => onChange(e.target.value)}><option value="[Me]">Me</option><option value="">A person</option></select>
        {!me && <ValueInput col={{ id: 0, key: '', title: 'Person', kind: 'person', required: false, settings: {}, position: 0 } as Column} value={value ? Number(value) : null} names={names}
          onChange={(v) => onChange(v ? String(v) : '')} />}
      </div>
    )
  }
  const type = column?.kind === 'date' ? 'date' : 'text'
  return <input aria-label="Value" className="grow" type={type} value={value} onChange={(e) => onChange(e.target.value)} />
}

export function SortDialog({ sort, columns, onClose, onApply }: { sort: Sort[]; columns: Column[]; onClose: () => void; onApply: (s: Sort[]) => void }) {
  const [s, setS] = useState<Sort[]>(sort)
  const queryable = [...columns.filter((c) => c.kind !== 'calculated').map((c) => ({ key: c.key, title: c.title })),
    ...Object.entries(rowBuiltIns).map(([key, title]) => ({ key, title }))]
  return (
    <Dialog open title="Sort" onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); onApply(s); onClose() }}>
        {s.map((x, k) => (
          <div className="field-row" key={k}>
            <select aria-label="Column" value={x.column} onChange={(e) => setS((v) => v.map((y, j) => (j === k ? { ...y, column: e.target.value } : y)))}>
              {queryable.map((c) => <option key={c.key} value={c.key}>{c.title}</option>)}
            </select>
            <select aria-label="Order" value={x.desc ? 'desc' : 'asc'} onChange={(e) => setS((v) => v.map((y, j) => (j === k ? { ...y, desc: e.target.value === 'desc' } : y)))}>
              <option value="asc">A to Z, low to high</option><option value="desc">Z to A, high to low</option>
            </select>
            <IconButton icon="x" label="Remove sort" type="button" onClick={() => setS((v) => v.filter((_, j) => j !== k))} />
          </div>
        ))}
        {s.length < 5 && <div><Button type="button" kind="ghost" icon="plus" onClick={() => setS((v) => [...v, { column: queryable[0]?.key ?? 'title' }])}>Add sort</Button></div>}
        <div className="actions"><Button kind="primary" type="submit">Apply</Button></div>
      </form>
    </Dialog>
  )
}

export function NewView({ full, onClose, onSave }: { full: boolean; onClose: () => void; onSave: (title: string, personal: boolean) => void }) {
  const [title, setTitle] = useState('')
  const [everyone, setEveryone] = useState(false)
  return (
    <Dialog open title="New view" onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); onSave(title, !everyone) }}>
        <Field label="Name" required maxLength={100} value={title} onChange={(e) => setTitle(e.target.value)} autoFocus />
        {full && <label className="check-row"><input type="checkbox" checked={everyone} onChange={(e) => setEveryone(e.target.checked)} />Everyone sees it</label>}
        <div className="actions"><Button kind="primary" type="submit">Save</Button></div>
      </form>
    </Dialog>
  )
}

export function ShowColumns({ columns, shown, onClose, onApply }: { columns: Column[]; shown: string[]; onClose: () => void; onApply: (keys: string[]) => void }) {
  const [keys, setKeys] = useState(shown)
  const all = [...columns.map((c) => ({ key: c.key, title: c.title, kind: c.kind })), ...Object.entries(rowBuiltIns).map(([key, title]) => ({ key, title, kind: 'builtin' }))]
  return (
    <Dialog open title="Columns" onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); onApply(keys.length ? keys : shown); onClose() }}>
        <fieldset className="choice">
          <legend>Shown</legend>
          {all.map((c) => (
            <label key={c.key}><input type="checkbox" checked={keys.includes(c.key)} onChange={(e) => setKeys((k) => (e.target.checked ? [...k, c.key] : k.filter((x) => x !== c.key)))} />
              {c.title}<span className="muted"> {columnKinds.find((k) => k.kind === c.kind)?.name ?? ''}</span></label>
          ))}
        </fieldset>
        <div className="actions"><Button kind="primary" type="submit">Apply</Button></div>
      </form>
    </Dialog>
  )
}
