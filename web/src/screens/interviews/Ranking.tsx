// The Scores tab of an interview season (docs/interviews-plan.md, "A season"):
// every applicant with their average, in the order the organiser puts them in.
// A row moves by dragging its handle, by the arrow keys on it, or by typing
// the place it goes to. With the names hidden the server sends numbers.
import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type PointerEvent } from 'react'
import { useData } from '../../lib/data'
import { useRows } from '../../ui/find'
import { Icon } from '../../ui/icons'
import { ask, Button, Empty, ErrorText, Field, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { Head } from './DayPage'
import { Editor } from './editors'
import { iapi, type Ranked, type Ranking as List } from './iapi'
import './scores.css'

// POLL: how often the list is read again while it is on the screen.
const POLL = 20_000

const digits = new Intl.NumberFormat(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
type Row = Ranked & { place: number }
type By = 'place' | 'average' | 'name' | 'sheets'

const SORT: Record<By, (a: Row, b: Row) => number> = {
  place: () => 0,
  average: (a, b) => (b.average ?? 0) - (a.average ?? 0),
  name: (a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }),
  sheets: (a, b) => b.sheets - a.sheets,
}

function moved(list: List, key: number, to: number): List {
  const rows = list.rows.filter((r) => r.key !== key)
  rows.splice(to - 1, 0, list.rows.find((r) => r.key === key)!)
  return { ...list, rows }
}

export default function Ranking({ season }: { season: number }) {
  const { data, error, reload, setData } = useData(() => iapi.ranking(season), [season])
  const [by, setBy] = useState<By>('place')
  const [placing, setPlacing] = useState<number | null>(null)
  // drag is the row held, and where it would land.
  const [drag, setDrag] = useState<{ key: number; to: number } | null>(null)
  const [failed, setFailed] = useState<unknown>(null)
  const list = useRef<HTMLUListElement>(null)
  const refocus = useRef<number | null>(null)
  // Moves are saved one after the other; the last one's answer is shown.
  const saving = useRef(Promise.resolve())
  const last = useRef(0)
  const pending = useRef(0)
  const held = useRef(false)
  held.current = !!drag
  useEffect(() => {
    const poll = setInterval(() => { if (document.visibilityState === 'visible' && !held.current && !pending.current) void reload() }, POLL)
    return () => clearInterval(poll)
  }, [reload])
  const show = useAction(async () => {
    if (await ask('Show the names of the applicants and interviewers on every day of the season?', 'Show names', false)) setData(await iapi.showNames(season))
  })
  const shown = data && drag ? moved(data, drag.key, drag.to) : data
  const rows = shown?.rows.map((r, i): Row => ({ ...r, place: i + 1 })).sort(SORT[by])
  const { rows: page, found, find, pager, turnTo } = useRows(rows, (r) => r.name, 'Search applicants')
  useLayoutEffect(() => {
    if (refocus.current === null) return
    if (turnTo((r) => r.key === refocus.current)) return
    list.current?.querySelector<HTMLElement>(`[data-key="${refocus.current}"] .iv-handle`)?.focus()
    refocus.current = null
  })
  if (!data || !rows) return <Waiting error={error} retry={reload} />

  const move = (key: number, to: number) => {
    if (data.rows[to - 1]?.key === key) return
    setData(moved(data, key, to))
    setFailed(null)
    const n = ++last.current
    pending.current++
    saving.current = saving.current.then(() => iapi.rank(season, { key, to, blind: data.blind }))
      .then((r) => { if (n === last.current) setData(r) }, (e: unknown) => { setFailed(e); return reload() })
      .finally(() => { pending.current-- })
  }
  const drags = by === 'place' && found.length === rows.length
  const down = (e: PointerEvent<HTMLButtonElement>, r: Row) => {
    if (e.button !== 0) return
    e.currentTarget.setPointerCapture(e.pointerId)
    setDrag({ key: r.key, to: r.place })
  }
  const over = (e: PointerEvent) => {
    if (!drag) return
    const at = [...(list.current?.children ?? [])].findIndex((x) => e.clientY < x.getBoundingClientRect().bottom)
    const to = (at < 0 ? page.at(-1)! : page[at]).place
    if (to !== drag.to) setDrag({ ...drag, to })
  }
  const drop = () => {
    if (drag) move(drag.key, drag.to)
    setDrag(null)
  }
  const press = (e: KeyboardEvent, r: Row) => {
    const to = e.key === 'ArrowUp' ? r.place - 1 : e.key === 'ArrowDown' ? r.place + 1 : 0
    if (to < 1 || to > rows.length) return
    e.preventDefault()
    refocus.current = r.key
    move(r.key, to)
  }
  const one = rows.find((r) => r.key === placing)
  return (
    <section aria-label="Scores">
      <Head name="Scores">
        {data.blind && <Button icon="eye" busy={show.busy} onClick={() => void show.run()}>Show names</Button>}
        {rows.length > 0 && <a className="btn btn-secondary" href={`/api/v1/interview-seasons/${season}/scores.xlsx`} download>Export to Excel</a>}
      </Head>
      <ErrorText error={error ?? show.error ?? failed} />
      {rows.length ? (
        <>
          <div className="iv-by-row">
            {find}
            <div className="field"><label htmlFor="iv-sort">Sort by</label>
              <select id="iv-sort" value={by} onChange={(e) => setBy(e.target.value as By)}>
                <option value="place">My order</option><option value="average">Average</option><option value="name">Applicant</option><option value="sheets">Sheets</option>
              </select>
            </div>
          </div>
          <ul className="card iv-list iv-ranking" data-surface="card" ref={list}>
            {page.map((r) => (
              <li key={r.key} data-key={r.key} className={drag?.key === r.key ? 'iv-held' : undefined}>
                {drags && (
                  <button type="button" className="iv-handle" aria-label={`Move ${r.name}, ${r.place} of ${rows.length}`}
                    onPointerDown={(e) => down(e, r)} onPointerMove={over} onPointerUp={drop} onPointerCancel={() => setDrag(null)} onKeyDown={(e) => press(e, r)}><Icon name="drag" /></button>
                )}
                <button type="button" className="iv-place" aria-label={`Place of ${r.name}: ${r.place}`} onClick={() => setPlacing(r.key)}>{r.place}</button>
                <span className="iv-what"><b>{r.name}</b><span>{r.sheets} of {r.wanted} sheets</span></span>
                <b className="iv-average">{r.average === undefined ? '–' : digits.format(r.average)}</b>
              </li>
            ))}
          </ul>
          {pager}
        </>
      ) : <Empty icon="forms" text="No applicants" />}
      {one && <Place key={one.key} row={one} of={rows.length} close={() => setPlacing(null)} save={(to) => move(one.key, to)} />}
    </section>
  )
}

// Place moves somebody further than one drags.
function Place({ row, of, save, close }: { row: Row; of: number; save: (to: number) => void; close: () => void }) {
  const [to, setTo] = useState(String(row.place))
  const n = Number(to)
  return (
    <Editor title={row.name} dirty={n !== row.place} valid={Number.isInteger(n) && n >= 1 && n <= of} close={close} word="Move" save={async () => save(n)}>
      <Field label={`Place (1 to ${of})`} type="number" inputMode="numeric" min={1} max={of} required autoFocus value={to} onChange={(e) => setTo(e.target.value)} />
    </Editor>
  )
}
