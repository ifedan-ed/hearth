// Tasks, in the way Microsoft To Do works: lists and smart views (today,
// planned, important) on the side, quick add, tasks with their subtasks
// nested, and a task's details beside the list (on a phone, instead of
// it). Task lists are calendars that hold tasks, so phones and Thunderbird
// sync them over CalDAV. Every change shows at once and is undone if the
// server refuses it.
import { useCallback, useEffect, useMemo, useRef, useState, type DragEvent, type FormEvent } from 'react'
import { api, ApiError } from '../../api/client'
import { on } from '../../lib/events'
import { match, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Icon, type IconName } from '../../ui/icons'
import { ask, Button, Dialog, Empty, ErrorText, IconButton, Loading, toast } from '../../ui/ui'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { CollectionDialog, Dot, ShareDialog, type Collection } from '../pim/collections'
import { TaskPanel } from './TaskPanel'
import { dueLabel, isDone, keyOf, ordersFor, overdue, priorityLevel, tapi, tree, type Node, type Sort, type Task, type TaskEdit } from './tapi'
import '../pim/pim.css'
import { AppFrame, AppNavigation, InSidebar, NavCaption, NavItem, NavToggle } from '../../ui/layout'
import './tasks.css'

type View = { kind: 'all' } | { kind: 'today' } | { kind: 'planned' } | { kind: 'important' } | { kind: 'list'; id: number }

const smart: { kind: 'all' | 'today' | 'planned' | 'important'; title: string; icon: IconName }[] = [
  { kind: 'today', title: 'Today', icon: 'sun' },
  { kind: 'important', title: 'Important', icon: 'flag' },
  { kind: 'planned', title: 'Planned', icon: 'calendarDay' },
  { kind: 'all', title: 'All tasks', icon: 'checkSquare' },
]

// Remembered per browser: a convenience, never needed.
function remembered<T>(key: string, fallback: T): T {
  try {
    const v = localStorage.getItem('hearth.tasks.' + key)
    return v === null ? fallback : (JSON.parse(v) as T)
  } catch {
    return fallback
  }
}
function remember(key: string, v: unknown) {
  try {
    localStorage.setItem('hearth.tasks.' + key, JSON.stringify(v))
  } catch {
    /* private mode: not remembered */
  }
}

function todayEnd() {
  const n = new Date()
  return new Date(n.getFullYear(), n.getMonth(), n.getDate(), 23, 59, 59)
}

