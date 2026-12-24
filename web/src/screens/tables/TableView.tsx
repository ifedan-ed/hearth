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
import { AppSidebar } from '../../ui/layout'
import { PermissionsDialog } from '../../ui/perms'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { rangeSource, SelectBox, SelectionBar, useSelection } from '../../ui/selection'
import { NoAccess } from '../../shell/noaccess'
import { ask as confirmIt, Badge, Button, Dialog, ErrorText, Field, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { ColumnDialog, formatValue, ValueInput, type Names } from './columns'
import { Grid, makerName, valueOf, type Change, type GridCol } from './Grid'
import { RowMarks } from './marks'
import { useRows } from './rows'
import './tables.css'
import { columnKinds, exportHref, rowBuiltIns, tapi, viewEdit, type Ask, type Column, type Filter, type Row, type Sort, type Summary, type View, type Where } from './tapi'
import { download } from '../../lib/download'
import { useKept } from '../../lib/kept'

// The import dialog loads when it is first opened (TableImport.tsx).
const TableImport = lazy(() => import('./TableImport'))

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

const ops: { op: Filter['op']; name: string; kinds?: string[] }[] = [
  { op: 'eq', name: 'is' }, { op: 'ne', name: 'is not' }, { op: 'contains', name: 'contains' },
  { op: 'lt', name: 'is less than' }, { op: 'gt', name: 'is more than' }, { op: 'le', name: 'is at most' }, { op: 'ge', name: 'is at least' },
  { op: 'empty', name: 'is empty' }, { op: 'notempty', name: 'is not empty' },
]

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
  const undoStack = useRef<{ i: number; id: number; before: Record<string, unknown> }[][]>([])
  // The saves still on their way: Undo waits for them, so it changes the
  // rows as the server has them (their new versions), never a stale one.
  const inflight = useRef<Promise<unknown>>(Promise.resolve())
  const save = useCallback((changes: Change[], record = true) => {
    // On screen at once; the server's answer (its version, calculated
    // columns) replaces it, a refusal puts the old values back. The undo
    // step is kept at once too, so Ctrl+Z right after works.
    const before = changes.map((c) => {
      const old: Record<string, unknown> = {}
      for (const k of Object.keys(c.data)) old[k] = c.row.data[k] ?? null
      store.put(c.i, { ...c.row, data: { ...c.row.data, ...c.data } })
      return { i: c.i, id: c.row.id, before: old }
    })
    if (record) {
      undoStack.current.push(before)
      if (undoStack.current.length > 100) undoStack.current.shift()
    }
    const done = tapi.patch(id, changes.map((c) => ({ id: c.row.id, version: c.row.version, data: c.data }))).then((rows) => {
      rows.forEach((r, k) => store.put(changes[k].i, r))
      if (moved(changes.flatMap((c) => Object.keys(c.data)))) store.reload()
      setTick((t) => t + 1)
    }, (e) => {
      changes.forEach((c) => store.put(c.i, c.row))
      undoStack.current = undoStack.current.filter((u) => u !== before)
      toast(e instanceof ApiError ? e.message : 'Not saved')
    })
    inflight.current = inflight.current.then(() => done)
  }, [id, store, moved])
  const undo = useCallback(() => {
    const last = undoStack.current.pop()
    if (!last) return
    void inflight.current.then(() => {
      const changes: Change[] = []
      for (const u of last) {
        const row = store.at(u.i)
        if (row && row.id === u.id) changes.push({ i: u.i, row, data: u.before })
      }
      if (changes.length) save(changes, false)
    })
  }, [save, store])
  const add = useCallback((rows: Record<string, unknown>[]) => {
    // Fetched again: a new row takes its place in the view's order, with
    // the names it mentions.
    tapi.add(id, rows).then(() => { store.reload(); setTick((t) => t + 1) }, (e) => toast(e instanceof ApiError ? e.message : 'Not added'))
  }, [id, store])

  // -------------------------------------------------------- selection --
  const source = useMemo(() => rangeSource(store.total), [store.total])
  const [record, setRecordAt] = useState<number | null>(null)
  const setRecord = useCallback((i: number | null) => {
    const row = i === null || i < 0 ? undefined : store.at(i)
    if (row && onOpenRow) onOpenRow(row, store.names, store.page?.columns ?? [])
    else setRecordAt(i)
  }, [store, onOpenRow])
  const sel = useSelection({ source, version: store.total, reset: `${id}:${JSON.stringify(ask)}`, open: (i) => setRecord(i) })
  const removeSelected = async () => {
    const idx = sel.selected()
    const ids = idx.map((i) => store.at(i)?.id).filter((x): x is number => !!x)
    if (!ids.length) return
    if (!(await confirmIt(`Delete ${ids.length === 1 ? 'this row' : `${ids.length} rows`}?`, 'Delete'))) return
    try {
      for (let k = 0; k < ids.length; k += 1000) await tapi.removeRows(id, ids.slice(k, k + 1000))
      sel.clear()
      store.reload()
      setTick((t) => t + 1)
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Not deleted')
    }
  }

  // ----------------------------------------------------------- menus --
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; actions: MenuAction[] } | null>(null)
  const [dialog, setDialog] = useState<'' | 'column' | 'filter' | 'sort' | 'view' | 'share' | 'settings' | 'import'>('')
  const closeDialog = useCallback(() => setDialog(''), [])
  const [editing, setEditing] = useState<Column | undefined>()

  const setColumns = (keys: string[]) => setDraft((d) => ({ ...d, columns: keys }))
  const headerMenu = (gc: GridCol, x: number, y: number) => {
    const i = shownKeys.indexOf(gc.key)
    const actions: MenuAction[] = [
      { label: 'Sort A to Z', icon: 'sort', run: () => setDraft((d) => ({ ...d, sort: [{ column: gc.key }] })), hidden: gc.kind === 'calculated' },
      { label: 'Sort Z to A', icon: 'sort', run: () => setDraft((d) => ({ ...d, sort: [{ column: gc.key, desc: true }] })), hidden: gc.kind === 'calculated' },
      { label: 'Filter by this', icon: 'filter', run: () => { setDraft((d) => ({ ...d, where: { ...where, filters: [...where.filters, { column: gc.key, op: 'eq', value: '' }] } })); setDialog('filter') }, hidden: gc.kind === 'calculated' },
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

  if (store.error) return <div className="tv"><NoAccess what="table" error={store.error} /></div>
  if (!page) return <div className="tv"><Loading /></div>
  const rowAt = record === null ? undefined : store.at(record)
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
              <button type="button" className="chip-label" onClick={() => setDialog('filter')}>{filterText(f, columns)}</button>
              <IconButton icon="x" label="Remove filter" onClick={() => setDraft((d) => ({ ...d, where: { ...where, filters: where.filters.filter((_, j) => j !== k) } }))} />
            </span>
          ))}
        </div>
      )}
      <ErrorText error={saveView.error} />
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
      {record !== null && (
        <Record key={record} table={id} row={record >= 0 ? rowAt : undefined} index={record} columns={columns} names={store.names}
          phone={phone} canAdd={page.canAdd}
          onSaved={(r, i, keys) => {
            if (i >= 0) store.put(i, r)
            else { store.reload(); setRecord(null) }
            if (i >= 0 && moved(keys)) store.reload()
            setTick((t) => t + 1)
          }}
          close={() => setRecord(null)} />
      )}
      {dialog === 'import' && (
        <Suspense fallback={null}>
          <TableImport open onClose={closeDialog} table={{ id, columns }} onDone={store.reload} />
        </Suspense>
      )}
      <ColumnDialog open={dialog === 'column'} onClose={closeDialog} at={{ path: `/tables/${id}`, self: id }} column={editing}
        lists={lookupLists ?? []} onSaved={() => store.reload()} />
      {dialog === 'filter' && (
        <FilterDialog where={where} columns={columns} onClose={closeDialog} onApply={(w) => setDraft((d) => ({ ...d, where: w }))} />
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
      <PermissionsDialog open={dialog === 'share'} onClose={closeDialog} title={page.table.title}
        load={async () => ({ inherits: false, grants: await tapi.grants(id) })}
        save={async (_inherits, grants) => ({ inherits: false, grants: await tapi.setGrants(id, grants) })} />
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

function filterText(f: Filter, columns: Column[]) {
  const c = columns.find((x) => x.key === f.column)
  const op = ops.find((o) => o.op === f.op)?.name ?? f.op
  const name = c?.title ?? rowBuiltIns[f.column] ?? f.column
  return f.op === 'empty' || f.op === 'notempty' ? `${name} ${op}` : `${name} ${op} ${f.value ?? ''}`
}

// FilterDialog edits the filters: each a column, a condition and a value
// ([Me] and [Today] stand for the reader and the day), all or any of them.
function FilterDialog({ where, columns, onClose, onApply }: { where: Where; columns: Column[]; onClose: () => void; onApply: (w: Where) => void }) {
  const [w, setW] = useState<Where>(where)
  const queryable = [...columns.filter((c) => c.kind !== 'calculated').map((c) => ({ key: c.key, title: c.title })),
    ...Object.entries(rowBuiltIns).map(([key, title]) => ({ key, title }))]
  const set = (k: number, f: Partial<Filter>) => setW((x) => ({ ...x, filters: x.filters.map((y, j) => (j === k ? { ...y, ...f } : y)) }))
  return (
    <Dialog open title="Filter" onClose={onClose} wide>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); onApply(w); onClose() }}>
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
              {ops.map((o) => <option key={o.op} value={o.op}>{o.name}</option>)}
            </select>
            {f.op !== 'empty' && f.op !== 'notempty' && (
              <FilterValue column={columns.find((c) => c.key === f.column)} value={f.value ?? ''} onChange={(v) => set(k, { value: v })} />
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

function FilterValue({ column, value, onChange }: { column?: Column; value: string; onChange: (v: string) => void }) {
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
  const type = column?.kind === 'date' ? 'date' : 'text'
  return <input aria-label="Value" className="grow" type={type} value={value} placeholder={column?.kind === 'person' ? '[Me]' : ''} onChange={(e) => onChange(e.target.value)} />
}

function SortDialog({ sort, columns, onClose, onApply }: { sort: Sort[]; columns: Column[]; onClose: () => void; onApply: (s: Sort[]) => void }) {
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

function NewView({ full, onClose, onSave }: { full: boolean; onClose: () => void; onSave: (title: string, personal: boolean) => void }) {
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

function ShowColumns({ columns, shown, onClose, onApply }: { columns: Column[]; shown: string[]; onClose: () => void; onApply: (keys: string[]) => void }) {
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

// Record is a row's whole record: every column, each saved as it is
// changed, and its earlier versions. In the side pane on a computer, a
// full sheet on a phone; with no row, a new one.
function Record({ table, row, index, columns, names, phone, canAdd, onSaved, close }: {
  table: number; row?: Row; index: number; columns: Column[]; names: ReturnType<typeof useRows>['names']; phone: boolean; canAdd: boolean
  onSaved: (r: Row, i: number, keys: string[]) => void; close: () => void
}) {
  const [draft, setDraft] = useState<Record<string, unknown>>(row?.data ?? {})
  const [current, setCurrent] = useState(row)
  const [versions, setVersions] = useState<null | Awaited<ReturnType<typeof tapi.versions>>>(null)
  const editable = current ? current.canEdit : canAdd
  const saveField = useAction(async (key: string, v: unknown) => {
    if (!current) return
    const [r] = await tapi.patch(table, [{ id: current.id, version: current.version, data: { [key]: v } }])
    setCurrent(r)
    onSaved(r, index, [key])
  })
  const create = useAction(async () => {
    const [r] = await tapi.add(table, [draft])
    onSaved(r, -1, Object.keys(draft))
  })
  const fields = (
    <div className="stack tv-record">
      {columns.filter((c) => c.kind !== 'calculated' || current).map((c) => c.kind === 'calculated' || !editable ? (
        <div className="field" key={c.key}><span className="setting-label">{c.title}</span><span>{formatValue(c, current?.data[c.key], names) || '—'}</span></div>
      ) : (
        <div key={c.key} onBlur={(e) => {
          if (!current || e.currentTarget.contains(e.relatedTarget as Node)) return
          if (JSON.stringify(draft[c.key] ?? null) !== JSON.stringify(current.data[c.key] ?? null)) void saveField.run(c.key, draft[c.key] ?? null)
        }}>
          <ValueInput col={c} value={draft[c.key]} names={names} onChange={(v) => {
            setDraft((d) => ({ ...d, [c.key]: v }))
            // Choices, yes and no, and people are saved as they are picked.
            if (current && ['choice', 'boolean', 'multichoice', 'person', 'rating', 'lookup', 'date'].includes(c.kind)) void saveField.run(c.key, v ?? null)
          }} />
        </div>
      ))}
      <ErrorText error={saveField.error ?? create.error} />
      {!current && <div className="actions"><Button kind="primary" onClick={() => void create.run()} busy={create.busy}>Add</Button></div>}
      {current && (
        <details className="tv-history" onToggle={(e) => { if ((e.target as HTMLDetailsElement).open && !versions) tapi.versions(table, current.id).then(setVersions, () => setVersions([])) }}>
          <summary>History</summary>
          {!versions ? <Loading /> : versions.length === 0 ? <p className="muted">No earlier versions</p> : (
            <ul className="tv-versions">{versions.map((v) => <li key={v.version}><span>{new Date(v.modified).toLocaleString()}</span> <span className="muted">{v.modifiedBy}</span></li>)}</ul>
          )}
        </details>
      )}
    </div>
  )
  const title = current ? String(current.data.title ?? 'Untitled') : 'New row'
  if (phone) return <Dialog open title={title} onClose={close} wide="full">{fields}</Dialog>
  return <AppSidebar title={title} label="Row" onClose={close}>{fields}</AppSidebar>
}
