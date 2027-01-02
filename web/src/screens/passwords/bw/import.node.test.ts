// @vitest-environment node
// What an import sends: the server takes an item's folder only from the
// relations, so a folder that is already there is named in them too.
import { afterEach, expect, it } from 'vitest'
import { newSymKey } from './crypto'
import { blankItem, NOTE } from './model'
import { hearthRelay, useTransport, Vault } from './vault'

afterEach(() => useTransport(hearthRelay))

it('puts items in a folder that exists and in a new one', async () => {
  const sent: { folders: { id?: string; name: string }[]; folderRelationships: { key: number; value: number }[] }[] = []
  useTransport({
    json: async <T,>(_method: string, path: string, body?: unknown) => {
      if (path === '/api/ciphers/import') sent.push(body as (typeof sent)[number])
      return undefined as T
    },
    raw: async () => new Response(),
  })
  // A vault with one folder, without an account's whole sync.
  const v = Object.assign(Object.create(Vault.prototype), {
    email: 'a@b.test', userKey: await newSymKey(), userId: 'u', sealNew: false, items: [], folders: [{ id: 'f-bank', name: 'Bank' }], refresh: async () => {},
  }) as Vault
  const note = (name: string) => ({ ...blankItem(NOTE), name })
  await v.importItems([note('a'), note('b'), note('c'), note('d')], ['Bank', 'New', null, 'Bank'])
  expect(sent[0].folders.map((f) => f.id)).toEqual(['f-bank', undefined])
  expect(sent[0].folderRelationships).toEqual([{ key: 0, value: 0 }, { key: 1, value: 1 }, { key: 3, value: 0 }])
})
