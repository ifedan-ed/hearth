// @vitest-environment node
// The vault while something else happens to it (locked, read again, the
// network gone) in the middle of a change, over a stand-in for Vaultwarden.
import { beforeEach, expect, it } from 'vitest'
import { ApiError } from '../../../api/client'
import { makeAccount, type NewAccount } from './account'
import { b64 } from './bytes'
import { random, rsaDecrypt, rsaEncrypt, rsaGenerate, stretch, symKey, type Argon2, type Kdf } from './crypto'
import { blankItem, LOGIN, type WireSync } from './model'
import { useTransport, Vault } from './vault'

const kdf: Kdf = { type: 0, iterations: 5000 }
const noArgon2: Argon2 = async () => { throw new Error('not used') }
const orgKey = random(64)

let account: NewAccount
let sync: WireSync
let sent: { method: string; path: string; body: Record<string, unknown> }[]
// answer is what the stand-in says to everything but a sync.
let answer: (method: string, path: string, body: Record<string, unknown>) => unknown
// onSync runs as a sync is asked for.
let onSync: () => void

const open = async () => Vault.open('a@b.test', await symKey(account.userKey.raw.slice()))

beforeEach(async () => {
  account ??= await makeAccount('a long vault password', 'a@b.test', kdf, noArgon2)
  const mine = Uint8Array.from(atob(account.publicKey), (c) => c.charCodeAt(0))
  sync = {
    profile: { id: 'me', key: account.wrappedUserKey, privateKey: account.wrappedPrivateKey,
      organizations: [{ id: 'o', name: 'Org', type: 0, status: 2, key: await rsaEncrypt(mine, orgKey) }] },
    userDecryption: { masterPasswordUnlock: { kdf: { kdfType: 0, iterations: 5000 }, salt: 'a@b.test' } },
    folders: [], collections: [], ciphers: [],
  } as unknown as WireSync
  sent = []
  answer = () => ({})
  onSync = () => {}
  useTransport({
    json: async <T,>(method: string, path: string, body?: unknown) => {
      if (path.startsWith('/api/sync')) {
        onSync()
        return sync as T
      }
      sent.push({ method, path, body: body as Record<string, unknown> })
      return answer(method, path, body as Record<string, unknown>) as T
    },
    raw: async () => new Response(),
  })
})

it('a vault locked while its password changes keeps the password it has', async () => {
  const v = await open()
  onSync = () => v.wipe()
  await expect(v.changePassword('old', { hash: 'new', stretched: await stretch(random(32)) })).rejects.toThrow('locked')
  expect(sent).toEqual([])
  // Nor is a key of zeros given to Hearth for its sign-in.
  expect(() => v.userKeyBytes).toThrow('locked')
})

it('members confirmed as the vault is read again and locked all get the organisation’s key', async () => {
  const v = await open()
  const pair = await rsaGenerate()
  const members = ['m1', 'm2', 'm3'].map((id) => ({ id, userId: `u-${id}`, status: 1 }))
  answer = (_method, path) => {
    if (path.includes('/users?')) return { data: members }
    if (path === '/api/users/u-m2/public-key') void v.refresh()
    if (path === '/api/users/u-m3/public-key') v.wipe()
    return path.endsWith('/public-key') ? { publicKey: b64(pair.publicKey) } : {}
  }
  await v.confirmPending('o')
  const keys = sent.filter((s) => s.path.endsWith('/confirm')).map((s) => s.body.key as string)
  expect(keys).toHaveLength(3)
  for (const k of keys) expect(await rsaDecrypt(pair.privateKey, k)).toEqual(orgKey)
})

it('an item saved just before the network went is saved, not made again', async () => {
  const v = await open()
  answer = (_method, _path, body) => ({ ...body, id: 'c1', revisionDate: '2027-01-02T00:00:00Z', creationDate: '2027-01-02T00:00:00Z' })
  onSync = () => { throw new ApiError(0, 'network', 'No connection') }
  const saved = await v.save({ ...blankItem(LOGIN), name: 'Library' })
  expect(saved).toMatchObject({ id: 'c1', name: 'Library', revisionDate: '2027-01-02T00:00:00Z' })
  expect(v.items.map((i) => i.id)).toEqual(['c1'])
  // Changed once more, still without a reading: the same item.
  await v.save({ ...saved, name: 'Town library' })
  expect(sent.map((s) => `${s.method} ${s.path}`)).toEqual(['POST /api/ciphers', 'PUT /api/ciphers/c1'])
  expect(v.items.map((i) => i.name)).toEqual(['Town library'])
})
