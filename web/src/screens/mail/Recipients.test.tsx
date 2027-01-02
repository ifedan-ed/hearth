import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { emails } from './core/state'
import type { Email, EmailAddress } from './core/types'
import { Recipients } from './Recipients'

// What the server finds, for the tests that let its answer come.
let contacts: object[] = []
vi.mock('./core/api', async (real) => ({ ...(await real<object>()), searchContacts: async () => contacts }))
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

/** The field with `typed` in it, and what Enter then adds; before: what happens first. */
async function enter(typed: string, before?: (input: HTMLInputElement) => Promise<void>): Promise<EmailAddress[]> {
  let got: EmailAddress[] = []
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  await act(async () => root.render(<Recipients label="To" value={[]} onChange={(v) => { got = v }} />))
  const input = host.querySelector('input')!
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, typed)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
  await before?.(input)
  await act(async () => { input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })) })
  await act(async () => root.unmount())
  return got
}

describe('a typed recipient', () => {
  emails.set('1:a', { acct: '1', id: 'a', threadId: 't', mailboxIds: {}, keywords: {}, from: [{ name: 'Joann', email: 'joann@example.net' }], to: [], subject: '', receivedAt: '2026-12-01T00:00:00Z',
    preview: '', hasAttachment: false, size: 0 } as Email)
  it('written out whole is that address, not a longer one that holds it', async () => {
    expect((await enter('ann@example.net')).map((a) => a.email)).toEqual(['ann@example.net'])
  })
  it('written in part takes the suggestion', async () => {
    expect((await enter('joa')).map((a) => a.email)).toEqual(['joann@example.net'])
  })
  it('chosen with the arrows stays the one chosen when the contacts come', async () => {
    emails.set('1:b', { ...emails.get('1:a')!, id: 'b', from: [{ name: 'Joanna', email: 'joanna@example.net' }], receivedAt: '2026-11-01T00:00:00Z' })
    contacts = [{ name: 'Joakim', email: 'joakim@example.net', kind: 'person' }]
    const got = await enter('joa', async (input) => {
      await act(async () => { input.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true })) })
      await vi.waitFor(async () => {
        await act(async () => {})
        expect(document.body.textContent).toContain('joakim@example.net')
      })
    })
    expect(got.map((a) => a.email)).toEqual(['joanna@example.net'])
  })
})
