import { expect, test, vi } from 'vitest'
import type { User } from '../../api/client'

vi.mock('../../api/client', () => ({
  api: async () => ({ teams: [], people: [{ id: 1, username: 'ben', displayName: 'Ben S' }, { id: 2, username: 'ben2', displayName: 'Ben T' }] }),
}))

test('every person found is listed, though all open the same screen', async () => {
  const { directory } = await import('./remotes')
  const { byKind } = await import('./found')
  const r = await directory('ben', { kind: 'user' } as User, { limit: 8 })
  expect(byKind([{ id: 'people', items: r.items, more: false }]).get('people')?.items.map((x) => x.title)).toEqual(['Ben S', 'Ben T'])
})
