// What a search shows and in what order: the sources asked, one thing
// found twice listed once, the best few, and later answers added only
// under what is on screen.
import { describe, expect, it, vi } from 'vitest'
import { Registry, type SearchContext, type SearchProvider, type SearchResult } from '../../shell/modules'
import { bestOf, byKind, isSince, sinceOf, under } from './found'
import { marksOf, nameScore, near } from './marks'
import { askAll, localGroups, type Asked, type Group } from './remotes'

const hit = (title: string, more: Partial<SearchResult> = {}): SearchResult => ({ href: `/x/${title}`, title, icon: 'file', ...more })
const group = (id: string, items: SearchResult[], more = false): Group => ({ id, items, more })
const ctx = { user: { id: 1 }, apps: [], registry: new Registry([]) } as unknown as SearchContext
const titles = (rs: SearchResult[]) => rs.map((r) => r.title)

describe('asking', () => {
  it('cuts a local provider to its few and says there is more', () => {
    const p: SearchProvider = { id: 'settings', name: 'Settings', order: 1, few: 2, local: () => [hit('1'), hit('2'), hit('3')] }
    expect(localGroups([p], 'h', ctx)).toEqual([group('settings', [hit('1'), hit('2')], true)])
  })

  it('tells what has come, who is still looking and who did not answer', async () => {
    let answer = (_: { items: SearchResult[] }) => {}
    const slow: SearchProvider = { id: 'contents', name: 'Contents', order: 1, remote: () => new Promise((r) => { answer = r }) }
    const files: SearchProvider = { id: 'files', name: 'Files', order: 2, remote: async () => ({ items: [hit('1')], next: 'n' }) }
    const broken: SearchProvider = { id: 'mail', name: 'Mail', order: 3, remote: async () => { throw new Error('down') } }
    const told: Asked[] = []
    const all = askAll([slow, files, broken], 'h', ctx, (a) => told.push(a))
    await vi.waitFor(() => expect(told.at(-1)).toEqual({ groups: [group('files', [hit('1')], true)], looking: ['Contents'], failed: ['Mail'] }))
    answer({ items: [hit('2')] })
    expect((await all).groups.map((g) => g.id)).toEqual(['contents', 'files'])
  })
})

describe('laying out', () => {
  it('lists a file found by its name and by its words once, with the passage', () => {
    const snippet = { text: 'the budget', marks: [[4, 10]] as [number, number][] }
    const kinds = byKind([group('files', [hit('budget.txt', { key: 'file 1' })]), group('contents', [hit('budget.txt', { key: 'file 1', in: 'files', snippet }), hit('To do', { in: 'tasks' })], true)])
    expect(kinds.get('files')!.items).toEqual([hit('budget.txt', { key: 'file 1', in: 'files', snippet })])
    expect([...kinds].map(([id, k]) => [id, k.items.length, k.more])).toEqual([['files', 1, true], ['tasks', 1, true]])
  })

  it('puts the names that answer best first, no kind taking every place', () => {
    const kinds = byKind([group('files', ['old budget.txt', 'budget 1', 'budget 2', 'budget 3', 'budget 4'].map((t) => hit(t))), group('notes', [hit('Budget')]), group('tasks', [hit('Order paint')])])
    expect(titles(bestOf(kinds, 'budget', 4))).toEqual(['Budget', 'budget 1', 'budget 2', 'old budget.txt'])
    expect(titles(bestOf(kinds, 'zebra', 3))).toEqual(['old budget.txt', 'Budget', 'Order paint'])
  })

  it('adds later answers under the sections drawn, never into them', () => {
    const seen = new Set(['/x/a'])
    const first = under([], byKind([group('files', [hit('a'), hit('b'), hit('c'), hit('d')])]), seen, 2)
    expect(first.map((s) => [s.id, titles(s.items)])).toEqual([['files', ['b', 'c']]])
    const then = under(first, byKind([group('mail', [hit('m')]), group('files', [hit('a'), hit('b'), hit('c'), hit('d'), hit('e')])]), seen, 2)
    expect(then[0]).toBe(first[0])
    expect(then.slice(1).map((s) => [s.id, s.again, titles(s.items)])).toEqual([['mail', false, ['m']], ['files', true, ['e']]])
  })

  it('leaves out what is older than When, and what has no date', () => {
    const now = new Date().toISOString()
    expect(isSince(hit('a', { date: now }), sinceOf('week'))).toBe(true)
    expect(isSince(hit('a', { date: '2001-01-01T00:00:00Z' }), sinceOf('year'))).toBe(false)
    expect(isSince(hit('a'), sinceOf('week'))).toBe(false)
    expect(isSince(hit('a'), sinceOf(''))).toBe(true)
  })
})

describe('words', () => {
  it('marks every word, whatever its case and signs', () => {
    expect(marksOf('Budget (2027), budget', 'budget (2').marks).toEqual([[0, 6], [7, 9], [15, 21]])
    expect(marksOf('Budget', ' ').marks).toEqual([])
  })
  it('scores a name', () => {
    expect(['Budget.xlsx', 'Budget 2027', 'The budget', 'Rebudgeting', 'Minutes'].map((n) => nameScore(n, 'budget'))).toEqual([4, 3, 2, 1, 0])
  })
  it('starts a passage shortly before its first marked word', () => {
    const text = `${'word '.repeat(20)}budget here`
    const cut = near({ text, marks: [[100, 106]] })
    expect(cut.text.length).toBeLessThan(40)
    expect(cut.text.slice(...cut.marks[0])).toBe('budget')
  })
})
