// A message being written gives up its place only once it is saved.
import { beforeEach, expect, it } from 'vitest'
import { compose, composeFromMailto, composer, keepsOpen } from './composer'
import { newAccount, state } from './state'
import { toasts } from './toast'
import type { AccountInfo } from './api'

beforeEach(() => {
  state.accounts = [{ ...newAccount({ id: 1, kind: 'jmap', auth: 'password', server: 'https://mail.example.org', username: 'ann@example.org', error: '', needsSignIn: false, colour: 'blue', native: true } as AccountInfo), connected: true }]
  composer.open = false
  toasts.splice(0)
})

it('keeps the message on screen while it cannot be saved, and says so', async () => {
  await compose()
  composer.draft.subject = 'Half written'
  const over = keepsOpen(async () => false)
  expect(await compose()).toBe(false)
  composeFromMailto('mailto:bob@example.net')
  await Promise.resolve()
  expect(composer.draft.subject).toBe('Half written')
  expect(toasts.map((t) => t.kind)).toEqual(['error', 'error'])
  over()
})

it('opens the next one once it is saved', async () => {
  await compose()
  composer.draft.subject = 'Half written'
  let saved = ''
  const over = keepsOpen(async () => { saved = composer.draft.subject; return true })
  expect(await compose([{ name: null, email: 'bob@example.net' }])).toBe(true)
  expect(saved).toBe('Half written')
  expect(composer.draft.to.map((a) => a.email)).toEqual(['bob@example.net'])
  over()
})
