// The preview's clock (preview.ts): a compile is stopped after TIME_LIMIT,
// but the compiler's own download is not counted.
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Request } from './protocol'
import { Previewer, TIME_LIMIT, type Compiled } from './preview'

vi.mock('./compiler.worker.ts?worker&url', () => ({ default: '/worker.js' }))

type Sent = Request & { id: number }
class FakeWorker {
  static last: FakeWorker
  onmessage: ((e: { data: unknown }) => void) | null = null
  sent: Sent[] = []
  ended = false
  constructor() { FakeWorker.last = this }
  postMessage(m: Sent) { this.sent.push(m) }
  terminate() { this.ended = true }
  answer(kind: Sent['kind'], res: unknown) {
    this.onmessage!({ data: { id: this.sent.find((m) => m.kind === kind)!.id, ok: true, res } })
  }
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.stubGlobal('Worker', FakeWorker)
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const source = { prefix: '/x?path=', folder: '/' }

test('a slow download of the compiler is waited for', async () => {
  const out: Compiled[] = []
  const p = new Previewer('a.typ', source, (c) => out.push(c))
  p.update('= Hi')
  await vi.advanceTimersByTimeAsync(TIME_LIMIT * 3)
  expect(FakeWorker.last.ended).toBe(false)
  FakeWorker.last.answer('source', { kind: 'ok' })
  FakeWorker.last.answer('compile', { kind: 'compiled', seq: 1, ok: true, pages: [{ w: 1, h: 1 }], diagnostics: [], ms: 1, memory: 0 })
  await vi.advanceTimersByTimeAsync(0)
  expect(out.at(-1)!.pages).toHaveLength(1)
  await vi.advanceTimersByTimeAsync(TIME_LIMIT * 2)
  expect(out).toHaveLength(1)
  p.close()
})

test('a compile that does not end is stopped', async () => {
  const out: Compiled[] = []
  const p = new Previewer('a.typ', source, (c) => out.push(c))
  p.update('#while true {}')
  FakeWorker.last.answer('source', { kind: 'ok' })
  await vi.advanceTimersByTimeAsync(TIME_LIMIT + 10)
  expect(FakeWorker.last.ended).toBe(true)
  expect(out.at(-1)!.stopped).toContain('took longer')
})

test('a compiler that did not start is said, and the next change starts another', async () => {
  const out: Compiled[] = []
  const p = new Previewer('a.typ', source, (c) => out.push(c))
  p.update('= Hi')
  const first = FakeWorker.last
  for (const m of first.sent) first.onmessage!({ data: { id: m.id, ok: false, error: 'Failed to fetch' } })
  await vi.advanceTimersByTimeAsync(0)
  expect(out.at(-1)!.stopped).toBeTruthy()
  expect(first.ended).toBe(true)
  p.update('= Hi there')
  expect(FakeWorker.last).not.toBe(first)
  p.close()
})

test('a closed preview starts no worker again', async () => {
  const out: Compiled[] = []
  const p = new Previewer('a.typ', source, (c) => out.push(c))
  p.update('one')
  const first = FakeWorker.last
  p.update('two')
  p.close()
  await vi.advanceTimersByTimeAsync(0)
  void p.textmap()
  await vi.advanceTimersByTimeAsync(0)
  expect(FakeWorker.last).toBe(first)
  expect(out).toHaveLength(0)
})
