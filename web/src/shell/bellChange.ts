// What the event stream says when the person's notifications changed in
// another tab or app (the server's notifications.Change), and that change
// applied to the bell's list, so a notification dismissed on a phone
// leaves an open bell at once and one read there loses its mark.
import type { Schemas } from '../api/client'

/** One change: t is read (id, or all without one), removed (id) or cleared (every one up to through, or all without it); unread is the count left. */
export type BellChange = { t: 'read' | 'removed' | 'cleared'; id?: number; through?: number; unread: number }

type Item = Schemas['Notification']

/** The list after a change made elsewhere; at is the time a read is marked with here (the list shows only that it is read). */
export function applyChange(items: Item[], c: BellChange, at: string): Item[] {
  switch (c.t) {
    case 'read':
      return items.map((x) => (x.readAt || (c.id && x.id !== c.id) ? x : { ...x, readAt: at }))
    case 'removed':
      return items.filter((x) => x.id !== c.id)
    case 'cleared':
      return c.through ? items.filter((x) => x.id > c.through!) : []
  }
}
