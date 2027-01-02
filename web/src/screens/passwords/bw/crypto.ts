// Bitwarden's cryptography as its published security whitepaper and help
// pages describe it, written for Hearth (docs/decisions.md, "Passwords":
// no Bitwarden client code was copied). Everything runs on WebCrypto
// except Argon2id, which browsers lack and which the caller hands in
// (Hearth's Rust core, through its worker: ./kdf.ts).
//
//   master key     = PBKDF2-SHA256(password, email, n) or
//                    Argon2id(password, SHA-256(email), m, t, p): 32 bytes
//   auth hash      = PBKDF2-SHA256(master key, password, 1): what the
//                    server checks; never the password or the master key
//   stretched key  = HKDF-Expand(master key, "enc") || HKDF-Expand(.., "mac")
//   user key       = 64 random bytes (AES-256 key || HMAC-SHA256 key),
//                    stored wrapped by the stretched key
//   cipher string  = "2." iv "|" AES-256-CBC(data) "|" HMAC-SHA256(iv||data)
//   RSA            = 2048-bit, its private key (PKCS#8) wrapped by the user
//                    key; organisation keys wrapped for it with RSA-OAEP
//                    SHA-1 ("4." cipher strings)
//
// That is the first account encryption (V1). In the second (V2) the user
// key is a COSE key and its cipher strings start with "7.": ./v2.ts does
// those, and the functions here choose by the key and the string.
//
// Keys live in memory only. A SymKey keeps its raw bytes so it can be
// handed to "Unlock with Hearth's sign-in" and overwritten on lock; the
// CryptoKeys made from them are not extractable.
import { ApiError } from '../../../api/client'
import { b64, concat, fromB64, utf8, fromUtf8 } from './bytes'
import { v2, type V2 } from './v2'

const subtle = () => globalThis.crypto.subtle

export function random(n: number): Uint8Array {
  return globalThis.crypto.getRandomValues(new Uint8Array(n))
}

// ----------------------------------------------------------------- keys --

// SymKey is an AES-256-CBC key with its HMAC-SHA256 key (64 bytes in all),
// or a V2 user key: raw is then its padded COSE key, always longer, and
// cbc is null.
export type SymKey = { raw: Uint8Array; cbc: { enc: CryptoKey; mac: CryptoKey } | null }

const V1_LEN = 64

