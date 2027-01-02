// The tasks API, and the pure parts of the tasks screen: the tree of
// tasks and subtasks, sorting, grouping by day or section, and reading
// due dates and reminders.
import { api, type Schemas } from '../../api/client'

export type Task = Schemas['Task']
export type TaskEdit = Schemas['TaskEdit']
export type Alarm = Schemas['Alarm']
export type QuickRead = Schemas['QuickRead']
export type TaskSettings = Schemas['TaskSettings']
export type Sort = 'manual' | 'due' | 'priority' | 'title'

// zone is the zone the screen shows times in (the browser's): what "9am"
// in a quick-add line means, and the zone timed dues are written in.
export const zone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'

const enc = encodeURIComponent

export const tapi = {
  lists: async () => (await api<{ lists: Schemas['Collection'][] | null }>('GET', '/tasks/lists')).lists ?? [],
  all: async () => (await api<{ tasks: Task[] | null }>('GET', '/tasks?lists=all')).tasks ?? [],
  create: (list: number, task: TaskEdit) => api<Task>('POST', '/tasks', { list, task }),
  update: (t: Task, edit: TaskEdit) => api<Task>('PATCH', `/tasks/${t.list}/${enc(t.uri)}`, { etag: t.etag, task: edit }),
  complete: async (t: Task, done: boolean, children = false) => (await api<{ tasks: Task[] | null }>('POST', `/tasks/${t.list}/${enc(t.uri)}/complete`, { etag: t.etag, done, children })).tasks ?? [],
  remove: (t: Task, children: boolean) => api('DELETE', `/tasks/${t.list}/${enc(t.uri)}?etag=${enc(t.etag)}&children=${children}`),
  move: (t: Task, to: number) => api<Task>('POST', `/tasks/${t.list}/${enc(t.uri)}/move`, { to }),
  // Quick add: read a line (its highlights) and make a task from it.
  parse: (list: number, text: string, signal?: AbortSignal) => api<QuickRead>('POST', '/tasks/parse', { list, text, zone: zone() }, { signal }),
  quick: (list: number, text: string, task: TaskEdit) => api<Task>('POST', '/tasks/quick', { list, text, zone: zone(), task }),
  // The Inbox, and the list new tasks go to when none is named.
  settings: () => api<TaskSettings>('GET', '/tasks/settings'),
  setDefault: (list: number) => api<TaskSettings>('PUT', '/tasks/settings', { defaultList: list }),
  sections: (list: number, sections: string[], renamed: { from: string; to: string }[] = []) =>
    api<Schemas['Collection']>('PUT', `/tasks/lists/${list}/sections`, { sections, renamed }),
}

export const isDone = (t: Task) => t.status === 'COMPLETED' || t.status === 'CANCELLED'
export const keyOf = (t: { list: number; uri: string }) => `${t.list}/${t.uri}`

// dueDate is when a task is due, as a Date (a day is due at its end, so
// "today" is not overdue until tomorrow); null without a due date.
export function dueDate(t: Task): Date | null {
  if (!t.due) return null
  if (t.due.length === 10) {
    const [y, m, d] = t.due.split('-').map(Number)
    return new Date(y, m - 1, d, 23, 59, 59)
  }
  return new Date(t.due)
}

export function overdue(t: Task, now = new Date()): boolean {
  const d = dueDate(t)
  return !!d && !isDone(t) && d < now
}

// dueLabel says when, briefly: Today, Tomorrow, Mon 30 Nov, 30 Nov 2027,
// with the time when there is one.
export function dueLabel(due: string, now = new Date()): string {
  const allDay = due.length === 10
  const d = allDay ? (() => { const [y, m, day] = due.split('-').map(Number); return new Date(y, m - 1, day) })() : new Date(due)
  const day0 = new Date(now.getFullYear(), now.getMonth(), now.getDate())
  const dd = new Date(d.getFullYear(), d.getMonth(), d.getDate())
  const diff = Math.round((dd.getTime() - day0.getTime()) / 86400000)
  let s: string
  if (diff === 0) s = 'Today'
  else if (diff === 1) s = 'Tomorrow'
  else if (diff === -1) s = 'Yesterday'
  else if (Math.abs(diff) < 7) s = d.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' })
  else s = d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: d.getFullYear() === now.getFullYear() ? undefined : 'numeric' })
  if (!allDay) s += ' ' + d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
  return s
}

