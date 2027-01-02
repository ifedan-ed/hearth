// A score sheet closed and opened again while the server cannot be
// reached: what was filled in is shown, and the next mark adds to it.
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { Draft } from './sheet'

const server = { online: true, sheet: { marks: {}, notes: '', done: false } as Draft }
vi.mock('../../api/client', async (real) => ({
  ...(await real<object>()),
  api: async (method: string, _: string, body?: Draft) => {
    if (!server.online) throw new TypeError('Failed to fetch')
    if (method === 'PUT') server.sheet = body!
    return { ...server.sheet, file: false, closed: false, criteria: [{ id: 1, name: 'Communication' }, { id: 2, name: 'Teamwork' }], others: [] }
  },
}))
vi.mock('../../lib/media', () => ({ usePhone: () => false }))
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
const { default: Sheet } = await import('./Sheet')

beforeEach(() => void vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

const wait = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms) })

async function opened() {
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  await act(async () => root.render(<Sheet base="/interviews/1" item={{ applicant: 7, with: ['Lucas Meyer'] }} call onClose={() => {}} />))
  const press = (criterion: string, mark: number) => act(async () => {
    const group = [...host.querySelectorAll('fieldset')].find((f) => f.querySelector('legend')!.textContent === criterion)!
    ;[...group.querySelectorAll('button')].find((b) => b.textContent === String(mark))!.click()
  })
  return { host, press, close: () => act(async () => { root.unmount(); host.remove() }) }
}

it('keeps the marks and notes of a sheet reopened offline', async () => {
  server.sheet = { marks: { 1: 4 }, notes: 'Kind.', done: false }
  const first = await opened()
  server.online = false
  await first.press('Communication', 5)
  await first.close()
  const again = await opened()
  await wait(1000)
  expect(again.host.querySelector('fieldset')).toBeNull()
  server.online = true
  await wait(4000)
  expect(again.host.querySelector('textarea')!.value).toBe('Kind.')
  await again.press('Teamwork', 3)
  await wait(1000)
  expect(server.sheet).toEqual({ marks: { 1: 5, 2: 3 }, notes: 'Kind.', done: false })
  await again.close()
})
