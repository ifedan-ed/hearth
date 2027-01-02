// Two-step login for Bitwarden's own apps: an authenticator app's code,
// or a security key, asked after the vault password when an app signs in
// to the public address. Vaultwarden's own web vault, where this is normally set up, is
// off, so Passwords settings do it here, with the calls Bitwarden's API
// has for its web vault (written from that API as Vaultwarden 1.37
// serves it, as the rest of ./bw):
//
//   GET    /api/two-factor                    which methods are on
//   POST   /api/two-factor/get-authenticator  the secret, and a short-lived
//                                            token bound to it; the vault
//                                            password's hash proves it is
//                                            the owner asking
//   PUT    /api/two-factor/authenticator      on: the secret, a code made
//                                            from it, the token
//   POST   /api/two-factor/get-recover        the recovery code (the hash
//                                            again)
//   DELETE /api/two-factor/authenticator      off: the secret and a token
//                                            from get-authenticator
//
// and for security keys (WebAuthn):
//
//   POST   /api/two-factor/get-webauthn       the account's keys, and a
//                                            token bound to them (the hash)
//   POST   /api/two-factor/get-webauthn-challenge
//                                            creation options for one more
//                                            key (the token)
//   PUT    /api/two-factor/webauthn           the browser's answer, from
//                                            Hearth's key page on the
//                                            vault's address (../securityKey)
//   DELETE /api/two-factor/webauthn/all       every key off (the token)
//
// Only the vault password's authentication hash (derive in ./account) is
// sent, never the password. The calls go through the same transport as
// the vault's (Hearth's relay in the app, a throwaway Vaultwarden in
// scripts/test-passwords.sh).
import { BwError } from './crypto'
import { vw } from './vault'

// Bitwarden's numbers for the methods Passwords offers
// (TwoFactorProviderType): the authenticator app and security keys.
export const AUTHENTICATOR = 0
export const SECURITY_KEY = 7

type Provider = { type: number; enabled: boolean }

// Methods: which of the offered methods are on.
export type Methods = { authenticator: boolean; keys: boolean }

// Secret is what turning the method on works with: the secret the
// authenticator app will hold (20 bytes in base32, 32 characters, made by
// the server) and the token that ties the next call to it.
export type Secret = { key: string; token: string; enabled: boolean }

// methodsOn reads which methods are on, in one call.
export async function methodsOn(): Promise<Methods> {
  const r = await vw<{ data: Provider[] }>('GET', '/api/two-factor')
  const on = (type: number) => r.data.some((p) => p.type === type && p.enabled)
  return { authenticator: on(AUTHENTICATOR), keys: on(SECURITY_KEY) }
}

// getSecret asks for the method's secret with the vault password's hash:
// a new one while the method is off, the one in use while it is on.
export async function getSecret(hash: string): Promise<Secret> {
  const r = await vw<{ authenticator: { enabled: boolean; key: string }; userVerificationToken: string }>(
    'POST', '/api/two-factor/get-authenticator', { masterPasswordHash: hash })
  return { key: r.authenticator.key, token: r.userVerificationToken, enabled: r.authenticator.enabled }
}

// turnOn switches the method on with a code the app made from the secret
// (so a secret typed wrong into the app is caught before it can lock
// anyone out), and returns the recovery code: the way in when the app is
// lost, shown once. '' when the method is on and the code could not be
// read (recoveryCode asks again).
export async function turnOn(hash: string, s: Secret, code: string): Promise<string> {
  await vw('PUT', '/api/two-factor/authenticator', { key: s.key, token: code.replace(/\s/g, ''), userVerificationToken: s.token })
  return recoveryCode(hash).catch(() => '')
}

// recoveryCode is the account's one recovery code, whichever method made
// it (Vaultwarden makes it with the first method and keeps it).
export async function recoveryCode(hash: string): Promise<string> {
  const r = await vw<{ code: string }>('POST', '/api/two-factor/get-recover', { masterPasswordHash: hash })
  return groupCode(r.code)
}

// turnOff switches the method off; the vault password alone signs in
// again.
export async function turnOff(hash: string): Promise<void> {
  const s = await getSecret(hash)
  if (!s.enabled) return
  await vw('DELETE', '/api/two-factor/authenticator', { key: s.key, userVerificationToken: s.token })
}

// groupCode writes a recovery code in groups of four, for reading and
// copying down; Bitwarden ignores the spaces and the case when it is used.
export function groupCode(code: string): string {
  return code.replace(/\s/g, '').toUpperCase().replace(/(.{4})(?=.)/g, '$1 ')
}

// MAX_KEYS is how many security keys Bitwarden keeps for an account (its
// ids are 1 to 5).
export const MAX_KEYS = 5

type KeyList = { webAuthn: { enabled: boolean; keys: { id: number; name: string }[] }; userVerificationToken: string }

// KeyRequest is one more key, under way: the creation options for the
// browser (Vaultwarden's JSON, binary values in base64url), the token
// that ties the answer to this account's keys, and the id the key will
// have.
export type KeyRequest = { options: Record<string, unknown>; token: string; id: number }

// startKey asks for one more key's creation options with the vault
// password's hash. Vaultwarden keeps the challenge until the answer
// comes (or the next request replaces it).
export async function startKey(hash: string): Promise<KeyRequest> {
  const list = await vw<KeyList>('POST', '/api/two-factor/get-webauthn', { masterPasswordHash: hash })
  const used = new Set(list.webAuthn.keys.map((k) => k.id))
  const id = [1, 2, 3, 4, 5].find((n) => !used.has(n))
  if (id === undefined) throw new BwError(`At most ${MAX_KEYS} security keys`)
  const r = await vw<{ options: Record<string, unknown> }>('POST', '/api/two-factor/get-webauthn-challenge', { userVerificationToken: list.userVerificationToken })
  // Vaultwarden adds its own status fields to the options; the browser
  // takes only WebAuthn's.
  const { status: _s, errorMessage: _e, ...options } = r.options
  return { options, token: list.userVerificationToken, id }
}

// addKey hands Vaultwarden the browser's answer (from Hearth's key page)
// under the person's name for the key, and returns the recovery code ('':
// as turnOn's).
export async function addKey(hash: string, req: KeyRequest, name: string, answer: unknown): Promise<string> {
  await vw('PUT', '/api/two-factor/webauthn', { id: req.id, name, deviceResponse: answer, userVerificationToken: req.token })
  return recoveryCode(hash).catch(() => '')
}

// keysOff removes every security key of the account.
export async function keysOff(hash: string): Promise<void> {
  const list = await vw<KeyList>('POST', '/api/two-factor/get-webauthn', { masterPasswordHash: hash })
  if (!list.webAuthn.keys.length) return
  await vw('DELETE', '/api/two-factor/webauthn/all', { userVerificationToken: list.userVerificationToken })
}
