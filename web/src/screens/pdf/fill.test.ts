// While a change is on its way to the file and back to the screen, the
// form's fields and pdf.js's drawing tools wait (holdFields): what they
// took then was thrown away with the version it was made on.
import { expect, test, vi } from 'vitest'
import { holdFields } from './fill'

test('presses on the fields and the drawing layers wait while a change is under way', () => {
  const root = document.createElement('div')
  root.innerHTML = '<div class="annotationLayer"><input></div><div class="annotationEditorLayer"></div><div class="textLayer"></div>'
  const heard = vi.fn()
  root.querySelectorAll('input, .annotationEditorLayer, .textLayer').forEach((el) => el.addEventListener('pointerdown', heard))
  const press = (sel: string) => {
    heard.mockClear()
    root.querySelector(sel)!.dispatchEvent(new Event('pointerdown', { bubbles: true, cancelable: true }))
    return heard.mock.calls.length
  }
  let held = true
  const stop = holdFields(root, () => held)
  expect([press('input'), press('.annotationEditorLayer'), press('.textLayer')]).toEqual([0, 0, 1])
  // (Highlight marks the text layer itself.)
  root.querySelector('.textLayer')!.classList.add('highlighting')
  expect(press('.textLayer')).toBe(0)
  held = false
  expect([press('input'), press('.annotationEditorLayer'), press('.textLayer')]).toEqual([1, 1, 1])
  stop()
})
