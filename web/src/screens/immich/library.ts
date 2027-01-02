// A person's Immich as the timeline draws it (screens/photos/source.ts).
//
// ImmichLibrary is a view with dates: Immich gives every month and its
// count at once, so every photo has its place from the start, and a
// month's photos come when the screen nears it. Until then their shapes
// are a guess; as a month arrives its rows are laid out again and what is
// on screen stays where it is (keep). What has been scrolled past is let
// go of beyond a bound, so a hundred thousand photos stay light.
//
// Found is a search: one run of photos in Immich's order, a page at a
// time.
import { ApiError } from '../../api/client'
import type { Layout } from '../photos/timeline/layout'
import { rowAt } from '../photos/timeline/layout'
import type { Shown, Source } from '../photos/source'
import { thumbURL, type Items, type Month } from './api'

/** Immich's flags (internal/immichlive); others: someone else's picture, never changed. */
export const FLAG = { favourite: 1, video: 2, live: 4, stack: 8, others: 16 }
// The marks the timeline knows (photos/api.ts, F): a stack's bit is RAW's
// there, and others' archived's.
const MARKS = FLAG.favourite | FLAG.video | FLAG.live

/** A photo of Immich's; mine: the key's own, so it may be changed. */
export type Pic = Shown & { id: string; mine: boolean }

const picture = (m: Items, j: number): Pic => ({
  id: m.ids[j], key: m.hashes[j], hash: m.hashes[j], flags: m.flags[j] & MARKS, taken: m.taken[j], duration: m.duration[j], mine: !(m.flags[j] & FLAG.others),
})

// The byte of a shape (layout.ts, shapeRatio, backwards).
const shape = (ratio: number) => Math.max(0, Math.min(255, Math.round(((Math.log2(ratio) + 3) / 6) * 255)))

const without = (m: Items, gone: (id: string) => boolean): Items => {
  const at = m.ids.map((_, j) => j).filter((j) => !gone(m.ids[j]))
  const pick = <T,>(v: T[]) => at.map((j) => v[j])
  return { ids: pick(m.ids), ratios: pick(m.ratios), hashes: pick(m.hashes), taken: pick(m.taken), flags: pick(m.flags), duration: pick(m.duration), stack: pick(m.stack) }
}

const mark = (m: Items, ids: Set<string>, on: boolean) => {
  m.ids.forEach((id, j) => { if (ids.has(id)) m.flags[j] = on ? m.flags[j] | FLAG.favourite : m.flags[j] & ~FLAG.favourite })
}

const src = (it: Shown, tier: 'grid' | 'preview') => thumbURL(it.id as string, it.key, tier === 'grid' ? 'thumbnail' : 'preview')

/** What both kinds give the screen beyond the timeline's own needs. */
export interface Pictures extends Source {
  readonly count: number
  /** Photos that can be selected (a search's next page is not here yet). */
  readonly known: number
  at(i: number): Pic | undefined
  picsOf(places: number[]): Promise<Pic[]>
  setFavourite(ids: Set<string>, on: boolean): void
  without(ids: Set<string>): Pictures
}

export class ImmichLibrary implements Pictures {
  readonly count: number
  readonly spine: { days: number[]; counts: number[] }
  readonly shapes: Uint8Array
  rev = 1
  // The first photo of each month, and the end.
  private readonly starts: number[] = [0]
  private readonly held = new Map<string, Items>()
  private readonly loading = new Map<string, Promise<unknown>>()
  // The most photos whose data is kept.
  private static MAX = 30_000

