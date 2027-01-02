// The two-step login calls, against a recording transport: each sends
// what Bitwarden's API documents, the vault password's hash and never the
// password, and reads the answers. scripts/test-passwords.sh runs the
// same code against a real Vaultwarden and Bitwarden's CLI.
import { afterEach, describe, expect, it } from 'vitest'
import { addKey, getSecret, groupCode, keysOff, methodsOn, startKey, turnOff, turnOn } from './twostep'
import { hearthRelay, useTransport } from './vault'

type Call = { method: string; path: string; body?: unknown }

function record(answers: Record<string, unknown>): Call[] {
  const calls: Call[] = []
  useTransport({
    json: async <T,>(method: string, path: string, body?: unknown) => {
      calls.push({ method, path, body })
      return answers[`${method} ${path}`] as T
    },
    raw: async () => new Response(),
  })
  return calls
}

afterEach(() => useTransport(hearthRelay))

describe('two-step login', () => {
  it('reads which methods are on', async () => {
    record({ 'GET /api/two-factor': { data: [{ type: 1, enabled: true }, { type: 0, enabled: false }] } })
    expect(await methodsOn()).toEqual({ authenticator: false, keys: false })
    record({ 'GET /api/two-factor': { data: [{ type: 0, enabled: true }] } })
    expect(await methodsOn()).toEqual({ authenticator: true, keys: false })
    record({ 'GET /api/two-factor': { data: [{ type: 7, enabled: true }, { type: 0, enabled: true }] } })
    expect(await methodsOn()).toEqual({ authenticator: true, keys: true })
    record({ 'GET /api/two-factor': { data: [] } })
    expect(await methodsOn()).toEqual({ authenticator: false, keys: false })
  })

  it('asks for the secret with the hash', async () => {
    const calls = record({ 'POST /api/two-factor/get-authenticator': { authenticator: { enabled: false, key: 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567' }, userVerificationToken: 'tok' } })
    expect(await getSecret('hash==')).toEqual({ key: 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567', token: 'tok', enabled: false })
    expect(calls).toEqual([{ method: 'POST', path: '/api/two-factor/get-authenticator', body: { masterPasswordHash: 'hash==' } }])
  })

  it('turns on with the code and the token, then fetches the recovery code', async () => {
    const calls = record({
      'PUT /api/two-factor/authenticator': { authenticator: { enabled: true } },
      'POST /api/two-factor/get-recover': { code: 'abcd2345efgh6723ijklmnopqrstuvwx' },
    })
    expect(await turnOn('hash==', { key: 'SECRET', token: 'tok', enabled: false }, ' 123 456 ')).toBe('ABCD 2345 EFGH 6723 IJKL MNOP QRST UVWX')
    expect(calls).toEqual([
      { method: 'PUT', path: '/api/two-factor/authenticator', body: { key: 'SECRET', token: '123456', userVerificationToken: 'tok' } },
      { method: 'POST', path: '/api/two-factor/get-recover', body: { masterPasswordHash: 'hash==' } },
    ])
  })

  it('is on even when the recovery code cannot be read', async () => {
    // (The record has no answer for it: reading its code throws.)
    record({ 'PUT /api/two-factor/authenticator': { authenticator: { enabled: true } } })
    expect(await turnOn('hash==', { key: 'SECRET', token: 'tok', enabled: false }, '123456')).toBe('')
  })

  it('turns off with the secret in use and a fresh token', async () => {
    const calls = record({
      'POST /api/two-factor/get-authenticator': { authenticator: { enabled: true, key: 'INUSE' }, userVerificationToken: 'tok2' },
      'DELETE /api/two-factor/authenticator': {},
    })
    await turnOff('hash==')
    expect(calls).toEqual([
      { method: 'POST', path: '/api/two-factor/get-authenticator', body: { masterPasswordHash: 'hash==' } },
      { method: 'DELETE', path: '/api/two-factor/authenticator', body: { key: 'INUSE', userVerificationToken: 'tok2' } },
    ])
    // Already off: nothing more is sent.
    const again = record({ 'POST /api/two-factor/get-authenticator': { authenticator: { enabled: false, key: 'NEW' }, userVerificationToken: 't' } })
    await turnOff('hash==')
    expect(again).toHaveLength(1)
  })

  it('groups a recovery code in fours', () => {
    expect(groupCode('abcdefgh')).toBe('ABCD EFGH')
    expect(groupCode('ABCD EFGH IJ')).toBe('ABCD EFGH IJ')
  })
})

describe('security keys', () => {
  const options = { rp: { id: 'vault.example', name: 'https://vault.example' }, challenge: 'Y2hhbGxlbmdl', status: 'ok', errorMessage: '' }

  it('asks for the keys with the hash, then for options with the token, and picks the first free id', async () => {
    const calls = record({
      'POST /api/two-factor/get-webauthn': { webAuthn: { enabled: true, keys: [{ id: 1, name: 'A' }, { id: 3, name: 'B' }] }, userVerificationToken: 'tok' },
      'POST /api/two-factor/get-webauthn-challenge': { options },
    })
    const req = await startKey('hash==')
    // Vaultwarden's own status fields are not handed to the browser.
    expect(req).toEqual({ options: { rp: options.rp, challenge: options.challenge }, token: 'tok', id: 2 })
    expect(calls).toEqual([
      { method: 'POST', path: '/api/two-factor/get-webauthn', body: { masterPasswordHash: 'hash==' } },
      { method: 'POST', path: '/api/two-factor/get-webauthn-challenge', body: { userVerificationToken: 'tok' } },
    ])
  })

  it('refuses a sixth key before asking for options', async () => {
    const calls = record({
      'POST /api/two-factor/get-webauthn': { webAuthn: { enabled: true, keys: [1, 2, 3, 4, 5].map((id) => ({ id, name: 'k' })) }, userVerificationToken: 'tok' },
    })
    await expect(startKey('hash==')).rejects.toThrow('At most 5 security keys')
    expect(calls).toHaveLength(1)
  })

  it('adds the key with its name and the answer, then fetches the recovery code', async () => {
    const answer = { id: 'cred', rawId: 'cred', type: 'public-key', response: { attestationObject: 'a', clientDataJSON: 'c' } }
    const calls = record({
      'PUT /api/two-factor/webauthn': { webAuthn: { enabled: true } },
      'POST /api/two-factor/get-recover': { code: 'abcd2345efgh6723ijklmnopqrstuvwx' },
    })
    expect(await addKey('hash==', { options: {}, token: 'tok', id: 2 }, 'Desk key', answer)).toBe('ABCD 2345 EFGH 6723 IJKL MNOP QRST UVWX')
    expect(calls).toEqual([
      { method: 'PUT', path: '/api/two-factor/webauthn', body: { id: 2, name: 'Desk key', deviceResponse: answer, userVerificationToken: 'tok' } },
      { method: 'POST', path: '/api/two-factor/get-recover', body: { masterPasswordHash: 'hash==' } },
    ])
  })

  it('turns every key off with a fresh token, and sends nothing more when there are none', async () => {
    const calls = record({
      'POST /api/two-factor/get-webauthn': { webAuthn: { enabled: true, keys: [{ id: 1, name: 'A' }] }, userVerificationToken: 'tok' },
      'DELETE /api/two-factor/webauthn/all': {},
    })
    await keysOff('hash==')
    expect(calls[1]).toEqual({ method: 'DELETE', path: '/api/two-factor/webauthn/all', body: { userVerificationToken: 'tok' } })
    const none = record({ 'POST /api/two-factor/get-webauthn': { webAuthn: { enabled: false, keys: [] }, userVerificationToken: 't' } })
    await keysOff('hash==')
    expect(none).toHaveLength(1)
  })
})
