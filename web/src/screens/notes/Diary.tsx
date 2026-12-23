// A diary's days (diary.ts), in place of a section's list of pages: a
// month's calendar where any day is opened, or made, with a press (days
// that have a page are marked), and under it the years and months, the
// current month open and the older ones folded.
//
// Years and months are only shown so: the pages are one folder of files
// named by their dates. The server sends every month's days (numbers
// alone) and the pages of the open months, so a diary of ten years costs
// what one of a month does (internal/notes/diary.go).
//
// Its own chunk: opening Notes without a diary loads none of it.
import { useCallback, useEffect, useMemo, useRef, useState, type MouseEvent } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { navigate } from '../../lib/router'
import { NavToggle } from '../../ui/layout'
import { Icon } from '../../ui/icons'
import { arraySource, SelectionBar, useBarAtFoot, useSelection, type BarAction, type SelectionApi } from '../../ui/selection'
import { Button, ErrorText, IconButton, Loading, toast } from '../../ui/ui'
import { accountZone, dayIn, monthBeside, monthDays, weekStart } from './days'
import { dayLabel, splitDay, writeDay } from './diary'
import { napi, type Notebook, type PageInfo } from './napi'
import { PageRow } from './PageRow'
import './diary.css'

type Days = Schemas['NoteDays']

const listDays = (section: number, months: string) => api<Days>('GET', `/notes/sections/${section}/days${months && '?months=' + months}`)
const openDay = (section: number, day: string) => api<Schemas['NoteDay']>('PUT', `/notes/sections/${section}/days/${day}`)
const failed = (e: unknown, what: string) => toast(e instanceof ApiError ? e.message : what)

// startDiary makes the person's diary, called Diary (or Diary 2, where a
// notebook has the name), and today's page in it.
export async function startDiary(books: Notebook[]): Promise<string> {
  const names = new Set(books.map((b) => b.name.toLowerCase()))
  let name = 'Diary'
  for (let n = 2; names.has(name.toLowerCase()); n++) name = `Diary ${n}`
  const [zone, nb] = await Promise.all([accountZone(), napi.createNotebook(name, 'diary')])
  return (await openDay(nb.sections[0].id, dayIn(new Date(), zone))).id
}

type Props = {
  section: number
  name: string
  canEdit: boolean
  // pageID and pageTitle: the open page, if any.
  pageID: string
  pageTitle: string
  // version: another number when the pages may have changed.
  version: number
  bar: (sel: SelectionApi<string>, rows: PageInfo[]) => BarAction[]
  onMenu: (e: MouseEvent, p: PageInfo) => void
  onNewPage: () => void
}