// priorityLevel groups RFC 5545's 1-9: 1-4 high, 5 medium, 6-9 low.
export function priorityLevel(p: number): 'high' | 'medium' | 'low' | '' {
  if (p >= 1 && p <= 4) return 'high'
  if (p === 5) return 'medium'
  if (p >= 6) return 'low'
  return ''
}

function compare(a: Task, b: Task, sort: Sort): number {
  const byDue = () => {
    const da = dueDate(a)?.getTime() ?? Infinity, db = dueDate(b)?.getTime() ?? Infinity
    return da - db
  }
  const byPrio = () => (a.priority || 10) - (b.priority || 10)
  const byOrder = () => (a.order ?? Number.MAX_SAFE_INTEGER) - (b.order ?? Number.MAX_SAFE_INTEGER)
  const byCreated = () => (a.created ?? '').localeCompare(b.created ?? '')
  const steps = sort === 'due' ? [byDue, byPrio, byCreated] : sort === 'priority' ? [byPrio, byDue, byCreated]
    : sort === 'title' ? [() => a.summary.localeCompare(b.summary)] : [byOrder, byCreated]
  for (const f of steps) {
    const r = f()
    if (r) return r
  }
  return a.summary.localeCompare(b.summary)
}

export type Node = { task: Task; depth: number; children: number; openChildren: number }

// Completing or deleting a task can touch every level, including children
// outside the current view and those under a completed parent. Walk once,
// only on the action, and stop at cycles in imported calendars.
export function subtasksOf(tasks: Task[], task: Task): Task[] {
  const kids = new Map<string, Task[]>()
  for (const t of tasks) {
    if (t.list !== task.list || !t.parent) continue
    const siblings = kids.get(t.parent)
    if (siblings) siblings.push(t)
    else kids.set(t.parent, [t])
  }
  const seen = new Set([task.uid])
  const queue = [task]
  for (const parent of queue) {
    for (const child of kids.get(parent.uid) ?? []) {
      if (seen.has(child.uid)) continue
      seen.add(child.uid)
      queue.push(child)
    }
  }
  return queue.slice(1)
}

// tree lays tasks out as rows: each parent followed by its subtasks, any
// depth, siblings sorted. A subtask whose parent is not among them is a
// top-level row. With hideDone, finished tasks are left out unless they
// still have open subtasks (shown dimmed, so those keep their place).
export function tree(tasks: Task[], sort: Sort, hideDone: boolean): Node[] {
  const byUID = new Map(tasks.map((t) => [`${t.list}/${t.uid}`, t]))
  const kids = new Map<string, Task[]>()
  const roots: Task[] = []
  for (const t of tasks) {
    const p = t.parent ? `${t.list}/${t.parent}` : ''
    if (p && byUID.has(p) && p !== `${t.list}/${t.uid}`) {
      if (!kids.has(p)) kids.set(p, [])
      kids.get(p)!.push(t)
    } else roots.push(t)
  }
  const openBelow = new Map<string, boolean>()
  const hasOpen = (t: Task, seen = new Set<string>()): boolean => {
    const k = `${t.list}/${t.uid}`
    if (openBelow.has(k)) return openBelow.get(k)!
    if (seen.has(k)) return false
    seen.add(k)
    const r = (kids.get(k) ?? []).some((c) => !isDone(c) || hasOpen(c, seen))
    openBelow.set(k, r)
    return r
  }
  const out: Node[] = []
  const walk = (list: Task[], depth: number, seen: Set<string>) => {
    for (const t of [...list].sort((a, b) => compare(a, b, sort))) {
      const k = `${t.list}/${t.uid}`
      if (seen.has(k)) continue
      if (hideDone && isDone(t) && !hasOpen(t)) continue
      const ch = kids.get(k) ?? []
      out.push({ task: t, depth, children: ch.length, openChildren: ch.filter((c) => !isDone(c)).length })
      walk(ch, depth + 1, new Set(seen).add(k))
    }
  }
  walk(roots, 0, new Set())
  return out
}

