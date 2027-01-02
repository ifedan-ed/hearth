// The timeline's API (internal/httpapi/photos.go) as Files' Timeline view
// uses it, and its data: the spine of a folder and its subfolders (or of
// all of Files) and its windows, fetched as the person scrolls and kept
// in a bounded cache.
import { api, ApiError, type Schemas } from '../../api/client'
import type { Shown, Source } from './source'

export type Spine = Schemas['TimelineSpine']
export type Window = Schemas['TimelineWindow']
export type Details = Schemas['PhotoDetails']

// Views: the timeline and its filters. hidden asks to confirm it is you
// (password or passkey) when the last confirmation is old.
export type View = '' | 'favourites' | 'videos' | 'archive' | 'hidden'

export const WINDOW = 500

// Window flags (internal/photos timeline.go).
export const F = { favourite: 1, video: 2, live: 4, raw: 8, archived: 16, hidden: 32 }

const enc = encodeURIComponent

export const photosApi = {
  // folder narrows the timeline to a folder and its subfolders ("/" is
  // all of Files).
  // first: the first window comes with it.
  spine: (view: View, folder = '/', first = false) =>
    api<Spine>('GET', view === 'hidden' ? `/photos/hidden/timeline?folder=${enc(folder)}${first ? '&first=true' : ''}`
      : `/photos/timeline?view=${view}&folder=${enc(folder)}${first ? '&first=true' : ''}`),
  window: (view: View, from: number, version: number, folder = '/') =>
    api<Window>('GET', view === 'hidden' ? `/photos/hidden/timeline/window?folder=${enc(folder)}&from=${from}&count=${WINDOW}&v=${version}`
      : `/photos/timeline/window?view=${view}&folder=${enc(folder)}&from=${from}&count=${WINDOW}&v=${version}`),
  // An external or network mount (at folder) shown in the timeline, or
  // left out again.
  mount: (folder: string, shown: boolean) => api<void>('PUT', '/photos/mounts', { folder, shown }),
  details: (id: number) => api<Details>('GET', `/photos/${id}`),
  act: (ids: number[], action: 'favourite' | 'unfavourite' | 'archive' | 'unarchive' | 'hide' | 'unhide' | 'delete') =>
    api<{ done: number }>('POST', '/photos/actions', { ids, action }),
}

// Pictures' addresses: the key versions them, so the browser keeps them a
// year.
const tierURL = (id: number | string, tier: 'grid' | 'preview', key: string) => `/api/v1/photos/${id}/tier/${tier}?k=${key}`

// Library holds one view's spine and the windows fetched so far. Windows
// are dropped oldest first past a bound, so a long scroll through a
// hundred thousand photos keeps memory flat on a phone.
export class Library implements Source {
  readonly view: View
  readonly folder: string
  spine: Spine
  shapes: Uint8Array
  private windows = new Map<number, Window>()
  private loading = new Map<number, Promise<Window | null>>()
  private static MAX = 40

  constructor(view: View, spine: Spine, folder = '/', first?: Window) {
    this.view = view
    this.folder = folder
    this.spine = spine
    this.shapes = Uint8Array.from(atob(spine.shapes), (c) => c.charCodeAt(0))
    if (first && first.version === spine.version) this.windows.set(0, first)
  }

  get count() {
    return this.spine.count
  }

  src(it: Shown, tier: 'grid' | 'preview') {
    return tierURL(it.id, tier, it.key)
  }

  // window is the window holding photo i, if it is here.
  window(i: number): Window | undefined {
    const w = this.windows.get(Math.floor(i / WINDOW))
    if (w) {
      this.windows.delete(w.from / WINDOW)
      this.windows.set(w.from / WINDOW, w)
    }
    return w
  }

  // load fetches the window holding photo i (once). null: the library
  // changed since this spine (the caller fetches the spine again).
  load(i: number): Promise<Window | null> {
    const k = Math.floor(i / WINDOW)
    const have = this.windows.get(k)
    if (have) return Promise.resolve(have)
    let p = this.loading.get(k)
    if (!p) {
      p = photosApi.window(this.view, k * WINDOW, this.spine.version, this.folder).then((w) => {
        this.windows.set(k, w)
        while (this.windows.size > Library.MAX) this.windows.delete(this.windows.keys().next().value!)
        return w
      }, (e) => {
        if (e?.code === 'stale') return null
        throw e
      }).finally(() => this.loading.delete(k))
      this.loading.set(k, p)
    }
    return p
  }

  // at is photo i's id, key and flags, when its window is here.
  at(i: number): { id: number; key: string; hash: string; flags: number; taken: number; duration: number } | undefined {
    const w = this.window(i)
    if (!w) return undefined
    const j = i - w.from
    return { id: w.ids[j], key: w.keys[j], hash: w.hashes[j], flags: w.flags[j], taken: w.taken[j], duration: w.duration[j] }
  }

  // idsOf gives the ids of the photos at these places, in order, fetching
  // the windows that are not here (a selection may reach photos never
  // scrolled to; the windows are fetched one after another, so a
  // selection of all of a large library stays within the cache's bound).
  async idsOf(indices: number[]): Promise<number[]> {
    const out: number[] = []
    for (const i of [...indices].sort((a, b) => a - b)) {
      const w = this.window(i) ?? (await this.load(i))
      // Never a part of them without a word.
      if (!w) throw new ApiError(409, 'stale', 'The photos changed meanwhile. Select them again')
      out.push(w.ids[i - w.from])
    }
    return out
  }

  // find looks for a photo in the windows around these places, and gives
  // its own place there (-1: not near them).
  async find(id: number, near: number[]): Promise<number> {
    for (const i of near) {
      if (i < 0 || i >= this.count) continue
      await this.load(i).catch(() => null)
      const at = this.indexOf(id)
      if (at >= 0) return at
    }
    return -1
  }

  // indexOf finds a photo's place among the windows here.
  indexOf(id: number): number {
    for (const w of this.windows.values()) {
      const j = w.ids.indexOf(id)
      if (j >= 0) return w.from + j
    }
    return -1
  }

  // patch changes one photo's flags in place (an action just done).
  patch(id: number, set: number, clear: number) {
    for (const w of this.windows.values()) {
      const j = w.ids.indexOf(id)
      if (j >= 0) w.flags[j] = (w.flags[j] | set) & ~clear
    }
  }
}

// dayLabel names a day as the timeline heads it: "Today", "Yesterday",
// "Saturday, 1 June" this year, "Saturday, 1 June 2019" before.
export function dayLabel(day: number, now = new Date()): string {
  const d = new Date(day * 86400000)
  const today = Math.floor((now.getTime() - now.getTimezoneOffset() * 60000) / 86400000)
  if (day === today) return 'Today'
  if (day === today - 1) return 'Yesterday'
  const sameYear = d.getUTCFullYear() === now.getFullYear()
  return d.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short', year: sameYear ? undefined : 'numeric', timeZone: 'UTC' })
}

// monthLabel is "June 2019", for the scrubber.
export function monthLabel(day: number): string {
  return new Date(day * 86400000).toLocaleDateString(undefined, { month: 'long', year: 'numeric', timeZone: 'UTC' })
}
