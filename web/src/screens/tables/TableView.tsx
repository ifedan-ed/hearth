// TableView is one table as its view shows it: a 48 px bar (the name,
// the views as tabs, Filter, Sort, Group, a search, Share and the menu),
// the filters as chips under it when there are any, then the grid to the
// window's edges with its summary row; a row's record opens in the side
// pane. Filters, sorts and grouping apply at once and are kept in the view
// only on Save view (everyone's views with full control; anyone keeps
// views of their own). On a phone the rows are cards and a row's record
// is a full sheet; the grid's typing is a computer's (AGENTS.md, "Phones").
//
// The Tables app shows it for any table; a space's list shows it inside
// the space's frame (spacePerms gives the space's own sharing then).
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { useMedia } from '../../lib/media'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { PermissionsDialog } from '../../ui/perms'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { SelectBox, SelectionBar, useSelection, type ListSource } from '../../ui/selection'
import { NoAccess } from '../../shell/noaccess'
import { ask as confirmIt, Badge, Button, ErrorText, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { ColumnDialog, formatValue, type Names } from './columns'
import { Grid, late, makerName, valueOf, type Change, type GridCol } from './Grid'
import { RowMarks } from './marks'
import { useRows } from './rows'
import './tables.css'
import { exportHref, filterOps, isPerson, MOST, rowBuiltIns, tapi, viewEdit, type Ask, type Column, type Filter, type Row, type Sort, type Summary, type View, type Where } from './tapi'
import { download } from '../../lib/download'
import { whenIdle } from '../../lib/idle'
import { useKept } from '../../lib/kept'

// The import dialog loads when it is first opened (TableImport.tsx).
const TableImport = lazy(() => import('./TableImport'))
// The record and the dialogs come with the rest of late.ts.
const Record = lazy(() => late().then((m) => ({ default: m.Record })))
const FilterDialog = lazy(() => late().then((m) => ({ default: m.FilterDialog })))
const SortDialog = lazy(() => late().then((m) => ({ default: m.SortDialog })))
const NewView = lazy(() => late().then((m) => ({ default: m.NewView })))
const ShowColumns = lazy(() => late().then((m) => ({ default: m.ShowColumns })))

type Props = {
  id: number
  view: number
  onView: (view: number) => void
  onGone: () => void
  /** A space's list: its sharing is the space's (opens Spaces' dialog). */
  spacePerms?: () => void
  /** The tables a lookup column may show (a space's lists). */
  lookupLists?: { id: number; title: string }[]
  /** Opens a row in the host's own pane (Spaces' item sidebar) instead of the record. */
  onOpenRow?: (row: Row, names: Names, columns: Column[]) => void
  /** Changes when the host changed rows itself: the grid fetches again. */
  refresh?: number
  /** The host's page names the table already (a space's list). */
  untitled?: boolean
}

const defaultWidth: Record<string, number> = { note: 260, boolean: 90, rating: 120, number: 120, currency: 130, date: 140, datetime: 190, person: 180 }

export function TableView({ id, view: viewId, onView, onGone, spacePerms, lookupLists, onOpenRow, refresh, untitled }: Props) {
  // What is shown but not saved in the view yet.
  const [draft, setDraft] = useState<{ where?: Where; sort?: Sort[]; group?: string; summary?: Record<string, string>; widths?: Record<string, number>; columns?: string[] }>({})
  const [q, setQ] = useKept('words', '')
  const [shownQ, setShownQ] = useState(q.trim())
  useEffect(() => { const t = setTimeout(() => setShownQ(q.trim()), 250); return () => clearTimeout(t) }, [q])
  useEffect(() => setDraft({}), [id, viewId])
  const ask: Ask = useMemo(() => ({ view: viewId || undefined, where: draft.where, sort: draft.sort, group: draft.group, q: shownQ || undefined }), [viewId, draft.where, draft.sort, draft.group, shownQ])
  const store = useRows(id, ask)
  const page = store.page
  const first = useRef(true)
  useEffect(() => {
    if (first.current) { first.current = false; return }
    store.reload()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refresh])
  useUsable(!!page || !!store.error)
  const phone = useMedia('(max-width: 720px)')
  // Once the rows stand, what the first look did without is fetched, so
  // that the first paste, filter or record waits for nothing.
  const shown = !!page
  useEffect(() => (shown ? whenIdle(() => void late()) : undefined), [shown])

  const view: View | undefined = page?.views.find((v) => v.id === page.viewId)
  const where = draft.where ?? view?.where ?? { match: 'all' as const, filters: [] }
  const sort = draft.sort ?? view?.sort ?? []
  const group = draft.group ?? view?.groupBy ?? ''
  const summaries = draft.summary ?? view?.settings?.summary ?? {}
  const widths = { ...view?.settings?.widths, ...draft.widths }
  const shownKeys = draft.columns ?? view?.columns ?? []
  const columns = page?.columns ?? []
  const level = page?.table.level ?? 'none'
  const full = level === 'full'
  const changed = Object.keys(draft).length > 0
  const canSaveView = !!view && (view.mine || full)

  const cols: GridCol[] = useMemo(() => {
    const out: GridCol[] = []
    for (const k of shownKeys) {
      const c = columns.find((x) => x.key === k)
      if (c) out.push({ key: c.key, title: c.title, kind: c.kind, col: c, width: widths[c.key] ?? defaultWidth[c.kind] ?? (c.key === 'title' ? 240 : 170), builtin: false })
      else {
        const b = builtinCol(k)
        if (b) out.push({ ...b, width: widths[k] ?? (k === 'id' ? 80 : 180) })
      }
    }
    return out
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [columns, shownKeys.join(','), JSON.stringify(widths)])

  // The summary row and the groups' counts, beside the first window and
  // again after a change (a moment later, so typing is not slowed).
  const [summary, setSummary] = useState<Summary | null>(null)
  const [tick, setTick] = useState(0)
  // The groups of another grouping are never shown under this one.
  useEffect(() => setSummary(null), [id, group])
  const wantSummary = Object.keys(summaries).length > 0 || !!group
  useEffect(() => {
    if (!page || !wantSummary) { setSummary(null); return }
    let gone = false
    const t = setTimeout(() => {
      tapi.summary(id, ask, draft.summary).then((s) => { if (!gone) setSummary(s) }, () => {})
    }, tick ? 600 : 0)
    return () => { gone = true; clearTimeout(t) }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [page, id, JSON.stringify(ask), JSON.stringify(draft.summary), wantSummary, tick])

  // Live (live.ts, loaded apart): others' changes (a form's answers,
  // another person's edits) are fetched as they come, never while a cell
  // is being typed in (the grid would move under the editor): then once
  // it closes.
  const typing = useRef(false)
  const behind = useRef(false)
  const catchUp = store.reload
  useEffect(() => {
    let stop: (() => void) | undefined
    let gone = false
    void import('./live').then((m) => {
      if (!gone) stop = m.watchTable(id, () => {
        if (typing.current) behind.current = true
        else { catchUp(); setTick((t) => t + 1) }
      })
    })
    return () => { gone = true; stop?.() }
  }, [id, catchUp])
  const onEditing = useCallback((now: boolean) => {
    typing.current = now
    if (!now && behind.current) {
      behind.current = false
      catchUp()
      setTick((t) => t + 1)
    }
  }, [catchUp])

  // ------------------------------------------------------------ edits --
  // A change to what the view filters, sorts or groups on moves rows: the
  // windows are fetched again (a row's place is the server's to decide).
  const ordered = useMemo(() => {
    const keys = new Set<string>(sort.map((x) => x.column))
    if (group) keys.add(group)
    for (const f of where.filters) keys.add(f.column)
    for (const g of where.groups ?? []) for (const f of g.filters) keys.add(f.column)
    return keys
  }, [sort, group, where])
  const moved = useCallback((keys: string[]) => keys.some((k) => ordered.has(k)), [ordered])
  // A step of undo: values to put back, and rows added to take out again
  // (their ids, once the server has answered).
  type Step = { changes: Change[]; added?: Promise<number[]> }
  const undoStack = useRef<Step[]>([])
  const remember = useCallback((step: Step) => {
    undoStack.current.push(step)
    if (undoStack.current.length > 100) undoStack.current.shift()
  }, [])
  useEffect(() => { undoStack.current = [] }, [id])
  // Saves go one after the other, each over the version the one before
  // left: two quick changes of a row never refuse each other. What waits
  // or is on its way is kept by row, to stay on screen when the answer to
  // an earlier change brings the row without it.
  const inflight = useRef<Promise<void>>(Promise.resolve())
  const waiting = useRef(new Map<number, Change[]>())
  const versions = useRef(new Map<number, number>())
  const save = useCallback((changes: Change[], record = true) => {
    const over = (row: Row): Row => (waiting.current.get(row.id) ?? []).reduce((r, c) => ({ ...r, data: { ...r.data, ...c.data } }), row)
    const settled = (c: Change) => {
      const left = (waiting.current.get(c.row.id) ?? []).filter((x) => x !== c)
      if (left.length) waiting.current.set(c.row.id, left)
      else waiting.current.delete(c.row.id)
    }
    const newest = (row: Row) => Math.max(row.version, store.find(row.id)?.version ?? 0, versions.current.get(row.id) ?? 0)
    // On screen at once; the server's answer (its version, calculated
    // columns) replaces it, a refusal puts the old values back. The undo
    // step is kept at once too, so Ctrl+Z right after works.
    const before: Change[] = changes.map((c) => {
      const old: Record<string, unknown> = {}
      for (const k of Object.keys(c.data)) old[k] = c.row.data[k] ?? null
      waiting.current.set(c.row.id, [...waiting.current.get(c.row.id) ?? [], c])
      store.put(over(store.find(c.row.id) ?? c.row))
      return { row: c.row, data: old }
    })
    if (record) remember({ changes: before })
    inflight.current = inflight.current.then(async () => {
      let done = 0
      try {
        for (; done < changes.length; done += MOST) {
          const part = changes.slice(done, done + MOST)
          const rows = await tapi.patch(id, part.map((c) => ({ id: c.row.id, version: newest(c.row), data: c.data })))
          part.forEach(settled)
          for (const r of rows) {
            versions.current.set(r.id, r.version)
            store.put(over(r))
          }
        }
      } catch (e) {
        const left = before.splice(done)
        changes.slice(done).forEach(settled)
        for (const u of left) {
          const now = store.find(u.row.id)
          if (now) store.put(over({ ...now, data: { ...now.data, ...u.data } }))
        }
        if (!done) undoStack.current = undoStack.current.filter((u) => u.changes !== before || u.added)
        const why = e instanceof ApiError ? e.message : 'Not saved'
        toast(done ? `${done} of ${changes.length} rows saved. ${why}` : why)
        // Changed by someone else: shown as it is now, so that the next
        // change of the row is not refused as well.
        if (e instanceof ApiError && e.status === 409) store.reload()
      }
      if (done && moved(changes.flatMap((c) => Object.keys(c.data)))) store.reload()
      setTick((t) => t + 1)
    })
  }, [id, store, moved, remember])
  // By the rows' ids: a row that its change moved, or took out of the view,
  // comes back as well.
  const undo = useCallback(() => {
    const last = undoStack.current.pop()
    if (last?.changes.length) save(last.changes, false)
    const added = last?.added
    // After the saves on their way: one of them may be of a row that goes.
    if (added) inflight.current = inflight.current.then(async () => {
      const ids = await added
      if (!ids.length) return
      try {
        for (let i = 0; i < ids.length; i += MOST) await tapi.removeRows(id, ids.slice(i, i + MOST))
      } catch (e) {
        toast(e instanceof ApiError ? e.message : 'Not undone')
      }
      store.reload()
      setTick((t) => t + 1)
    })
  }, [id, store, save])
  const begun = useRef<Record<string, unknown>>(undefined)
  const add = useCallback(async (rows: Record<string, unknown>[], joined?: boolean) => {
    // A row typed in the grid that needs more than that cell: the rest is
    // asked for in its record.
    const [one, two] = rows
    if (!two && !joined && store.page?.columns.some((c) => c.required && c.kind !== 'calculated' && one[c.key] === undefined)) {
      begun.current = one
      setRecordId(0)
      return
    }
    let done = 0
    const ids: number[] = []
    let answered = (_: number[]) => {}
    const added = new Promise<number[]>((ok) => { answered = ok })
    const last = undoStack.current.at(-1)
    if (joined && last) last.added = added
    else remember({ changes: [], added })
    try {
      for (; done < rows.length; done += MOST) ids.push(...(await tapi.add(id, rows.slice(done, done + MOST))).map((r) => r.id))
    } catch (e) {
      const why = e instanceof ApiError ? e.message : 'Not added'
      toast(done ? `${done} of ${rows.length} rows added. ${why}` : why)
      // Nothing came of it: there is nothing to undo.
      if (!done) undoStack.current = undoStack.current.filter((u) => u.added !== added || u.changes.length)
    }
    answered(ids)
    // Fetched again: a new row takes its place in the view's order, with
    // the names it mentions.
    if (done) {
      store.reload()
      setTick((t) => t + 1)
    }
  }, [id, store, remember])

  // -------------------------------------------------------- selection --
  // Rows are ticked by their id, never by their place: others' changes
  // and a sort move them while they are ticked.
  const source: ListSource<number> = useMemo(() => ({
    count: store.total,
    keyAt: (i) => store.at(i)?.id,
    indexOf: store.indexOf,
    partial: store.partial,
    fetch: (a, b) => {
      const more = store.load(a, b)
      more?.catch(() => toast('Not all rows could be selected'))
      return more
    },
    // The store is a new object each time it draws; its version says when
    // the rows in it changed.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }), [store.version, store.total, store.partial])
  // The record open beside the grid: its row's id, or 0 for a new row.
  const [record, setRecordId] = useState<number | null>(null)
  const setRecord = useCallback((i: number | null) => {
    const row = i === null || i < 0 ? undefined : store.at(i)
    if (row && onOpenRow) onOpenRow(row, store.names, store.page?.columns ?? [])
    else setRecordId(i === null ? null : row?.id ?? (i < 0 ? 0 : null))
    begun.current = undefined
  }, [store, onOpenRow])
  const sel = useSelection({ source, version: store.version, reset: `${id}:${JSON.stringify(ask)}`, open: (i) => setRecord(i) })
  const removeSelected = async () => {
    let done = 0
    let ids: number[] = []
    try {
      // A ticked row not among those held is in a window not fetched again
      // since, or gone: all are fetched, so the question says how many rows
      // there are to delete.
      if (sel.selected().length < sel.size) await store.load(0, store.total - 1)
      ids = sel.selected()
      if (!ids.length) return sel.clear()
      if (!(await confirmIt(`Delete ${ids.length === 1 ? 'this row' : `${ids.length} rows`}?`, 'Delete'))) return
      for (; done < ids.length; done += MOST) await tapi.removeRows(id, ids.slice(done, done + MOST))
      sel.clear()
    } catch (e) {
      const why = e instanceof ApiError ? e.message : 'Not deleted'
      toast(done ? `${done} of ${ids.length} rows deleted. ${why}` : why)
    }
    store.reload()
    setTick((t) => t + 1)
  }

  // ----------------------------------------------------------- menus --
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; actions: MenuAction[] } | null>(null)
  const [dialog, setDialog] = useState<'' | 'column' | 'filter' | 'sort' | 'view' | 'share' | 'settings' | 'import'>('')
  const closeDialog = useCallback(() => setDialog(''), [])
  // The column a header's "Filter by this" opened the filters for: a filter
  // without its value yet, applied with the dialog and not before.
  const [filterBy, setFilterBy] = useState('')
  // The people the filters name, who may be in none of the rows found.
  const known = useRef<Names['people']>({})
  Object.assign(known.current, store.names.people)
  const [editing, setEditing] = useState<Column | undefined>()

  const setColumns = (keys: string[]) => setDraft((d) => ({ ...d, columns: keys }))
  const headerMenu = (gc: GridCol, x: number, y: number) => {
    const i = shownKeys.indexOf(gc.key)
    const actions: MenuAction[] = [
      { label: 'Sort A to Z', icon: 'sort', run: () => setDraft((d) => ({ ...d, sort: [{ column: gc.key }] })), hidden: gc.kind === 'calculated' },
      { label: 'Sort Z to A', icon: 'sort', run: () => setDraft((d) => ({ ...d, sort: [{ column: gc.key, desc: true }] })), hidden: gc.kind === 'calculated' },
      { label: 'Filter by this', icon: 'filter', run: () => { setFilterBy(gc.key); setDialog('filter') }, hidden: gc.kind === 'calculated' },
      { label: 'Summary', icon: 'sigma', run: () => footerMenu(gc, x, y), hidden: gc.kind === 'note' },
      { label: group === gc.key ? 'Stop grouping' : 'Group by this', icon: 'group', run: () => setDraft((d) => ({ ...d, group: group === gc.key ? '' : gc.key })), hidden: gc.kind === 'calculated' },
      'sep',
      { label: 'Move left', icon: 'chevronLeft', run: () => { const k = [...shownKeys]; [k[i - 1], k[i]] = [k[i], k[i - 1]]; setColumns(k) }, hidden: i <= 0 },
      { label: 'Move right', icon: 'chevron', run: () => { const k = [...shownKeys]; [k[i + 1], k[i]] = [k[i], k[i + 1]]; setColumns(k) }, hidden: i < 0 || i >= shownKeys.length - 1 },
      { label: 'Hide', icon: 'eyeOff', run: () => setColumns(shownKeys.filter((k) => k !== gc.key)), hidden: shownKeys.length <= 1 },
      'sep',
      { label: 'Edit column', icon: 'pencil', run: () => { setEditing(gc.col); setDialog('column') }, hidden: !full || gc.builtin },
      { label: 'Delete column', icon: 'trash', danger: true, hidden: !full || gc.builtin || gc.key === 'title', run: async () => {
        if (!(await confirmIt(`Delete the column “${gc.title}” and its values?`, 'Delete'))) return
        try { await tapi.removeColumn(id, gc.col.id); store.reload() } catch (e) { toast(e instanceof ApiError ? e.message : 'Not deleted') }
      } },
    ]
    setMenu({ at: { x, y }, actions })
  }
  const footerMenu = (gc: GridCol, x: number, y: number) => {
    const numeric = ['number', 'currency', 'rating'].includes(gc.col.kind)
    const pick = (fn: string) => setDraft((d) => {
      const s = { ...summaries }
      if (fn) s[gc.key] = fn
      else delete s[gc.key]
      return { ...d, summary: s }
    })
    const now = summaries[gc.key] ?? ''
    const items: [string, string, boolean][] = [['', 'None', true], ['filled', 'Filled', true], ['sum', 'Sum', numeric], ['avg', 'Average', numeric], ['min', 'Least', true], ['max', 'Most', true]]
    setMenu({ at: { x, y }, actions: items.filter(([, , ok]) => ok).map(([fn, label]) => ({ label, icon: 'sigma' as const, checked: now === fn, run: () => pick(fn) })) })
  }

  const saveView = useAction(async (as?: { title: string; personal: boolean }) => {
    if (!view) return
    const e = viewEdit(view)
    const next = { ...e, where, sort, groupBy: group, columns: shownKeys, settings: { ...e.settings, summary: summaries, widths } }
    if (as) {
      const v = await tapi.saveView(id, 0, { ...next, title: as.title, personal: as.personal, isDefault: false })
      setDraft({})
      onView(v.id)
      store.reload()
      return
    }
    await tapi.saveView(id, view.id, next)
    setDraft({})
    store.reload()
  })
  const removeView = async () => {
    if (!view || !(await confirmIt(`Delete the view “${view.title}”?`, 'Delete'))) return
    try { await tapi.removeView(id, view.id); onView(0); store.reload() } catch (e) { toast(e instanceof ApiError ? e.message : 'Not deleted') }
  }
  // On a phone the bar holds the search, Filter and this menu only:
  // Sort, Share and Select come first in the menu, so the search field
  // keeps the row's width (beside five icons it was cut to "Sea").
  const tableMenu: MenuAction[] = [
    ...(phone ? [
      { label: sort.length ? `Sort (${sort.length})` : 'Sort', icon: 'sort', run: () => setDialog('sort') },
      { label: 'Share', icon: 'share', run: () => (spacePerms ? spacePerms() : setDialog('share')), hidden: !(full || spacePerms) },
      { label: 'Select', icon: 'select', run: () => sel.enter() },
      'sep',
    ] satisfies MenuAction[] : []),
    { label: 'Add column', icon: 'columnAdd', run: () => { setEditing(undefined); setDialog('column') }, hidden: !full },
    { label: 'Save view', icon: 'check', run: () => void saveView.run(), hidden: !changed || !canSaveView },
    { label: 'Save as a new view', icon: 'plus', run: () => setDialog('view') },
    { label: 'Undo the view’s changes', icon: 'undo', run: () => setDraft({}), hidden: !changed },
    { label: 'Show columns', icon: 'columns', run: () => setDialog('settings') },
    { label: 'Import rows', icon: 'upload', run: () => setDialog('import'), hidden: level !== 'edit' && !full },
    { label: 'Export to CSV', icon: 'download', run: () => download(exportHref(id, ask, shownKeys, 'csv')) },
    { label: 'Export to Excel', icon: 'download', run: () => download(exportHref(id, ask, shownKeys, 'xlsx')) },
    { label: 'Delete view', icon: 'trash', run: () => void removeView(), hidden: !view || !(view.mine || full) || (page?.views.filter((v) => !v.mine).length ?? 0) <= 1 && !view.mine },
    'sep',
    { label: 'Delete table', icon: 'trash', danger: true, hidden: !full || !!spacePerms, run: async () => {
      if (!(await confirmIt(`Delete “${page?.table.title}” and all its rows?`, 'Delete'))) return
      try { await tapi.remove(id); onGone() } catch (e) { toast(e instanceof ApiError ? e.message : 'Not deleted') }
    } },
  ]

  // A filter the server refuses, or a dropped line, is said above the rows
  // held, with the view and its unsaved changes still there.
  const held = page?.table.id === id && !(store.error instanceof ApiError && [403, 404].includes(store.error.status))
  if (store.error && !held) return <div className="tv"><NoAccess what="table" error={store.error} /></div>
  if (!page) return <div className="tv"><Loading /></div>
  const recordRow = record ? store.find(record) : undefined
  const filterCount = where.filters.length + (where.groups?.length ?? 0)

  return (
    <div className="tv">
      <div className="tv-bar" data-surface="toolbar">
        {!untitled && <h1 className="tv-title">{page.table.title}</h1>}
        <div className="tv-views" role="tablist" aria-label="Views">
          {page.views.slice(0, phone ? 0 : 5).map((v) => (
            <button key={v.id} role="tab" aria-selected={v.id === page.viewId} className="tv-tab" onClick={() => onView(v.id)}>
              {v.title}{v.mine && <Icon name="user" size={14} />}
            </button>
          ))}
          {(phone || page.views.length > 5) && (
            <Button kind="ghost" onClick={(e) => setMenu({ at: { x: e.clientX, y: e.clientY }, actions: page.views.map((v) => ({ label: v.title, icon: 'table', checked: v.id === page.viewId, run: () => onView(v.id) })) })}>
              {phone ? view?.title ?? 'Views' : 'More views'}<Icon name="chevronDown" size={16} />
            </Button>
          )}
          {changed && <Badge>Changed</Badge>}
        </div>
        <div className="tv-tools">
          <label className="tv-search">
            <Icon name="search" size={18} />
            <input aria-label="Search the table" type="search" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search" />
          </label>
          {phone ? <IconButton icon="filter" label={filterCount ? `Filter (${filterCount})` : 'Filter'} onClick={() => setDialog('filter')} />
            : <Button kind="ghost" icon="filter" onClick={() => setDialog('filter')}>Filter{filterCount ? ` ${filterCount}` : ''}</Button>}
          {!phone && <Button kind="ghost" icon="sort" onClick={() => setDialog('sort')}>Sort{sort.length ? ` ${sort.length}` : ''}</Button>}
          {!phone && <Button kind="ghost" icon="group" onClick={(e) => setMenu({ at: { x: e.clientX, y: e.clientY }, actions: [
            { label: 'No grouping', icon: 'x', checked: !group, run: () => setDraft((d) => ({ ...d, group: '' })) },
            ...cols.filter((c) => c.kind !== 'calculated' && c.kind !== 'note').map((c) => ({ label: c.title, icon: 'group' as const, checked: group === c.key, run: () => setDraft((d) => ({ ...d, group: c.key })) })),
          ] })}>Group</Button>}
          {(full || spacePerms) && !phone && <Button kind="ghost" icon="share" onClick={() => (spacePerms ? spacePerms() : setDialog('share'))}>Share</Button>}
          {changed && canSaveView && !phone && <Button onClick={() => void saveView.run()} busy={saveView.busy}>Save view</Button>}
          {page.canAdd && !phone && <Button kind="primary" icon="plus" onClick={() => setRecord(-1)}>New row</Button>}
          <IconButton icon="more" label="Table menu" onClick={(e) => setMenu({ at: { x: e.clientX, y: e.clientY }, actions: tableMenu })} />
        </div>
      </div>
      {filterCount > 0 && (
        <div className="tv-chips" aria-label="Filters">
          {where.filters.length > 1 && <span className="muted">{where.match === 'any' ? 'Any of' : 'All of'}</span>}
          {where.filters.map((f, k) => (
            <span key={k} className="chip">
              <button type="button" className="chip-label" onClick={() => setDialog('filter')}>{filterText(f, columns, known.current)}</button>
              <IconButton icon="x" label="Remove filter" onClick={() => setDraft((d) => ({ ...d, where: { ...where, filters: where.filters.filter((_, j) => j !== k) } }))} />
            </span>
          ))}
        </div>
      )}
      <ErrorText error={saveView.error} />
      {!!store.error && <div className="tv-failed"><ErrorText error={store.error} /><Button onClick={store.reload}>Try again</Button></div>}
      {phone ? (
        <Cards store={store} cols={cols} view={view} onOpen={setRecord} canAdd={page.canAdd} onAdd={() => setRecord(-1)} sel={sel} label={page.table.title} />
      ) : (
        <Grid store={store} cols={cols} save={save} add={add} undo={undo} canAdd={page.canAdd} open={setRecord} sel={sel}
          groups={group ? summary?.groups : undefined} groupCol={cols.find((c) => c.key === group) ?? (group ? builtinCol(group) : undefined)}
          summary={summary} summaries={summaries}
          onWidth={(k, w) => setDraft((d) => ({ ...d, widths: { ...d.widths, [k]: w } }))}
          onHeader={headerMenu} onFooter={footerMenu} onAddColumn={full ? () => { setEditing(undefined); setDialog('column') } : undefined} onEditing={onEditing}
          label={page.table.title} />
      )}
      <SelectionBar sel={sel} label="Selection" actions={[{ label: 'Delete', icon: 'trash', danger: true, run: () => void removeSelected(), hidden: !page.canAdd && level === 'read' }]} />
      {menu && <RowMenu at={menu.at} actions={menu.actions} close={() => setMenu(null)} />}
      <Suspense fallback={null}>
        {record !== null && (
          <Record key={record} table={id} row={recordRow} start={begun.current} columns={columns} names={store.names}
            phone={phone} canAdd={page.canAdd}
            onSaved={(r, keys) => {
              if (record) store.put(r)
              else {
                remember({ changes: [], added: Promise.resolve([r.id]) })
                setRecord(null)
              }
              if (!record || moved(keys)) store.reload()
              setTick((t) => t + 1)
            }}
            close={() => setRecord(null)} />
        )}
        {dialog === 'import' && <TableImport open onClose={closeDialog} table={{ id, columns }} onDone={store.reload} />}
        {dialog === 'filter' && (
          <FilterDialog where={filterBy ? { ...where, filters: [...where.filters, { column: filterBy, op: 'eq', value: '' }] } : where} columns={columns} names={{ ...store.names, people: known.current }}
            onClose={() => { closeDialog(); setFilterBy('') }} onApply={(w) => setDraft((d) => ({ ...d, where: w }))} />
        )}
        {dialog === 'sort' && (
          <SortDialog sort={sort} columns={columns} onClose={closeDialog} onApply={(s) => setDraft((d) => ({ ...d, sort: s }))} />
        )}
        {dialog === 'view' && (
          <NewView full={full} onClose={closeDialog} onSave={(title, personal) => { setDialog(''); void saveView.run({ title, personal }) }} />
        )}
        {dialog === 'settings' && (
          <ShowColumns columns={columns} shown={shownKeys} onClose={closeDialog} onApply={setColumns} />
        )}
      </Suspense>
      <ColumnDialog open={dialog === 'column'} onClose={closeDialog} at={{ path: `/tables/${id}`, self: id }} column={editing}
        lists={lookupLists ?? []} onSaved={() => store.reload()} />
      <PermissionsDialog open={dialog === 'share'} onClose={closeDialog} title={page.table.title}
        load={async () => ({ inherits: false, grants: await tapi.grants(id) })}
        save={async (_inherits, grants, before) => ({ inherits: false, grants: await tapi.setGrants(id, grants, before) })} />
    </div>
  )
}

// builtinCol is a row's built-in value (ID, Created, Modified and by whom)
// as a column: shown in the grid or grouped by.
function builtinCol(key: string): GridCol | undefined {
  if (!rowBuiltIns[key]) return undefined
  const kind = key === 'id' ? 'number' : key.endsWith('_by') ? 'person' : 'datetime'
  return { key, title: rowBuiltIns[key], kind: 'builtin', builtin: true, width: 160, col: { id: 0, key, title: rowBuiltIns[key], kind, required: false, settings: {}, position: 0 } as Column }
}

function filterText(f: Filter, columns: Column[], people: Names['people']) {
  const c = columns.find((x) => x.key === f.column)
  const op = filterOps.find((o) => o.op === f.op)?.name ?? f.op
  const name = c?.title ?? rowBuiltIns[f.column] ?? f.column
  const value = f.value === '[Me]' ? 'Me' : isPerson(f.column, columns) ? people[f.value ?? ''] ?? f.value : c?.kind === 'boolean' ? f.value === 'true' ? 'Yes' : 'No' : f.value ?? ''
  return f.op === 'empty' || f.op === 'notempty' ? `${name} ${op}` : `${name} ${op} ${value}`
}

// Cards are the rows on a phone: the title and up to three fields (the
// view's choice, else its first shown columns), drawn only near the view.
// They select as every list does (ui/selection: hold, then taps).
function Cards({ store, cols, view, onOpen, canAdd, onAdd, sel, label }: {
  store: ReturnType<typeof useRows>; cols: GridCol[]; view?: View; onOpen: (i: number) => void; canAdd: boolean; onAdd: () => void
  sel: ReturnType<typeof useSelection<number>>; label: string
}) {
  const ref = useRef<HTMLDivElement | null>(null)
  const { ref: selRef, ...selProps } = sel.listProps
  const [top, setTop] = useState(0)
  const [height, setHeight] = useState(800)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const f = () => { setTop(el.scrollTop); setHeight(el.clientHeight) }
    f()
    el.addEventListener('scroll', f, { passive: true })
    return () => el.removeEventListener('scroll', f)
  }, [])
  const title = cols[0]
  const picked = (view?.settings?.cards?.length ? view.settings.cards : cols.slice(1, 4).map((c) => c.key))
  const fields = picked.map((k) => cols.find((c) => c.key === k)).filter((c): c is GridCol => !!c).slice(0, 3)
  // A card's height from what it shows (tables.css sets these lines): the
  // padding, the title's line, a line and a gap per field, and the 8 px
  // between cards. A fixed 88 px cut a card of three fields mid-line.
  const H = 20 + 24 + fields.length * 22 + 8
  const first = Math.max(0, Math.floor(top / H) - 6)
  const last = Math.min(store.total, Math.ceil((top + height) / H) + 6)
  useEffect(() => { store.want(first, last) }, [first, last, store])
  const cards = []
  for (let i = first; i < last; i++) {
    const r = store.at(i)
    const name = r && title ? formatValue(title.col, valueOf(r, title), store.names) || 'Untitled' : ''
    cards.push(
      <div key={r ? r.id : `i${i}`} role="row" className={`tv-card${sel.isSelected(i) ? ' selected' : ''}`} data-surface="card"
        style={{ top: i * H, height: H - 8 }} {...sel.rowProps(i)} onClick={() => r && onOpen(i)}>
        <span className="tv-card-title" role="gridcell">
          <span className="sel-slot"><SelectBox sel={sel} i={i} label={name || `Row ${i + 1}`} /></span><span className="tv-card-name">{name}</span>
          {r && <RowMarks row={r} />}
        </span>
        {r && fields.map((c) => {
          const t = makerName(r, c, store.names) ?? formatValue(c.col, valueOf(r, c), store.names)
          return t ? <span key={c.key} role="gridcell" className="tv-card-field"><span className="muted">{c.title}</span> {t}</span> : null
        })}
      </div>,
    )
  }
  return (
    <div className="tv-cards" {...selProps} ref={(el) => { ref.current = el; selRef(el) }} role="grid" aria-label={`${label} rows`}>
      <div style={{ height: store.total * H + 8, position: 'relative' }}>{cards}</div>
      {canAdd && <Button kind="primary" icon="plus" className="tv-fab" onClick={onAdd}>New row</Button>}
    </div>
  )
}
