// Tasks, with Todoist as the reference: lists and smart views (Today with
// what is overdue, Upcoming by day, Important) on the side, quick add that
// reads dates, repeats, #list, /section, @labels and priorities as they are
// typed, a list's tasks under its sections, subtasks nested, and a task's
// details beside the list (on a phone, instead of it). Task lists are
// calendars that hold tasks, so iPhones, Thunderbird and DAVx5 sync them
// over CalDAV. Every change shows at once and is undone if the server
// refuses it.
import { useCallback, useEffect, useMemo, useRef, useState, type DragEvent, type FormEvent } from 'react'
import { api, ApiError } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import { on } from '../../lib/events'
import { match, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useSeen } from '../../lib/seen'
import { Icon, type IconName } from '../../ui/icons'
import { useRows } from '../../ui/find'
import { PAGE } from '../../ui/pager'
import { NoAccess } from '../../shell/noaccess'
import { ask, Button, Dialog, Empty, ErrorText, Field, IconButton, Loading, toast } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { closePanel } from '../../ui/leave'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { capi } from '../calendar/capi'
import { CollectionDialog, Dot, ShareDialog, type Collection } from '../pim/collections'
import { TaskPanel } from './TaskPanel'
import { DeckCards } from './DeckCards'
import type { ScreenProps } from '../../shell/modules'
import { QuickAdd, repeatText } from './QuickAdd'
import { dayKey, dayTitle, dueLabel, groupRows, isDone, keyOf, ordersFor, overdue, priorityLevel, sectionsOf, subtasksOf, tapi, todayKey, tree, type Node, type QuickRead, type Sort, type Task, type TaskEdit, type TaskSettings } from './tapi'
import '../pim/pim.css'
import { AppFrame, AppNavigation, InSidebar, NavCaption, NavItem, NavToggle } from '../../ui/layout'
import './tasks.css'

// cards: Deck's cards due for you (DeckCards), when the person has Deck.
type View = { kind: 'all' } | { kind: 'today' } | { kind: 'upcoming' } | { kind: 'important' } | { kind: 'cards' } | { kind: 'list'; id: number }

const smart: { kind: 'all' | 'today' | 'upcoming' | 'important'; title: string; icon: IconName }[] = [
  { kind: 'today', title: 'Today', icon: 'sun' },
  { kind: 'upcoming', title: 'Upcoming', icon: 'calendarDay' },
  { kind: 'important', title: 'Important', icon: 'flag' },
  { kind: 'all', title: 'All tasks', icon: 'checkSquare' },
]

// A section dialog: a new one, or one renamed.
type SectionDialog = { kind: 'section'; list: Collection; from: string | null }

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

// noInbox: a guest has no Inbox or default list of their own, and the
// server refuses them; the lists shared with them are there all the same.
const noInbox = (e: unknown) => {
  if (e instanceof ApiError && e.status === 403) return null
  throw e
}

// The task can be redrawn by a live update while its details are open.
// Find its current title by the same identity used for the description.
const taskMetaID = (key: string) => `task-meta-${encodeURIComponent(key)}`

const NONE: never[] = []
// saved: a task still on its way is not one to come back to.
const saved = (ts: Task[] | null) => ts?.filter((t) => t.uid)

