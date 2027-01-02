// What a search shows and in what order, for the header's box and the
// search page alike: the best few first, whatever they are, then each
// kind under its head.
//
// Answers come one by one (names in a moment, words inside documents and
// mail later), and nothing on screen may jump as they do. So:
// - The older term's results stay until the new one's first answer.
// - The best few are drawn at the first answer and may still change for
//   SETTLE ms, faster than anyone reads or presses; then they stand.
// - The kinds are drawn once all have answered, or after LAY ms. What
//   comes later is added under them, never between.
import { useEffect, useRef, useState } from 'react'
import type { Boot } from '../../api/client'
import type { HearthModule, Registry, SearchResult } from '../../shell/modules'
import { nameScore } from './marks'
import { askAll, localGroups, type Asked, type Group } from './remotes'

const SETTLE = 120
const LAY = 400

/** One kind's results: how many came and whether there are more. */
export type Kind = { items: SearchResult[]; more: boolean }
/** Results under a head; again: more of a kind that has a section above. */
export type Section = { id: string; again: boolean; items: SearchResult[] }
export type Found = Asked & { term: string; when: string; kinds: Map<string, Kind>; best: SearchResult[]; sections: Section[]; done: boolean }

export const keyOf = (r: SearchResult) => r.key ?? r.href

/** The choices of When, and the moment each begins. */
export const whens = [['', 'Any time'], ['week', 'Past week'], ['month', 'Past month'], ['year', 'Past year']] as const
const days: Record<string, number> = { week: 7, month: 30, year: 365 }
export const sinceOf = (when: string) => (days[when] ? new Date(Date.now() - days[when] * 86400_000).toISOString() : undefined)
export const isSince = (r: SearchResult, since?: string) => !since || (!!r.date && new Date(r.date) >= new Date(since))

/** byKind sorts the answers by what they found. The same thing found by its
 *  name and by its words is one result, with the passage. */
export function byKind(groups: Group[], since?: string): Map<string, Kind> {
  const kinds = new Map<string, Kind>(), had = new Map<string, SearchResult>()
  for (const g of groups) {
    const touched = new Set<Kind>()
    for (const r of g.items.filter((r) => isSince(r, since))) {
      const id = r.in ?? g.id, twin = had.get(keyOf(r))
      const kind = kinds.get(id) ?? { items: [], more: false }
      kinds.set(id, kind)
      touched.add(kind)
      if (twin) {
        if (!twin.snippet?.marks.length) twin.snippet = r.snippet
        twin.date ??= r.date
        continue
      }
      const own = { ...r, in: id }
      had.set(keyOf(r), own)
      kind.items.push(own)
    }
    if (g.more) for (const k of touched) k.more = true
  }
  return kinds
}

/** bestOf is the few whose names answer the term best, no kind taking
 *  every place; when no name does, the first of each kind. */
export function bestOf(kinds: Map<string, Kind>, term: string, top: number): SearchResult[] {
  const all = [...kinds.values()].flatMap((k) => k.items.slice(0, top - 1).map((r, place) => ({ r, place, score: nameScore(r.title, term) })))
  const named = all.filter((x) => x.score)
  return (named.length ? named : all).sort((a, b) => b.score - a.score || a.place - b.place).slice(0, top).map((x) => x.r)
}

/** under is the kinds not drawn yet as sections after those that are.
 *  seen: everything placed so far, or passed over as more than few. */
export function under(sections: Section[], kinds: Map<string, Kind>, seen: Set<string>, few: number): Section[] {
  const out = [...sections]
  for (const [id, kind] of kinds) {
    const items = kind.items.filter((r) => !seen.has(keyOf(r)))
    if (!items.length) continue
    out.push({ id, again: sections.some((s) => s.id === id), items: items.slice(0, few) })
    for (const r of items) seen.add(keyOf(r))
  }
  return out
}

/** The kinds a person's search has, in order, with name and icon: every
 *  provider's, and the apps whose things only the index finds. */
