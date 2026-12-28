// A call's notice in a chat whose keys moved on as it was sent.
import { beforeEach, expect, it, vi } from 'vitest'
import { ApiError } from '../../../api/client'

const m = vi.hoisted(() => ({ api: vi.fn(), call: vi.fn(), refresh: vi.fn(), makeGeneration: vi.fn(), generationSent: vi.fn() }))
vi.mock('../../../api/client', async (real) => ({ ...await real<object>(), api: m.api }))
vi.mock('../crypt', () => ({ call: m.call }))
vi.mock('../generation', () => ({ makeGeneration: m.makeGeneration, generationSent: m.generationSent }))
vi.mock('../store', () => ({ applyCall: vi.fn(), hasCallEnded: vi.fn(), ready: vi.fn(), refresh: m.refresh, roomOf: () => ({ id: 3, gen: 0 }), sealGen: () => 1 }))
vi.mock('./live', () => ({ enter: vi.fn(), onEvent: vi.fn(), resumeChat: vi.fn() }))
const { chat } = await import('./roomCall')

const refused = (code: string) => new ApiError(409, code, 'no')

beforeEach(() => {
  vi.resetAllMocks()
  m.makeGeneration.mockResolvedValueOnce({ wraps: 1 }).mockResolvedValueOnce({ wraps: 3 })
  m.call.mockResolvedValueOnce({ body: 'a', client: 'first' }).mockResolvedValueOnce({ body: 'b', client: 'second' })
})

it('is sealed again, for who is known now, and sent once more', async () => {
  m.api.mockRejectedValueOnce(refused('talk_stale_keys')).mockResolvedValueOnce({ seq: 1 })
  expect(await chat.sendCallNotice(3, 0, { notice: 'call', video: true })).toEqual({ seq: 1, client: 'second' })
  expect(m.refresh).toHaveBeenCalledOnce()
  expect(m.api).toHaveBeenLastCalledWith('POST', '/talk/rooms/3/messages', { body: 'b', generation: { wraps: 3 } })
  expect(m.generationSent).toHaveBeenCalledOnce()
})

it('is not sent a third time, nor again for another reason', async () => {
  m.api.mockRejectedValue(refused('talk_stale_keys'))
  await expect(chat.sendCallNotice(3, 0, { notice: 'call' })).rejects.toMatchObject({ code: 'talk_stale_keys' })
  expect(m.api).toHaveBeenCalledTimes(2)
  m.api.mockReset().mockRejectedValue(refused('talk_server_away'))
  m.call.mockResolvedValue({ body: 'c', client: 'third' })
  await expect(chat.sendCallNotice(3, 0, { notice: 'call' })).rejects.toMatchObject({ code: 'talk_server_away' })
  expect(m.api).toHaveBeenCalledOnce()
})
