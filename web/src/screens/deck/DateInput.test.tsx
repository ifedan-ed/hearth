// A date being typed passes through values nobody meant (nothing while a
// part is missing, the years 2, 20 and 202): only a whole date is passed on.
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, test, vi } from 'vitest'
import { DateInput, localTime } from './DateInput'

test('passes on whole dates only, and goes back to the one that stands', () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  const onDate = vi.fn()
  act(() => root.render(<DateInput type="date" value="2027-01-15" onDate={onDate} />))
  const input = host.querySelector('input')!
  const type = (v: string) => act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, v)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
  for (const v of ['', '0002-01-15', '0020-01-15', '0202-01-15']) type(v)
  expect(onDate).not.toHaveBeenCalled()
  type('2028-01-15')
  expect(onDate.mock.calls).toEqual([['2028-01-15']])
  type('')
  act(() => input.dispatchEvent(new FocusEvent('focusout', { bubbles: true })))
  expect(input.value).toBe('2027-01-15')
  expect(onDate).toHaveBeenCalledTimes(1)
  act(() => root.unmount())
})

test('a time is taken away only when it is left empty', () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  const onDate = vi.fn()
  act(() => root.render(<DateInput type="time" value="09:00" onDate={onDate} />))
  const input = host.querySelector('input')!
  const type = (v: string) => act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, v)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
  const leave = () => act(() => input.dispatchEvent(new FocusEvent('focusout', { bubbles: true })))
  type('')
  expect(onDate).not.toHaveBeenCalled()
  type('10:30')
  leave()
  expect(onDate.mock.calls).toEqual([['10:30']])
  type('')
  leave()
  expect(onDate.mock.calls).toEqual([['10:30'], ['']])
  act(() => root.unmount())
})

test('writes a year with four digits', () => {
  const d = new Date(2027, 0, 5, 9, 7)
  expect(localTime(d.toISOString())).toBe('2027-01-05T09:07')
  d.setFullYear(202)
  expect(localTime(d.toISOString())).toMatch(/^0202-01-05T/)
})
