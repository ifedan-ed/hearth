import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { emails } from './core/state'
import type { Email, EmailAddress } from './core/types'
import { Recipients } from './Recipients'

vi.mock('./core/api', async (real) => ({ ...(await real<object>()), searchContacts: async () => [] }))
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

/** The field with `typed` in it, and what Enter then adds. */
async function enter(typed: string): Promise<EmailAddress[]> {
  let got: EmailAddress[] = []
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  await act(async () => root.render(<Recipients label="To" value={[]} onChange={(v) => { got = v }} />))
  const input = host.querySelector('input')!
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, typed)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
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
})
