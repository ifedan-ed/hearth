// Where the keyboard is after a row's menu closes, and what Copy says when
// nothing was copied.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { RowMenu } from './rowmenu'
import { Copy } from './copy'
import { Toasts } from './ui'

let root: Root
let host: HTMLElement
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  host = document.body.appendChild(document.createElement('div'))
  root = createRoot(host)
})
afterEach(() => { act(() => root.unmount()); host.remove(); vi.unstubAllGlobals() })

const draw = (open: boolean, run = () => {}) => act(() => root.render(<>
  <div id="row" tabIndex={0} /><div id="other" tabIndex={0} /><input id="field" />
  {open && <RowMenu at={{ x: 0, y: 0 }} actions={[{ label: 'Open', run }]} close={() => draw(false)} />}
</>))
const at = (id: string) => document.getElementById(id)!

test('the focus goes back to the row the menu was opened from', () => {
  draw(false)
  at('row').focus()
  draw(true)
  expect(document.activeElement?.textContent).toBe('Open')
  draw(false)
  expect(document.activeElement).toBe(at('row'))
})

test('it stays where the action put it, and never opens a keyboard', () => {
  draw(false)
  at('row').focus()
  draw(true)
  at('other').focus()
  draw(false)
  expect(document.activeElement).toBe(at('other'))
  at('field').focus()
  draw(true)
  draw(false)
  expect(document.activeElement).not.toBe(at('field'))
})

test('Copy says so when nothing was copied', async () => {
  const write = vi.fn(async () => { throw new Error('refused') })
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: write } })
  act(() => root.render(<><Copy value="secret" label="Password" /><Toasts /></>))
  const button = host.querySelector('button')!
  await act(async () => button.click())
  expect(host.textContent).toContain('Not copied')
  expect(button.getAttribute('aria-label')).toBe('Copy')
  write.mockImplementation(async () => undefined as never)
  await act(async () => button.click())
  expect(button.getAttribute('aria-label')).toBe('Copied')
})
