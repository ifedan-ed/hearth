// A board as its screen holds it, and the pure steps that change it: a
// live change merged in, a card or stack moved before the server answers
// (optimistic), the cards of a stack in order. Kept apart from React so
// the rules are tested on their own (deck.test.ts).
import type { BoardView, Card, Change, Stack } from './dapi'

// byPos orders by position, then id, as the server does.
const byPos = <T extends { position: number; id: number }>(a: T, b: T) => a.position - b.position || a.id - b.id

export function stacksOf(v: BoardView): Stack[] {
  return [...v.stacks].sort(byPos)
}

// cardsIn are a stack's live cards in order.
export function cardsIn(v: BoardView, stackId: number): Card[] {
  return v.cards.filter((c) => c.stackId === stackId && !c.archived).sort(byPos)
}

// Pending are the cards with a change of ours on its way, each with what
// came of it from the event stream meanwhile (Board.tsx's run merges that
// after our answer, which may be the older of the two).
export type Pending = Map<number, Card | undefined>

// hold keeps the pending cards of a change for that.
export function hold(pending: Pending, c: Change) {
  for (const n of c.cards ?? []) if (pending.has(n.id)) pending.set(n.id, n)
}

// merge applies a change from the event stream (or an answer of our
// own) to the board shown. A card is taken when it is at least as new as
// the one shown (version), unless a change of ours to it is still on its
// way (pending): it waits there for our answer. A card now archived, or on
// another board, leaves the view.
export function merge(v: BoardView, c: Change, pending: { has: (id: number) => boolean } = new Set()): BoardView {
  let cards = v.cards
  let stacks = v.stacks
  let labels = v.labels
  if (c.cards?.length) {
    const byId = new Map(cards.map((x) => [x.id, x]))
    for (const n of c.cards) {
      if (pending.has(n.id)) continue
      const old = byId.get(n.id)
      if (old && old.version > n.version) continue
      if (n.boardId !== v.board.id || n.archived) byId.delete(n.id)
      else byId.set(n.id, n)
    }
    cards = [...byId.values()]
  }
  if (c.stacks?.length) {
    const byId = new Map(stacks.map((x) => [x.id, x]))
    for (const n of c.stacks) byId.set(n.id, n)
    stacks = [...byId.values()]
  }
  if (c.labels?.length) {
    const byId = new Map(labels.map((x) => [x.id, x]))
    for (const n of c.labels) byId.set(n.id, n)
    labels = [...byId.values()]
  }
  const gone = c.removed ?? {}
  if (gone.cards?.length) cards = cards.filter((x) => !gone.cards!.includes(x.id))
  if (gone.stacks?.length) {
    stacks = stacks.filter((x) => !gone.stacks!.includes(x.id))
    cards = cards.filter((x) => !gone.stacks!.includes(x.stackId))
  }
  if (gone.labels?.length) {
    labels = labels.filter((x) => !gone.labels!.includes(x.id))
    cards = cards.map((x) => (x.labels.some((l) => gone.labels!.includes(l)) ? { ...x, labels: x.labels.filter((l) => !gone.labels!.includes(l)) } : x))
  }
  return { ...v, cards, stacks, labels }
}

// placeBetween is where an item goes right after `after` (0: first)
// among others in order: halfway to the next, as the server places it.
// The server's answer then gives the real position.
export function placeBetween(others: { id: number; position: number }[], after: number): number {
  if (after === 0) return others.length ? others[0].position - 1024 : 1024
  const i = others.findIndex((o) => o.id === after)
  if (i < 0) return (others.at(-1)?.position ?? 0) + 1024
  if (i === others.length - 1) return others[i].position + 1024
  return (others[i].position + others[i + 1].position) / 2
}

// moveCard moves a card in the view: to a stack, right after a card there.
export function moveCard(v: BoardView, id: number, stackId: number, after: number): BoardView {
  const others = cardsIn(v, stackId).filter((c) => c.id !== id)
  const position = placeBetween(others, after)
  return { ...v, cards: v.cards.map((c) => (c.id === id ? { ...c, stackId, position } : c)) }
}

// moveStack moves a stack in the view, right after another.
export function moveStack(v: BoardView, id: number, after: number): BoardView {
  const others = stacksOf(v).filter((s) => s.id !== id)
  const position = placeBetween(others, after)
  return { ...v, stacks: v.stacks.map((s) => (s.id === id ? { ...s, position } : s)) }
}

// afterFor is the item an item dropped before list[index] goes right
// after (0: first): the nearest one above that is not the item itself.
export function afterFor(list: { id: number }[], id: number, index: number): number {
  for (let j = Math.min(index, list.length) - 1; j >= 0; j--) if (list[j].id !== id) return list[j].id
  return 0
}

// matches says whether a card holds every word of a filter (title,
// description, label titles, assignees' names).
export function matches(c: Card, words: string[], labelTitle: (id: number) => string): boolean {
  if (!words.length) return true
  const hay = [c.title, c.description, ...c.labels.map(labelTitle), ...c.assignees.map((a) => a.name ?? '')].join(' ').toLowerCase()
  return words.every((w) => hay.includes(w))
}

// CardFilter narrows a board's cards, as Trello's and Planner's filters
// do: any of the labels chosen, any of the people chosen (a person, or
// "nobody"), any of the due spans chosen. Empty lists leave cards be.
export type DueSpan = 'overdue' | 'week' | 'none'
export type CardFilter = { labels: number[]; people: string[]; due: DueSpan[] }
export const noFilter: CardFilter = { labels: [], people: [], due: [] }

// NOBODY is the people filter's choice for cards assigned to no one.
export const NOBODY = 'nobody'

// personKey names an assignee in the people filter ("user:3").
export const personKey = (a: { kind: string; id: number }) => `${a.kind}:${a.id}`

export function filterCount(f: CardFilter): number {
  return f.labels.length + f.people.length + f.due.length
}

// dueSpan says which due span a card is in: overdue (not done), due
// before the end of the coming seven days, or none. A card due later is
// in no span.
export function dueSpan(c: Card, now = Date.now()): DueSpan | null {
  if (!c.dueAt) return 'none'
  const t = Date.parse(c.dueAt)
  if (t < now) return c.doneAt ? null : 'overdue'
  return t < now + 7 * 864e5 ? 'week' : null
}

// passes says whether a card is in a filter.
export function passes(c: Card, f: CardFilter, now = Date.now()): boolean {
  if (f.labels.length && !c.labels.some((l) => f.labels.includes(l))) return false
  if (f.people.length) {
    const keys = c.assignees.length ? c.assignees.map(personKey) : [NOBODY]
    if (!keys.some((k) => f.people.includes(k))) return false
  }
  if (f.due.length) {
    const s = dueSpan(c, now)
    if (!s || !f.due.includes(s)) return false
  }
  return true
}
