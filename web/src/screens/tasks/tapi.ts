// The tasks API, and the pure parts of the tasks screen: the tree of
// tasks and subtasks, sorting, and reading due dates.
import { api, type Schemas } from '../../api/client'

export type Task = Schemas['Task']
export type TaskEdit = Schemas['TaskEdit']
export type Sort = 'manual' | 'due' | 'priority' | 'title'

const enc = encodeURIComponent

export const tapi = {
  lists: async () => (await api<{ lists: Schemas['Collection'][] | null }>('GET', '/tasks/lists')).lists ?? [],
  all: async () => (await api<{ tasks: Task[] | null }>('GET', '/tasks')).tasks ?? [],
  create: (list: number, task: TaskEdit) => api<Task>('POST', '/tasks', { list, task }),
  update: (t: Task, edit: TaskEdit) => api<Task>('PATCH', `/tasks/${t.list}/${enc(t.uri)}`, { etag: t.etag, task: edit }),
  complete: async (t: Task, done: boolean, children = false) => (await api<{ tasks: Task[] | null }>('POST', `/tasks/${t.list}/${enc(t.uri)}/complete`, { etag: t.etag, done, children })).tasks ?? [],
  remove: (t: Task, children: boolean) => api('DELETE', `/tasks/${t.list}/${enc(t.uri)}?etag=${enc(t.etag)}&children=${children}`),
  move: (t: Task, to: number) => api<Task>('POST', `/tasks/${t.list}/${enc(t.uri)}/move`, { to }),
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
