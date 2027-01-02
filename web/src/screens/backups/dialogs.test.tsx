// The restore and the personal backup dialogs against a stand-in API:
// whose files receive a restore, and what is typed while a backup runs.
import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

vi.mock('../../api/client', async (real) => ({
  ...(await real<object>()),
  api: vi.fn(async (_method: string, path: string) => {
    if (path.startsWith('/admin/users')) {
      // Two pages: one member is past the first.
      const first = path.endsWith('offset=0')
      return { users: [first ? { id: 1, username: 'anna', displayName: 'Anna' } : { id: 2, username: 'late', displayName: 'Late' }], total: 2 }
    }
    if (path.includes('/browse')) return { entries: [] }
    if (path.startsWith('/admin/backups/runs/')) {
      return { homes: [{ id: 1, username: 'anna', displayName: 'Anna' }, { id: 9, username: 'bob', displayName: 'Bob' }], teamFolders: [] }
    }
    return { runs: [{ run: 'r1', started: '2027-01-01T00:00:00Z' }] }
  }),
}))

const { api } = await import('../../api/client')
const { RestoreDialog } = await import('./Admin')
const { BackupDialog } = await import('./Personal')

let host: HTMLElement
let root: Root
beforeEach(() => {
  HTMLDialogElement.prototype.showModal = function () { this.open = true }
  HTMLDialogElement.prototype.close = function () { this.open = false }
  host = document.body.appendChild(document.createElement('div'))
  root = createRoot(host)
})
afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
})
const draw = (what: ReactNode) => act(async () => root.render(what))
const settle = () => act(async () => { await new Promise((r) => setTimeout(r, 20)) })
const give = (el: HTMLInputElement | HTMLSelectElement, v: string) => act(async () => {
  Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), 'value')!.set!.call(el, v)
  el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
})

it('never keeps one person as the receiver of the files of another', async () => {
  await draw(<RestoreDialog open places={[{ id: 1, name: 'Here' }] as never} onClose={() => {}} onQueued={() => {}} />)
  await settle()
  const source = document.querySelector<HTMLSelectElement>('#rs-src')!
  const into = document.querySelector<HTMLSelectElement>('#rs-into')!
  await give(source, 'home:1')
  await settle()
  expect(into.value).toBe('1')
  // Bob is gone: nobody is filled in, and the one before is not kept.
  await give(source, 'home:9')
  await settle()
  expect(into.value).toBe('0')
  expect([...into.options].map((o) => o.value)).toContain('2')
})

it('keeps what is typed while the list is read again', async () => {
  const kinds = () => [{ name: 'webdav', label: 'WebDAV', params: [], oauth: false }] as never
  const dialog = () => <BackupDialog backup="new" kinds={kinds()} onClose={() => {}} onSaved={() => {}} />
  await draw(dialog())
  const name = document.querySelector<HTMLInputElement>('dialog input')!
  await give(name, 'My copies')
  await draw(dialog())
  expect(name.value).toBe('My copies')
})

it('saves the folder typed but not added', async () => {
  await draw(<BackupDialog backup="new" kinds={[{ name: 'webdav', label: 'WebDAV', params: [], oauth: false }] as never} onClose={() => {}} onSaved={() => {}} />)
  await give(document.querySelector<HTMLInputElement>('dialog input')!, 'My copies')
  await give(document.querySelector<HTMLInputElement>('#pb-folder')!, 'Documents/')
  await act(async () => { document.querySelector('dialog form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) })
  await settle()
  expect(vi.mocked(api).mock.calls.find(([m, p]) => m === 'POST' && p === '/me/backups')?.[2]).toMatchObject({ folders: ['/Documents'] })
})