export function kindsOf(registry: Registry, boot: Boot): Pick<HearthModule, 'id' | 'name' | 'icon'>[] {
  const own = registry.search(boot).filter((p) => p.id !== 'contents')
    .map((p) => ({ id: p.id, name: p.name, icon: registry.modules.find((m) => m.search?.some((x) => x.id === p.id))!.icon }))
  const more = registry.modules.filter((m) => ['tasks', 'tables'].includes(m.id) && boot.apps.some((a) => a.id === m.id))
  const end = own.findIndex((k) => k.id === 'passwords' || k.id === 'settings')
  return [...own.slice(0, end), ...more, ...own.slice(end)]
}

/** useFound asks every provider for a term, after a pause in typing, and
 *  lays out the answers. on: false keeps what was found and asks nothing
 *  (one kind is being paged through). again asks once more. */
export function useFound(boot: Boot, registry: Registry, term: string, { pause = 0, top = 4, few = 8, when = '', on = true }): [Found | null, () => void] {
  const [found, setFound] = useState<Found | null>(null)
  const [round, setRound] = useState(0)
  const shown = useRef<Found | null>(null), whole = useRef('')
  useEffect(() => {
    if (!on) return
    const show = (f: Found | null) => setFound((shown.current = f))
    if (!term) {
      whole.current = ''
      return show(null)
    }
    // Back from one kind: everything is still here.
    const name = JSON.stringify([term, when, round])
    if (whole.current === name) return
    whole.current = ''
    const providers = registry.search(boot), since = sinceOf(when)
    const ctx = { user: boot.user!, apps: boot.apps.map((a) => a.id), registry }
    const was = shown.current
    // What the older term found whose name still answers this one: it
    // shows at the key itself, with what needs no request.
    const early = { id: '', items: (was?.best ?? []).filter((r) => nameScore(r.title, term) && isSince(r, since)), more: false }
    let live = true, settling = false, standing = false, laid = false, done = false
    let now: Asked = { groups: localGroups(providers, term, ctx), looking: providers.filter((p) => !p.local).map((p) => p.name), failed: [] }
    let best: SearchResult[] = [], sections: Section[] = []
    const seen = new Set<string>()
    const timers: ReturnType<typeof setTimeout>[] = []
    const later = (ms: number, then: () => void) => timers.push(setTimeout(() => { then(); draw() }, ms))
    const draw = () => {
      if (!live) return
      if (done) laid = standing = true
      const kinds = byKind(now.groups, since)
      if (!standing || !best.length) best = bestOf(kinds, term, top)
      if (laid && standing) {
        for (const r of best) seen.add(keyOf(r))
        sections = under(sections, kinds, seen, few)
      }
      // A row that stands still takes the passage found for it later: it
      // goes on a line the row has already.
      const passages = new Map([...kinds.values()].flatMap((k) => k.items).map((r) => [keyOf(r), r.snippet]))
      const told = (r: SearchResult) => ({ ...r, snippet: passages.get(keyOf(r)) ?? r.snippet })
      best = best.map(told)
      sections = sections.map((s) => ({ ...s, items: s.items.map(told) }))
      const first = standing || laid ? best : bestOf(byKind([...now.groups, early], since), term, top)
      const drawn = first.length || laid ? first : was?.best ?? [], kept = new Set(drawn.map(keyOf))
      show({
        ...now, term, when, done, best: drawn, kinds: laid || !was ? kinds : was.kinds,
        sections: laid ? sections : (was?.sections ?? []).map((s) => ({ ...s, items: s.items.filter((r) => !kept.has(keyOf(r))) })).filter((s) => s.items.length),
      })
    }
    draw()
    later(pause + LAY, () => { laid = true })
    const wait = setTimeout(() => void askAll(providers, term, ctx, (a) => {
      now = a
      draw()
      if (best.length && !settling) {
        settling = true
        later(SETTLE, () => { standing = true })
      }
    }, since).then((a) => {
      now = a
      done = true
      // Nothing is left to wait for, and a timer would say otherwise.
      timers.forEach(clearTimeout)
      draw()
      if (live) whole.current = name
    }), pause)
    return () => { live = false; clearTimeout(wait); timers.forEach(clearTimeout) }
  }, [boot, registry, term, when, on, round, pause, top, few])
  return [found, () => setRound((n) => n + 1)]
}
