// Deck's board rules in the web app: live changes merged by version,
// moves placed between neighbours, checklists counted and ticked.
import { describe, expect, it, vi } from 'vitest'
import { ApiError } from '../../api/client'
import { afterFor, cardsIn, dueSpan, hold, merge, moveCard, NOBODY, noFilter, passes, placeBetween, type Pending } from './board'
import { checklist, describe as describeCard, dueState, spanText, tickItem, type BoardView, type Card } from './dapi'
import { groupOf } from './Upcoming'

const card = (id: number, stackId: number, position: number, extra: Partial<Card> = {}): Card => ({
  id, boardId: 1, stackId, title: 'c' + id, description: '', position, archived: false, labels: [], assignees: [],
  comments: 0, attachments: 0, links: 0, createdAt: '', updatedAt: '', version: 1, ...extra,
})
const view = (cards: Card[]): BoardView => ({
  board: { id: 1, title: 'B', color: '0082c9', archived: false, owner: { id: 1, name: 'A' }, perm: { edit: true, share: true, manage: true, owner: true }, shared: false, updatedAt: '' },
  stacks: [{ id: 10, boardId: 1, title: 'S', position: 1 }, { id: 11, boardId: 1, title: 'T', position: 2 }], cards, labels: [], acl: [], people: [], notify: 'mine',
})

describe('board', () => {
  it('keeps the newer card and leaves pending ones alone', () => {
    const v = view([card(1, 10, 1, { version: 3, title: 'new' })])
    expect(merge(v, { board: 1, by: 2, cards: [card(1, 10, 1, { version: 2, title: 'old' })], removed: {} }).cards[0].title).toBe('new')
    expect(merge(v, { board: 1, by: 2, cards: [card(1, 10, 1, { version: 4, title: 'newer' })], removed: {} }).cards[0].title).toBe('newer')
    expect(merge(v, { board: 1, by: 2, cards: [card(1, 10, 1, { version: 9, title: 'x' })], removed: {} }, new Set([1])).cards[0].title).toBe('new')
  })
  it("keeps somebody else's newer card for when our own answer is in", () => {
    const pending: Pending = new Map([[1, undefined]])
    hold(pending, { board: 1, by: 2, cards: [card(1, 10, 1, { version: 5, title: 'theirs' }), card(2, 10, 2)], removed: {} })
    expect([...pending.keys()]).toEqual([1])
    const v = view([card(1, 10, 1, { version: 3 })])
    expect(merge(v, { board: 1, by: 1, cards: [card(1, 10, 1, { version: 4, title: 'ours' }), pending.get(1)!], removed: {} }).cards[0].title).toBe('theirs')
  })
  it('drops cards archived or moved to another board, and removed stacks with their cards', () => {
    const v = view([card(1, 10, 1), card(2, 11, 1)])
    expect(merge(v, { board: 1, by: 2, cards: [card(1, 10, 1, { version: 2, archived: true })], removed: {} }).cards.map((c) => c.id)).toEqual([2])
    expect(merge(v, { board: 1, by: 2, cards: [card(1, 10, 1, { version: 2, boardId: 5 })], removed: {} }).cards.map((c) => c.id)).toEqual([2])
    expect(merge(v, { board: 1, by: 2, removed: { stacks: [11] } }).cards.map((c) => c.id)).toEqual([1])
  })
  it('places between neighbours and works out what a drop goes after', () => {
    const list = [{ id: 1, position: 1024 }, { id: 2, position: 2048 }]
    expect(placeBetween(list, 0)).toBe(0)
    expect(placeBetween(list, 1)).toBe(1536)
    expect(placeBetween(list, 2)).toBe(3072)
    // Dropped before list[2], the card itself being list[1]: after list[0].
    expect(afterFor([{ id: 1 }, { id: 2 }, { id: 3 }], 2, 2)).toBe(1)
    expect(afterFor([{ id: 1 }, { id: 2 }], 1, 0)).toBe(0)
    const v = moveCard(view([card(1, 10, 1024), card(2, 10, 2048), card(3, 11, 1024)]), 3, 10, 1)
    expect(cardsIn(v, 10).map((c) => c.id)).toEqual([1, 3, 2])
  })
})