  /**
   * get reads a month; grown is told when a month holds more or fewer
   * photos than its count said (Immich changed meanwhile), with the
   * library as it is now. from: the library this one takes the place of,
   * whose months it keeps where the count is the same.
   */
  constructor(readonly months: Month[], private readonly get: (bucket: string) => Promise<Items>, private readonly grown: (lib: ImmichLibrary) => void,
    first: Items[] = [], from?: ImmichLibrary) {
    for (const m of months) this.starts.push(this.starts[this.starts.length - 1] + m.count)
    this.count = this.starts[months.length]
    this.spine = { days: months.map((m) => Date.parse(m.bucket) / 86_400_000), counts: months.map((m) => m.count) }
    // The guess: the average of the photos that came with the months.
    const seen = first.flatMap((m) => m.ratios)
    this.shapes = new Uint8Array(this.count).fill(shape(seen.length ? 2 ** (seen.reduce((n, r) => n + Math.log2(r), 0) / seen.length) : 4 / 3))
    if (from) {
      const were = new Map(from.months.map((m, k) => [m.bucket, k]))
      months.forEach((m, k) => {
        const w = were.get(m.bucket)
        if (w === undefined || from.months[w].count !== m.count) return
        this.shapes.set(from.shapes.subarray(from.starts[w], from.starts[w + 1]), this.starts[k])
        const items = from.held.get(m.bucket)
        if (items) this.held.set(m.bucket, items)
      })
    }
    first.forEach((m, k) => { if (months[k]?.count === m.ids.length) this.put(k, m) })
  }

  get known() {
    return this.count
  }

  // monthOf is the month holding photo i.
  private monthOf(i: number): number {
    let lo = 0, hi = this.months.length - 1
    while (lo < hi) {
      const mid = (lo + hi + 1) >> 1
      if (this.starts[mid] <= i) lo = mid
      else hi = mid - 1
    }
    return lo
  }

  private put(k: number, m: Items) {
    const { bucket } = this.months[k]
    this.held.delete(bucket)
    this.held.set(bucket, m)
    m.ratios.forEach((r, j) => { this.shapes[this.starts[k] + j] = shape(r) })
    let n = 0
    for (const h of this.held.values()) n += h.ids.length
    for (const [b, h] of this.held) {
      if (n <= ImmichLibrary.MAX || b === bucket) break
      this.held.delete(b)
      n -= h.ids.length
    }
  }

  window(i: number): Items | undefined {
    const bucket = this.months[this.monthOf(i)]?.bucket
    const m = this.held.get(bucket)
    if (m) {
      // Used last: let go of last.
      this.held.delete(bucket)
      this.held.set(bucket, m)
    }
    return m
  }

  load(i: number): Promise<unknown> {
    const k = this.monthOf(i)
    const { bucket, count } = this.months[k]
    const have = this.held.get(bucket)
    if (have) return Promise.resolve(have)
    let p = this.loading.get(bucket)
    if (!p) {
      p = this.get(bucket).then((m) => {
        if (m.ids.length !== count) {
          const months = this.months.map((x, j) => (j === k ? { bucket, count: m.ids.length } : x)).filter((x) => x.count > 0)
          const lib = new ImmichLibrary(months, this.get, this.grown, [], this)
          if (m.ids.length) lib.put(k, m)
          this.grown(lib)
          return null
        }
        this.put(k, m)
        this.rev++
        return m
      }).finally(() => this.loading.delete(bucket))
      this.loading.set(bucket, p)
    }
    return p
  }

  at(i: number): Pic | undefined {
    const k = this.monthOf(i)
    const m = this.held.get(this.months[k]?.bucket)
    const j = i - this.starts[k]
    return m && j < m.ids.length ? picture(m, j) : undefined
  }

  src = src

  /** The photos at these places, fetching the months that are not here one after another. */
  async picsOf(places: number[]): Promise<Pic[]> {
    const out: Pic[] = []
    for (const i of [...places].sort((a, b) => a - b)) {
      if (!this.window(i)) await this.load(i)
      const p = this.at(i)
      // Never a part of them without a word.
      if (!p) throw new ApiError(409, 'stale', 'The photos changed meanwhile. Select them again')
      out.push(p)
    }
    return out
  }

  setFavourite(ids: Set<string>, on: boolean) {
    for (const m of this.held.values()) mark(m, ids, on)
  }

