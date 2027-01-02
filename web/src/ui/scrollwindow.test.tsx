import { act, useRef } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useScrollWindow } from './scrollwindow'

globalThis.IS_REACT_ACT_ENVIRONMENT = true
let root: Root
beforeEach(() => {
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  document.body.innerHTML = '<div></div>'
  root = createRoot(document.querySelector('div')!)
})
afterEach(() => {
  act(() => root.unmount())
  vi.unstubAllGlobals()
})

function List({ ready }: { ready: boolean }) {
  const box = useRef<HTMLDivElement>(null)
  const win = useScrollWindow(box, 500, 50)
  return ready ? <div ref={box} id="box">{`${win.start}-${win.end}`}</div> : <p>Loading</p>
}

it('follows the scrolling of a box that came after the screen', async () => {
  await act(async () => root.render(<List ready={false} />))
  await act(async () => root.render(<List ready />))
  const box = document.getElementById('box')!
  box.scrollTop = 10_000
  await act(async () => {
    box.dispatchEvent(new Event('scroll'))
    await new Promise((r) => requestAnimationFrame(() => r(0)))
  })
  expect(box.textContent).toMatch(/^190-/)
})
