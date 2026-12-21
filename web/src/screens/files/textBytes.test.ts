import { expect, test, vi } from 'vitest'
import { readTextBytes } from './textBytes'

test('a reload accepts a new length up to the exact limit, with no length header', async () => {
  const res = new Response(new ReadableStream<Uint8Array>({
    start(c) {
      for (let i = 0; i < 7; i++) c.enqueue(new Uint8Array([i]))
      c.close()
    },
  }))
  expect(await readTextBytes(res, 7)).toEqual(new Uint8Array([0, 1, 2, 3, 4, 5, 6]))
  expect(await readTextBytes(new Response(''), 7)).toEqual(new Uint8Array())
})

test('a known oversized response is cancelled before reading the body', async () => {
  const cancel = vi.fn()
  const pull = vi.fn((c: ReadableStreamDefaultController<Uint8Array>) => c.close())
  const body = new ReadableStream<Uint8Array>({ pull, cancel }, { highWaterMark: 0 })
  expect(await readTextBytes(new Response(body, { headers: { 'Content-Length': '8' } }), 7)).toBe('large')
  expect(pull).not.toHaveBeenCalled()
  expect(cancel).toHaveBeenCalledOnce()
})

test('a compressed reload is bounded by the bytes received, never just the advertised size', async () => {
  const cancel = vi.fn()
  const body = new ReadableStream<Uint8Array>({
    start(c) {
      c.enqueue(new Uint8Array(4))
      c.enqueue(new Uint8Array(4))
    },
    cancel,
  })
  const res = new Response(body, { headers: { 'Content-Encoding': 'gzip', 'Content-Length': '3' } })
  expect(await readTextBytes(res, 7)).toBe('large')
  expect(cancel).toHaveBeenCalledOnce()
})