export default function Tasks({ path, boot }: Pick<ScreenProps, 'path'> & Partial<Pick<ScreenProps, 'boot'>>) {
  const hasDeck = !!boot?.apps.some((a) => a.id === 'deck')
  const sel = match('/tasks/t/:list/:uri', path)
  const selKey = sel ? `${sel.list}/${sel.uri}` : ''
  const [lists, setLists] = useSeen<Collection[]>('task-lists', NONE)
  const [settings, setSettings] = useSeen<TaskSettings | null>('task-settings', null)
  const [tasks, setTasks] = useSeen<Task[] | null>('tasks', null, saved)
  // fresh: the server has answered since the screen opened; what is drawn
  // from memory before that says nothing of what is not there.
  const [fresh, setFresh] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [view, setView] = useState<View>(() => {
    const v = remembered<View | { kind: 'planned' }>('view', { kind: 'all' })
    return v.kind === 'planned' ? { kind: 'upcoming' } : v
  })
  const [sort, setSort] = useState<Sort>(() => remembered<Sort>('sort', 'manual'))
  const [showDone, setShowDone] = useState<boolean>(() => remembered('done', false))
  const [dialog, setDialog] = useState<null | { kind: 'list'; edit: Collection | null } | { kind: 'share'; coll: Collection } | { kind: 'children'; task: Task; open: number } | SectionDialog>(null)
  const [sectionName, setSectionName] = useState('')
  // addIn: the section whose own add line is open ("" none).
  const [addIn, setAddIn] = useState<string | null>(null)
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; actions: MenuAction[] } | null>(null)
  const [drag, setDrag] = useState<string>('')
  const [dropAt, setDropAt] = useState<string>('')
  const inputRef = useRef<HTMLTextAreaElement>(null)
  // The keyboard can open a task between any two rows. On Close or Back,
  // continue at its title if it is still in the list.
  const openedFrom = useRef('')
  // Quick Add shows the row before the server assigns its real address.
  // Keep the title under the pointer across that change, and honour a
  // press while saving only if the person is still in the same view.
  const creating = useRef(new WeakMap<Task, Promise<Task>>())
  const rowKeys = useRef(new WeakMap<Task, string>())
  const [opening, setOpening] = useState<Task | null>(null)
  useEffect(() => { setOpening(null) }, [view, path])
  useEffect(() => {
    if (!opening) return
    const saved = creating.current.get(opening)
    if (!saved) return
    let current = true
    void saved.then((task) => {
      if (current) navigate(`/tasks/t/${task.list}/${encodeURIComponent(task.uri)}`)
    }, () => { /* add keeps the draft and reports the error */ })
    return () => { current = false }
  }, [opening])
  useEffect(() => {
    if (!selKey && openedFrom.current) {
      document.getElementById(taskMetaID(openedFrom.current))?.closest('button')?.focus({ preventScroll: true })
      openedFrom.current = ''
    }
  }, [selKey])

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

  // Only keep state for outstanding requests. A failed operation must
  // never put back an old snapshot of the whole list.
  const saving = useRef(new Map<string, { saved: Task; shown: Task; tail: Promise<void> }>())
  const removing = useRef(new Map<string, Task | null>())
  // A live refresh started before Create can finish after the new list
  // opens. Its older list of calendars would send the view to All tasks.
  // The set also records quick adds acknowledged while this read was in
  // flight. The server may have taken its snapshot before those writes.
  const latestLoad = useRef<Set<string> | null>(null)
  // heldBack: a read left out a task that looks like one still being added.
  const heldBack = useRef(false)
  const load = useCallback(async () => {
    const added = new Set<string>()
    latestLoad.current = added
    try {
      const [l, t, st] = await Promise.all([tapi.lists(), tapi.all(), tapi.settings().catch(noInbox)])
      if (added !== latestLoad.current) return
      setLists(l)
      setSettings(st)
      // An unrelated live event can reload the list during a save.
      // Keep local edits over their original version only. Keep deleted
      // rows hidden, remembering their latest state if deletion fails.
      let shown = t
      if (saving.current.size || removing.current.size) {
        for (const k of removing.current.keys()) removing.current.set(k, null)
        shown = []
        for (const x of t) {
          const k = keyOf(x)
          if (removing.current.has(k)) removing.current.set(k, x)
          else {
            const save = saving.current.get(k)
            shown.push(save && save.saved.etag === x.etag ? save.shown : x)
          }
        }
      }
      // Keep the original pending objects: their promises, keyboard focus
      // and queued opens belong to those rows. Prefer a server version of
      // a newly saved task whenever this read already contains it.
      if (added.size) for (const x of shown) added.delete(keyOf(x))
      setTasks((xs) => {
        const keep = xs?.filter((x) => !x.uid || (added.size > 0 && added.has(keyOf(x))))
        if (!keep?.length) return shown
        // This read may hold a task being added before its own reply is
        // here: it is on screen once, as the row being added, until then.
        const known = new Set(xs?.map(keyOf))
        const twins = new Set(keep.filter((x) => !x.uid).map((x) =>
          shown.find((s) => s.list === x.list && s.summary === x.summary && !known.has(keyOf(s)))))
        twins.delete(undefined)
        if (twins.size) heldBack.current = true
        return [...shown.filter((x) => !twins.has(x)), ...keep]
      })
      setFresh(true)
      setError(null)
    } catch (e) {
      if (added === latestLoad.current) setError(e)
    } finally {
      if (added === latestLoad.current) latestLoad.current = null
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

  // A view whose list is gone falls back to all tasks; so does Deck's
  // cards' view for someone without Deck.
  useEffect(() => {
    if (view.kind === 'list' && fresh && lists.length > 0 && !lists.some((l) => l.id === view.id)) setView({ kind: 'all' })
    if (view.kind === 'cards' && !hasDeck) setView({ kind: 'all' })
  }, [lists, view, hasDeck, fresh])

  // The day, for a page left open past midnight.
  const [day, setDay] = useState(todayKey)
  useEffect(() => {
    const t = setInterval(() => setDay(todayKey()), 60_000)
    return () => clearInterval(t)
  }, [])
  const visible = useMemo(() => new Set(lists.filter((l) => !l.hidden).map((l) => l.id)), [lists])
  const inView = useMemo(() => {
    const end = todayEnd()
    return (tasks ?? []).filter((t) => {
      switch (view.kind) {
        case 'list': return t.list === view.id
        case 'today': { const d = t.due ? new Date(t.due.length === 10 ? t.due + 'T12:00:00' : t.due) : null; return visible.has(t.list) && !!d && d <= end }
        case 'upcoming': return visible.has(t.list) && !!t.due
        case 'important': return visible.has(t.list) && priorityLevel(t.priority) === 'high'
        default: return visible.has(t.list)
      }
    })
  }, [tasks, view, visible, day])
  // Today and Upcoming read by time; a list by its own order.
  const viewSort: Sort = view.kind === 'today' || view.kind === 'upcoming' ? 'due' : sort
  const rows = useMemo(() => tree(inView, viewSort, !showDone), [inView, viewSort, showDone])
  const doneCount = inView.filter(isDone).length
  // A smart view adds to the person's default list (the Inbox unless
  // they chose another in Settings, Tasks).
  const target = view.kind === 'list' ? lists.find((l) => l.id === view.id) : lists.find((l) => l.id === settings?.defaultList)
  const writable = lists.filter((l) => l.writable)
  const viewTitle = view.kind === 'list' ? (lists.find((l) => l.id === view.id)?.name ?? 'Tasks') : view.kind === 'cards' ? 'Deck cards' : smart.find((s) => s.kind === view.kind)!.title
  const listOf = (id: number) => lists.find((l) => l.id === id)

  // Local changes, applied before the server answers.
  const put = (ts: Task[]) => {
    const visible = removing.current.size ? ts.filter((t) => {
      const k = keyOf(t)
      if (!removing.current.has(k)) return true
      removing.current.set(k, t)
      return false
    }) : ts
    if (!visible.length) return
    setTasks((xs) => {
      const m = new Map(visible.map((t) => [keyOf(t), t]))
      const out = (xs ?? []).map((x) => {
        const k = keyOf(x)
        const updated = m.get(k)
        if (updated) m.delete(k)
        return updated ?? x
      })
      for (const t of m.values()) out.push(t)
      return out
    })
  }
  // Undo only the optimistic rows still on screen. A newer edit or a
  // refresh that brought in a different version takes precedence.
  const undo = (rows: Map<Task, Task>) => {
    for (const [shown, saved] of rows) {
      const k = keyOf(shown)
      if (removing.current.get(k) === shown) removing.current.set(k, saved)
    }
    setTasks((xs) => xs?.map((x) => rows.get(x) ?? x) ?? null)
  }
  // Saves of one task go one after another, each with the version the
  // last one returned, so quick edits in a row never trip over their own
  // etag. While more are queued the screen keeps the optimistic values.
  const serial = (t: Task, patch: Partial<Task>, run: (cur: Task) => Promise<Task[]>): Promise<Task[] | null> => {
    const k = keyOf(t)
    if (removing.current.has(k)) return Promise.resolve(null)
    const save = saving.current.get(k) ?? { saved: t, shown: t, tail: Promise.resolve() }
    const shown = { ...save.shown, ...patch }
    save.shown = shown
    saving.current.set(k, save)
    put([shown])
    const result = save.tail.then(() => run(save.saved)).then((out) => {
      save.saved = out.find((n) => keyOf(n) === k) ?? save.saved
      if (save.shown === shown) saving.current.delete(k)
      put(save.shown === shown ? out : out.filter((n) => keyOf(n) !== k))
      return out
    }, (e) => {
      if (save.shown === shown) {
        saving.current.delete(k)
        undo(new Map([[shown, save.saved]]))
      }
      fail(e)
      return null
    })
    save.tail = result.then(() => {})
    return result
  }
  const fail = (e: unknown) => {
    toast(e instanceof ApiError ? (e.status === 412 ? 'It changed elsewhere; shown as it is now' : e.message) : 'Could not save that')
    if (e instanceof ApiError && e.status === 412) void load()
  }

  // Quick add: the line goes to the server, which reads it as it was
  // highlighted; the row shows at once with what the reading said.
  const add = async (text: string, read: QuickRead | null, section = '') => {
    if (!target) return false
    const edit: TaskEdit = {}
    if (view.kind === 'today') edit.due = todayKey()
    if (view.kind === 'important') edit.priority = 1
    if (section) edit.section = section
    const into = read?.list ?? target.id
    if (sort === 'manual') {
      const top = rows.filter((r) => r.depth === 0 && r.task.list === into).map((r) => r.task.order ?? 0)
      edit.order = (top.length ? Math.max(...top) : 0) + 1024
    }
    const temp: Task = { list: into, uri: 'new-' + Date.now(), etag: '', uid: '', summary: read?.title || text, status: 'NEEDS-ACTION',
      priority: read?.priority ?? edit.priority ?? 0, percent: 0, categories: read?.labels ?? [], due: read?.due ?? edit.due, order: edit.order,
      section: read?.section || section || undefined, rrule: read?.rrule }
    setOpening(null)
    setTasks((xs) => [...(xs ?? []), temp])
    try {
      const created = tapi.quick(target.id, text, edit)
      creating.current.set(temp, created)
      const t = await created
      latestLoad.current?.add(keyOf(t))
      if (openedFrom.current === keyOf(temp)) openedFrom.current = keyOf(t)
      rowKeys.current.set(t, keyOf(temp))
      setTasks((xs) => {
        // A refresh can see the new task before the POST replies. It may
        // even contain a later edit. Remove only this request's placeholder.
        if (xs?.some((x) => x.list === t.list && x.uri === t.uri)) return xs.filter((x) => x !== temp)
        return xs?.map((x) => x === temp ? t : x) ?? [t]
      })
      if (t.section && !listOf(t.list)?.sections?.includes(t.section)) void load()
      if (t.list !== target.id) toast(`Added to ${listOf(t.list)?.name ?? 'the list'}`)
      return true
    } catch (err) {
      setOpening((wanted) => wanted === temp ? null : wanted)
      // Other additions may have succeeded since this request started.
      setTasks((xs) => xs?.filter((x) => x !== temp) ?? null)
      fail(err)
      return false
    } finally {
      // What was held back may have been another task of the same name, or
      // this one saved though its reply was lost.
      if (heldBack.current) {
        heldBack.current = false
        void load()
      }
    }
  }

  const complete = async (t: Task, done: boolean, children: boolean) => {
    const now = new Date().toISOString()
    const changed = await serial(t, { status: done ? 'COMPLETED' : 'NEEDS-ACTION', completed: done ? now : undefined },
      (cur) => tapi.complete(cur, done, children))
    const n = changed?.[0]
    if (done && n && !isDone(n) && n.rrule && n.due) toast(`Done. Next: ${dueLabel(n.due)}`)
  }
  const toggle = (t: Task, done: boolean) => {
    const open = done ? subtasksOf(tasks ?? [], t).filter((child) => !isDone(child)).length : 0
    if (open) setDialog({ kind: 'children', task: t, open })
    else void complete(t, done, false)
  }

  const edit = async (t: Task, patch: TaskEdit) => {
    const out = await serial(t, patch as Partial<Task>, async (cur) => [await tapi.update(cur, patch)])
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
    const kids = subtasksOf(tasks ?? [], t)
    const also = kids.length === 1 ? ' and its subtask' : kids.length ? ` and its ${kids.length} subtasks` : ''
    const rows = [t, ...kids]
    const writes = rows.map((x) => saving.current.get(keyOf(x)))
    if (!(await ask(`Delete “${t.summary}”${also}?`, 'Delete'))) return
    const gone = new Set(rows.map(keyOf))
    rows.forEach((x, i) => removing.current.set(keyOf(x), writes[i]?.saved ?? x))
    setTasks((xs) => (xs ?? []).filter((x) => !gone.has(keyOf(x))))
    if (selKey === keyOf(t)) navigate('/tasks', true)
    try {
      // A field just blurred may still be saving. Delete against the
      // version that save committed, and never redisplay a queued child.
      if (writes.some(Boolean)) await Promise.all(writes.map((w) => w?.tail))
      await tapi.remove(writes[0]?.saved ?? t, true)
    } catch (e) {
      const restore = [...gone].flatMap((k) => removing.current.get(k) ?? [])
      setTasks((xs) => {
        const present = new Set(xs?.map(keyOf))
        return [...(xs ?? []), ...restore.filter((x) => !present.has(keyOf(x)))]
      })
      fail(e)
    } finally {
      for (const k of gone) removing.current.delete(k)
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
    if (subtasksOf(tasks ?? [], moving).some((x) => x.uid === onto.uid)) return
    const parent = onto.parent ?? ''
    // Dropped among another section's tasks, it joins that section.
    const section = onto.section ?? ''
    const sibs = rows.map((r) => r.task).filter((x) => x.list === onto.list && (x.parent ?? '') === parent && keyOf(x) !== keyOf(moving))
    sibs.splice(sibs.indexOf(onto), 0, moving)
    const orders = ordersFor(sibs)
    const shown = sibs.map((x) => ({ ...x, order: orders.get(keyOf(x)), parent: x === moving ? parent || undefined : x.parent, section: x === moving ? section || undefined : x.section }))
    put(shown)
    if (sort !== 'manual') setSort('manual')
    try {
      for (const x of sibs) {
        const o = orders.get(keyOf(x))!
        const moved = x === moving && ((x.parent ?? '') !== parent || (x.section ?? '') !== section)
        if (x.order !== o || moved) {
          const n = await tapi.update(x, x === moving ? { order: o, parent, section } : { order: o })
          put([n])
        }
      }
    } catch (err) {
      undo(new Map(shown.map((x, i) => [x, sibs[i]])))
      fail(err)
    }
  }

  // Sections: added, renamed and removed through the list's one list of
  // names; a renamed one carries its tasks, a removed one lets them go.
  const saveSections = async (l: Collection, names: string[], renamed: { from: string; to: string }[] = []) => {
    try {
      const c = await tapi.sections(l.id, names, renamed)
      setLists((xs) => xs.map((x) => (x.id === c.id ? { ...x, sections: c.sections } : x)))
      if (renamed.length || names.length < sectionsOf(l.sections ?? [], (tasks ?? []).filter((t) => t.list === l.id)).length) void load()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not save the sections')
    }
  }
  const allSections = (l: Collection) => sectionsOf(l.sections ?? [], (tasks ?? []).filter((t) => t.list === l.id))
  const sectionDone = async (e: FormEvent) => {
    e.preventDefault()
    if (dialog?.kind !== 'section') return
    const name = sectionName.trim()
    if (!name) return
    const l = dialog.list
    const cur = allSections(l)
    setDialog(null)
    if (dialog.from === null) await saveSections(l, [...cur, name])
    else if (name !== dialog.from) await saveSections(l, cur.map((x) => (x === dialog.from ? name : x)), [{ from: dialog.from, to: name }])
  }
  const sectionMenu = (e: React.MouseEvent, l: Collection, name: string) => {
    e.preventDefault()
    e.stopPropagation()
    const cur = allSections(l)
    const i = cur.indexOf(name)
    const swap = (j: number) => { const n = [...cur]; [n[i], n[j]] = [n[j], n[i]]; void saveSections(l, n) }
    setMenu({ at: { x: e.clientX, y: e.clientY }, actions: [
      { label: 'Rename', icon: 'pencil', run: () => { setSectionName(name); setDialog({ kind: 'section', list: l, from: name }) } },
      { label: 'Move up', icon: 'arrowUp', run: () => swap(i - 1), hidden: i <= 0 },
      { label: 'Move down', icon: 'arrowDown', run: () => swap(i + 1), hidden: i >= cur.length - 1 },
      'sep',
      { label: 'Delete section', icon: 'trash', danger: true, run: () => void (async () => {
        const n = (tasks ?? []).filter((t) => t.list === l.id && t.section === name).length
        if (await ask(n ? `Delete the section “${name}”? Its ${n} tasks stay in the list.` : `Delete the section “${name}”?`, 'Delete')) await saveSections(l, cur.filter((x) => x !== name))
      })() },
    ] })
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
      { label: l.hidden ? 'Show in views' : 'Hide from views', icon: 'list', run: () => void api('PATCH', `/pim/collections/${l.id}`, { name: l.name, color: l.color, description: l.description, order: l.order, components: l.components, hidden: !l.hidden }).then(load, (e) => toast(e instanceof ApiError ? e.message : 'Could not change it')) },
      'sep',
      { label: l.owned ? 'Delete' : 'Leave', icon: 'trash', danger: true, run: () => void deleteList(l) },
    ] })
  }
  const deleteList = async (l: Collection) => {
    const tasksIn = (tasks ?? []).filter((t) => t.list === l.id).length
    try {
      const what = l.components?.includes('VEVENT') ? `${l.name} is also a calendar: deleting it deletes its events and ${tasksIn} tasks.${l.owned ? await capi.cancels(l.id) : ''}` : `Delete ${l.name} and its ${tasksIn} tasks?`
      if (!(await ask(l.owned ? what : `Stop seeing ${l.name}?`, l.owned ? 'Delete' : 'Leave'))) return
      await api('DELETE', `/pim/collections/${l.id}`)
      setView({ kind: 'all' })
      void load()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not delete it')
    }
  }

  // Tree is a task with the subtasks shown under it.
  type Tree = { group: string; nodes: Node[] }
  // The headings rows go under: Today has Overdue and Today, Upcoming a
  // day each (overdue first), a list its sections (tasks in none first).
  type Shown = { key: string; title: string; rows: Node[]; late?: boolean; section?: string; list?: Collection }
  const groups: Shown[] = (() => {
    const today = todayKey()
    if (view.kind === 'today' || view.kind === 'upcoming') {
      const m = groupRows(rows, (t) => (dayKey(t) < today ? 'late' : view.kind === 'today' ? today : dayKey(t)), ['late', today])
      return [...m].filter(([, r]) => r.length).map(([k, r]) => ({ key: k, rows: r, late: k === 'late',
        title: k === 'late' ? 'Overdue' : view.kind === 'today' && !m.get('late')?.length ? '' : dayTitle(k) }))
    }
    if (view.kind === 'list') {
      const l = listOf(view.id)
      const names = l ? allSections(l) : []
      const m = groupRows(rows, (t) => t.section ?? '', ['', ...names])
      return [...m].filter(([k, r]) => k !== '' || r.length).map(([k, r]) => ({ key: 's:' + k, title: k, rows: r, section: k, list: l }))
    }
    return [{ key: 'all', title: '', rows }]
  })()

  // The list by pages, a task with its subtasks being one of the fifty;
  // the words are looked for in both.
  const trees = groups.flatMap((g) => g.rows.reduce<Tree[]>((all, n) => {
    if (n.depth === 0 || !all.length) all.push({ group: g.key, nodes: [n] })
    else all[all.length - 1].nodes.push(n)
    return all
  }, []))
  const pages = useRows(tasks && trees, (x) => x.nodes.map((n) => [n.task.summary, n.task.description, ...(n.task.categories ?? [])].join(' ')).join(' '), 'Search tasks',
    { of: JSON.stringify(view), open: selKey, is: (x) => x.nodes.some((n) => keyOf(n.task) === selKey) })
  const lastPage = pages.page * PAGE >= pages.found.length
  // A section with no tasks keeps its heading, to add one: on the last page.
  const onPage = groups.map((g) => ({ ...g, here: pages.rows.filter((x) => x.group === g.key).flatMap((x) => x.nodes) }))
    .filter((g) => g.here.length > 0 || (g.rows.length === 0 && lastPage && pages.found.length === trees.length))
  const show = (v: View) => { setView(v); pages.go(1, true) }

  const row = (n: Node) => {
    const t = n.task
    const k = keyOf(t)
    const done = isDone(t)
    const prio = priorityLevel(t.priority)
    const late = overdue(t)
    const list = listOf(t.list)
    const editable = !!t.uid && !!list?.writable
    const meta = taskMetaID(k)
    return (
      <li key={rowKeys.current.get(t) ?? k} className={`trow${done ? ' done' : ''}${k === selKey ? ' active' : ''}${dropAt === k ? ' drop' : ''}${t.uid === '' ? ' pending' : ''}`}
        aria-level={n.depth + 1} style={{ paddingLeft: `min(${8 + n.depth * 28}px, 20%)` }}
        draggable={editable} onDragStart={(e) => { setDrag(k); e.dataTransfer.effectAllowed = 'move' }}
        onDragOver={(e) => { if (drag && drag !== k) { e.preventDefault(); setDropAt(k) } }} onDragLeave={() => setDropAt('')} onDrop={(e) => void drop(e, t)}
        onClick={(e) => {
          if ((e.target as Element).closest('.tcheck')) return
          openedFrom.current = e.detail === 0 ? k : ''
          setOpening(t.uid ? null : t)
          // Another task takes the open one's place: Back leads to the list.
          if (t.uid) navigate(`/tasks/t/${t.list}/${encodeURIComponent(t.uri)}`, !!selKey)
        }} onContextMenu={editable ? (e) => rowMenu(e, t) : undefined}>
        <button className={`tcheck${prio ? ' p-' + prio : ''}`} role="checkbox" aria-checked={done} aria-label={done ? `Open “${t.summary}” again` : `Complete “${t.summary}”`}
          disabled={!editable} onClick={(e) => { e.stopPropagation(); toggle(t, !done) }}>
          <Icon name={done ? 'circleCheck' : 'circle'} size={22} />
        </button>
        <button type="button" className="ttext" aria-current={k === selKey || undefined} aria-label={`Open “${t.summary}”`} aria-describedby={meta}>
          <span className="ttitle">{t.summary}</span>
          <span className="tmeta" id={meta}>
            {opening === t && <span role="status">Opening…</span>}
            {view.kind !== 'list' && list && <span className="tlistname"><Dot color={list.color} />{list.name}{t.section ? ` / ${t.section}` : ''}</span>}
            {t.due && <span className={`tdue${late ? ' late' : ''}`}><Icon name="calendarDay" size={14} />{dueLabel(t.due)}</span>}
            {t.rrule && <span title={repeatText(t.rrule)}><Icon name="repeat" size={14} /></span>}
            {(t.alarms?.length ?? 0) > 0 && <span title="Reminder"><Icon name="bell" size={14} /></span>}
            {n.children > 0 && <span className="tsub">{n.children - n.openChildren} of {n.children}</span>}
            {(t.categories ?? []).map((c) => <span key={c} className="ttag">{c}</span>)}
            {t.description && <span title="Has notes"><Icon name="doc" size={14} /></span>}
          </span>
        </button>
        {prio && <span className={`tprio ${prio}`} title={`Priority: ${prio}`}><Icon name="flag" size={16} /></span>}
        {editable && <button className="icon-btn tmore" aria-label={`Actions for “${t.summary}”`} onClick={(e) => rowMenu(e, t)}><Icon name="more" size={18} /></button>}
      </li>
    )
  }

  const selected = (tasks ?? []).find((t) => keyOf(t) === selKey) ?? null
  // The address names a task that is not here (deleted, or in a list no
  // longer shared).
  const lost = selKey !== '' && fresh && !error && !selected
  // The Inbox stands above the views, as Todoist's does.
  const inbox = lists.find((l) => l.id === settings?.inbox)
  const counts = (pred: (t: Task) => boolean) => (tasks ?? []).filter((t) => !isDone(t) && pred(t)).length
  const viewCount = (k: View['kind']) => k === 'today' ? counts((t) => visible.has(t.list) && !!t.due && new Date(t.due.length === 10 ? t.due + 'T12:00:00' : t.due) <= todayEnd())
    : k === 'upcoming' ? counts((t) => visible.has(t.list) && !!t.due) : k === 'important' ? counts((t) => visible.has(t.list) && priorityLevel(t.priority) === 'high') : counts((t) => visible.has(t.list))

  return (
    <AppFrame className={`tasks${selected ? ' has-pane' : ''}`} navigation={
      <AppNavigation label="Task lists">
        {inbox && (
          <NavItem name={inbox.name} icon="inbox" active={view.kind === 'list' && view.id === inbox.id} onClick={() => show({ kind: 'list', id: inbox.id })}
            onContextMenu={(e) => listMenu(e, inbox)} count={counts((t) => t.list === inbox.id) || ''} actions={<IconButton icon="more" label={`Actions for ${inbox.name}`} onClick={(e) => listMenu(e, inbox)} />} />
        )}
        {smart.map((s) => (
          <NavItem key={s.kind} name={s.title} icon={s.icon} active={view.kind === s.kind} onClick={() => show({ kind: s.kind })} count={viewCount(s.kind) || ''} />
        ))}
        {hasDeck && <NavItem name="Deck cards" icon="deck" active={view.kind === 'cards'} onClick={() => show({ kind: 'cards' })} />}
        <NavCaption title="Lists" action={currentBoot()?.user?.kind !== 'guest' && <IconButton icon="plus" label="New list" onClick={() => setDialog({ kind: 'list', edit: null })} />} />
        {lists.filter((l) => l !== inbox).map((l) => (
          <NavItem key={l.id} name={<>{l.name}{!l.owned && <span className="muted"> · {l.owner}</span>}</>} lead={<Dot color={l.color} />} dim={l.hidden}
            active={view.kind === 'list' && view.id === l.id} onClick={() => show({ kind: 'list', id: l.id })} onContextMenu={(e) => listMenu(e, l)}
            count={counts((t) => t.list === l.id) || ''} actions={<IconButton icon="more" label={`Actions for ${l.name}`} onClick={(e) => listMenu(e, l)} />} />
        ))}
      </AppNavigation>
    }>
      <section className="tmain" aria-label={viewTitle}>
        <div className="thead">
          <NavToggle />
          <h1>{viewTitle}</h1>
          <span className="grow" />
          {view.kind !== 'today' && view.kind !== 'upcoming' && view.kind !== 'cards' && (
            <select aria-label="Sort by" value={sort} onChange={(e) => setSort(e.target.value as Sort)}>
              <option value="manual">My order</option>
              <option value="due">Due date</option>
              <option value="priority">Priority</option>
              <option value="title">Title</option>
            </select>
          )}
          {view.kind === 'list' && target && <IconButton icon="more" label={`Actions for ${target.name}`} onClick={(e) => listMenu(e, target)} />}
        </div>

        {view.kind === 'cards' ? <DeckCards /> : target?.writable !== false && target && (
          <QuickAdd list={target.id} inputRef={inputRef} listName={(id) => listOf(id)?.name ?? ''} onAdd={add}
            placeholder={view.kind === 'list' ? 'Add a task' : `Add a task to ${target.name}`} />
        )}
        {tasks !== null && <ErrorText error={error} />}
        {lost ? <NoAccess what="task"><Button onClick={() => navigate('/tasks', true)}>Tasks</Button></NoAccess> : view.kind === 'cards' ? null : tasks === null ? error ? <NotNow error={error} retry={load} /> : <Loading /> : rows.length === 0 && !(view.kind === 'list' && listOf(view.id) && allSections(listOf(view.id)!).length) ? (
          <Empty icon="checkSquare" text={inView.length > 0 ? 'All done' : view.kind === 'today' ? 'Nothing due today' : view.kind === 'upcoming' ? 'Nothing planned' : 'No tasks here'} />
        ) : <>{pages.find}{onPage.map((g) => (
          <section key={g.key} className="tgroup" aria-label={g.title || viewTitle}>
            {g.title && (
              <div className={`tgroup-head${g.late ? ' late' : ''}`}>
                <h2>{g.title}</h2>
                <span className="muted">{g.rows.filter((n) => !isDone(n.task)).length || ''}</span>
                <span className="grow" />
                {g.section !== undefined && g.list?.writable && (
                  <>
                    <IconButton icon="plus" label={`Add a task to ${g.title}`} onClick={() => setAddIn(addIn === g.section ? null : g.section!)} />
                    <IconButton icon="more" label={`Actions for section ${g.title}`} onClick={(e) => sectionMenu(e, g.list!, g.section!)} />
                  </>
                )}
              </div>
            )}
            {g.section !== undefined && addIn === g.section && g.section !== '' && target && (
              <QuickAdd list={target.id} listName={(id) => listOf(id)?.name ?? ''} placeholder={`Add a task to ${g.title}`}
                onAdd={(text, read) => add(text, read, g.section)} />
            )}
            {g.here.length > 0 && (
              <ul className="tlist" aria-label={g.title ? `Tasks: ${g.title}` : 'Tasks'}>
                {g.here.map(row)}
              </ul>
            )}
          </section>
        ))}{pages.pager}</>}
        {view.kind === 'list' && listOf(view.id)?.writable && tasks !== null && (
          <button className="link-btn taddsection" onClick={() => { setSectionName(''); setDialog({ kind: 'section', list: listOf(view.id)!, from: null }) }}>
            <Icon name="plus" size={16} />Add section
          </button>
        )}
        {doneCount > 0 && view.kind !== 'cards' && (
          <button className="link-btn tshowdone" onClick={() => setShowDone(!showDone)}>
            {showDone ? 'Hide completed' : `Show completed (${doneCount})`}
          </button>
        )}
      </section>

      {selected && (
        <InSidebar label="Task">
          <TaskPanel key={selKey} task={selected} lists={lists} all={tasks ?? []} onEdit={edit} onComplete={toggle}
            onDelete={(t) => void remove(t)} onMove={(t, to) => void moveTo(t, to)} onAddSub={async (t, s) => {
              const n = await tapi.create(t.list, { summary: s, parent: t.uid })
              put([n])
            }} onClose={() => closePanel('/tasks')} />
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
      <Dialog open={dialog?.kind === 'section'} title={dialog?.kind === 'section' && dialog.from !== null ? 'Rename section' : 'New section'} onClose={() => setDialog(null)}>
        <form className="stack" onSubmit={(e) => void sectionDone(e)}>
          <Field label="Name" value={sectionName} onChange={(e) => setSectionName(e.target.value)} maxLength={100} autoFocus />
          <div className="actions">
            <Button type="button" onClick={() => setDialog(null)}>Cancel</Button>
            <Button kind="primary" type="submit" disabled={!sectionName.trim()}>{dialog?.kind === 'section' && dialog.from !== null ? 'Rename' : 'Add'}</Button>
          </div>
        </form>
      </Dialog>
    </AppFrame>
  )
}
