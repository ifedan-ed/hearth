// What the event stream says when the person's notifications changed in
// another tab or app (the server's notifications.Change), and that change
// applied to the bell's list, so a notification dismissed on a phone
// leaves an open bell at once and one read there loses its mark.
import type { Schemas } from '../api/client'

/** One change: t is read (ids, or id, or all without either), removed (ids or id) or cleared (every one up to through, or all without it); unread is the count left. */
export type BellChange = { t: 'read' | 'removed' | 'cleared'; id?: number; ids?: number[]; through?: number; unread: number }

/** Whether a change is about the notification id. */
export function concerns(c: BellChange, id: number): boolean {
  if (c.t === 'cleared') return !c.through || id <= c.through
  if (c.ids) return c.ids.includes(id)
  return c.id ? c.id === id : c.t === 'read'
}

type Item = Schemas['Notification']

/** The list after a change made elsewhere; at is the time a read is marked with here (the list shows only that it is read). */
export function applyChange(items: Item[], c: BellChange, at: string): Item[] {
  return c.t === 'read'
    ? items.map((x) => (x.readAt || !concerns(c, x.id) ? x : { ...x, readAt: at }))
    : items.filter((x) => !concerns(c, x.id))
}
