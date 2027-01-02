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

const combo = (options: FormField['options']): FormField => ({ name: 'Drop-down 1', type: 'combo', page: 1, rect: [100, 100, 200, 120], options })

function draw(field: FormField, change: (ops: PDFOp[]) => Promise<boolean>, rulesOpen = false) {
  act(() => root.render(<FieldProps field={field} phone={false} size={0} change={change} rename={async () => true} resize={async () => {}}
    duplicate={async () => {}} remove={() => {}} rulesOpen={rulesOpen} setRulesOpen={() => {}} ruleDrafts={new Map()} />))
}

// type puts text into the box as a person's typing does (React reads the
// native value setter's change).
function type(box: HTMLTextAreaElement | HTMLInputElement, text: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(Object.getPrototypeOf(box), 'value')!.set!.call(box, text)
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

test('choices with hidden values are shown and left alone', () => {
  const change = vi.fn(async () => true)
  draw(combo([{ value: 'DE', label: 'Germany' }, { value: 'FR', label: 'France' }]), change)
  expect(host.querySelector('textarea')!.value).toBe('Germany\nFrance')
  expect(host.querySelector('textarea')!.readOnly).toBe(true)
  expect([...host.querySelectorAll('button')].find((b) => b.textContent === 'Duplicate')!.disabled).toBe(true)
  expect(host.textContent).toContain('hidden values')
})

test('a limit takes a comma as its point, and what is no number is said and not sent', async () => {
  const change = vi.fn(async (_ops: PDFOp[]) => true)
  draw({ ...combo(undefined), type: 'text', rules: { kind: 'number', decimals: 2, min: 1, required: false } }, change, true)
  const min = [...host.querySelectorAll('label')].find((l) => l.textContent === 'Minimum')!.parentElement!.querySelector('input')!
  const leave = async (v: string) => {
    act(() => min.focus())
    type(min, v)
    await act(async () => { min.blur() })
  }
  await leave('1.2.3')
  expect(change).not.toHaveBeenCalled()
  expect(host.querySelector('[role=alert]')!.textContent).toBe('Not a number')
  await leave('1,5')
  expect(change).toHaveBeenCalledTimes(1)
  expect(change.mock.calls[0][0][0].rules).toMatchObject({ kind: 'number', min: 1.5 })
  expect(host.querySelector('[role=alert]')).toBeNull()
})
