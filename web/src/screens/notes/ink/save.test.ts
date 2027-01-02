// The file service replaces a drawing only at its quoted version.
// The browser test exercises a real conflict. These cases cover the
// bounded retries and the reads that must never turn into writes.
import { afterEach, expect, it, vi } from 'vitest'
import { emptyInk, readInk, toSVG, writeInk, type Stroke } from '../ink'

afterEach(() => vi.unstubAllGlobals())

const stroke = (id: string): Stroke => ({ id, c: '#1d1d1f', s: 3, p: [[10, 10, 0.6], [20, 20, 0.7]] })
const mine = { ...emptyInk(), strokes: [stroke('mine'), stroke('erased-elsewhere')] }
const save = () => writeInk('/Sketch.ink.svg', mine, new Set(['mine']), new Set(['removed']))
const file = (ids: string[], version: string) => new Response(toSVG({ ...emptyInk(), strokes: ids.map(stroke) }), { headers: { ETag: version } })

it('reapplies only this change when the saved version moves', async () => {
  const versions: string[] = []
  vi.stubGlobal('fetch', async (_: string, init: RequestInit) => {
    if (init.method !== 'PUT') return versions.length ? file(['removed', 'new'], '"second"') : file(['removed', 'erased-elsewhere'], '"first"')
    versions.push(new Headers(init.headers).get('If-Match')!)
    return new Response('{"etag":"saved"}', { status: versions.length === 1 ? 412 : 200 })
  })
  const { ink: merged, etag } = await save()
  expect(etag).toBe('saved')
  expect(versions).toEqual(['"first"', '"second"'])
  expect(merged.strokes.map(s => s.id)).toEqual(['new', 'mine'])
})

// The live proxy compresses the drawing and marks its tag weak; it is the
// same version, so the save is made against the strong tag.
it('saves through a compressing proxy\'s weak tag', async () => {
  const sent: string[] = []
  vi.stubGlobal('fetch', async (_: string, init: RequestInit) => {
    if (init.method !== 'PUT') return file([], 'W/"v"')
    sent.push(new Headers(init.headers).get('If-Match')!)
    return new Response('{"etag":"saved"}')
  })
  expect((await save()).etag).toBe('saved')
  expect(sent).toEqual(['"v"'])
})

it('keeps the previous drawing after an interrupted refresh', async () => {
  vi.stubGlobal('fetch', vi.fn().mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce(new Response('', { status: 503 })))
  expect(await readInk('/Sketch.ink.svg', mine)).toBe(mine)
  expect(await readInk('/Sketch.ink.svg', mine)).toBe(mine)
})

it('does not show a drawing that could not be read as an empty one', async () => {
  vi.stubGlobal('fetch', vi.fn().mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce(new Response('', { status: 503 })))
  expect(await readInk('/Sketch.ink.svg')).toBeNull()
  expect(await readInk('/Sketch.ink.svg')).toBeNull()
})

const failures: [string, () => Response][] = [
  ['missing', () => new Response('', { status: 404 })],
  ['unavailable', () => new Response('', { status: 503 })],
  ['unversioned', () => new Response(toSVG(emptyInk()))],
  ['wildcard', () => file([], '"*"')],
  ['duplicate stroke', () => file(['a', 'a'], '"v"')],
  ['unidentified stroke', () => file([''], '"v"')],
  ['incomplete', () => new Response('<svg/>', { headers: { ETag: '"v"' } })],
  ['damaged stroke', () => new Response(toSVG(mine).replace('[10,10,0.6]', '[10,10,null]'), { headers: { ETag: '"v"' } })],
]
it.each(failures)('leaves a %s drawing alone', async (_, result) => {
  const fetch = vi.fn(result)
  vi.stubGlobal('fetch', fetch)
  await expect(save()).rejects.toThrow('could not be read')
  expect(fetch).toHaveBeenCalledTimes(1)
})

it.each([[412, 3], [423, 1], [503, 1]])('stops after %i with a bounded number of writes', async (status, attempts) => {
  let writes = 0
  vi.stubGlobal('fetch', async (_: string, init: RequestInit) => {
    if (init.method !== 'PUT') return file([], '"v"')
    writes++
    return new Response('{}', { status })
  })
  await expect(save()).rejects.toMatchObject({ status })
  expect(writes).toBe(attempts)
})
