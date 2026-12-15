// The Citations tab's browsing: the libraries with their collections in
// one answer, and a library's records a page at a time, read once per
// scope.
import { beforeEach, expect, test, vi } from 'vitest'

const rows = Array.from({ length: 120 }, (_, i) => ({ id: i + 1, title: 'Paper ' + (i + 1), authors: 'Okello', year: 2020, container: 'J', key: 'k', type: 'article-journal', added: '' }))
vi.mock('../../references/rapi', () => ({
  rapi: {
    libraries: vi.fn(async () => [{ id: 5, name: 'My library', can: 'delete', items: 120 }, { id: 9, name: 'Lab', team: 3, can: 'read', items: 0 }]),
    view: vi.fn(async (lib: number) => ({ can: 'read', tags: [], collections: lib === 5 ? [{ id: 11, name: 'Malaria', items: 2 }, { id: 12, parent: 11, name: 'Children', items: 1 }] : [] })),
    items: vi.fn(async () => rows),
    addPubMed: vi.fn(async (_lib: number, pmids: string[]) => pmids.map((pmid, i) => ({ pmid, id: 200 + i }))),
    abstracts: vi.fn(async (pmids: string[]) => Object.fromEntries(pmids.map((p) => [p, 'Abstract of ' + p]))),
    resolve: vi.fn(async (ids: number[]) => Object.fromEntries(ids.map((id) => [String(id), { id, uri: 'u' + id, csl: { id: 'u' + id, type: 'article-journal' } }]))),
  },
}))

import { rapi } from '../../references/rapi'
import { handle } from './references'

const io = { part: () => {}, signal: new AbortController().signal, file: 1 }
beforeEach(() => vi.mocked(rapi.items).mockClear())

test('the tree is every readable library with its collections, a team library too', async () => {
  const t = (await handle('tree', {}, io)) as { id: number; team: number; collections: { id: number; parent: number }[] }[]
  expect(t.map((l) => [l.id, l.team])).toEqual([[5, 0], [9, 3]])
  expect(t[0].collections).toEqual([{ id: 11, parent: 0, name: 'Malaria', items: 2 }, { id: 12, parent: 11, name: 'Children', items: 1 }])
  expect(t[1].collections).toEqual([])
})

test('items come a page at a time; later pages of one scope are not read again', async () => {
  const p1 = (await handle('items', { library: 5, offset: 0, limit: 50 }, io)) as { total: number; items: { id: number }[] }
  expect(p1.total).toBe(120)
  expect(p1.items.map((r) => r.id)).toEqual(rows.slice(0, 50).map((r) => r.id))
  const p3 = (await handle('items', { library: 5, offset: 100, limit: 50 }, io)) as { items: { id: number }[] }
  expect(p3.items).toHaveLength(20)
  expect(rapi.items).toHaveBeenCalledTimes(1)
  expect(rapi.items).toHaveBeenCalledWith(5, { unfiled: false, q: '', quick: false })
})

test('a collection takes in those under it; words search there', async () => {
  await handle('items', { library: 5, collection: 11, q: ' okello ' }, io)
  expect(rapi.items).toHaveBeenCalledWith(5, { collections: [11], deep: true, q: 'okello', quick: false })
  await handle('items', { library: 5, unfiled: true }, io)
  expect(rapi.items).toHaveBeenLastCalledWith(5, { unfiled: true, q: '', quick: false })
})

test('a page never exceeds 100 rows, and a library must be named', async () => {
  const p = (await handle('items', { library: 5, limit: 1000 }, io)) as { items: unknown[] }
  expect(p.items).toHaveLength(100)
  await expect(handle('items', {}, io)).rejects.toThrow('No library')
})

test('records picked from a list are resolved by id for citing', async () => {
  const r = (await handle('resolveIds', { ids: [3, 'x', -1, 4] }, io)) as Record<string, { uri: string }>
  expect(Object.keys(r)).toEqual(['3', '4'])
  expect(rapi.resolve).toHaveBeenCalledWith([3, 4])
})

test('a PubMed paper is saved into the collection the panel is in, or the own library', async () => {
  const a = (await handle('addPubMed', { pmids: ['123'], library: 9, collection: 44 }, io)) as { pmid: string; uri: string }[]
  expect(rapi.addPubMed).toHaveBeenLastCalledWith(9, ['123'], 44)
  expect(a).toEqual([{ pmid: '123', id: 200, uri: 'u200', csl: { id: 'u200', type: 'article-journal' } }])
  await handle('addPubMed', { pmids: ['7'] }, io)
  expect(rapi.addPubMed).toHaveBeenLastCalledWith(5, ['7'], undefined)
  await expect(handle('addPubMed', { pmids: [] }, io)).rejects.toThrow('No paper')
})

test('abstracts are read by PMID, anything else left out', async () => {
  expect(await handle('abstracts', { pmids: ['11', 'x; drop', '22'] }, io)).toEqual({ 11: 'Abstract of 11', 22: 'Abstract of 22' })
  expect(rapi.abstracts).toHaveBeenLastCalledWith(['11', '22'])
  expect(await handle('abstracts', { pmids: [] }, io)).toEqual({})
})
