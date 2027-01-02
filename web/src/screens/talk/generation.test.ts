// A new key of a chat is made for every member, in a large one too.
import { expect, it, vi } from 'vitest'

const m = vi.hoisted(() => ({ api: vi.fn(), call: vi.fn() }))
vi.mock('../../api/client', () => ({ api: m.api }))
vi.mock('./crypt', () => ({ call: m.call, csrf: () => '' }))
vi.mock('./store', () => ({ keepsSealedCopy: vi.fn(), roomOf: vi.fn(), updateRoom: vi.fn() }))
const { makeGeneration } = await import('./generation')

it('asks for the keys of twelve hundred members in parts and wraps for all with keys', async () => {
  const asked: number[] = []
  m.api.mockImplementation(async (_: string, path: string) => {
    if (path === '/talk/rooms/3') return { members: Array.from({ length: 1201 }, (_, i) => ({ user: i + 1, pending: i === 0 })) }
    const ids = path.split('ids=')[1].split(',').map(Number)
    asked.push(ids.length)
    return { keys: ids.map((user) => ({ user, public: `p${user}` })) }
  })
  await makeGeneration(3, 2)
  expect(asked).toEqual([500, 500, 200])
  const { members, gen } = m.call.mock.calls[0][1]
  expect(gen).toBe(2)
  expect(members).toHaveLength(1200)
  expect(members.at(-1)).toEqual({ user: 1201, public: 'p1201' })
})
