// A Bitwarden account's keys: made for a new account, and opened with
// the vault password. The values sent to a server are exactly those
// Bitwarden's registration sends: never the password or a usable key.
import { b64 } from './bytes'
import { authHash, BwError, decrypt, encrypt, masterKey, normEmail, rsaGenerate, stretch, symKey, type Argon2, type Kdf, type SymKey } from './crypto'
import type { WireSync } from './model'

// derive is the vault password's two derived values for an account: the
// hash the server checks, and the stretched key that wraps the user key.
export async function derive(password: string, email: string, kdf: Kdf, argon2: Argon2): Promise<{ hash: string; stretched: SymKey }> {
  const master = await masterKey(password, normEmail(email), kdf, argon2)
  try {
    const [hash, stretched] = await Promise.all([authHash(master, password), stretch(master)])
    return { hash, stretched }
  } finally {
    master.fill(0)
  }
}

// NewAccount is what registration sends, and the user key kept here.
export type NewAccount = {
  authHash: string
  wrappedUserKey: string
  publicKey: string
  wrappedPrivateKey: string
  kdf: Kdf
  userKey: SymKey
}

export async function makeAccount(password: string, email: string, kdf: Kdf, argon2: Argon2): Promise<NewAccount> {
  const { hash, stretched } = await derive(password, email, kdf, argon2)
  const userKey = await symKey(crypto.getRandomValues(new Uint8Array(64)))
  const pair = await rsaGenerate()
  try {
    return {
      authHash: hash, kdf, userKey,
      wrappedUserKey: await encrypt(stretched, userKey.raw),
      publicKey: b64(pair.publicKey),
      wrappedPrivateKey: await encrypt(userKey, pair.privateKey),
    }
  } finally {
    pair.privateKey.fill(0)
    stretched.raw.fill(0)
  }
}

// kdfOf is the account's key derivation settings, as its sync carries them.
export function kdfOf(s: WireSync): Kdf {
  const k = s.userDecryption?.masterPasswordUnlock?.kdf
  if (!k) throw new BwError('This account has no vault password')
  return { type: k.kdfType as 0 | 1, iterations: k.iterations, memory: k.memory, parallelism: k.parallelism }
}

// openUserKey unwraps the user key with the vault password. A wrong
// password fails the wrapped key's MAC: checked here, nothing is sent.
export async function openUserKey(s: WireSync, email: string, password: string, argon2: Argon2): Promise<SymKey> {
  const { stretched } = await derive(password, email, kdfOf(s), argon2)
  try {
    return await symKey(await decrypt(stretched, s.profile.key))
  } catch {
    throw new BwError('Wrong vault password')
  } finally {
    stretched.raw.fill(0)
  }
}
