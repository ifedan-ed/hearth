// An end-to-end folder when one of its members has new keys or is gone.
// The core is a stand-in here: a public key's fingerprint is "fp-" and its
// text, and an envelope is plain JSON.
import { beforeEach, expect, test, vi } from 'vitest'
import { ApiError } from '../api/client'
import { toB64 } from '../lib/base64'
import { openFolder, removeMember } from './e2ee'

const had = vi.hoisted(() => ({ folder: {} as Record<string, unknown>, keys: {} as Record<string, string>, asked: [] as string[], put: '' }))
const b64 = (s: string) => toB64(new TextEncoder().encode(s))
const str = (b: Uint8Array) => new TextDecoder().decode(b)
const bodyOf = (envelope: string) => atob(JSON.parse(envelope).body)

vi.mock('../api/client', async (real) => ({
  ...await real<object>(),
  api: async (method: string, path: string, body: { envelope: string }) => {
    if (method === 'PUT') return void (had.put = atob(body.envelope))
    if (path.startsWith('/crypt/metadata')) return had.folder
    const who = path.split('/').pop()!
    had.asked.push(who)
    if (had.keys[who] === 'down') throw new ApiError(502, 'x', 'away')
    if (!had.keys[who]) throw new ApiError(404, 'crypt_no_person', 'That person has not set up encryption keys')
    return { username: who, public: b64(had.keys[who]), fingerprint: '' }
  },
}))
vi.mock('./client', async (real) => ({
  ...await real<object>(),
  call: async (op: string, a: Record<string, never>) => {
    switch (op) {
      case 'signer': return JSON.parse(a.envelope).signer
      case 'fingerprint': return `fp-${str(a.public)}`
      case 'status': return { unlocked: true, fingerprint: 'fp-ann' }
      case 'openMetadata':
        if (`fp-${str(a.signerPublic)}` !== JSON.parse(a.envelope).signer) throw new Error('signature')
        return bodyOf(a.envelope)
      case 'unwrap':
      case 'randomKey': return new Uint8Array(32)
      case 'wrapFor': return a.public
      case 'sealMetadata': return a.draft
      case 'decryptMetadata': return '{"entries":{}}'
    }
    throw new Error(op)
  },
}))

const member = (user: string) => ({ user, fp: `fp-${user}`, write: true, key: '' })
// signed is the folder as the server gives it, signed by someone.
const signed = (by: string, members: string[], signerPublic?: string) => ({
  root: '/Vault', id: 5, counter: 3, write: true, links: [], signerPublic: signerPublic && b64(signerPublic),
  envelope: b64(JSON.stringify({ signer: `fp-${by}`, body: b64(JSON.stringify({ folder: '5', counter: 3, gen: 1, members: members.map(member) })) })),
})

beforeEach(() => {
  localStorage.clear()
  had.asked = []
  had.keys = { ann: 'ann', bo: 'bo', cy: 'cy' }
})

test('a folder opens with the keys kept from its signing, whatever became of the signer', async () => {
  had.folder = signed('bo', ['ann', 'bo'], 'bo')
  had.keys.bo = 'newer'
  expect((await openFolder('/Vault')).counter).toBe(3)
  delete had.keys.bo
  expect((await openFolder('/Vault')).counter).toBe(3)
  expect(had.asked).toEqual([])
})

test('without them, or with those of an older signing, the signer’s present keys are asked for', async () => {
  for (const kept of [undefined, 'cy']) {
    had.folder = signed('bo', ['ann', 'bo'], kept)
    had.keys.bo = 'bo'
    expect((await openFolder('/Vault')).counter).toBe(3)
  }
  had.folder = signed('dee', ['ann', 'dee'])
  had.keys.dee = 'newer'
  await expect(openFolder('/Vault')).rejects.toThrow('changed')
})

test('taking someone out leaves out who has other keys or none, and stops for a server that does not answer', async () => {
  had.folder = signed('ann', ['ann', 'bo', 'cy', 'dee', 'eve'], 'ann')
  had.keys = { ann: 'ann', cy: 'cy', dee: 'newer', eve: 'eve' }
  await removeMember('/Vault', 'Cy')
  expect(JSON.parse(had.put)).toMatchObject({ counter: 4, gen: 2, members: [{ user: 'ann', key: b64('ann') }, { user: 'eve', key: b64('eve') }] })
  had.put = ''
  had.keys.eve = 'down'
  await expect(removeMember('/Vault', 'Cy')).rejects.toThrow('away')
  expect(had.put).toBe('')
})