  without(ids: Set<string>): ImmichLibrary {
    const left = new Map<string, Items>()
    for (const [b, m] of this.held) {
      const kept = without(m, (id) => ids.has(id))
      if (kept.ids.length < m.ids.length) left.set(b, kept)
    }
    const months = this.months.map((m) => ({ bucket: m.bucket, count: left.get(m.bucket)?.ids.length ?? m.count })).filter((m) => m.count > 0)
    const lib = new ImmichLibrary(months, this.get, this.grown, [], this)
    months.forEach((m, k) => {
      const items = left.get(m.bucket)
      if (items) lib.put(k, items)
    })
    return lib
  }

  /**
   * The first photo on screen stays where it is; of those drawn already
   * when there are any. Where two months meet, the end of the upper one may
   * still be grey: held by a grey place, its photos would push the lower
   * month's down or up as they arrive.
   */
  keep(old: Layout, now: Layout, top: number, height: number, had: ReadonlySet<number>): number {
    if (top <= 0 || !old.rows || !now.rows) return top
    const first = old.rowStart[Math.min(old.rows - 1, rowAt(old, top))]
    let i = first
    while (i < old.y.length && old.y[i] < top + height && !had.has(i)) i++
    if (!had.has(i) || old.y[i] >= top + height) i = first
    return i < now.y.length ? Math.max(0, now.y[i] + top - old.y[i]) : top
  }
}

/** Found is a search's photos so far; the place after the last stands for the next page. */
export class Found implements Pictures {
  readonly spine: { days: number[]; counts: number[] } = { days: [], counts: [0] }
  shapes = new Uint8Array(0)
  rev = 0
  private pics: Pic[] = []
  private ratios: number[] = []
  private next = 0
  private coming: Promise<unknown> | null = null

  /** more is told when another page is in. */
  constructor(private readonly get: (page: number) => Promise<{ items: Items; next: number }>, first: { items: Items; next: number }, private readonly more: () => void) {
    this.take(first)
  }

  private take(p: { items: Items; next: number }) {
    // Immich may move a photo from one page to the next between two reads.
    const have = new Set(this.pics.map((x) => x.id))
    p.items.ids.forEach((id, j) => {
      if (have.has(id)) return
      this.pics.push(picture(p.items, j))
      this.ratios.push(p.items.ratios[j])
    })
    this.next = p.next
    this.lay()
  }

  private lay() {
    this.shapes = Uint8Array.from({ length: this.count }, (_, i) => shape(this.ratios[i] ?? 4 / 3))
    this.spine.counts = [this.count]
    this.rev++
  }

  get known() {
    return this.pics.length
  }

  get count() {
    return this.pics.length + (this.next ? 1 : 0)
  }

  window(i: number) {
    return this.pics[i]
  }

  load(): Promise<unknown> {
    if (!this.next) return Promise.resolve(null)
    return (this.coming ??= this.get(this.next).then((p) => { this.take(p); this.more(); return p }).finally(() => { this.coming = null }))
  }

  at(i: number): Pic | undefined {
    const p = this.pics[i]
    return p && { ...p }
  }

  src = src

  picsOf(places: number[]): Promise<Pic[]> {
    return Promise.resolve([...places].sort((a, b) => a - b).flatMap((i) => this.at(i) ?? []))
  }

  setFavourite(ids: Set<string>, on: boolean) {
    for (const p of this.pics) if (ids.has(p.id)) p.flags = on ? p.flags | FLAG.favourite : p.flags & ~FLAG.favourite
  }

  without(ids: Set<string>): Found {
    const lib: Found = Object.assign(Object.create(Found.prototype), this)
    const left = this.pics.map((_, i) => i).filter((i) => !ids.has(this.pics[i].id))
    lib.coming = null
    lib.pics = left.map((i) => this.pics[i])
    lib.ratios = left.map((i) => this.ratios[i])
    lib.lay()
    return lib
  }
}