// ordersFor gives siblings new manual orders (spaced, so a later move
// between two needs no renumbering), as a map from key to order.
export function ordersFor(siblings: Task[]): Map<string, number> {
  const m = new Map<string, number>()
  siblings.forEach((t, i) => m.set(keyOf(t), (i + 1) * 1024))
  return m
}

export const repeats: { rule: string; label: string }[] = [
  { rule: '', label: 'Does not repeat' },
  { rule: 'FREQ=DAILY', label: 'Every day' },
  { rule: 'FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR', label: 'Every weekday' },
  { rule: 'FREQ=WEEKLY', label: 'Every week' },
  { rule: 'FREQ=MONTHLY', label: 'Every month' },
  { rule: 'FREQ=YEARLY', label: 'Every year' },
]

// dayKey is a task's due day as "YYYY-MM-DD" in the browser's zone.
export function dayKey(t: Task): string {
  if (!t.due) return ''
  if (t.due.length === 10) return t.due
  return new Date(t.due).toLocaleDateString('sv')
}

export const todayKey = (now = new Date()) => now.toLocaleDateString('sv')

// Group is a heading and the rows under it.
export type Group = { key: string; title: string; rows: Node[]; late?: boolean }

// groupRows puts rows under headings: each top-level row goes to the
// group keyOf names, its subtasks with it. Groups come in the order
// order gives (keys missing from it last, in the order met).
export function groupRows(rows: Node[], keyOf: (t: Task) => string, order: string[]): Map<string, Node[]> {
  const m = new Map<string, Node[]>(order.map((k) => [k, []]))
  let cur = ''
  for (const n of rows) {
    if (n.depth === 0) cur = keyOf(n.task)
    if (!m.has(cur)) m.set(cur, [])
    m.get(cur)!.push(n)
  }
  return m
}

// dayTitle names a day for Upcoming: Today, Tomorrow, then the weekday
// and date.
export function dayTitle(key: string, now = new Date()): string {
  const [y, m, d] = key.split('-').map(Number)
  const day = new Date(y, m - 1, d)
  const date = day.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short', year: y === now.getFullYear() ? undefined : 'numeric' })
  const rel = dueLabel(key, now)
  return rel === 'Today' || rel === 'Tomorrow' ? `${rel} · ${date}` : date
}

// sectionsOf is a list's sections: the list's own order, then any a task
// names that the list does not have yet.
export function sectionsOf(listSections: string[], tasks: Task[]): string[] {
  const out = [...listSections]
  for (const t of tasks) if (t.section && !out.includes(t.section)) out.push(t.section)
  return out
}

// The reminders offered: before the due (a duration from it), or a
// moment chosen.
export const alarmChoices: { label: string; trigger: string }[] = [
  { label: 'At due time', trigger: 'PT0S' },
  { label: '5 minutes before', trigger: '-PT5M' },
  { label: '15 minutes before', trigger: '-PT15M' },
  { label: '30 minutes before', trigger: '-PT30M' },
  { label: '1 hour before', trigger: '-PT1H' },
  { label: '1 day before', trigger: '-P1D' },
]

// alarmLabel says what a reminder is: one of the choices, a moment, or
// the duration as written.
export function alarmLabel(a: Alarm, now = new Date()): string {
  const c = alarmChoices.find((x) => x.trigger === a.trigger && a.relatedEnd)
  if (c) return c.label
  const m = /^(\d{4})(\d{2})(\d{2})T(\d{2})(\d{2})(\d{2})Z$/.exec(a.trigger)
  if (m) {
    const d = new Date(Date.UTC(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], +m[6]))
    return dueLabel(d.toISOString(), now)
  }
  return a.trigger
}

// momentTrigger is the trigger of a reminder at a local date and time.
export function momentTrigger(local: string): string {
  return new Date(local).toISOString().replace(/[-:]/g, '').replace(/\.\d{3}/, '')
}

// priorityName says a priority as the screen does, p1 to p4 as Todoist
// numbers them.
export function priorityName(p: number): string {
  const l = priorityLevel(p)
  return l === 'high' ? 'Priority 1' : l === 'medium' ? 'Priority 2' : l === 'low' ? 'Priority 3' : 'Priority 4'
}
