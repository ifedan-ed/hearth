// The auto-lock goes by the clock: a computer asleep holds the timer, and
// neither the first key after nor the tab shown again keeps the vault open.
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

vi.mock('../../api/client', async (real) => ({ ...(await real<object>()), api: vi.fn(async () => ({ userKey: '' })) }))
vi.mock('./bw/crypto', async (real) => ({ ...(await real<object>()), symKey: vi.fn(async () => ({})) }))
vi.mock('./bw/vault', () => ({
  KeyChanged: class extends Error {},
  fetchSync: vi.fn(),
  Vault: { open: async () => ({ items: [], wipe: () => {} }) },
}))

const { current, lock, setState, touch, unlockWithSignin } = await import('./session')

beforeEach(async () => {
  vi.useFakeTimers()
  setState({ email: 'a@b.test', settings: { autoLockMinutes: 5, unlockWithSignin: false } } as never)
  await unlockWithSignin()
  expect(current().vault).not.toBeNull()
})
afterEach(() => {
  lock()
  vi.useRealTimers()
})

// asleep moves the clock and not the timers.
const asleep = (minutes: number) => vi.setSystemTime(Date.now() + minutes * 60_000)

it('the first key after a long sleep locks', () => {
  asleep(6)
  touch()
  expect(current().vault).toBeNull()
})

it('the tab shown again after a long sleep is locked', () => {
  asleep(6)
  document.dispatchEvent(new Event('visibilitychange'))
  expect(current().vault).toBeNull()
})

it('use within the minutes keeps it open', () => {
  asleep(4)
  touch()
  asleep(4)
  document.dispatchEvent(new Event('visibilitychange'))
  touch()
  expect(current().vault).not.toBeNull()
  vi.advanceTimersByTime(5 * 60_000)
  expect(current().vault).toBeNull()
})
