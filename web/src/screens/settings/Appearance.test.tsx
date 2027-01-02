// The colour picker sends the colour it came to rest on, once, and an
// earlier answer never takes a later choice's place.
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, test, vi } from 'vitest'
import { Appearance } from './Appearance'

type Mine = { theme: string; primary: string }
const had = vi.hoisted(() => ({ puts: [] as { body: unknown; answer: (v: unknown) => void }[] }))
vi.mock('../../api/client', async (real) => ({
  ...await real<object>(),
  api: async (method: string, path: string, body: unknown) => {
    if (method === 'PUT') return new Promise((answer) => had.puts.push({ body, answer }))
    return path === '/auth/me' ? { theming: { userTheming: true, primary: '#0082c9' } }
      : { theme: 'system', primary: 'instance', dyslexiaFont: false, homeLayout: 'instance', apps: { custom: false, order: [], hidden: [] } }
  },
}))
vi.mock('../../lib/theming', () => ({ applyTheming: () => {}, homeLayouts: {}, useTheming: () => ({ apps: { order: [], hidden: [] } }) }))
vi.mock('../../shell/registry', () => ({ useRegistry: () => ({ allApps: () => [] }) }))
vi.mock('./AppOrder', () => ({ AppOrder: () => null }))

test('a dragged colour is saved once, and only the last answer is taken', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  await act(async () => root.render(<Appearance />))
  const colour = () => host.querySelector<HTMLInputElement>('input[type=color]')!
  await vi.waitFor(() => expect(colour()).not.toBeNull())
  const drag = (v: string) => act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(colour(), v)
    colour().dispatchEvent(new Event('input', { bubbles: true }))
  })
  await drag('#111111')
  await drag('#222222')
  await drag('#333333')
  await act(async () => { await vi.waitFor(() => expect(had.puts).toHaveLength(1)) })
  expect(had.puts[0].body).toMatchObject({ primary: '#333333' })

  // A theme chosen before that answer: it carries the colour, and the
  // colour's late answer changes nothing.
  await act(async () => host.querySelectorAll<HTMLInputElement>('input[name=theme]')[2].click())
  expect(had.puts[1].body).toMatchObject({ theme: 'dark', primary: '#333333' })
  await act(async () => had.puts[0].answer(had.puts[0].body))
  const shown = () => host.querySelector<HTMLInputElement>('input[name=theme]:checked')!.closest('label')!.textContent
  expect(shown()).toBe('Dark')
  await act(async () => had.puts[1].answer({ ...(had.puts[1].body as Mine) }))
  expect(shown()).toBe('Dark')
  act(() => root.unmount())
  host.remove()
  vi.unstubAllGlobals()
})
