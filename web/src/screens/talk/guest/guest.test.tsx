// A guest's page against a small stand-in of the server.
import { act, createElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ApiError } from '../../../api/client'
import { plainSeal } from '../plain'

const m = vi.hoisted(() => ({ api: vi.fn() }))
vi.mock('../../../api/client', async (real) => ({ ...await real<object>(), api: m.api }))
import Guest from './Guest'

globalThis.IS_REACT_ACT_ENVIRONMENT = true
let root: Root
const b64 = (b: Uint8Array) => btoa(String.fromCharCode(...b))
const wire = (seq: number, text: string, kind = 1, ref = 0) => ({
  seq, sender: 2, kind, ref, at: '2027-01-02T10:00:00Z', body: b64(plainSeal({ room: 1, sender: 2, kind, ref, client: new Uint8Array(16) }, { v: 1, text })),
})
const people: Record<string, string> = {}
const sent: { text: string; client: string }[] = []
let lost = false
const shown = () => [...document.querySelectorAll('.tg-text')].map((x) => x.textContent)
const draw = () => act(async () => root.render(createElement(Guest, { link: 'abc' })))

async function server(method: string, path: string, body?: unknown) {
  if (path === '/talk/guest/room') return { name: 'Open day', people: { ...people } }
  if (method === 'POST') {
    sent.push(body as { text: string; client: string })
    if (lost) throw new TypeError('the answer was lost')
    return {}
  }
  // Ben joined after the page was opened.
  people[2] = 'Ben'
  if (path.includes('before=3')) return { messages: [wire(1, 'first'), wire(2, 'seccond')], more: false }
  if (path.includes('after=')) return { messages: [], more: false }
  return { messages: [wire(4, 'second', 2, 2), wire(3, 'third')], more: true }
}

beforeEach(() => {
  m.api.mockReset().mockImplementation(server)
  sent.length = 0
  delete people[2]
  lost = false
  localStorage.setItem('hearth.talkGuest.abc', 'token')
  document.body.innerHTML = '<div></div>'
  root = createRoot(document.querySelector('div')!)
})
afterEach(() => act(() => root.unmount()))
const press = (label: string) => act(async () => [...document.querySelectorAll('button')].find((b) => b.textContent === label)!.click())

it('reads the older messages too, with their edits and the names of who joined since', async () => {
  await draw()
  expect(shown()).toEqual(['third'])
  await press('Older messages')
  expect(shown()).toEqual(['first', 'second', 'third'])
  expect(document.querySelector('.tg-name')!.textContent).toBe('Ben')
  expect(document.querySelector('.tg-older')).toBeNull()
})

it('sends a message again as the same one when the answer was lost', async () => {
  await draw()
  const field = document.querySelector('textarea')!
  const send = () => act(async () => document.querySelector<HTMLButtonElement>('.tg-send')!.click())
  field.value = 'Hello'
  lost = true
  await send()
  expect(field.value).toBe('Hello')
  lost = false
  await send()
  expect(field.value).toBe('')
  expect(sent).toHaveLength(2)
  expect(sent[1].client).toBe(sent[0].client)
})

it('offers to try again unless there is no such link', async () => {
  m.api.mockRejectedValueOnce(new TypeError('offline'))
  await draw()
  await press('Try again')
  expect(shown()).toEqual(['third'])
  await act(async () => root.unmount())
  root = createRoot(document.querySelector('div')!)
  m.api.mockRejectedValueOnce(new ApiError(404, 'not_found', ''))
  await draw()
  expect(document.body.textContent).toBe('This link is not open')
})
