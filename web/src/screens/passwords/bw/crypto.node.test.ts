// @vitest-environment node
// The vault's cryptography against independent implementations: Node's
// own crypto (OpenSSL) for PBKDF2, HKDF's expand step, AES-CBC, HMAC and
// RSA-OAEP, and the Argon2id reference implementation's known answer.
// (scripts/test-passwords.sh proves the whole against Bitwarden's CLI.)
import { createCipheriv, createHmac, generateKeyPairSync, pbkdf2Sync, publicEncrypt, constants, createHash } from 'node:crypto'
import { describe, expect, it } from 'vitest'
import { b64, fromB64, utf8 } from './bytes'
import {
  authHash, decrypt, decryptFile, decryptText, encrypt, encryptFile, encryptText, masterKey, normEmail, rsaDecrypt, rsaEncrypt, rsaGenerate, stretch, symKey, wrapKey,
} from './crypto'
import { nodeArgon2, vectors } from './testing.node'
import { openUserKey } from './account'
import { decryptCipher, encryptItem } from './cipher'
import type { Obj, WireCipher, WireSync } from './model'

const email = '  Ada@Vault.Hearth.Test '
const password = 'correct horse battery staple'

describe('key derivation', () => {
  it('PBKDF2 master key, auth hash and stretched key match OpenSSL', async () => {
    const mk = await masterKey(password, normEmail(email), { type: 0, iterations: 600000 }, nodeArgon2)
    const want = pbkdf2Sync(password, 'ada@vault.hearth.test', 600000, 32, 'sha256')
    expect(b64(mk)).toBe(want.toString('base64'))
    expect(await authHash(mk, password)).toBe(pbkdf2Sync(want, password, 1, 32, 'sha256').toString('base64'))
    const st = await stretch(mk)
    const exp = (info: string) => createHmac('sha256', want).update(Buffer.concat([Buffer.from(info), Buffer.from([1])])).digest()
    expect(b64(st.raw)).toBe(Buffer.concat([exp('enc'), exp('mac')]).toString('base64'))
  })

  it('Argon2id master key is Argon2id over SHA-256 of the e-mail', async () => {
    const mk = await masterKey(password, normEmail(email), { type: 1, iterations: 3, memory: 16, parallelism: 4 }, nodeArgon2)
    const salt = createHash('sha256').update('ada@vault.hearth.test').digest()
    expect(b64(mk)).toBe(b64(await nodeArgon2(utf8(password), salt, 16 * 1024, 3, 4)))
    // The reference implementation's answer for these inputs.
    expect(Buffer.from(await nodeArgon2(utf8('correct horse battery staple'), utf8('0123456789abcdef'), 16 * 1024, 3, 4)).toString('hex'))
      .toBe('977ec995f1a0373752c3a2657a4a0836d9cab7b97419f9a998ac0235d19c474c')
  })

  it('refuses a weak or incomplete setting', async () => {
    await expect(masterKey('x', 'a@b.c', { type: 0, iterations: 10 }, nodeArgon2)).rejects.toThrow()
    await expect(masterKey('x', 'a@b.c', { type: 1, iterations: 3 }, nodeArgon2)).rejects.toThrow()
  })
})

describe('cipher strings', () => {
  it('type 2 opens what OpenSSL wrote, and OpenSSL opens what it writes', async () => {
    const raw = crypto.getRandomValues(new Uint8Array(64))
    const k = await symKey(raw)
    const iv = crypto.getRandomValues(new Uint8Array(16))
    const c = createCipheriv('aes-256-cbc', raw.slice(0, 32), iv)
    const ct = Buffer.concat([c.update('héllo wörld'), c.final()])
    const mac = createHmac('sha256', raw.slice(32)).update(Buffer.concat([iv, ct])).digest()
    expect(await decryptText(k, `2.${b64(iv)}|${ct.toString('base64')}|${mac.toString('base64')}`)).toBe('héllo wörld')

    const s = await encryptText(k, 'secret')
    const [ivS, ctS, macS] = s.slice(2).split('|').map(fromB64)
    expect(createHmac('sha256', raw.slice(32)).update(Buffer.concat([ivS, ctS])).digest().toString('base64')).toBe(b64(macS))
  })

  it('refuses a changed value, a wrong key and other types', async () => {
    const k = await symKey(crypto.getRandomValues(new Uint8Array(64)))
    const s = await encrypt(k, utf8('data'))
    const parts = s.split('|')
    const flipped = fromB64(parts[1])
    flipped[0] ^= 1
    await expect(decrypt(k, `${parts[0]}|${b64(flipped)}|${parts[2]}`)).rejects.toThrow(/authenticate/)
    await expect(decrypt(await symKey(crypto.getRandomValues(new Uint8Array(64))), s)).rejects.toThrow()
    await expect(decrypt(k, '0.' + s.slice(2))).rejects.toThrow()
    await expect(symKey(new Uint8Array(32))).rejects.toThrow()
  })

  it('attachments round-trip and refuse tampering', async () => {
    const k = await symKey(crypto.getRandomValues(new Uint8Array(64)))
    const data = Uint8Array.from({ length: 100_000 }, (_, i) => (i * 7) % 251)
    const f = await encryptFile(k, data)
    expect(f[0]).toBe(2)
    expect(await decryptFile(k, f)).toEqual(data)
    f[f.length - 1] ^= 1
    await expect(decryptFile(k, f)).rejects.toThrow()
  })
})

