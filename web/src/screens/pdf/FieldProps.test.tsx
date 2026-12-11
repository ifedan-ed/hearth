// A drop-down's properties (FormsPanel's FieldProps): choices being
// typed are the person's until they leave the box. The version that made
// the drop-down brings its own two choices after the box has shown none,
// and they replaced what was typed, which was then never sent (pdf-forms
// .spec in Safari's engine, 2026-12-11).
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { PDFOp } from './api'
import { FieldProps } from './FormsPanel'
import type { FormField } from './form'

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

const combo = (options: string[]): FormField => ({ name: 'Drop-down 1', type: 'combo', page: 1, rect: [100, 100, 200, 120], options })

function draw(field: FormField, change: (ops: PDFOp[]) => Promise<boolean>) {
  act(() => root.render(<FieldProps field={field} phone={false} size={0} change={change} rename={async () => true} resize={async () => {}}
    duplicate={async () => {}} remove={() => {}} rulesOpen={false} setRulesOpen={() => {}} ruleDrafts={new Map()} />))
}

// type puts text into the box as a person's typing does (React reads the
// native value setter's change).
function type(box: HTMLTextAreaElement, text: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(box, text)
    box.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

test('choices typed before the version that made the drop-down are kept and sent', async () => {
  const change = vi.fn(async (_ops: PDFOp[]) => true)
  draw(combo([]), change)
  const box = host.querySelector('textarea')!
  act(() => box.focus())
  type(box, 'Red\nGreen\nBlue')
  // The version comes, with the drop-down's own two choices.
  draw(combo(['Choice 1', 'Choice 2']), change)
  expect(box.value).toBe('Red\nGreen\nBlue')
  await act(async () => { box.blur() })
  expect(change).toHaveBeenCalledWith([{ op: 'field_props', field: 'Drop-down 1', options: ['Red', 'Green', 'Blue'] }])
})

test('choices not being typed follow the file (an undo, a change elsewhere)', () => {
  draw(combo(['Choice 1', 'Choice 2']), vi.fn(async () => true))
  draw(combo(['Small', 'Large']), vi.fn(async () => true))
  expect(host.querySelector('textarea')!.value).toBe('Small\nLarge')
})
