// An end-to-end folder's key goes with its shares: taking someone off
// makes the new key first, so a failure leaves them listed, to try again.
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, test, vi } from 'vitest'
import { Sharing } from './Sharing'

const had = vi.hoisted(() => ({ calls: [] as string[], down: false, removeMember: vi.fn(), addMember: vi.fn() }))
const share = { id: 7, type: 'user', with: 'ann', withName: 'Ann', permissions: 1, label: '' }
vi.mock('../../api/client', async (real) => ({
  ...await real<object>(),
  api: async (method: string, path: string) => {
    had.calls.push(`${method} ${path.split('?')[0]}`)
    if (had.down) throw new TypeError('Failed to fetch')
    if (method === 'PATCH') return { ...share, permissions: 15 }
    if (path.startsWith('/shares/access')) return { access: [{ kind: 'user', id: 2, name: 'Ann', role: 'view', reason: 'shared', shareId: 7, mine: true }] }
    return { shares: [share] }
  },
}))
vi.mock('../../crypt/e2ee', () => ({ addMember: had.addMember, removeMember: had.removeMember, person: async () => ({ username: 'ann', fingerprint: 'ab' }), groups: (s: string) => s }))
vi.mock('../../crypt/Keys', () => ({ KeysGate: ({ children }: { children: () => unknown }) => children() }))
vi.mock('../../people/RecipientSearch', () => ({ RecipientSearch: () => null }))
vi.mock('./ItemAction', () => ({ ItemAction: () => null }))

test('the folder key is changed before the share, and a failure keeps the person listed', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  const node = { id: 1, path: '/Secret', isDir: true, permissions: 31, crypt: { mode: 'e2ee', own: true } } as unknown as Parameters<typeof Sharing>[0]['node']
  await act(async () => root.render(<Sharing node={node} />))
  const stop = () => host.querySelector<HTMLElement>('[aria-label="Stop sharing with Ann"]')
  await vi.waitFor(() => expect(stop()).not.toBeNull())
  had.calls.length = 0

  had.removeMember.mockRejectedValueOnce(new Error('Bo has no keys any more'))
  await act(async () => stop()!.click())
  expect(had.calls.some((c) => c.startsWith('DELETE'))).toBe(false)
  await vi.waitFor(() => expect(stop()).not.toBeNull())

  // The role too: the signed list first, then the share.
  had.addMember.mockRejectedValueOnce(new Error('offline'))
  const role = host.querySelector<HTMLSelectElement>('select.share-rights')!
  await act(async () => { role.value = 'edit'; role.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(had.calls.some((c) => c.startsWith('PATCH'))).toBe(false)

  had.removeMember.mockImplementationOnce(async () => { had.calls.push('new key') })
  await act(async () => stop()!.click())
  expect(had.calls.filter((c) => c === 'new key' || c.startsWith('DELETE'))).toEqual(['new key', 'DELETE /shares/7'])
  expect(stop()).toBeNull()
  act(() => root.unmount())
  host.remove()
  vi.unstubAllGlobals()
})

test('shares that do not load can be asked for again', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  const node = { id: 2, path: '/Plan.txt', isDir: false, permissions: 31 } as unknown as Parameters<typeof Sharing>[0]['node']
  had.down = true
  await act(async () => root.render(<Sharing node={node} />))
  const again = () => [...host.querySelectorAll('button')].find((b) => b.textContent === 'Try again')
  expect(again()).toBeTruthy()
  had.down = false
  await act(async () => again()!.click())
  expect(again()).toBeUndefined()
  expect(host.querySelector('[aria-label="Stop sharing with Ann"]')).not.toBeNull()
  act(() => root.unmount())
  host.remove()
  vi.unstubAllGlobals()
})
