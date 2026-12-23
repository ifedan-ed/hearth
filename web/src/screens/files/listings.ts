// Folders seen in this tab, kept in memory so that going back to one (Back,
// a breadcrumb, opening it again) draws it at once; the server is always
// asked as well and its answer takes the place of what was kept. Never on
// disk, and gone with the page: signing out loads a new one (Shell.tsx).
//
// rest asks for a folder while the pointer rests on it, so that most of the
// wait is over by the click. It is only a listing: nothing counts as
// opened. One at a time, stopped when the pointer moves on, and not on a
// line that is slow or paid by the byte.
import { on, onCatchUp } from '../../lib/events'
import { filesApi, type Item } from './fapi'

type Answer = Awaited<ReturnType<typeof filesApi.list>>
type Listing = Pick<Answer, 'folder' | 'children'>

// Bounds on what is kept: rows are some 0.5 KB each in memory.
const FOLDERS = 50
const ROWS = 30_000
// REST is how long the pointer stays before a folder is asked for; FRESH,
// how old an answer asked for early may be to be the opening's own.
const REST = 80
const FRESH = 3000

const kept = new Map<string, Listing>()

/** keep remembers a folder's listing, the oldest ones making room. Not an
 *  end-to-end folder's: its own screen (E2EEBrowser) acts on the rows it is
 *  given, so they are always the server's. */
export function keep(dir: string, l: Listing) {
  kept.delete(dir)
  if (l.folder.crypt?.mode === 'e2ee') return
  kept.set(dir, l)
  let rows = 0
  for (const k of kept.values()) rows += k.children.length
  for (const [d, k] of kept) {
    if (d === dir || (kept.size <= FOLDERS && rows <= ROWS)) break
    kept.delete(d)
    rows -= k.children.length
  }
}
export const seen = (dir: string) => kept.get(dir)
/** forget drops a folder that is gone, or moved, and those inside it. */
export function forget(dir: string) {
  for (const d of kept.keys()) if (d === dir || d.startsWith(dir + '/')) kept.delete(d)
}

type Early = { dir: string; timer: ReturnType<typeof setTimeout>; stop: AbortController; at?: number; list?: Promise<Answer> }
let early: Early | null = null

function slow() {
  const c = (navigator as { connection?: { saveData?: boolean; effectiveType?: string } }).connection
  return !!c && (!!c.saveData || (c.effectiveType ?? '4g') !== '4g')
}

/** rest is told the folder under the pointer, or null when there is none. */
export function rest(dir: string | null) {
  if (early?.dir === dir) return
  if (early) {
    clearTimeout(early.timer)
    early.stop.abort()
    early = null
  }
  if (!dir || kept.has(dir) || slow()) return
  const e: Early = {
    dir, stop: new AbortController(),
    timer: setTimeout(() => {
      e.at = Date.now()
      e.list = filesApi.list(dir, false, e.stop.signal)
      e.list.catch(() => {})
    }, REST),
  }
  early = e
}

// Something changed in Files, or may have while the stream was away: what
// was asked for early may be from before it.
on('files', () => rest(null))
onCatchUp(() => rest(null))

/** askFolder asks for a folder: the answer already on its way, or a new one. */
export function askFolder(dir: string, links: boolean): Promise<Answer> {
  const e = early
  early = null
  if (e) clearTimeout(e.timer)
  if (e?.dir === dir && e.list && !links && Date.now() - e.at! < FRESH) return e.list.catch(() => filesApi.list(dir))
  e?.stop.abort()
  return filesApi.list(dir, links)
}

/** unchanged says whether two listings show the same rows, so the ones on
 *  screen can stay: nothing is drawn, selected or scrolled anew. */
export function unchanged(a: Item[], b: Item[]): boolean {
  return a.length === b.length && a.every((x, i) => JSON.stringify(x) === JSON.stringify(b[i]))
}