describe('RSA', () => {
  it('opens a type 4 key that OpenSSL wrapped, and wraps one OpenSSL-compatible', async () => {
    const { publicKey, privateKey } = generateKeyPairSync('rsa', { modulusLength: 2048 })
    const der = privateKey.export({ type: 'pkcs8', format: 'der' })
    const secret = crypto.getRandomValues(new Uint8Array(64))
    const wrapped = publicEncrypt({ key: publicKey, padding: constants.RSA_PKCS1_OAEP_PADDING, oaepHash: 'sha1' }, secret)
    expect(await rsaDecrypt(new Uint8Array(der), `4.${wrapped.toString('base64')}`)).toEqual(secret)

    const pair = await rsaGenerate()
    const s = await rsaEncrypt(pair.publicKey, secret)
    expect(s.startsWith('4.')).toBe(true)
    expect(await rsaDecrypt(pair.privateKey, s)).toEqual(secret)
  })
})

// Bitwarden's own values for a V2 account (crypt/vectors/bitwarden.json).
// The account's signatures and refusals are tested in crypt/vault.
describe('the second encryption', () => {
  const a = vectors.account
  const cipher = (x: Obj) => ({ id: 'i', organizationId: null, folderId: null, type: 1, name: null, notes: null, favorite: false, revisionDate: '2026-12-26T00:00:00Z', ...x }) as WireCipher

  it('the vault password opens the user key', async () => {
    const kdf = { kdfType: 1, iterations: a.kdf.iterations, memory: a.kdf.memory, parallelism: a.kdf.parallelism }
    const s = { profile: { key: a.wrappedUserKey }, userDecryption: { masterPasswordUnlock: { kdf, salt: a.email } } } as unknown as WireSync
    expect(b64((await openUserKey(s, a.email, a.password, nodeArgon2)).raw)).toBe(a.userKey)
    await expect(openUserKey(s, a.email, 'wrong password', nodeArgon2)).rejects.toThrow('Wrong vault password')
  })

  it('a sealed item opens, and what this version does not know in it goes back', async () => {
    const key = await symKey(fromB64(a.userKey))
    const v = vectors.items[0]
    const it = await decryptCipher(cipher({ key: v.key, data: v.data }), key)
    expect(it).toMatchObject({ name: v.name, notes: v.notes, login: { username: v.username, password: v.password }, edit: true })
    it.src!.content.later = { a: [1, null, 'x'] }
    it.src!.data.newField = 'kept'
    const req = await encryptItem({ ...it, notes: 'changed' }, key, 'me', true)
    expect(req).toMatchObject({ name: null, notes: null, key: v.key, encryptedByKeyId: a.userKeyId })
    expect(req.login).toBeUndefined()
    const again = await decryptCipher(cipher({ key: req.key, data: req.data }), key)
    expect(again.notes).toBe('changed')
    expect(again.src!.content.later).toEqual({ a: [1, null, 'x'] })
    expect(again.src!.data.newField).toBe('kept')
    // Shared into an organisation it goes field by field, and nothing that
    // was sealed goes in the clear.
    const org = await symKey(crypto.getRandomValues(new Uint8Array(64)))
    const own = await symKey(fromB64(v.itemKey))
    const shared = JSON.stringify(await encryptItem({ ...again, orgId: 'o', keyStr: await wrapKey(org, own) }, org, 'me', false))
    for (const secret of ['kept', v.name, v.username, v.password]) expect(shared).not.toContain(secret)
  })

  it('an item of fields keeps what this version does not know', async () => {
    const key = await symKey(crypto.getRandomValues(new Uint8Array(64)))
    const uri = { uri: await encryptText(key, 'https://a.example.test'), match: null, later: 'x' }
    const c = cipher({ name: await encryptText(key, 'A'), login: { username: null, password: null, uris: [uri], later: 5, uri: uri.uri }, archivedDate: '2026-12-01T00:00:00Z' })
    const req = await encryptItem(await decryptCipher(c, key), key, 'me', true)
    expect(req).toMatchObject({ archivedDate: '2026-12-01T00:00:00Z', login: { later: 5, uris: [{ later: 'x' }] } })
    expect(req.login!.uri).toBeUndefined()
    const sum = (req.login!.uris as { uriChecksum: string }[])[0].uriChecksum
    expect(await decryptText(key, sum)).toBe(createHash('sha256').update('https://a.example.test').digest('base64'))
  })
})
