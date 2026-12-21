// Exercise the real Citations bridge and References client together.
// Mock only HTTP so an accidental full list or a second call is visible.
import { beforeEach, expect, test, vi } from 'vitest'

const request = vi.hoisted(() => vi.fn())
vi.mock('../../../api/client', () => ({ api: request }))

import { handle } from './references'

const io = { part: () => {}, signal: new AbortController().signal, file: 1 }
const options = { signal: io.signal }
beforeEach(() => { request.mockReset() })

test('the tree is one request for every readable library and its collections', async () => {
  request.mockResolvedValueOnce({ libraries: [
    { id: 5, name: 'My library', can: 'delete', items: 120, collections: [{ id: 11, name: 'Malaria', items: 2 }, { id: 12, parent: 11, name: 'Children', items: 1 }] },
    { id: 9, name: 'Lab', team: 3, can: 'read', items: 0, collections: [] },
  ] })
  expect(await handle('tree', {}, io)).toEqual([
    { id: 5, name: 'My library', team: 0, can: 'delete', items: 120, collections: [{ id: 11, parent: 0, name: 'Malaria', items: 2 }, { id: 12, parent: 11, name: 'Children', items: 1 }] },
    { id: 9, name: 'Lab', team: 3, can: 'read', items: 0, collections: [] },
  ])
  expect(request).toHaveBeenCalledTimes(1)
  expect(request).toHaveBeenCalledWith('GET', '/references/tree', undefined, options)
})

test('only the requested page is fetched, with fresh counts and current access on Show more', async () => {
  const first = { total: 10000, items: Array.from({ length: 50 }, (_, i) => ({ id: 10000 - i })) }
  const next = { total: 51, items: [{ id: 12, title: 'Edited' }] }
  request.mockResolvedValueOnce(first).mockResolvedValueOnce(next).mockRejectedValueOnce(new Error('Library not found'))
  expect(await handle('items', { library: 5 }, io)).toEqual(first)
  expect(request).toHaveBeenLastCalledWith('GET', '/references/libraries/5/page?offset=0&limit=50', undefined, options)
  expect(await handle('items', { library: 5, offset: 50 }, io)).toEqual(next)
  expect(request).toHaveBeenLastCalledWith('GET', '/references/libraries/5/page?offset=50&limit=50', undefined, options)
  await expect(handle('items', { library: 5, offset: 50 }, io)).rejects.toThrow('Library not found')
  expect(request).toHaveBeenCalledTimes(3)
})

test('a collection includes its children and takes precedence over unfiled, preserving phrases and quick search', async () => {
  request.mockResolvedValue({ items: [], total: 0 })
  await handle('items', { library: 5, collection: 11, unfiled: true, q: ' "A & B" ', quick: true }, io)
  expect(request).toHaveBeenLastCalledWith('GET', '/references/libraries/5/page?offset=0&limit=50&collection=11&q=%22A+%26+B%22&quick=true', undefined, options)
  await handle('items', { library: 5, unfiled: true, offset: -3, limit: 1000 }, io)
  expect(request).toHaveBeenLastCalledWith('GET', '/references/libraries/5/page?offset=0&limit=100&unfiled=true', undefined, options)
  await expect(handle('items', {}, io)).rejects.toThrow('No library')
  await expect(handle('items', { library: 5, collection: -4 }, io)).rejects.toThrow('No collection')
  expect(request).toHaveBeenCalledTimes(2)
})

const record = { id: 200, uri: 'u200', csl: { id: 'key', type: 'article-journal', title: 'Saved title' } }
const paper = { pmid: '123', id: 200, exists: true }

test('ranked search and resolution preserve complete citation data', async () => {
  request.mockResolvedValueOnce({ items: [record] }).mockResolvedValueOnce({ records: { 200: record } })
  expect(await handle('search', { q: 'ABC', quick: true }, io)).toEqual([record])
  expect(request).toHaveBeenLastCalledWith('GET', '/references/search?q=ABC&limit=20&quick=true', undefined, options)
  expect(await handle('resolveIds', { ids: [200, 'x', -1, 4] }, io)).toEqual({ 200: record })
  expect(request).toHaveBeenLastCalledWith('POST', '/references/resolve', { ids: [200, 4] }, options)
})

