// The name a link's visitor types before they edit: not left blank.
import { act, createElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import LinkEditor from './LinkEditor'

const openLink = vi.hoisted(() => vi.fn((..._: unknown[]) => new Promise(() => {})))
vi.mock('./api', () => ({ officeApi: { openLink }, isPhone: () => false, isDark: () => false }))
vi.mock('./Frame', () => ({ OfficeFrame: () => null }))

globalThis.IS_REACT_ACT_ENVIRONMENT = true
let root: Root
beforeEach(async () => {
  localStorage.clear()
  document.body.innerHTML = '<div></div>'
  root = createRoot(document.querySelector('div')!)
  await act(async () => root.render(createElement(LinkEditor, { token: 't', path: '/', name: 'Memo.docx', editable: true, onClose: () => {} })))
})
afterEach(() => act(() => root.unmount()))

const type = (v: string) => act(async () => {
  const box = document.querySelector('input')!
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(box, v)
  box.dispatchEvent(new Event('input', { bubbles: true }))
})
const open = () => document.querySelector<HTMLButtonElement>('button[type=submit]')!

it('opens only once a name is typed', async () => {
  expect(open().disabled).toBe(true)
  await type('   ')
  expect(open().disabled).toBe(true)
  await type(' Vera ')
  expect(open().disabled).toBe(false)
  await act(async () => open().click())
  expect(openLink.mock.calls.map((c) => c[4])).toEqual(['Vera'])
})
