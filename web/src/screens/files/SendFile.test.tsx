// Send on an open file: what its menu offers follows the person's apps and
// what they may do with the file, and what goes is saved first.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { takeFiles } from '../../lib/handover'
import { SendFile } from './SendFile'
import type { Item } from './fapi'

const had = vi.hoisted(() => ({ apps: [] as string[], byId: vi.fn(), navigate: vi.fn(), toast: vi.fn(), sent: vi.fn() }))
vi.mock('../../lib/boot', () => ({ currentBoot: () => ({ apps: had.apps.map((id) => ({ id })) }) }))
vi.mock('../../lib/router', () => ({ navigate: had.navigate }))
vi.mock('../../ui/ui', () => ({ toast: had.toast, Button: ({ icon: _, busy: __, ...rest }: Record<string, unknown>) => <button {...rest} /> }))
vi.mock('./fapi', async (real) => ({ ...await real<object>(), filesApi: { byId: had.byId } }))
vi.mock('../talk/SendToChat', () => ({ default: ({ items, fresh }: { items: Item[]; fresh?: () => Promise<Item> }) =>
  <p>chat for {items[0].name}<button onClick={() => void (fresh ? fresh() : Promise.resolve(items[0])).then((it) => had.sent(it.size), (e) => had.sent(e.message))}>Ben</button></p> }))

let root: Root
let host: HTMLElement
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  had.apps = ['talk', 'mail']
  had.byId.mockReset().mockResolvedValue({ id: 5, name: 'Report.docx' })
  had.navigate.mockReset()
  had.toast.mockReset()
  had.sent.mockReset()
  host = document.body.appendChild(document.createElement('div'))
  root = createRoot(host)
})
afterEach(() => {
  act(() => root.unmount())
  host.remove()
  takeFiles()
  vi.unstubAllGlobals()
})

const draw = (o: Partial<Parameters<typeof SendFile>[0]> = {}) => act(async () => root.render(<SendFile id={5} chat mail saved={async () => {}} {...o} />))
const button = () => host.querySelector('button')
const items = () => [...document.querySelectorAll<HTMLElement>('[role=menuitem]')]
const open = async () => {
  await act(async () => button()!.click())
  await vi.waitFor(() => expect(items().length).toBeGreaterThan(0))
}
const choose = (name: string) => act(async () => items().find((i) => i.textContent === name)!.click())

test('each entry is there only when its app is on and the file allows it', async () => {
  await draw()
  await open()
  expect(items().map((i) => i.textContent)).toEqual(['Send to a chat', 'Send by mail'])
  await draw({ chat: false })
  expect(items().map((i) => i.textContent)).toEqual(['Send by mail'])
  had.apps = ['talk']
  await draw()
  expect(items().map((i) => i.textContent)).toEqual(['Send to a chat'])
  await draw({ chat: false })
  expect(button()).toBeNull()
})

test('the file is saved before it goes to a mail', async () => {
  const order: string[] = []
  had.byId.mockImplementation(async () => { order.push('read'); return { id: 5, name: 'Report.docx' } })
  await draw({ saved: async () => { order.push('saved') } })
  await open()
  await choose('Send by mail')
  expect(order).toEqual(['saved', 'read'])
  expect(had.navigate).toHaveBeenCalledWith('/mail/compose')
  expect(takeFiles().item?.name).toBe('Report.docx')
})

test('and before it goes to a chat, over the open file', async () => {
  await draw()
  await open()
  await choose('Send to a chat')
  await vi.waitFor(() => expect(host.textContent).toContain('chat for Report.docx'))
  expect(had.navigate).not.toHaveBeenCalled()
})

test('not saved: nothing goes', async () => {
  await draw({ saved: async () => false })
  await open()
  await choose('Send by mail')
  await draw({ saved: async () => { throw new Error('The latest changes could not be saved') } })
  await open()
  await choose('Send by mail')
  expect(had.byId).not.toHaveBeenCalled()
  expect(had.navigate).not.toHaveBeenCalled()
  expect(had.toast.mock.calls).toEqual([['The latest changes could not be saved']])
  expect(button()!.textContent).toBe('Send')
})

test('a quiet save: the chats are listed at once, and the sending waits for it', async () => {
  const ben = () => act(async () => [...host.querySelectorAll('button')].find((b) => b.textContent === 'Ben')!.click())
  let finish = () => {}
  let fail = (_: Error) => {}
  const saved = vi.fn(() => new Promise<void>((ok, no) => { finish = ok; fail = no }))
  had.byId.mockResolvedValueOnce({ id: 5, name: 'Report.docx', size: 1 }).mockResolvedValue({ id: 5, name: 'Report.docx', size: 2 })
  await draw({ quiet: true, saved })
  await open()
  await choose('Send to a chat')
  await vi.waitFor(() => expect(host.textContent).toContain('chat for Report.docx'))
  expect(saved).toHaveBeenCalledTimes(1)
  await ben()
  expect(had.sent).not.toHaveBeenCalled()
  // Not saved: it says so, and nothing old goes. Tried again, it saves again.
  await act(async () => fail(new Error('not saved')))
  expect(had.sent.mock.calls).toEqual([['not saved']])
  await ben()
  expect(saved).toHaveBeenCalledTimes(2)
  await act(async () => finish())
  expect(had.sent.mock.calls).toEqual([['not saved'], [2]])
})

test('no connection is said in words', async () => {
  await draw({ quiet: true, saved: async () => { throw new TypeError('Load failed') } })
  had.byId.mockRejectedValue(new TypeError('Failed to fetch'))
  for (const way of ['Send to a chat', 'Send by mail']) {
    await open()
    await choose(way)
  }
  expect(had.toast.mock.calls).toEqual([['No connection'], ['No connection']])
})
