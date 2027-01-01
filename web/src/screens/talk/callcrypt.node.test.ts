// What a phone seals in a call, by LiveKit's rule for phones worked out here
// with OpenSSL, opened with the key as LiveKit's web library derives it.
// @vitest-environment node
import { createCipheriv, pbkdf2Sync, randomBytes } from 'node:crypto'
import { expect, it } from 'vitest'
import { callKey } from './callcrypt'
import type { Kit } from './worker'

it('opens what a phone seals', async () => {
  const raw = new Uint8Array(randomBytes(32))
  const k = { callKeys: new Map(), pendingCall: new Map([['aa', { raw: raw, n: 0, start: 0 }]]) } as unknown as Kit
  const { key } = await callKey(k, { room: 2, seq: 10, start: 10, client: 'aa' })
  const iv = randomBytes(12)
  const phone = createCipheriv('aes-128-gcm', pbkdf2Sync(raw, 'LKFrameEncryptionKey', 100_000, 16, 'sha256'), iv)
  const sealed = Buffer.concat([phone.update('a frame'), phone.final(), phone.getAuthTag()])
  const aes = await crypto.subtle.deriveKey({ name: key.algorithm.name, salt: new TextEncoder().encode('LKFrameEncryptionKey'), hash: 'SHA-256', iterations: 100_000, info: new ArrayBuffer(128) } as Pbkdf2Params, key, { name: 'AES-GCM', length: 128 }, false, ['decrypt'])
  expect(Buffer.from(await crypto.subtle.decrypt({ name: 'AES-GCM', iv }, aes, sealed)).toString()).toBe('a frame')
})
