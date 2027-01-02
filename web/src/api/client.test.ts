// What people read when a request failed: the server's words, or some of
// the app's own when the answer had none.
import { afterEach, expect, it, vi } from 'vitest'
import { api, wordsOf } from './client'

afterEach(() => vi.unstubAllGlobals())

const failing = async (answer: () => Promise<Response>) => {
  vi.stubGlobal('fetch', answer)
  return wordsOf(await api('GET', '/x').catch((e: unknown) => e))
}

it('says the server\'s words', async () => {
  expect(await failing(async () => new Response('{"code":"taken","message":"Already taken"}', { status: 409 }))).toBe('Already taken')
})

it('has words for an answer without any (a proxy)', async () => {
  expect(await failing(async () => new Response('', { status: 502 }))).toBe('Hearth is not answering')
  expect(await failing(async () => new Response('<html>', { status: 413 }))).toBe('Something went wrong')
})

it('says a lost connection', async () => {
  expect(await failing(async () => { throw new TypeError('Failed to fetch') })).toBe('No connection')
  expect(wordsOf(new TypeError('x is not a function'))).toBe('Something went wrong')
})

it('does not take an answer cut off on its way for an empty one', async () => {
  expect(await failing(async () => new Response('{"files":[{"na', { status: 200 }))).toBe('Something went wrong')
})

it('takes an answer without a word for what it is (Vaultwarden gives them)', async () => {
  vi.stubGlobal('fetch', async () => new Response('', { status: 200 }))
  expect(await api('PUT', '/x')).toEqual({})
})
