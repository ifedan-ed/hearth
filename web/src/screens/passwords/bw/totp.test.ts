// @vitest-environment node
// One-time codes against RFC 6238's own test vectors (appendix B), and the
// forms an authenticator key takes.
import { describe, expect, it } from 'vitest'
import { base32, code, parseTotp, remaining, type Totp } from './totp'

const enc = (s: string) => new TextEncoder().encode(s)
const at = (secret: string, algorithm: Totp['algorithm']): Totp => ({ secret: enc(secret), algorithm, digits: 8, period: 30, steam: false })
const SHA1 = at('12345678901234567890', 'SHA-1')
const SHA256 = at('12345678901234567890123456789012', 'SHA-256')
const SHA512 = at('1234567890123456789012345678901234567890123456789012345678901234', 'SHA-512')

describe('RFC 6238 vectors', () => {
  const rows: [number, string, string, string][] = [
    [59, '94287082', '46119246', '90693936'],
    [1111111109, '07081804', '68084774', '25091201'],
    [1111111111, '14050471', '67062674', '99943326'],
    [1234567890, '89005924', '91819424', '93441116'],
    [2000000000, '69279037', '90698825', '38618901'],
    [20000000000, '65353130', '77737706', '47863826'],
  ]
  for (const [t, s1, s256, s512] of rows) {
    it(`at ${t}`, async () => {
      expect(await code(SHA1, t * 1000)).toBe(s1)
      expect(await code(SHA256, t * 1000)).toBe(s256)
      expect(await code(SHA512, t * 1000)).toBe(s512)
    })
  }
})

describe('keys', () => {
  it('reads base32 with spaces, lower case and padding', () => {
    expect(base32('GEZD GNBV gy3t qojq====')).toEqual(enc('1234567890'))
    expect(() => base32('not base32!')).toThrow()
  })
  it('reads otpauth addresses', () => {
    const t = parseTotp('otpauth://totp/Fake:ada@example.test?secret=JBSWY3DPEHPK3PXP&issuer=Fake&algorithm=SHA256&digits=8&period=60')!
    expect(t).toMatchObject({ algorithm: 'SHA-256', digits: 8, period: 60, steam: false })
    expect(remaining(t, 0)).toBe(60)
    expect(remaining(t, 59_000)).toBe(1)
  })
  it('reads plain keys and Steam keys, and refuses others', async () => {
    expect(parseTotp('JBSWY3DPEHPK3PXP')).toMatchObject({ digits: 6, period: 30 })
    const steam = parseTotp('steam://JBSWY3DPEHPK3PXP')!
    expect(await code(steam, 1_700_000_000_000)).toMatch(/^[23456789BCDFGHJKMNPQRTVWXY]{5}$/)
    expect(parseTotp('')).toBeNull()
    expect(parseTotp('hello world!')).toBeNull()
  })
})
