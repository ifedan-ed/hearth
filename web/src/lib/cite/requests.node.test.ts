// @vitest-environment node
// The editor asks to format a citation with the real local CSL files.
// Delays and errors here affect only this test's fetch, never a provider.
import { readFileSync } from 'node:fs'
import { afterEach, expect, test, vi } from 'vitest'
import { genbank } from './fixtures'

const doc = [{ citationID: 'a', citationItems: [{ key: 'g', itemData: genbank }] }]
const nlm = 'http://www.zotero.org/styles/nlm-citation-sequence'
const file = '/csl/styles/nlm-citation-sequence.csl'
const aliases = '/csl/styles/renamed.json'
const index = '/csl/styles/index.json'
const english = '/csl/locales/locales-en-US.xml'

function reply(path: string) {
  return new Response(readFileSync(new URL('../../../public' + path, import.meta.url), 'utf8'))
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.resetModules()
})

test('loads the locale alongside the index and reads old names only for a renamed style', async () => {
  const calls: string[] = []
  let resume!: () => void
  const pause = new Promise<void>((done) => { resume = done })
  vi.stubGlobal('fetch', async (path: string) => {
    calls.push(path)
    if (path === index) await pause
    return reply(path)
  })
  const { format, resolveStyle } = await import('./engine')
  const work = format(nlm, doc, true)
  const before = [...calls]
  resume()
  expect((await work).citations[0].plain).toBe('(1)')
  expect(before).toContain(english)
  expect(calls).not.toContain(aliases)
  expect((await resolveStyle('http://www.zotero.org/styles/vancouver'))?.id).toBe(nlm)
  expect(calls.filter((p) => p === aliases)).toHaveLength(1)
  await format(nlm, doc, true)
  expect(calls.filter((p) => p === file)).toHaveLength(1)
  expect(calls.filter((p) => p === english)).toHaveLength(1)
})

test.each([index, file, english, aliases])('a lost %s can be retried without reloading the document', async (failed) => {
  let n = 0
  vi.stubGlobal('fetch', async (path: string) => {
    if (path === failed && ++n === 1) return new Response('Unavailable', { status: 503 })
    return reply(path)
  })
  const { format } = await import('./engine')
  const style = failed === aliases ? 'http://www.zotero.org/styles/vancouver' : nlm
  await expect(format(style, doc, true)).rejects.toThrow()
  const result = await format(style, doc, true)
  expect(result.citations[0].plain).toBe('(1)')
  expect(result.bibliography?.plain).toContain('GenBank.')
  expect(n).toBe(2)
})
