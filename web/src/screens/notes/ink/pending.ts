// Ink not yet in its file, kept on the device until it is.
//
// The editor saves half a second after the pen lifts, and a save reads
// the file before it writes (ink.ts writeInk: the merge that keeps
// others' strokes). A page reloaded or closed inside that time is gone
// before the read answers, so the stroke was lost (seen on an iPhone:
// the screen showed it, the file never had it).
//
// So every change is also written here at once, synchronously, and
// taken away when its save has landed. The next time the drawing opens
// for editing, whatever is still here is put back on the drawing and
// saved through the same merge, so it joins others' strokes rather than
// replacing them, and nothing has to choose between the two.
//
// Why localStorage, written at every change: it is the one store a page
// writes synchronously, so a change is kept the moment it is made, with
// no event at the page's end to count on (iOS Safari does not always
// send pagehide when a tab is swiped away or killed). IndexedDB commits
// asynchronously, after the page may be gone; a keepalive request would
// need the server to merge (it only stores the file) and is capped at
// 64 KB. Replaying is safe to repeat: strokes are matched by id and never
// changed in place (ink.ts), so a change saved twice is the same file.
import type { Ink, Stroke } from '../ink'

// Pending is one drawing's changes not yet known to be in its file: the
// strokes added (whole, as drawn), the ids taken away, and its size.
export type Pending = { w: number; h: number; add: Stroke[]; erase: string[] }

// Store is the part of localStorage used here (a stand-in in tests).
export type Store = Pick<Storage, 'getItem' | 'setItem' | 'removeItem'>

// pendingKey names one person's changes to one drawing: two people may
// use the same browser, and their drawings may have the same path.
export const pendingKey = (user: string | number, path: string) => `hearth.notes.ink.pending:${user}:${path}`

// keep writes what is waiting to be saved, or removes the entry when
// nothing is. A full or refused store leaves the save as the only copy,
// as before this module.
export function keep(store: Store, key: string, ink: Ink, added: ReadonlySet<string>, erased: ReadonlySet<string>, sized: boolean) {
  try {
    if (!added.size && !erased.size && !sized) return store.removeItem(key)
    const p: Pending = { w: ink.w, h: ink.h, add: ink.strokes.filter((s) => added.has(s.id)), erase: [...erased] }
    store.setItem(key, JSON.stringify(p))
  } catch {
    /* private mode or full: the save alone */
  }
}

// take reads what an earlier page left unsaved for this drawing; null
// when nothing, or when the entry cannot be read (it is dropped then).
export function take(store: Store, key: string): Pending | null {
  try {
    const raw = store.getItem(key)
    if (!raw) return null
    const p = JSON.parse(raw) as Pending
    const ok = Array.isArray(p.add) && Array.isArray(p.erase) && Number.isFinite(p.w) && Number.isFinite(p.h) &&
      p.add.every((s) => typeof s?.id === 'string' && Array.isArray(s.p)) && p.erase.every((id) => typeof id === 'string')
    if (ok) return p
    store.removeItem(key)
  } catch {
    try { store.removeItem(key) } catch { /* nothing more to do */ }
  }
  return null
}

// replay puts the kept changes on a drawing: its added strokes (replacing
// one of the same id), less the ones taken away, at the larger size. The
// ids come back as the editor's waiting sets, so its next save merges
// them into the file as it is then; sized says the size grew.
export function replay(ink: Ink, p: Pending): { ink: Ink; added: Set<string>; erased: Set<string>; sized: boolean } {
  const added = new Set(p.add.map((s) => s.id))
  const erased = new Set(p.erase.filter((id) => !added.has(id)))
  const strokes = ink.strokes.filter((s) => !added.has(s.id) && !erased.has(s.id)).concat(p.add)
  const w = Math.max(ink.w, p.w), h = Math.max(ink.h, p.h)
  return { ink: { ...ink, w, h, strokes }, added, erased, sized: w > ink.w || h > ink.h }
}
