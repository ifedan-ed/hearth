// Mail left and opened again: it follows its mailboxes once more, and asks
// at once for what came meanwhile.
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

const heard = new Map<string, Set<(d: unknown) => void>>()
vi.mock('../../../lib/events', () => ({
  on: (type: string, f: (d: unknown) => void) => {
    const all = heard.get(type) ?? new Set()
    heard.set(type, all.add(f))
    return () => all.delete(f)
  },
}))

const { follow, teardown } = await import('./accounts')
const { newAccount, runtimes, state } = await import('./state')
type Runtime = import('./state').Runtime
type AccountInfo = import('./api').AccountInfo

const say = (type: string, d: unknown) => heard.get(type)?.forEach((f) => f(d))
const request = vi.fn(async (calls: [string, unknown, string][]) => Object.fromEntries(calls.map(([name, , id]) => [id, { name, args: { list: [], ids: [], total: 0 } }])))

beforeEach(() => void vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

it('goes on hearing of new mail after the screen was left', async () => {
  state.accounts = [{ ...newAccount({ id: 1, kind: 'jmap', auth: 'password', server: 'https://mail.example.org', username: 'ann@example.org', error: '', needsSignIn: false, colour: 'blue', native: true } as AccountInfo), connected: true }]
  runtimes.set('1', { client: { accountId: 'a', request }, emailState: null } as unknown as Runtime)
  const asked = async () => {
    await vi.advanceTimersByTimeAsync(1000)
    const n = request.mock.calls.length
    request.mockClear()
    return n
  }
  follow(false)
  say('mail', { account: 1 })
  expect(await asked()).toBeGreaterThan(0)
  teardown()
  say('mail', { account: 1 })
  expect(await asked()).toBe(0)
  follow(true)
  expect(await asked()).toBeGreaterThan(0)
  say('mail', { account: 1 })
  expect(await asked()).toBeGreaterThan(0)
  teardown()
})