export default function Tasks({ path }: { path: string }) {
  const sel = match('/tasks/t/:list/:uri', path)
  const selKey = sel ? `${sel.list}/${sel.uri}` : ''
  const [lists, setLists] = useState<Collection[]>([])
  const [tasks, setTasks] = useState<Task[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [view, setView] = useState<View>(() => remembered<View>('view', { kind: 'all' }))
  const [sort, setSort] = useState<Sort>(() => remembered<Sort>('sort', 'manual'))
  const [showDone, setShowDone] = useState<boolean>(() => remembered('done', false))
  const [title, setTitle] = useState('')
  const [dialog, setDialog] = useState<null | { kind: 'list'; edit: Collection | null } | { kind: 'share'; coll: Collection } | { kind: 'children'; task: Task; open: number }>(null)
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; actions: MenuAction[] } | null>(null)
  const [drag, setDrag] = useState<string>('')
  const [dropAt, setDropAt] = useState<string>('')
  const inputRef = useRef<HTMLInputElement>(null)

  // /tasks/new (an address of its own): the quick-add box, ready, as
  // soon as the lists are in and it is drawn.
  const [focusAdd, setFocusAdd] = useState(path === '/tasks/new')
  useEffect(() => {
    if (path === '/tasks/new') {
      setFocusAdd(true)
      navigate('/tasks', true)
    }
  }, [path])
  useEffect(() => {
    if (focusAdd && inputRef.current) {
      inputRef.current.focus()
      setFocusAdd(false)
    }
  })
  useEffect(() => remember('view', view), [view])
  useEffect(() => remember('sort', sort), [sort])
  useEffect(() => remember('done', showDone), [showDone])
  useEffect(() => {
    document.title = 'Tasks - Hearth'
  }, [])

  const load = useCallback(async () => {
    try {
      const [l, t] = await Promise.all([tapi.lists(), tapi.all()])
      setLists(l)
      setTasks(t)
      etags.current.clear()
      setError(null)
    } catch (e) {
      setError(e)
    }
  }, [])
  useEffect(() => {
    void load()
  }, [load])
  useUsable(tasks !== null)

  // Live: changes from elsewhere (another tab, a phone over CalDAV).
  const listIDs = useRef(new Set<number>())
  listIDs.current = new Set(lists.map((l) => l.id))
  useEffect(() => {
    let t: ReturnType<typeof setTimeout> | undefined
    const later = () => {
      clearTimeout(t)
      t = setTimeout(() => void load(), 300)
    }
    const offs = [on('pim.object', (d) => listIDs.current.has(d.collection) && later()), on('pim.collection', later)]
    return () => {
      offs.forEach((f) => f())
      clearTimeout(t)
    }
  }, [load])

  // A view whose list is gone falls back to all tasks.
  useEffect(() => {
    if (view.kind === 'list' && lists.length > 0 && !lists.some((l) => l.id === view.id)) setView({ kind: 'all' })
  }, [lists, view])

  const visible = useMemo(() => new Set(lists.filter((l) => !l.hidden).map((l) => l.id)), [lists])
  const inView = useMemo(() => {
    const end = todayEnd()
    return (tasks ?? []).filter((t) => {
      switch (view.kind) {
        case 'list': return t.list === view.id
        case 'today': { const d = t.due ? new Date(t.due.length === 10 ? t.due + 'T12:00:00' : t.due) : null; return visible.has(t.list) && !!d && d <= end }
        case 'planned': return visible.has(t.list) && !!t.due
        case 'important': return visible.has(t.list) && priorityLevel(t.priority) === 'high'
        default: return visible.has(t.list)
      }
    })
  }, [tasks, view, visible])
  const rows = useMemo(() => tree(inView, sort, !showDone), [inView, sort, showDone])
  const doneCount = inView.filter(isDone).length
  const writable = lists.filter((l) => l.writable)
  const target = view.kind === 'list' ? lists.find((l) => l.id === view.id) : writable[0]
  const viewTitle = view.kind === 'list' ? (lists.find((l) => l.id === view.id)?.name ?? 'Tasks') : smart.find((s) => s.kind === view.kind)!.title
  const listOf = (id: number) => lists.find((l) => l.id === id)

  // Local changes, applied before the server answers.
  const put = (ts: Task[]) => setTasks((xs) => {
    const m = new Map(ts.map((t) => [keyOf(t), t]))
    const out = (xs ?? []).map((x) => m.get(keyOf(x)) ?? x)
    for (const t of ts) if (!out.some((x) => keyOf(x) === keyOf(t))) out.push(t)
    return out
  })
  // Saves of one task go one after another, each with the version the
  // last one returned, so quick edits in a row never trip over their own
  // etag. While more are queued the screen keeps the optimistic values.
  const tasksRef = useRef(tasks)
  tasksRef.current = tasks
  const etags = useRef(new Map<string, string>())
  const chains = useRef(new Map<string, Promise<void>>())
  const pending = useRef(new Map<string, number>())
  const serial = (t: Task, run: (cur: Task) => Promise<Task[]>, rollback: Task[] | null): Promise<Task[] | null> => {
    const k = keyOf(t)
    pending.current.set(k, (pending.current.get(k) ?? 0) + 1)
    const p = (chains.current.get(k) ?? Promise.resolve()).then(async () => {
      const etag = etags.current.get(k) ?? tasksRef.current?.find((x) => keyOf(x) === k)?.etag ?? t.etag
      const out = await run({ ...t, etag })
      for (const n of out) etags.current.set(keyOf(n), n.etag)
      return out
    })
    chains.current.set(k, p.then(() => {}, () => {}))
    const done = () => {
      const n = (pending.current.get(k) ?? 1) - 1
      pending.current.set(k, n)
      return n
    }
    return p.then((out) => {
      put(done() === 0 ? out : out.filter((n) => keyOf(n) !== k))
      return out
    }, (e) => {
      done()
      fail(e, rollback)
      return null
    })
  }
  const fail = (e: unknown, before: Task[] | null) => {
    setTasks(before)
    toast(e instanceof ApiError ? (e.status === 412 ? 'It changed elsewhere; shown as it is now' : e.message) : 'Could not save that')
    if (e instanceof ApiError && e.status === 412) void load()
  }

  const add = async (e: FormEvent) => {
    e.preventDefault()
    const s = title.trim()
    if (!s || !target) return
    const edit: TaskEdit = { summary: s }
    if (view.kind === 'today') edit.due = new Date().toLocaleDateString('sv')
    if (view.kind === 'important') edit.priority = 1
    if (sort === 'manual') {
      const top = rows.filter((r) => r.depth === 0 && r.task.list === target.id).map((r) => r.task.order ?? 0)
      edit.order = (top.length ? Math.max(...top) : 0) + 1024
    }
    setTitle('')
    const temp: Task = { list: target.id, uri: 'new-' + Date.now(), etag: '', uid: '', summary: s, status: 'NEEDS-ACTION', priority: edit.priority ?? 0, percent: 0, categories: [], due: edit.due, order: edit.order }
    const before = tasks
    setTasks((xs) => [...(xs ?? []), temp])
    try {
      const t = await tapi.create(target.id, edit)
      setTasks((xs) => (xs ?? []).map((x) => (x === temp ? t : x)))
    } catch (err) {
      fail(err, before)
    }
  }

  const complete = async (t: Task, done: boolean, children: boolean) => {
    const before = tasks
    const now = new Date().toISOString()
    put([{ ...t, status: done ? 'COMPLETED' : 'NEEDS-ACTION', completed: done ? now : undefined }])
    const changed = await serial(t, (cur) => tapi.complete(cur, done, children), before)
    const n = changed?.[0]
    if (done && n && !isDone(n) && n.rrule && n.due) toast(`Done. Next: ${dueLabel(n.due)}`)
  }
  const toggle = (node: Node) => {
    const t = node.task
    if (!isDone(t) && node.openChildren > 0) setDialog({ kind: 'children', task: t, open: node.openChildren })
    else void complete(t, !isDone(t), false)
  }

  const edit = async (t: Task, patch: TaskEdit) => {
    const before = tasks
    put([{ ...t, ...(patch as Partial<Task>) }])
    const out = await serial(t, async (cur) => [await tapi.update(cur, patch)], before)
    return out?.[0] ?? null
  }

  // Indent: a subtask of the row above at the same level.
  const siblingsOf = (t: Task) => rows.filter((r) => r.task.list === t.list && (r.task.parent ?? '') === (t.parent ?? '') && rows.find((x) => x.task === t)?.depth === r.depth).map((r) => r.task)
  const indent = (t: Task) => {
    const sib = siblingsOf(t)
    const i = sib.indexOf(t)
    if (i <= 0) return toast('There is no task above to put it under')
    void edit(t, { parent: sib[i - 1].uid })
  }
  const outdent = (t: Task) => {
    if (!t.parent) return
    const p = (tasks ?? []).find((x) => x.list === t.list && x.uid === t.parent)
    void edit(t, { parent: p?.parent ?? '' })
  }
  const remove = async (t: Task) => {
    const kids = (tasks ?? []).filter((x) => x.list === t.list && x.parent === t.uid).length
    if (!(await ask(kids ? `Delete “${t.summary}” and its ${kids} subtasks?` : `Delete “${t.summary}”?`, 'Delete'))) return
    const before = tasks
    const gone = new Set([keyOf(t)])
    if (kids) {
      const walk = (uid: string) => (tasks ?? []).filter((x) => x.list === t.list && x.parent === uid).forEach((x) => { gone.add(keyOf(x)); walk(x.uid) })
      walk(t.uid)
    }
    setTasks((xs) => (xs ?? []).filter((x) => !gone.has(keyOf(x))))
    if (selKey === keyOf(t)) navigate('/tasks', true)
    try {
      await tapi.remove(t, true)
    } catch (e) {
      fail(e, before)
    }
  }
  const moveTo = async (t: Task, to: number) => {
    try {
      await tapi.move(t, to)
      toast(`Moved to ${listOf(to)?.name ?? 'the list'}`)
      if (selKey === keyOf(t)) navigate('/tasks', true)
      void load()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not move it')
    }
  }

  // Drag to reorder (manual order): dropped onto a row, a task goes just
  // above it, at its level.
  const drop = async (e: DragEvent, onto: Task) => {
    e.preventDefault()
    setDropAt('')
    const moving = (tasks ?? []).find((x) => keyOf(x) === drag)
    setDrag('')
    if (!moving || keyOf(moving) === keyOf(onto) || moving.list !== onto.list) return
    // Never under itself.
    for (let p = onto.parent; p; p = (tasks ?? []).find((x) => x.list === onto.list && x.uid === p)?.parent) if (p === moving.uid) return
    const parent = onto.parent ?? ''
    const sibs = rows.map((r) => r.task).filter((x) => x.list === onto.list && (x.parent ?? '') === parent && keyOf(x) !== keyOf(moving))
    sibs.splice(sibs.indexOf(onto), 0, moving)
    const orders = ordersFor(sibs)
    const before = tasks
    put(sibs.map((x) => ({ ...x, order: orders.get(keyOf(x)), parent: x === moving ? parent || undefined : x.parent })))
    if (sort !== 'manual') setSort('manual')
    try {
      for (const x of sibs) {
        const o = orders.get(keyOf(x))!
        if (x.order !== o || (x === moving && (x.parent ?? '') !== parent)) {
          const n = await tapi.update(x, x === moving ? { order: o, parent } : { order: o })
          put([n])
        }
      }
    } catch (err) {
      fail(err, before)
    }
  }

  const rowMenu = (e: React.MouseEvent, t: Task) => {
    e.preventDefault()
    e.stopPropagation()
    const others = writable.filter((l) => l.id !== t.list)
    setMenu({ at: { x: e.clientX, y: e.clientY }, actions: [
      { label: 'Make a subtask', icon: 'indent', run: () => indent(t) },
      { label: 'Move up a level', icon: 'outdent', run: () => outdent(t), hidden: !t.parent },
      ...others.map((l) => ({ label: `Move to ${l.name}`, icon: 'move' as IconName, run: () => void moveTo(t, l.id) })),
      'sep',
      { label: 'Delete', icon: 'trash', danger: true, run: () => void remove(t) },
    ] })
  }
  const listMenu = (e: React.MouseEvent, l: Collection) => {
    e.preventDefault()
    e.stopPropagation()
    setMenu({ at: { x: e.clientX, y: e.clientY }, actions: [
      { label: 'Edit', icon: 'pencil', run: () => setDialog({ kind: 'list', edit: l }) },
      { label: 'Share', icon: 'share', run: () => setDialog({ kind: 'share', coll: l }), hidden: !l.owned },
      { label: l.hidden ? 'Show in views' : 'Hide from views', icon: 'list', run: () => void api('PATCH', `/pim/collections/${l.id}`, { name: l.name, color: l.color, description: l.description, order: l.order, components: l.components, hidden: !l.hidden }).then(load) },
      'sep',
      { label: l.owned ? 'Delete' : 'Leave', icon: 'trash', danger: true, run: () => void deleteList(l) },
    ] })
  }
  const deleteList = async (l: Collection) => {
    const tasksIn = (tasks ?? []).filter((t) => t.list === l.id).length
    const what = l.components?.includes('VEVENT') ? `${l.name} is also a calendar: deleting it deletes its events and ${tasksIn} tasks.` : `Delete ${l.name} and its ${tasksIn} tasks?`
    if (!(await ask(l.owned ? what : `Stop seeing ${l.name}?`, l.owned ? 'Delete' : 'Leave'))) return
    try {
      await api('DELETE', `/pim/collections/${l.id}`)
      setView({ kind: 'all' })
      void load()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not delete it')
    }
  }

  const selected = (tasks ?? []).find((t) => keyOf(t) === selKey) ?? null
  const counts = (pred: (t: Task) => boolean) => (tasks ?? []).filter((t) => !isDone(t) && pred(t)).length
  const viewCount = (k: View['kind']) => k === 'today' ? counts((t) => visible.has(t.list) && !!t.due && new Date(t.due.length === 10 ? t.due + 'T12:00:00' : t.due) <= todayEnd())
    : k === 'planned' ? counts((t) => visible.has(t.list) && !!t.due) : k === 'important' ? counts((t) => visible.has(t.list) && priorityLevel(t.priority) === 'high') : counts((t) => visible.has(t.list))

  return (
    <AppFrame className={`tasks${selected ? ' has-pane' : ''}`} navigation={
      <AppNavigation label="Task lists">
        {smart.map((s) => (
          <NavItem key={s.kind} name={s.title} icon={s.icon} active={view.kind === s.kind} onClick={() => setView({ kind: s.kind })} count={viewCount(s.kind) || ''} />
        ))}
        <NavCaption title="Lists" action={<IconButton icon="plus" label="New list" onClick={() => setDialog({ kind: 'list', edit: null })} />} />
        {lists.map((l) => (
          <NavItem key={l.id} name={<>{l.name}{!l.owned && <span className="muted"> · {l.owner}</span>}</>} lead={<Dot color={l.color} />} dim={l.hidden}
            active={view.kind === 'list' && view.id === l.id} onClick={() => setView({ kind: 'list', id: l.id })} onContextMenu={(e) => listMenu(e, l)}
            count={counts((t) => t.list === l.id) || ''} actions={<IconButton icon="more" label={`Actions for ${l.name}`} onClick={(e) => listMenu(e, l)} />} />
        ))}
      </AppNavigation>
    }>
      <section className="tmain" aria-label={viewTitle}>
        <div className="thead">
          <NavToggle />
          <h1>{viewTitle}</h1>
          <span className="grow" />
          <select aria-label="Sort by" value={sort} onChange={(e) => setSort(e.target.value as Sort)}>
            <option value="manual">My order</option>
            <option value="due">Due date</option>
            <option value="priority">Importance</option>
            <option value="title">Title</option>
          </select>
          {view.kind === 'list' && target && <IconButton icon="more" label={`Actions for ${target.name}`} onClick={(e) => listMenu(e, target)} />}
        </div>

        {target?.writable !== false && target && (
          <form className="tadd" onSubmit={add}>
            <Icon name="plus" size={20} />
            <input ref={inputRef} value={title} onChange={(e) => setTitle(e.target.value)} placeholder={view.kind === 'list' ? 'Add a task' : `Add a task to ${target.name}`} aria-label="Add a task" maxLength={1000} />
            {title.trim() && <Button kind="primary" type="submit">Add</Button>}
          </form>
        )}
        <ErrorText error={error} />
        {tasks === null ? <Loading /> : rows.length === 0 ? (
          <Empty icon="checkSquare" text={inView.length > 0 ? 'All done' : view.kind === 'today' ? 'Nothing due today' : 'No tasks here'} />
        ) : (
          <ul className="tlist" aria-label="Tasks">
            {rows.map((n) => {
              const t = n.task
              const k = keyOf(t)
              const done = isDone(t)
              const prio = priorityLevel(t.priority)
              const late = overdue(t)
              return (
                <li key={k} className={`trow${done ? ' done' : ''}${k === selKey ? ' active' : ''}${dropAt === k ? ' drop' : ''}${t.uid === '' ? ' pending' : ''}`}
                  style={{ paddingLeft: 8 + n.depth * 28 }}
                  draggable={!!t.uid && listOf(t.list)?.writable} onDragStart={(e) => { setDrag(k); e.dataTransfer.effectAllowed = 'move' }}
                  onDragOver={(e) => { if (drag && drag !== k) { e.preventDefault(); setDropAt(k) } }} onDragLeave={() => setDropAt('')} onDrop={(e) => void drop(e, t)}
                  onClick={() => t.uid && navigate(`/tasks/t/${t.list}/${encodeURIComponent(t.uri)}`)} onContextMenu={(e) => rowMenu(e, t)}>
                  <button className="tcheck" role="checkbox" aria-checked={done} aria-label={done ? `Open “${t.summary}” again` : `Complete “${t.summary}”`}
                    disabled={!t.uid} onClick={(e) => { e.stopPropagation(); toggle(n) }}>
                    <Icon name={done ? 'circleCheck' : 'circle'} size={22} />
                  </button>
                  <span className="ttext">
                    <span className="ttitle">{t.summary}</span>
                    <span className="tmeta">
                      {view.kind !== 'list' && listOf(t.list) && <span className="tlistname"><Dot color={listOf(t.list)!.color} />{listOf(t.list)!.name}</span>}
                      {t.due && <span className={`tdue${late ? ' late' : ''}`}><Icon name="calendarDay" size={14} />{dueLabel(t.due)}</span>}
                      {t.rrule && <span title="Repeats"><Icon name="repeat" size={14} /></span>}
                      {n.children > 0 && <span className="tsub">{n.children - n.openChildren} of {n.children}</span>}
                      {(t.categories ?? []).map((c) => <span key={c} className="ttag">{c}</span>)}
                      {t.description && <span title="Has notes"><Icon name="doc" size={14} /></span>}
                    </span>
                  </span>
                  {prio && <span className={`tprio ${prio}`} title={`Importance: ${prio}`}><Icon name="flag" size={16} /></span>}
                  <button className="icon-btn tmore" aria-label={`Actions for “${t.summary}”`} onClick={(e) => rowMenu(e, t)}><Icon name="more" size={18} /></button>
                </li>
              )
            })}
          </ul>
        )}
        {doneCount > 0 && (
          <button className="link-btn tshowdone" onClick={() => setShowDone(!showDone)}>
            {showDone ? 'Hide completed' : `Show completed (${doneCount})`}
          </button>
        )}
      </section>

      {selected && (
        <InSidebar label="Task">
          <TaskPanel key={selKey} task={selected} lists={lists} all={tasks ?? []} onEdit={edit} onComplete={(t, d) => void complete(t, d, false)}
            onDelete={(t) => void remove(t)} onMove={(t, to) => void moveTo(t, to)} onAddSub={async (t, s) => {
              const n = await tapi.create(t.list, { summary: s, parent: t.uid })
              put([n])
            }} onClose={() => navigate('/tasks')} />
        </InSidebar>
      )}

      {menu && <RowMenu at={menu.at} actions={menu.actions} close={() => setMenu(null)} />}
      <CollectionDialog open={dialog?.kind === 'list'} kind="calendar" edit={dialog?.kind === 'list' ? dialog.edit : null} onClose={() => setDialog(null)}
        onSaved={(c) => {
          // Into the lists at once, so the view can switch to it before the reload.
          setLists((xs) => [...xs.filter((x) => x.id !== c.id), c])
          if (dialog?.kind === 'list' && !dialog.edit) setView({ kind: 'list', id: c.id })
          void load()
        }} />
      <ShareDialog coll={dialog?.kind === 'share' ? dialog.coll : null} onClose={() => setDialog(null)} />
      <Dialog open={dialog?.kind === 'children'} title="Complete subtasks too?" onClose={() => setDialog(null)}>
        {dialog?.kind === 'children' && (
          <>
            <p>“{dialog.task.summary}” has {dialog.open === 1 ? 'an open subtask' : `${dialog.open} open subtasks`}.</p>
            <div className="actions">
              <Button onClick={() => setDialog(null)}>Cancel</Button>
              <Button onClick={() => { void complete(dialog.task, true, false); setDialog(null) }}>Only this one</Button>
              <Button kind="primary" autoFocus onClick={() => { void complete(dialog.task, true, true); setDialog(null) }}>Complete all</Button>
            </div>
          </>
        )}
      </Dialog>
    </AppFrame>
  )
}
