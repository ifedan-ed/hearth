// A text field's rules (FieldRules): a limit typed is kept with the panel
// at once, so the section drawn anew for the next version of the file
// starts from it. Kept only inside React's state update, it was lost when
// that redraw came in the same moment as the typing (the update never
// runs for a section already taken down): a minimum typed just as the
// kind's version came was dropped (pdf-forms.spec in Safari's engine,
// 2026-12-11).
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { PDFOp } from './api'
import { FieldRules, type KeptDraft } from './FieldRules'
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

const age: FormField = { name: 'Age', type: 'text', page: 1, rect: [100, 100, 200, 120], rules: { kind: 'number', required: false } }

test('a limit typed as the section is drawn anew is kept', () => {
  const drafts = new Map<string, KeptDraft>()
  const change = vi.fn(async (_ops: PDFOp[]) => true)
  // (version: the redraw's key, as each version of the file draws the
  // properties anew.)
  const draw = (version: number) => <FieldRules key={version} field={age} change={change} open setOpen={() => {}} drafts={drafts} />
  act(() => root.render(draw(1)))
  const min = [...host.querySelectorAll('label')].find((l) => l.textContent?.startsWith('Minimum'))!
  const box = (min.control ?? host.querySelector(`#${CSS.escape(min.htmlFor)}`)) as HTMLInputElement
  // Typed, and in the same moment the next version draws the section anew.
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(box, '18')
    box.dispatchEvent(new Event('input', { bubbles: true }))
    root.render(draw(2))
  })
  const again = [...host.querySelectorAll('label')].find((l) => l.textContent?.startsWith('Minimum'))!
  expect(((again.control ?? host.querySelector(`#${CSS.escape(again.htmlFor)}`)) as HTMLInputElement).value).toBe('18')
})
