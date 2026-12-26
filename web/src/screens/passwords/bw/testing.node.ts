// For the tests only (never imported by the app): Hearth's WebAssembly
// loaded in Node, and an account moved to Bitwarden's second encryption
// (V2) the way its apps do it.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import * as core from '../../../crypt/pkg/hearth_crypt_wasm.js'
import * as vault from '../../../crypt/pkg/hearth_vault_wasm.js'
import { derive, kdfOf } from './account'
import { fromB64 } from './bytes'
import { decryptCipher, encryptItem } from './cipher'
import { encrypt, keyId, symKey, unwrapKey, wrapKey, encryptText, decryptText, type Argon2, type SymKey } from './crypto'
import type { WireSync } from './model'
import { useV2 } from './v2'

const file = (path: string) => readFileSync(fileURLToPath(new URL(path, import.meta.url)))

let ready = false

export const nodeArgon2: Argon2 = async (password, salt, memoryKiB, passes, lanes) => {
  if (!ready) {
    core.initSync({ module: file('../../../crypt/pkg/hearth_crypt_wasm_bg.wasm') })
    ready = true
  }
  return core.argon2id(password, salt, memoryKiB, passes, lanes)
}

useV2(async () => {
  vault.initSync({ module: file('../../../crypt/pkg/hearth_vault_wasm_bg.wasm') })
  return vault
})

// Bitwarden's own test values; the account keys the tests use are its, so
// that nothing here has to sign anything.
export const vectors = JSON.parse(file('../../../../../crypt/vectors/bitwarden.json').toString())
const keys = vectors.account as Record<string, string>

// withTestPair gives a new V1 account the key pair the V2 keys are signed
// for: a move keeps the account's public key.
export async function withTestPair<T extends { userKey: SymKey }>(a: T): Promise<T & { publicKey: string; wrappedPrivateKey: string }> {
  return { ...a, publicKey: keys.publicKey, wrappedPrivateKey: await encrypt(a.userKey, fromB64(keys.rawPrivateKey)) }
}

type Json = (method: string, path: string, body?: unknown) => Promise<unknown>

// moveToV2 gives a V1 account (withTestPair) the V2 keys, with everything
// in it encrypted anew. keep: the way that leaves sessions signed in and an
// upgrade token for them; otherwise the way that ends them.
export async function moveToV2(json: Json, email: string, password: string, keep: boolean): Promise<SymKey> {
  const s = (await json('GET', '/api/sync?excludeDomains=true')) as WireSync
  const { hash, stretched } = await derive(password, email, kdfOf(s), nodeArgon2)
  const old = await unwrapKey(stretched, s.profile.key)
  const key = await symKey(fromB64(keys.userKey))
  const ciphers = await Promise.all(s.ciphers.filter((c) => !c.organizationId).map(async (c) => {
    const own = c.key ? await wrapKey(key, await unwrapKey(old, c.key)) : null
    const it = await decryptCipher(c, old)
    // An item with its own key keeps every value; one without gets each
    // under the new key, its attachments' names and keys too.
    const files = own ? [] : await Promise.all((c.attachments ?? []).map(async (a) => [a.id, {
      fileName: await encryptText(key, await decryptText(old, a.fileName)), key: await wrapKey(key, await unwrapKey(old, a.key!)),
    }]))
    return { ...(await encryptItem({ ...it, keyStr: own }, key, s.profile.id, false)), id: c.id, attachments2: Object.fromEntries(files) }
  }))
  const folders = await Promise.all(s.folders.map(async (f) => ({ id: f.id, name: await encryptText(key, await decryptText(old, f.name)) })))
  const oldUserKeyId = await keyId(old), newUserKeyId = await keyId(key)
  const wrapped = await wrapKey(stretched, key)
  const kdf = s.userDecryption!.masterPasswordUnlock!.kdf
  const state = {
    publicKeyEncryptionKeyPair: { wrappedPrivateKey: keys.privateKey, publicKey: keys.publicKey, signedPublicKey: keys.signedPublicKey },
    signatureKeyPair: { wrappedSigningKey: keys.signingKey, verifyingKey: keys.verifyingKey, signatureAlgorithm: 'mldsa44' },
    securityState: { securityState: keys.securityState, securityVersion: keys.securityVersion },
  }
  const unlock = { emergencyAccessUnlockData: [], organizationAccountRecoveryUnlockData: [], passkeyUnlockData: [], deviceKeyUnlockData: [] }
  const rest = { accountData: { ciphers, folders, sends: [] }, oldUserKeyId, newUserKeyId }
  if (keep) {
    await json('POST', '/api/accounts/key-management/rotate-user-keys', {
      ...rest, wrappedAccountCryptographicState: state,
      unlockData: { ...unlock, v2UpgradeToken: { wrappedUserKey1: await wrapKey(key, old), wrappedUserKey2: await wrapKey(old, key) } },
      unlockMethodData: { unlockMethod: 1, masterPasswordUnlockData: { salt: email, kdf, masterKeyWrappedUserKey: wrapped, containedKeyId: newUserKeyId } },
    })
  } else {
    await json('POST', '/api/accounts/key-management/rotate-user-account-keys', {
      ...rest, oldMasterKeyAuthenticationHash: hash,
      accountKeys: { ...state, userKeyEncryptedAccountPrivateKey: keys.privateKey, accountPublicKey: keys.publicKey },
      accountUnlockData: { ...unlock, masterPasswordUnlockData: {
        ...kdf, email, masterKeyAuthenticationHash: hash, masterKeyEncryptedUserKey: wrapped, containedKeyId: newUserKeyId,
      } },
    })
  }
  return key
}
