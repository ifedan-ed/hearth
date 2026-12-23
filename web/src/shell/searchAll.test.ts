// The All view's groups: a few of each provider, more when it has more,
// a failing or empty provider left out, and the search page's addresses.
import { describe, expect, it, vi } from 'vitest'
import { Registry, type SearchContext, type SearchProvider, type SearchResult } from './modules'
import { groupHref, localGroups } from './searchAll'
import { allGroups } from '../screens/search/remotes'

const hit = (n: number): SearchResult => ({ href: `/x/${n}`, title: `Hit ${n}`, icon: 'file' })
const ctx = { user: { id: 1 }, apps: [], registry: new Registry([]) } as unknown as SearchContext

describe('searchAll', () => {
  it('cuts a local provider to its few and says there is more', () => {
    const p: SearchProvider = { id: 'settings', name: 'Settings', order: 1, few: 2, local: () => [hit(1), hit(2), hit(3)] }
    expect(localGroups([p], 'h', ctx)).toEqual([{ id: 'settings', name: 'Settings', items: [hit(1), hit(2)], more: true }])
  })

  it('asks each remote provider for its few and keeps its next as more', async () => {
    const asked: number[] = []
    const files: SearchProvider = { id: 'files', name: 'Files', order: 1, remote: async (_t, _c, ask) => { asked.push(ask.limit); return { items: [hit(1)], next: 'n' } } }
    const mail: SearchProvider = { id: 'mail', name: 'Mail', order: 2, few: 6, remote: async (_t, _c, ask) => { asked.push(ask.limit); return { items: [hit(2)] } } }
    const broken: SearchProvider = { id: 'notes', name: 'Notes', order: 3, remote: async () => { throw new Error('down') } }
    const none: SearchProvider = { id: 'deck', name: 'Deck', order: 4, remote: async () => ({ items: [] }) }
    const groups = await allGroups([files, mail, broken, none], 'h', ctx)
    expect(groups.map((g) => [g.id, g.more])).toEqual([['files', true], ['mail', false]])
    expect(asked).toEqual([8, 6])
  })

  it('keeps an empty group that has a note, and the note of one with results', async () => {
    const off: SearchProvider = { id: 'contents', name: 'In contents', order: 1, remote: async () => ({ items: [], note: 'Search in contents is off' }) }
    const behind: SearchProvider = { id: 'more', name: 'More', order: 2, remote: async () => ({ items: [hit(1)], note: 'Still indexing' }) }
    const none: SearchProvider = { id: 'deck', name: 'Deck', order: 3, remote: async () => ({ items: [] }) }
    expect(await allGroups([off, behind, none], 'h', ctx)).toEqual([
      { id: 'contents', name: 'In contents', items: [], more: false, note: 'Search in contents is off' },
      { id: 'more', name: 'More', items: [hit(1)], more: false, note: 'Still indexing' },
    ])
  })

  // Searching inside documents took two seconds on a full index, and the
  // box said "No results" until it answered, over files found by name.
  it('tells what has come at each answer, in the providers\' order', async () => {
    let answer = (_: { items: SearchResult[] }) => {}
    const contents: SearchProvider = { id: 'contents', name: 'In contents', order: 1, remote: () => new Promise((r) => { answer = r }) }
    const files: SearchProvider = { id: 'files', name: 'Files', order: 2, remote: async () => ({ items: [hit(1)] }) }
    const told: string[][] = []
    const all = allGroups([contents, files], 'h', ctx, (g) => told.push(g.map((x) => x.id)))
    await vi.waitFor(() => expect(told).toEqual([['files']]))
    answer({ items: [hit(2)] })
    expect((await all).map((g) => g.id)).toEqual(['contents', 'files'])
    expect(told).toEqual([['files'], ['contents', 'files']])
  })

  it('writes the search page address with the group', () => {
    expect(groupHref('a b&c')).toBe('/search?q=a%20b%26c')
    expect(groupHref('x', 'mail')).toBe('/search?q=x&group=mail')
  })
})
