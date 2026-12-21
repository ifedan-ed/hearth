// The shapes over the pages (Overlay): while a new version of the file
// draws a page again (pdf.js takes the page's element away for a moment)
// a shape stays where it was, the same element, with what it holds. It
// was taken off and put back as new: a field's properties inside it lost
// a limit being typed in that moment, and the focus (pdf-forms.spec
// "field rules", Firefox and Safari's engine, 2026-12-11).
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test } from 'vitest'
import type { PDFViewer } from 'pdfjs-dist/web/pdf_viewer.mjs'
import { Overlay, type Shape } from './Overlay'

let host: HTMLElement
let root: Root

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  host = document.body.appendChild(document.createElement('div'))
  root = createRoot(host)
})
afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

test('a shape stays, the same element, while its page is drawn again', () => {
  const page = document.body.appendChild(document.createElement('div'))
  const viewer = { getPageView: () => ({ div: page, viewport: { clone: () => ({ width: 100 }) } }) } as unknown as PDFViewer
  const shapes: Shape[] = [{ key: 'pf:Age:0', page: 1, box: [10, 10, 60, 30], kind: 'field', onMove: () => {}, children: <input aria-label="Minimum" /> }]
  act(() => root.render(<Overlay viewer={viewer} shapes={shapes} tick={1} />))
  const box = host.querySelector('input')!
  box.value = '18'
  // The new version: the page's element is away while it is drawn again.
  page.remove()
  act(() => root.render(<Overlay viewer={viewer} shapes={shapes} tick={2} />))
  expect(host.querySelector('input')).toBe(box)
  expect(box.value).toBe('18')
  document.body.append(page)
  act(() => root.render(<Overlay viewer={viewer} shapes={shapes} tick={3} />))
  expect(host.querySelector('input')).toBe(box)
  page.remove()
})

test('a field keeps its accessible name while its visible label follows the zoom', () => {
  const page = document.body.appendChild(document.createElement('div'))
  let width = 300
  Object.defineProperty(page, 'clientWidth', { get: () => width })
  const viewer = { getPageView: () => ({ div: page, viewport: { clone: () => ({ width: 600 }) } }) } as unknown as PDFViewer
  const shapes: Shape[] = [{ key: 'city', page: 1, box: [20, 20, 200, 42], kind: 'field', label: 'City', onClick: () => {} }]
  const draw = () => act(() => root.render(<Overlay viewer={viewer} shapes={shapes} tick={width} />))
  draw()
  const field = host.querySelector('button[aria-label="City"]')!
  expect(field.textContent).toBe('')
  width = 600
  draw()
  expect(field.textContent).toBe('City')
  width = 300
  draw()
  expect(field.textContent).toBe('')
  expect(host.querySelector('button[aria-label="City"]')).toBe(field)
  page.remove()
})