describe('cards', () => {
  it('counts and ticks checklist items', () => {
    const d = 'Buy\n\n- [ ] tomatoes\n- [x] basil\n* [ ] beans'
    expect(checklist(d)).toEqual({ done: 1, total: 3 })
    expect(tickItem(d, 2)(d)).toBe('Buy\n\n- [ ] tomatoes\n- [x] basil\n* [x] beans')
    expect(tickItem(d, 1)(d)).toBe('Buy\n\n- [ ] tomatoes\n- [ ] basil\n* [ ] beans')
  })
  it('ticks only its item in a text others changed meanwhile', () => {
    const tick = tickItem('- [ ] one\n- [ ] two\n- [ ] two', 2)
    expect(tick('New\n- [x] one\n- [ ] two\n- [ ] zero\n- [ ] two')).toBe('New\n- [x] one\n- [ ] two\n- [ ] zero\n- [x] two')
    // Ticked by someone else already: it stays ticked.
    expect(tickItem('- [ ] one', 0)('- [x] one')).toBe('- [x] one')
    expect(tickItem('- [ ] one', 0)('- [ ] other')).toBe(null)
  })
  it('describes a card on the text as it is now, never over an unseen one', async () => {
    let now = card(1, 10, 1, { description: '- [ ] one\nmore', version: 5 })
    const to = {
      card: vi.fn(async () => now),
      updateCard: vi.fn(async (_: number, e: { description?: string; version?: number }) => {
        if (e.version !== now.version) throw new ApiError(409, 'changed', 'The description was changed meanwhile')
        return (now = { ...now, description: e.description!, version: now.version + 1 })
      }),
    }
    const shown = card(1, 10, 1, { description: '- [ ] one', version: 3 })
    expect((await describeCard(shown, tickItem(shown.description, 0), to)).description).toBe('- [x] one\nmore')
    // A written text: only over the text it was written from.
    const mine = (t: string) => (t === '- [ ] one' ? 'mine' : null)
    await expect(describeCard(shown, mine, to)).rejects.toMatchObject({ code: 'changed' })
    expect(now.description).toBe('- [x] one\nmore')
    // Another part of the card changed (a label): the text is taken.
    now = { ...now, description: '- [ ] one', version: 9 }
    expect((await describeCard(shown, mine, to)).description).toBe('mine')
  })
  it('says how a due date stands', () => {
    const now = Date.parse('2026-11-24T12:00:00Z')
    expect(dueState('2026-11-24T11:00:00Z', false, now)).toBe('overdue')
    expect(dueState('2026-11-24T20:00:00Z', false, now)).toBe('soon')
    expect(dueState('2026-11-30T20:00:00Z', false, now)).toBe('later')
    expect(dueState('2026-11-24T11:00:00Z', true, now)).toBe('done')
    expect(groupOf('2026-11-20T10:00:00Z', new Date(now))).toBe('Overdue')
  })
  it('puts a due time in its column by the person\'s own days, across midnight', () => {
    // Local times (the test runner's zone), as the browser reads them.
    const at = (d: number, h: number, m = 0) => new Date(2026, 10, d, h, m)
    const late = at(24, 23, 50)
    expect(groupOf(at(25, 0, 30).toISOString(), late)).toBe('Tomorrow')
    expect(groupOf(at(24, 23, 55).toISOString(), late)).toBe('Today')
    expect(groupOf(at(26, 0, 10).toISOString(), late)).toBe('Next 7 days')
    const early = at(25, 0, 10)
    expect(groupOf(at(25, 23, 50).toISOString(), early)).toBe('Today')
    expect(groupOf(at(26, 10).toISOString(), early)).toBe('Tomorrow')
    expect(groupOf(at(24, 23, 50).toISOString(), early)).toBe('Overdue')
  })
  it('filters by labels, people and due spans, each choice widening its own kind', () => {
    const now = Date.parse('2026-12-21T12:00:00Z')
    const day = 864e5
    const at = (d: number) => new Date(now + d * day).toISOString()
    const a = card(1, 10, 1, { labels: [5], assignees: [{ kind: 'user', id: 3, name: 'Ann' }], dueAt: at(-1) })
    const b = card(2, 10, 2, { labels: [6], dueAt: at(3) })
    const c = card(3, 10, 3, { labels: [5, 6], assignees: [{ kind: 'group', id: 4, name: 'G' }] })
    const d = card(4, 10, 4, { dueAt: at(-2), doneAt: at(-3) })
    const e = card(5, 10, 5, { dueAt: at(30) })
    const ids = (f: typeof noFilter) => [a, b, c, d, e].filter((x) => passes(x, f, now)).map((x) => x.id)
    expect(ids(noFilter)).toEqual([1, 2, 3, 4, 5])
    expect(ids({ ...noFilter, labels: [5] })).toEqual([1, 3])
    expect(ids({ ...noFilter, labels: [5, 6] })).toEqual([1, 2, 3])
    expect(ids({ ...noFilter, people: ['user:3'] })).toEqual([1])
    expect(ids({ ...noFilter, people: [NOBODY] })).toEqual([2, 4, 5])
    expect(ids({ ...noFilter, due: ['overdue'] })).toEqual([1])
    expect(ids({ ...noFilter, due: ['week'] })).toEqual([2])
    expect(ids({ ...noFilter, due: ['none'] })).toEqual([3])
    expect(ids({ labels: [6], people: [NOBODY], due: ['week', 'overdue'] })).toEqual([2])
    expect(dueSpan(d, now)).toBe(null)
  })
  it('writes a span of dates', () => {
    const now = new Date(2026, 11, 21, 12)
    expect(spanText(undefined, new Date(2026, 11, 22, 9).toISOString(), now)).toBe('tomorrow')
    expect(spanText(new Date(2026, 11, 18, 9).toISOString(), new Date(2026, 11, 22, 9).toISOString(), now)).toMatch(/^(18 Dec|Dec 18) – tomorrow$/)
    expect(spanText(new Date(2026, 11, 18, 9).toISOString(), undefined, now)).toMatch(/^Starts (18 Dec|Dec 18)$/)
  })
})