export async function symKey(raw: Uint8Array): Promise<SymKey> {
  if (raw.length > V1_LEN) {
    await inV2((m) => m.keyId(raw))
    return { raw, cbc: null }
  }
  if (raw.length !== V1_LEN) throw new BwError('A vault key must be 64 bytes')
  const [enc, mac] = await Promise.all([
    subtle().importKey('raw', raw.slice(0, 32) as BufferSource, 'AES-CBC', false, ['encrypt', 'decrypt']),
    subtle().importKey('raw', raw.slice(32) as BufferSource, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign', 'verify']),
  ])
  return { raw, cbc: { enc, mac } }
}

// inV2 runs one of the V2 module's functions; its refusals are BwErrors.
export async function inV2<T>(f: (m: V2) => T): Promise<T> {
  const m = await v2()
  try {
    return f(m)
  } catch (e) {
    throw new BwError(e instanceof Error ? e.message : String(e))
  }
}

// keyId names a key as the server does, so that it can refuse a value
// made with a key the account no longer has. A V1 key's id is its COSE
// thumbprint (RFC 9679): SHA-256 of the CBOR map {1: 4, -1: key}, cut to
// 16 bytes.
export async function keyId(key: SymKey): Promise<string> {
  if (!key.cbc) return inV2((m) => m.keyId(key.raw))
  const id = (await sha256(concat(new Uint8Array([0xa2, 0x01, 0x04, 0x20, 0x58, 0x40]), key.raw))).subarray(0, 16)
  return Array.from(id, (b) => b.toString(16).padStart(2, '0')).join('')
}

export const newSymKey = () => symKey(random(64))

// forget overwrites a key's raw bytes (lock). The CryptoKeys cannot be
// wiped by script; dropping every reference is all a page can do.
export function forget(k: SymKey | null | undefined) {
  k?.raw.fill(0)
}

// bytesOf is a key's bytes to store or to send, never of one forgotten
// meanwhile (the vault was locked): the zeros in their place would be kept
// as the key, and nothing would open again.
export function bytesOf(k: SymKey): Uint8Array {
  if (k.raw.every((b) => !b)) throw new BwError('The vault is locked')
  return k.raw
}

// BwError is a refusal of the vault's cryptography: a wrong password, a
// value that does not authenticate. Its message is for people, shown as
// any refusal from the server is.
export class BwError extends ApiError {
  constructor(message: string) {
    super(0, 'vault', message)
  }
}

// ------------------------------------------------------- cipher strings --

// Cipher string types (Bitwarden's EncryptionType).
const AES_HMAC = 2
const RSA_OAEP_SHA256 = 3
const RSA_OAEP_SHA1 = 4

async function hmac(key: CryptoKey, data: Uint8Array): Promise<Uint8Array> {
  return new Uint8Array(await subtle().sign('HMAC', key, data as BufferSource))
}

// Constant-time comparison of two MACs.
function same(a: Uint8Array, b: Uint8Array): boolean {
  if (a.length !== b.length) return false
  let d = 0
  for (let i = 0; i < a.length; i++) d |= a[i] ^ b[i]
  return d === 0
}

// cbcSeal is AES-256-CBC with its HMAC over IV and data: the parts of a
// type 2 value.
async function cbcSeal(key: SymKey, data: Uint8Array): Promise<{ iv: Uint8Array; ct: Uint8Array; mac: Uint8Array }> {
  if (!key.cbc) throw new BwError('Not a key for this kind of value')
  const iv = random(16)
  const ct = new Uint8Array(await subtle().encrypt({ name: 'AES-CBC', iv: iv as BufferSource }, key.cbc.enc, data as BufferSource))
  return { iv, ct, mac: await hmac(key.cbc.mac, concat(iv, ct)) }
}

// cbcOpen checks the MAC first; a value that does not authenticate is
// refused, never decrypted.
async function cbcOpen(key: SymKey, iv: Uint8Array, ct: Uint8Array, mac: Uint8Array): Promise<Uint8Array> {
  if (!key.cbc || !same(await hmac(key.cbc.mac, concat(iv, ct)), mac)) throw new BwError('The value does not authenticate')
  return new Uint8Array(await subtle().decrypt({ name: 'AES-CBC', iv: iv as BufferSource }, key.cbc.enc, ct as BufferSource))
}

// encrypt makes a type 2 cipher string of bytes.
export async function encrypt(key: SymKey, data: Uint8Array): Promise<string> {
  const { iv, ct, mac } = await cbcSeal(key, data)
  return `${AES_HMAC}.${b64(iv)}|${b64(ct)}|${b64(mac)}`
}

export async function encryptText(key: SymKey, text: string): Promise<string> {
  return key.cbc ? encrypt(key, utf8(text)) : inV2((m) => m.sealString(bytesOf(key), utf8(text)))
}

// wrapKey and unwrapKey: a key encrypted with another key.
export async function wrapKey(key: SymKey, inner: SymKey): Promise<string> {
  return key.cbc ? encrypt(key, bytesOf(inner)) : inV2((m) => m.sealKey(bytesOf(key), bytesOf(inner)))
}

export async function unwrapKey(key: SymKey, s: string): Promise<SymKey> {
  return symKey(isV2(s) ? await inV2((m) => m.openKey(key.raw, s)) : await decrypt(key, s))
}

// encryptMaybe encrypts a text field, leaving an empty one null (as
// Bitwarden's clients send absent fields).
export async function encryptMaybe(key: SymKey, text: string | null | undefined): Promise<string | null> {
  return text ? encryptText(key, text) : null
}

// parse splits a cipher string into its type and parts.
function parse(s: string): { type: number; parts: Uint8Array[] } {
  const dot = s.indexOf('.')
  if (dot < 1) throw new BwError('Not a cipher string')
  const type = Number(s.slice(0, dot))
  return { type, parts: s.slice(dot + 1).split('|').map(fromB64) }
}

const isV2 = (s: string) => s.startsWith('7.')

// decrypt opens a cipher string of type 2 or 7.
export async function decrypt(key: SymKey, s: string): Promise<Uint8Array> {
  if (isV2(s)) return inV2((m) => m.openString(key.raw, s))
  const { type, parts } = parse(s)
  if (type !== AES_HMAC || parts.length !== 3) throw new BwError('Unsupported cipher string')
  return cbcOpen(key, parts[0], parts[1], parts[2])
}

export async function decryptText(key: SymKey, s: string): Promise<string> {
  return fromUtf8(await decrypt(key, s))
}

// decryptMaybe opens an optional text field.
export async function decryptMaybe(key: SymKey, s: string | null | undefined): Promise<string> {
  return s ? decryptText(key, s) : ''
}

// Encrypted files (attachments) are one buffer: the type byte, the IV, the
// MAC, then the data (Bitwarden's EncArrayBuffer).
export async function encryptFile(key: SymKey, data: Uint8Array): Promise<Uint8Array> {
  const { iv, ct, mac } = await cbcSeal(key, data)
  return concat(new Uint8Array([AES_HMAC]), iv, mac, ct)
}

export async function decryptFile(key: SymKey, buf: Uint8Array): Promise<Uint8Array> {
  if (buf[0] === 7) return inV2((m) => m.openFile(key.raw, buf))
  if (buf.length < 1 + 16 + 32 + 16 || buf[0] !== AES_HMAC) throw new BwError('Unsupported file encryption')
  return cbcOpen(key, buf.subarray(1, 17), buf.subarray(49), buf.subarray(17, 49))
}

// ------------------------------------------------------ key derivation --

// Kdf is an account's key derivation settings: type 0 PBKDF2-SHA256
// (iterations), type 1 Argon2id (iterations = passes, memory in MiB,
// parallelism = lanes).
export type Kdf = { type: 0 | 1; iterations: number; memory?: number | null; parallelism?: number | null }

// Bitwarden's defaults for new accounts.
export const DEFAULT_KDF: Kdf = { type: 1, iterations: 3, memory: 64, parallelism: 4 }

// Argon2 is Argon2id with a 32-byte output, supplied by the caller.
export type Argon2 = (password: Uint8Array, salt: Uint8Array, memoryKiB: number, passes: number, lanes: number) => Promise<Uint8Array>

async function pbkdf2(password: Uint8Array, salt: Uint8Array, iterations: number): Promise<Uint8Array> {
  const base = await subtle().importKey('raw', password as BufferSource, 'PBKDF2', false, ['deriveBits'])
  return new Uint8Array(await subtle().deriveBits({ name: 'PBKDF2', hash: 'SHA-256', salt: salt as BufferSource, iterations }, base, 256))
}

export async function sha256(data: Uint8Array): Promise<Uint8Array> {
  return new Uint8Array(await subtle().digest('SHA-256', data as BufferSource))
}

// An account's salt is its e-mail, trimmed and lower case.
export const normEmail = (email: string) => email.trim().toLowerCase()

// masterKey derives a 32-byte key from a password and a salt (an
// account's normalised e-mail, or a password-protected export's own
// random salt, used as it is).
export async function masterKey(password: string, saltText: string, kdf: Kdf, argon2: Argon2): Promise<Uint8Array> {
  const pw = utf8(password)
  const salt = utf8(saltText)
  if (kdf.type === 0) {
    if (kdf.iterations < 5000) throw new BwError('Key derivation too weak')
    return pbkdf2(pw, salt, kdf.iterations)
  }
  if (!kdf.memory || !kdf.parallelism) throw new BwError('Key derivation settings missing')
  return argon2(pw, await sha256(salt), kdf.memory * 1024, kdf.iterations, kdf.parallelism)
}

// authHash is what the server checks for this password: one PBKDF2 round
// over the master key, salted with the password.
export async function authHash(master: Uint8Array, password: string): Promise<string> {
  return b64(await pbkdf2(master, utf8(password), 1))
}

// expand is HKDF-Expand (RFC 5869) for one 32-byte block: Bitwarden uses
// the master key directly as the pseudorandom key, with no extract step.
async function expand(prk: Uint8Array, info: string): Promise<Uint8Array> {
  const k = await subtle().importKey('raw', prk as BufferSource, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign'])
  return hmac(k, concat(utf8(info), new Uint8Array([1])))
}

// stretch turns a 32-byte master key into the 64-byte key that wraps the
// user key.
export async function stretch(master: Uint8Array): Promise<SymKey> {
  const [enc, mac] = await Promise.all([expand(master, 'enc'), expand(master, 'mac')])
  return symKey(concat(enc, mac))
}

// ------------------------------------------------------------------ RSA --

// An RSA key pair as Bitwarden stores it: the public key as SPKI DER, the
// private key as PKCS#8 DER.
export type RsaPair = { publicKey: Uint8Array; privateKey: Uint8Array }

const OAEP1 = { name: 'RSA-OAEP', hash: 'SHA-1' }

export async function rsaGenerate(): Promise<RsaPair> {
  const k = await subtle().generateKey({ ...OAEP1, modulusLength: 2048, publicExponent: new Uint8Array([1, 0, 1]) }, true, ['encrypt', 'decrypt'])
  const [pub, priv] = await Promise.all([subtle().exportKey('spki', k.publicKey), subtle().exportKey('pkcs8', k.privateKey)])
  return { publicKey: new Uint8Array(pub), privateKey: new Uint8Array(priv) }
}

// rsaEncrypt wraps a key for a public key (a type 4 cipher string).
export async function rsaEncrypt(publicKey: Uint8Array, data: Uint8Array): Promise<string> {
  const k = await subtle().importKey('spki', publicKey as BufferSource, OAEP1, false, ['encrypt']).catch(() => {
    throw new BwError('This account has a kind of key Hearth does not know')
  })
  return `${RSA_OAEP_SHA1}.${b64(new Uint8Array(await subtle().encrypt(OAEP1, k, data as BufferSource)))}`
}

// rsaDecrypt opens a type 3 or 4 cipher string with a private key.
export async function rsaDecrypt(privateKey: Uint8Array, s: string): Promise<Uint8Array> {
  const { type, parts } = parse(s)
  const hash = type === RSA_OAEP_SHA1 ? 'SHA-1' : type === RSA_OAEP_SHA256 ? 'SHA-256' : ''
  if (!hash || parts.length < 1) throw new BwError('Unsupported key wrapping')
  const k = await subtle().importKey('pkcs8', privateKey as BufferSource, { name: 'RSA-OAEP', hash }, false, ['decrypt'])
  return new Uint8Array(await subtle().decrypt({ name: 'RSA-OAEP' }, k, parts[0] as BufferSource))
}
