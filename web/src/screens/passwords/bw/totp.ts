// One-time codes (TOTP, RFC 6238) from what an item keeps in its
// authenticator key field, in the forms Bitwarden accepts: a base32
// secret, an otpauth://totp/ address (with its algorithm, digits and
// period), or steam://<secret> (Steam's five-letter codes). Computed here
// with WebCrypto's HMAC; the secret never leaves the page.

export type Totp = { secret: Uint8Array; algorithm: 'SHA-1' | 'SHA-256' | 'SHA-512'; digits: number; period: number; steam: boolean }

const B32 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'

export function base32(s: string): Uint8Array {
  const clean = s.toUpperCase().replace(/[\s=-]/g, '')
  const out: number[] = []
  let bits = 0, value = 0
  for (const ch of clean) {
    const v = B32.indexOf(ch)
    if (v < 0) throw new Error('Not a base32 key')
    value = (value << 5) | v
    bits += 5
    if (bits >= 8) {
      out.push((value >>> (bits - 8)) & 0xff)
      bits -= 8
    }
  }
  return new Uint8Array(out)
}

// parseTotp reads the field; null when it is not a key.
export function parseTotp(field: string): Totp | null {
  const s = field.trim()
  if (!s) return null
  try {
    if (/^steam:\/\//i.test(s)) return { secret: base32(s.slice(8)), algorithm: 'SHA-1', digits: 5, period: 30, steam: true }
    if (/^otpauth:\/\/totp\//i.test(s)) {
      const u = new URL(s)
      const p = u.searchParams
      const alg = (p.get('algorithm') ?? 'SHA1').toUpperCase()
      const digits = Number(p.get('digits') ?? 6)
      const period = Number(p.get('period') ?? 30)
      return {
        secret: base32(p.get('secret') ?? ''),
        algorithm: alg === 'SHA256' ? 'SHA-256' : alg === 'SHA512' ? 'SHA-512' : 'SHA-1',
        digits: digits >= 5 && digits <= 10 ? digits : 6,
        period: period > 0 && period <= 300 ? period : 30,
        steam: false,
      }
    }
    const secret = base32(s)
    return secret.length ? { secret, algorithm: 'SHA-1', digits: 6, period: 30, steam: false } : null
  } catch {
    return null
  }
}

const STEAM = '23456789BCDFGHJKMNPQRTVWXY'

// code is the code for a moment (milliseconds since 1970).
export async function code(t: Totp, at: number): Promise<string> {
  const counter = Math.floor(at / 1000 / t.period)
  const msg = new Uint8Array(8)
  new DataView(msg.buffer).setUint32(4, counter >>> 0)
  new DataView(msg.buffer).setUint32(0, Math.floor(counter / 2 ** 32))
  const key = await crypto.subtle.importKey('raw', t.secret as BufferSource, { name: 'HMAC', hash: t.algorithm }, false, ['sign'])
  const h = new Uint8Array(await crypto.subtle.sign('HMAC', key, msg))
  const off = h[h.length - 1] & 0x0f
  let bin = ((h[off] & 0x7f) << 24) | (h[off + 1] << 16) | (h[off + 2] << 8) | h[off + 3]
  if (t.steam) {
    let out = ''
    for (let i = 0; i < 5; i++) {
      out += STEAM[bin % STEAM.length]
      bin = Math.floor(bin / STEAM.length)
    }
    return out
  }
  return String(bin % 10 ** t.digits).padStart(t.digits, '0')
}

// remaining is the seconds left before the code changes.
export function remaining(t: Totp, at: number): number {
  return t.period - (Math.floor(at / 1000) % t.period)
}
