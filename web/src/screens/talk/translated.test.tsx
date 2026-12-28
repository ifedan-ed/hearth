// Numbers that change while the browser translates the page: Google's way
// puts each text in <font><font>, and what React writes must still show.
import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it } from 'vitest'
import { ScheduledBar } from './bars'
import { CallLine } from './call/lines'
import Reactions from './Reactions'
import type { Call, Msg } from './store'
import { MessageRow } from './Talk'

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

function translate() {
  const texts: Text[] = []
  const walk = document.createTreeWalker(box, NodeFilter.SHOW_TEXT)
  while (walk.nextNode()) texts.push(walk.currentNode as Text)
  for (const t of texts) {
    const outer = document.createElement('font')
    const inner = document.createElement('font')
    inner.textContent = t.data
    outer.append(inner)
    t.replaceWith(outer)
  }
}

const at = '2026-12-28T10:00:00Z'
const msg = (replies: number): Msg => ({ seq: 1, sender: 2, at, kind: 1, client: 'aa', text: 'Hello', ok: true, thread: { replies, lastAt: at, unread: replies } })
const row = (replies: number) => (
  <MessageRow m={msg(replies)} mine={false} first day={null} name="Ben" me={1} room={1} active={false} setActive={() => {}} onMore={() => {}} onThread={() => {}} />
)
const call = (endedAt?: string) => ({ id: 1, room: 1, startSeq: 1, keySeq: 1, startedBy: 2, video: false, startedAt: at, answeredAt: at, endedAt, people: [], joined: [1, 2] }) as Call
const line = (c: Call) => <CallLine m={{ ...msg(0), notice: 'call' }} call={c} mine={false} me={1} />

it('counts replies, and those not read', async () => {
  await draw(row(1))
  const chip = () => box.querySelector('.talk-thread-chip')!.textContent
  expect(chip()).toBe('1 reply1')
  translate()
  await draw(row(2))
  expect(chip()).toBe('2 replies2')
})

it('counts reactions', async () => {
  const some = (users: number[]) => <Reactions room={1} seq={1} viewer={1} reactions={[{ emoji: '👍', users }]} />
  await draw(some([2]))
  translate()
  await draw(some([2, 3]))
  expect(box.textContent).toBe('👍2')
})

it('counts messages to be sent later, and says how a call ended', async () => {
  await draw(<ScheduledBar n={1} onClick={() => {}} />)
  translate()
  await draw(<ScheduledBar n={2} onClick={() => {}} />)
  expect(box.textContent).toBe('2 scheduled messages')
  await draw(line(call()))
  translate()
  await draw(line(call('2026-12-28T10:01:00Z')))
  expect(box.textContent).toContain('Call, 1 min')
})
