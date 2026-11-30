// Deck's board rules in the web app: live changes merged by version,
// moves placed between neighbours, checklists counted and ticked.
import { describe, expect, it } from 'vitest'
import { afterFor, cardsIn, merge, moveCard, placeBetween } from './board'
import { checklist, dueState, toggleItem, type BoardView, type Card } from './dapi'
import { groupOf } from './Upcoming'

const card = (id: number, stackId: number, position: number, extra: Partial<Card> = {}): Card => ({
  id, boardId: 1, stackId, title: 'c' + id, description: '', position, archived: false, labels: [], assignees: [],
  comments: 0, attachments: 0, createdAt: '', updatedAt: '', version: 1, ...extra,
})
const view = (cards: Card[]): BoardView => ({
  board: { id: 1, title: 'B', color: '0082c9', archived: false, owner: { id: 1, name: 'A' }, perm: { edit: true, share: true, manage: true, owner: true }, shared: false, updatedAt: '' },
  stacks: [{ id: 10, boardId: 1, title: 'S', position: 1 }, { id: 11, boardId: 1, title: 'T', position: 2 }], cards, labels: [], acl: [], people: [],
})

describe('board', () => {
  it('keeps the newer card and leaves pending ones alone', () => {
    const v = view([card(1, 10, 1, { version: 3, title: 'new' })])
    expect(merge(v, { board: 1, by: 2, cards: [card(1, 10, 1, { version: 2, title: 'old' })], removed: {} }).cards[0].title).toBe('new')
    expect(merge(v, { board: 1, by: 2, cards: [card(1, 10, 1, { version: 4, title: 'newer' })], removed: {} }).cards[0].title).toBe('newer')
    expect(merge(v, { board: 1, by: 2, cards: [card(1, 10, 1, { version: 9, title: 'x' })], removed: {} }, new Set([1])).cards[0].title).toBe('new')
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
    expect(toggleItem(d, 2)).toBe('Buy\n\n- [ ] tomatoes\n- [x] basil\n* [x] beans')
    expect(toggleItem(d, 1)).toBe('Buy\n\n- [ ] tomatoes\n- [ ] basil\n* [ ] beans')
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
})
