import { beforeEach, expect, it, vi } from 'vitest'
import { ApiError } from '../api/client'

const m = vi.hoisted(() => ({ api: vi.fn(), connect: vi.fn(), disconnect: vi.fn(), forget: vi.fn(), toast: vi.fn() }))
vi.mock('../api/client', async (real) => ({ ...await real<object>(), api: m.api }))
vi.mock('../lib/events', () => ({ connect: m.connect, disconnect: m.disconnect }))
vi.mock('../lib/devicekeys', () => ({ forgetDeviceKeys: m.forget }))
vi.mock('../ui/ui', () => ({ toast: m.toast }))
const { signOut } = await import('./signout')

beforeEach(() => vi.resetAllMocks())

it('says so when the person is still signed in', async () => {
  m.api.mockRejectedValue(new TypeError('offline'))
  await signOut()
  expect(m.toast).toHaveBeenCalledOnce()
  expect(m.connect).toHaveBeenCalledOnce()
  expect(m.forget).not.toHaveBeenCalled()
})

it('leaves when the session was over already, and after the idle limit', async () => {
  m.api.mockRejectedValueOnce(new ApiError(401, 'x', ''))
  await signOut()
  m.api.mockRejectedValueOnce(new TypeError('offline'))
  await signOut(true)
  expect(m.forget).toHaveBeenCalledTimes(2)
  expect(m.toast).not.toHaveBeenCalled()
})
