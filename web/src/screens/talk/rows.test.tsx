// What a chat's rows and its field keep apart: the pictures of a grid, the
// pictures of two chats, and what was written in each chat.
import { act, createRef, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

const m = vi.hoisted(() => ({ call: vi.fn(() => new Promise(() => {})) }))
vi.mock('./crypt', () => ({ call: m.call, csrf: () => '', TalkCryptError: class extends Error {} }))

import { openSealed } from './media/Rich'
import type { Msg, Room } from './store'
import { Composer, MessageRow } from './Talk'

globalThis.IS_REACT_ACT_ENVIRONMENT = true
let root: Root
let box: HTMLElement
beforeEach(() => {
  document.body.innerHTML = '<div></div>'
  box = document.querySelector('div')!
  root = createRoot(box)
})
afterEach(() => act(() => root.unmount()))
const draw = (el: ReactNode) => act(async () => root.render(el))

it('acts on the picture of a grid that was pressed', async () => {
  const at = '2026-12-28T10:00:00Z'
  const pic = (seq: number): Msg => ({ seq, sender: 2, at, kind: 1, client: `c${seq}`, text: '', ok: true, rich: { pic: { id: seq, key: 'k', mime: 'image/png', w: 10, h: 10, name: `p${seq}.png` } } }) as Msg
  const setActive = vi.fn()
  const onQuote = vi.fn()
  const row = (gridActive: number) => (
    <MessageRow m={pic(1)} grid={[pic(2), pic(3)]} mine={false} first day={null} name="Ben" me={1} room={1} active={gridActive} setActive={setActive} onMore={() => {}} onQuote={onQuote} />
  )
  await draw(row(0))
  await vi.waitFor(() => expect(box.querySelectorAll('.talk-grid-cell')).toHaveLength(3))
  const third = box.querySelectorAll('.talk-grid-cell')[2]
  await act(async () => third.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true })))
  await act(async () => third.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true })))
  expect(setActive.mock.calls).toEqual([[3]])
  await draw(row(3))
  await vi.waitFor(() => expect(third.querySelector('[aria-label="Reply"]')).not.toBeNull())
  expect(box.querySelectorAll('[role=toolbar]')).toHaveLength(1)
  await act(async () => third.querySelector<HTMLElement>('[aria-label="Reply"]')!.click())
  expect(onQuote.mock.calls[0][0].seq).toBe(3)
})

it('does not show the picture of one chat in another whose number is the same', () => {
  m.call.mockClear()
  const p = { id: 5, key: 'k', mime: 'image/png' }
  void openSealed(1, p)
  void openSealed(-2, p)
  void openSealed(1, p)
  expect(m.call.mock.calls.map((c: unknown[]) => (c[1] as { room: number }).room)).toEqual([1, -2])
})

it('keeps what was written in each chat while another is open', async () => {
  const field = createRef<HTMLTextAreaElement>()
  const chat = (id: number) => <Composer key={id} room={{ id } as Room} field={field} copilot={false} onEmoji={() => {}} />
  await draw(chat(1))
  field.current!.value = 'half a thought'
  await draw(chat(2))
  expect(field.current!.value).toBe('')
  await draw(null)
  await draw(chat(1))
  expect(field.current!.value).toBe('half a thought')
  expect(box.querySelector<HTMLButtonElement>('[aria-label="Send"]')!.disabled).toBe(false)
  field.current!.value = ''
  await draw(chat(2))
  await draw(chat(1))
  expect(field.current!.value).toBe('')
})
