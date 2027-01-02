// Going straight from one form to another: the editor of the second never
// starts from the first one's questions.
import { act, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, test, vi } from 'vitest'
import type { ScreenProps } from '../../shell/modules'
import type { Form } from './fapi'
import Forms from './Forms'

const form = (id: number) => ({ id, title: `Form ${id}`, level: 'full', answers: 0, taking: false, address: '/p/f/x', settings: { state: 'draft' } }) as unknown as Form
let five: (f: Form) => void = () => {}
vi.mock('./fapi', async (real) => ({
  ...await real<object>(),
  fapi: { get: (id: number) => (id === 5 ? new Promise<Form>((done) => { five = done }) : Promise.resolve(form(id))) },
}))
// The editor reads its form once, as useDraft does.
vi.mock('./Editor', () => ({
  Editor: ({ form: f }: { form: Form }) => {
    const [first] = useState(f.id)
    return <output>{first}</output>
  },
}))
vi.mock('../../ui/layout', () => ({ AppFrame: ({ children }: { children: React.ReactNode }) => <div>{children}</div>, NavToggle: () => null }))

test('another form opens with its own questions', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  const show = (path: string) => act(async () => root.render(<Forms {...{ path } as ScreenProps} />))
  await show('/forms/6')
  expect(host.querySelector('output')?.textContent).toBe('6')
  await show('/forms/5')
  // Nothing of form 6 to type into while form 5 loads.
  expect(host.querySelector('output')).toBeNull()
  await act(async () => five(form(5)))
  expect(host.querySelector('output')?.textContent).toBe('5')
  await act(async () => root.unmount())
  host.remove()
})
