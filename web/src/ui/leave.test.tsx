// An editor with links beside it: one pressed while something is unsaved
// asks first, and then does all it does when pressed (useLinksAsk).
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { useLinksAsk } from './leave'

let host: HTMLElement
let root: Root
const asked = vi.fn<(to: string, press: () => void) => void>()
const pressed = vi.fn()
function Screen({ dirty }: { dirty: boolean }) {
  useLinksAsk(dirty, asked)
  return <a href="/references/1/trash?a=b" onClick={(e) => { e.preventDefault(); pressed() }}><b>Trash</b></a>
}
const draw = (dirty: boolean) => act(async () => root.render(<Screen dirty={dirty} />))
const click = (init: MouseEventInit = {}) => act(async () => {
  host.querySelector('b')!.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, ...init }))
})
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  asked.mockReset()
  pressed.mockReset()
  host = document.body.appendChild(document.createElement('div'))
  root = createRoot(host)
})
afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
})

test('a link asks only while something is unsaved', async () => {
  await draw(false)
  await click()
  expect(pressed).toHaveBeenCalledTimes(1)
  await draw(true)
  await click()
  expect(pressed).toHaveBeenCalledTimes(1)
  expect(asked.mock.calls[0][0]).toBe('/references/1/trash?a=b')
  // Yes: followed as pressed, and the next one asks again.
  await act(async () => asked.mock.calls[0][1]())
  expect(pressed).toHaveBeenCalledTimes(2)
  await click()
  expect(asked).toHaveBeenCalledTimes(2)
  // To a new tab: nothing here is left.
  await click({ ctrlKey: true })
  expect(asked).toHaveBeenCalledTimes(2)
})