test('details still open by id with all authors and the abstract', async () => {
  request.mockResolvedValueOnce({ id: 200, library: 5, collections: [11], csl: { title: 'Paper', author: [{ literal: 'Group' }], abstract: 'Results', DOI: '10.1234/abc' } })
  expect(await handle('record', { id: 200 }, io)).toMatchObject({ title: 'Paper', authors: ['Group'], abstract: 'Results', doi: '10.1234/abc', collections: [11] })
  expect(request).toHaveBeenCalledWith('GET', '/references/items/200', undefined, options)
})

test('a PubMed add returns the saved citation with no extra request, including an existing paper', async () => {
  request.mockResolvedValueOnce({ papers: [paper], records: { 200: record } })
  expect(await handle('addPubMed', { pmids: ['123'], library: 9, collection: 44 }, io)).toEqual([{ pmid: '123', ...record }])
  expect(request).toHaveBeenCalledWith('POST', '/references/libraries/9/pubmed?cite=true', { pmids: ['123'], collection: 44 })
  expect(request).toHaveBeenCalledTimes(1)
  await expect(handle('addPubMed', { pmids: [] }, io)).rejects.toThrow('No paper')
})

test('the fallback library is looked up for the current account each time', async () => {
  for (const id of [5, 15]) {
    request.mockResolvedValueOnce({ libraries: [{ id }] }).mockResolvedValueOnce({ papers: [] })
    expect(await handle('addPubMed', { pmids: ['7'] }, io)).toEqual([])
    expect(request).toHaveBeenLastCalledWith('POST', `/references/libraries/${id}/pubmed?cite=true`, { pmids: ['7'], collection: undefined })
  }
  expect(request).toHaveBeenCalledTimes(4)
})

test('a missing citation retries just the read and a failure reports the successful save', async () => {
  const add = () => handle('addPubMed', { library: 5, pmids: ['123'] }, io)
  request.mockResolvedValueOnce({ papers: [paper] }).mockResolvedValueOnce({ records: { 200: record } })
  expect(await add()).toEqual([{ pmid: '123', ...record }])
  expect(request).toHaveBeenLastCalledWith('POST', '/references/resolve', { ids: [200] }, options)
  request.mockResolvedValueOnce({ papers: [paper] }).mockRejectedValueOnce(new Error('offline'))
  await expect(add()).rejects.toThrow('in your library')
  request.mockResolvedValueOnce({ papers: [paper] }).mockResolvedValueOnce({ records: {} })
  await expect(add()).rejects.toThrow('no longer available')
  expect(request).toHaveBeenCalledTimes(6)
})

test('abstracts are read by PMID, anything else left out', async () => {
  request.mockResolvedValueOnce({ abstracts: { 11: 'Abstract of 11', 22: 'Abstract of 22' } })
  expect(await handle('abstracts', { pmids: ['11', 'x; drop', '22'] }, io)).toEqual({ 11: 'Abstract of 11', 22: 'Abstract of 22' })
  expect(request).toHaveBeenCalledWith('GET', '/references/pubmed/abstracts?pmids=11,22', undefined, options)
  expect(await handle('abstracts', { pmids: [] }, io)).toEqual({})
  expect(request).toHaveBeenCalledTimes(1)
})

test('cancelling an outdated read reaches the fetch in progress', async () => {
  const cancel = new AbortController()
  request.mockImplementationOnce((_method, _url, _body, { signal }) => new Promise((_resolve, reject) => {
    signal.addEventListener('abort', () => reject(new Error('Cancelled')), { once: true })
  }))
  const pending = handle('pubmed', { q: 'first' }, { ...io, signal: cancel.signal })
  expect(request).toHaveBeenLastCalledWith('GET', '/references/pubmed?q=first&limit=15', undefined, { signal: cancel.signal })
  cancel.abort()
  await expect(pending).rejects.toThrow('Cancelled')
})
