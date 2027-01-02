// The permissions dialog: what it was opened on before never shows under
// another title, and a save says which list it was made from.
import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { PermissionsDialog, type Grant, type Perms } from './perms'

vi.mock('./ui', async (real) => ({ ...await real<object>(), Dialog: ({ open, title, children }: { open: boolean; title: string; children: ReactNode }) =>
  open ? <section aria-label={title}>{children}</section> : null }))

let root: Root
let host: HTMLElement
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  host = document.body.appendChild(document.createElement('div'))
  root = createRoot(host)
})
afterEach(() => { act(() => root.unmount()); host.remove(); vi.unstubAllGlobals() })

const user = (id: number, name: string, level: Grant['level'] = 'read'): Grant => ({ kind: 'user', id, name, level })
const button = (name: string) => [...host.querySelectorAll('button')].find((b) => b.textContent === name || b.getAttribute('aria-label') === name)!

test('a page opened after another shows nothing of it, also when its answer comes late', async () => {
  const answers: ((p: Perms) => void)[] = []
  const load = () => new Promise<Perms>((ok) => { answers.push(ok) })
  const draw = (open: boolean, title: string) => act(async () => root.render(<PermissionsDialog open={open} title={title} load={load} save={vi.fn()} onClose={() => {}} />))
  await draw(true, 'Page A')
  await draw(false, 'Page A')
  await draw(true, 'Page B')
  await act(async () => answers[0]({ inherits: false, grants: [user(1, 'Ann', 'full')] }))
  expect(host.textContent).not.toContain('Ann')
  await act(async () => answers[1]({ inherits: false, grants: [user(2, 'Ben', 'full')] }))
  expect(host.textContent).toContain('Ben')
  await draw(false, 'Page B')
  await draw(true, 'Page C')
  expect(host.textContent).not.toContain('Ben')
})

test('a save sends the list it was made from', async () => {
  const shown = [user(1, 'Ann', 'full'), user(2, 'Ben')]
  const save = vi.fn(async (_: boolean, grants: Grant[]) => ({ inherits: false, grants }))
  await act(async () => root.render(<PermissionsDialog open title="Page" load={async () => ({ inherits: false, grants: shown })} save={save} onClose={() => {}} />))
  act(() => button('Remove Ben').click())
  await act(async () => button('Save').click())
  expect(save).toHaveBeenCalledWith(false, [shown[0]], shown)
})
