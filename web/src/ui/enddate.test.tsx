import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it } from 'vitest'
import { EndDate } from './enddate'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

it('saves a whole date only, never the empty one of a part typed anew', async () => {
  const saved: string[] = []
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  await act(async () => root.render(<EndDate label="End date" value="2027-03-01" min="2027-01-03" onSave={(d) => saved.push(d)} />))
  const input = host.querySelector('input')!
  const give = (v: string) => act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, v)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
  await give('')
  await give('0002-03-05')
  expect(saved).toEqual([])
  await give('2027-03-05')
  expect(saved).toEqual(['2027-03-05'])
  await give('')
  await act(async () => { input.dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
  expect(input.value).toBe('2027-03-01')
  expect(saved).toHaveLength(1)
  await act(async () => root.unmount())
})
