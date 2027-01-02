// Whose card an address shows: only a contact that has exactly it.
import { expect, it, vi } from 'vitest'

const card = (fn: string, email: string, also?: string) => ({ book: 1, uri: fn, etag: '1', fn, email, also, hasPhoto: false })
let answer: () => Promise<object>
vi.mock('../api/client', async (real) => ({ ...(await real<object>()), api: () => answer() }))

it('shows nobody whose address only holds it, and finds a second address', async () => {
  const { lookupPerson } = await import('./PersonCard')
  answer = async () => ({ contacts: [card('Mojo', 'mojo@example.org')] })
  expect(await lookupPerson('jo@example.org')).toBeNull()
  answer = async () => ({ contacts: [card('Mojo', 'mojo@example.net'), card('Jo', 'work@example.net', 'Joey Jo@example.net 0123')] })
  expect((await lookupPerson('jo@example.net'))?.name).toBe('Jo')
  // A lookup that failed is asked again.
  answer = () => Promise.reject(new Error('no server'))
  expect(await lookupPerson('bea@example.net')).toBeNull()
  answer = async () => ({ contacts: [card('Bea', 'bea@example.net')] })
  expect((await lookupPerson('bea@example.net'))?.name).toBe('Bea')
})