export function DiaryList({ section, name, canEdit, pageID, pageTitle, version, bar, onMenu, onNewPage }: Props) {
  const zone = useRef<Promise<string> | null>(null)
  const [today, setToday] = useState(() => dayIn(new Date()))
  const [data, setData] = useState<Days | null>(null)
  const [error, setError] = useState<unknown>(null)
  // The open page's day, by its title until the list has it.
  const shown = data?.pages.find((p) => p.id === pageID)?.day ?? (pageID && splitDay(pageTitle)?.day) ?? ''
  const [month, setMonth] = useState((shown || today).slice(0, 7))
  // The open years ("2026"), months ("2026-12") and "others".
  const [open, setOpen] = useState(() => new Set(['others', month.slice(0, 4), month]))
  const show = useCallback((m: string) => {
    setMonth(m)
    setOpen((cur) => (cur.has(m) && cur.has(m.slice(0, 4)) ? cur : new Set([...cur, m.slice(0, 4), m])))
  }, [])
  const fold = (key: string) => setOpen((cur) => {
    const next = new Set(cur)
    if (!next.delete(key)) next.add(key)
    return next
  })
  // refresh asks for today in the account's zone: the browser's stands
  // until it is known, and a screen left open overnight is put right.
  const refresh = useCallback(async () => {
    zone.current ??= accountZone()
    const d = dayIn(new Date(), await zone.current)
    setToday(d)
    return d
  }, [])
  useEffect(() => { void refresh() }, [refresh])
  useEffect(() => { if (shown) show(shown.slice(0, 7)) }, [shown, show])

  // The days, with the pages of the open months. Only the latest load's
  // answer is kept. A diary with nothing this month opens at its newest.
  const months = [...open].filter((k) => k.length === 7).sort().join(',')
  const loadNo = useRef(0)
  const first = useRef(true)
  const load = useCallback(async () => {
    const n = ++loadNo.current
    try {
      const d = await listDays(section, months)
      if (n !== loadNo.current) return
      setData(d)
      setError(null)
      if (first.current && d.months.length && !d.pages.length) show(d.months[0].month)
      first.current = false
    } catch (e) {
      if (n === loadNo.current) setError(e)
    }
  }, [section, months, show])
  useEffect(() => { void load() }, [load, version])

  // A press opens the day's page, made when there is none. One at a time.
  const opening = useRef(false)
  const go = async (day: string | Promise<string>) => {
    if (opening.current) return
    opening.current = true
    try {
      const d = await day
      show(d.slice(0, 7))
      const have = data?.pages.find((p) => p.day === d && !p.level)
      const r = have ?? (await openDay(section, d))
      navigate(`/notes/p/${r.id}`)
      if ('made' in r && r.made) void load()
    } catch (e) {
      failed(e, 'Could not open that day')
    } finally {
      opening.current = false
    }
  }

  // What the list shows, top to bottom: the pages of open months of open
  // years, then the others.
  const years = useMemo(() => {
    const out: { year: string; months: { month: string; count: number; pages: PageInfo[] }[] }[] = []
    for (const m of data?.months ?? []) {
      const year = m.month.slice(0, 4)
      if (out.at(-1)?.year !== year) out.push({ year, months: [] })
      out.at(-1)!.months.push({ month: m.month, count: m.days.length, pages: open.has(year) && open.has(m.month) ? data!.pages.filter((p) => p.day?.startsWith(m.month)) : [] })
    }
    return out
  }, [data, open])
  const others = data && open.has('others') ? data.others : []
  const rows = useMemo(() => [...years.flatMap((y) => y.months.flatMap((m) => m.pages)), ...others], [years, others])
  const at = useMemo(() => new Map(rows.map((p, i) => [p.id, i])), [rows])
  const source = useMemo(() => arraySource(rows, (p) => p.id), [rows])
  const href = (p: PageInfo) => `/notes/p/${p.id}${p.placed ? `?s=${section}` : ''}`
  const sel = useSelection({ source, version: rows, reset: section, open: (i) => navigate(href(rows[i])) })
  const foot = useBarAtFoot()

  const row = (p: PageInfo) => {
    const day = !p.level && p.day
    const label = dayLabel(p.title)
    const menu = (e: MouseEvent) => onMenu(e, { ...p, title: label })
    if (!day) return <PageRow key={p.id} page={p} i={at.get(p.id)!} sel={sel} href={href(p)} active={p.id === pageID} onMenu={menu} />
    const rest = splitDay(p.title)?.rest
    return <PageRow key={p.id} page={p} i={at.get(p.id)!} sel={sel} href={href(p)} active={p.id === pageID} onMenu={menu} label={label}
      lead={<span className="nd-num">{Number(day.slice(8))}</span>} title={writeDay(day, { weekday: 'long' }) + (rest ? ` · ${rest}` : '')} />
  }
  const head = (key: string, text: string, count: number, cls: string) => (
    <li key={key} role="row" className={cls}>
      <span role="gridcell">
        <button type="button" className="nd-fold" aria-expanded={open.has(key)} onClick={() => (key.length === 7 && !open.has(key) ? show(key) : fold(key))}>
          <Icon name={open.has(key) ? 'chevronDown' : 'chevron'} size={16} />
          <span>{text}</span>
          <span className="nd-count">{count}</span>
        </button>
      </span>
    </li>
  )
  const list = [
    ...years.flatMap((y) => [
      head(y.year, y.year, y.months.reduce((n, m) => n + m.count, 0), 'nd-year'),
      ...(open.has(y.year) ? y.months.flatMap((m) => [head(m.month, writeDay(m.month + '-01', { month: 'long' }), m.count, 'nd-month'), ...m.pages.map(row)]) : []),
    ]),
    ...(data?.others.length ? [head('others', 'Other pages', data.others.length, 'nd-year'), ...others.map(row)] : []),
  ]

  return (
    <>
      {sel.selecting && !foot ? <SelectionBar sel={sel} actions={bar(sel, rows)} label="Selection" /> : (
        <div className="notes-list-head">
          <NavToggle />
          <h1>{name}</h1>
          {canEdit && <Button kind="primary" icon="calendar" onClick={() => void go(refresh())}>Today</Button>}
          {canEdit && <IconButton icon="plus" label="New page" onClick={onNewPage} />}
          {rows.length > 0 && <IconButton icon="select" label="Select" onClick={sel.enter} />}
        </div>
      )}
      {(!sel.selecting || foot) && <SelectionBar sel={sel} actions={bar(sel, rows)} label="Selection" />}
      <ErrorText error={error} />
      <div className="nd-scroll">
        <Month month={month} setMonth={setMonth} days={data?.months.find((m) => m.month === month)?.days ?? []} today={today} shown={shown} canEdit={canEdit && !!data} go={(d) => void go(d)} />
        {data ? list.length > 0 && <ul className="notes-pages" role="grid" aria-label="Pages" {...sel.listProps}>{list}</ul> : !error && <Loading />}
      </div>
    </>
  )
}

// Month is the calendar: the days that have a page marked, today ringed,
// the open page's day filled. Without the right to edit, only days that
// have a page can be pressed.
function Month({ month, setMonth, days, today, shown, canEdit, go }: { month: string; setMonth: (m: string) => void; days: number[]; today: string; shown: string; canEdit: boolean; go: (day: string) => void }) {
  const start = useMemo(() => weekStart(), [])
  const { before, days: all } = useMemo(() => monthDays(month, start), [month, start])
  return (
    <div className="nd-cal" role="group" aria-label="Days">
      <div className="nd-cal-head">
        <IconButton icon="chevron" label="Previous month" onClick={() => setMonth(monthBeside(month, -1))} />
        <span aria-live="polite">{writeDay(month + '-01', { month: 'long', year: 'numeric' })}</span>
        <IconButton icon="chevron" label="Next month" onClick={() => setMonth(monthBeside(month, 1))} />
      </div>
      <div className="nd-grid">
        {/* 2 January 2000 was a Sunday. */}
        {Array.from({ length: 7 }, (_, i) => <span key={i} className="nd-weekday" aria-hidden="true">{writeDay(`2000-01-0${2 + ((start + i) % 7)}`, { weekday: 'narrow' })}</span>)}
        {all.map((d, i) => {
          const has = days.includes(i + 1)
          return (
            <button key={d} type="button" className={`nd-day${has ? ' has' : ''}`} style={i ? undefined : { gridColumnStart: before + 1 }} disabled={!has && !canEdit}
              aria-current={d === today ? 'date' : undefined} aria-pressed={d === shown} aria-label={dayLabel(d) + (has ? ', has a page' : '')} onClick={() => go(d)}>
              {i + 1}
            </button>
          )
        })}
      </div>
    </div>
  )
}
