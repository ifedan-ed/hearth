// The thread as drawn, with a stand-in API: older turns that cannot be
// fetched are not asked for again until the person scrolls, and not at
// all while the thread is out of sight; an edited question the server
// refuses keeps its new words in its box.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { ApiError } from '../../api/client'
import type { Chat } from './capi'

const older = vi.hoisted(() => vi.fn())
vi.mock('./capi', () => ({
  capi: { chat: (_id: number, w: { before?: number }) => w.before ? older() : Promise.resolve(chat) },
  streamTurn: () => Promise.reject(new ApiError(429, 'limit', 'No questions left today')),
}))
vi.mock('../../lib/events', () => ({ on: () => () => {}, onCatchUp: () => () => {} }))

const chat: Chat = {
  id: 7, title: 'T', pinned: false, archived: false, createdAt: 'x', updatedAt: 'x', sources: [], more: true, busy: false,
  items: [{ kind: 'user', id: '5', text: 'the old words' }, { kind: 'answer', id: '6', text: 'an answer', run: 50 }] as Chat['items'],
  turns: [{ message: 5, run: 50, versions: [5], attachments: [], runs: [{ id: 50, prompt: 5, model: 'standin', state: 'done', steps: 1, tokensIn: 1, tokensOut: 1, createdAt: '' }] }],
}

const { ChatStore } = await import('./store')
const { ThreadView } = await import('./Thread')

let host: HTMLElement
let root: Root
let height = 500
const settle = () => act(async () => { await new Promise((r) => setTimeout(r, 50)) })

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  vi.spyOn(Element.prototype, 'clientHeight', 'get').mockImplementation(() => height)
  older.mockReset().mockImplementation(async () => { throw new ApiError(503, 'away', 'Not now') })
  host = document.body.appendChild(document.createElement('div'))
  root = createRoot(host)
})
afterEach(() => {
  act(() => root.unmount())
  host.remove()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

async function show() {
  const store = new ChatStore()
  const actions = { resend: (_key: number, text: string) => store.send({ text, edit: 0 }), again() {}, show() {}, branchFrom() {}, saveAs() {}, decide() {}, cont() {} }
  await act(async () => { root.render(<ThreadView store={store} actions={actions} />) })
  await act(async () => { await store.open(7) })
  await settle()
  return store
}

test('older turns that cannot be fetched wait for the next scroll', async () => {
  height = 500
  await show()
  expect(older).toHaveBeenCalledTimes(1)
  host.querySelector('.cp-scroll')!.dispatchEvent(new Event('scroll'))
  await settle()
  expect(older).toHaveBeenCalledTimes(2)
})

test('a thread out of sight fetches nothing', async () => {
  height = 0
  await show()
  expect(older).not.toHaveBeenCalled()
})

test('an edited question that is refused keeps its words', async () => {
  height = 500
  await show()
  const box = () => host.querySelector<HTMLTextAreaElement>('textarea[aria-label="Edit question"]')
  await act(async () => { host.querySelector<HTMLButtonElement>('button[aria-label="Edit"]')!.click() })
  await vi.waitFor(async () => { await settle(); expect(box()).not.toBeNull() })
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(box(), 'the new words')
    box()!.dispatchEvent(new Event('input', { bubbles: true }))
  })
  await act(async () => { [...host.querySelectorAll('button')].find((b) => b.textContent === 'Send')!.click() })
  await settle()
  expect(host.textContent).toContain('No questions left today')
  expect(box()?.value).toBe('the new words')
  // Cancel puts the question back as it was.
  await act(async () => { [...host.querySelectorAll('button')].find((b) => b.textContent === 'Cancel')!.click() })
  expect(host.querySelector('.cp-bubble')?.textContent).toBe('the old words')
})
