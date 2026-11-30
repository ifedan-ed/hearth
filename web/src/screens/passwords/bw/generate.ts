// The password generator: passwords from chosen character sets, and
// passphrases from the EFF's long word list (7,776 words, 12.9 bits each;
// CC BY 3.0, Electronic Frontier Foundation). Randomness from
// crypto.getRandomValues, drawn without bias (rejection sampling), and
// every required set appears at least once, at a random place.

export type PasswordOptions = {
  length: number
  upper: boolean
  lower: boolean
  digits: boolean
  special: boolean
  minDigits: number
  minSpecial: number
  // Leave out characters easily confused (0 O 1 l I).
  avoidAmbiguous: boolean
}
export type PassphraseOptions = { words: number; separator: string; capitalize: boolean; includeNumber: boolean }

export const DEFAULT_PASSWORD: PasswordOptions = { length: 20, upper: true, lower: true, digits: true, special: true, minDigits: 1, minSpecial: 1, avoidAmbiguous: false }
export const DEFAULT_PASSPHRASE: PassphraseOptions = { words: 5, separator: '-', capitalize: false, includeNumber: false }

export const LIMITS = { minLength: 5, maxLength: 128, minWords: 3, maxWords: 20 }

// below is a uniform random whole number in [0, n).
export function below(n: number): number {
  if (n < 1 || n > 2 ** 32) throw new RangeError('below: out of range')
  const limit = Math.floor(2 ** 32 / n) * n
  const buf = new Uint32Array(1)
  for (;;) {
    crypto.getRandomValues(buf)
    if (buf[0] < limit) return buf[0] % n
  }
}

const pick = (s: string) => s[below(s.length)]

function shuffle<T>(xs: T[]): T[] {
  for (let i = xs.length - 1; i > 0; i--) {
    const j = below(i + 1)
    ;[xs[i], xs[j]] = [xs[j], xs[i]]
  }
  return xs
}

const SETS = {
  upper: 'ABCDEFGHIJKLMNOPQRSTUVWXYZ',
  lower: 'abcdefghijklmnopqrstuvwxyz',
  digits: '0123456789',
  special: '!@#$%^&*',
}
const AMBIGUOUS = /[0O1lI]/g

export function password(o: PasswordOptions): string {
  const length = Math.min(LIMITS.maxLength, Math.max(LIMITS.minLength, Math.round(o.length)))
  const set = (k: keyof typeof SETS) => (o.avoidAmbiguous ? SETS[k].replace(AMBIGUOUS, '') : SETS[k])
  const on = (['upper', 'lower', 'digits', 'special'] as const).filter((k) => o[k])
  if (!on.length) on.push('lower')
  const all = on.map(set).join('')
  const out: string[] = []
  // At least one of each chosen set, and the minimums asked for.
  for (const k of on) out.push(pick(set(k)))
  for (let i = 1; i < (o.digits ? o.minDigits : 0); i++) out.push(pick(set('digits')))
  for (let i = 1; i < (o.special ? o.minSpecial : 0); i++) out.push(pick(set('special')))
  while (out.length < length) out.push(pick(all))
  return shuffle(out).slice(0, length).join('')
}

let words: string[] | null = null

// wordList loads the word list (its own chunk, only when a passphrase is
// first asked for).
export async function wordList(): Promise<string[]> {
  if (!words) words = (await import('./eff-large-wordlist.txt?raw')).default.split('\n').filter(Boolean)
  return words
}

export function passphrase(o: PassphraseOptions, list: string[]): string {
  const n = Math.min(LIMITS.maxWords, Math.max(LIMITS.minWords, Math.round(o.words)))
  const ws = Array.from({ length: n }, () => {
    const w = list[below(list.length)]
    return o.capitalize ? w[0].toUpperCase() + w.slice(1) : w
  })
  if (o.includeNumber) {
    const i = below(n)
    ws[i] += String(below(10))
  }
  return ws.join(o.separator)
}

// strength is a rough measure for the bar under a password: bits of
// entropy as if drawn at random from the sets it uses (a generated one
// is exactly that; a typed one is weaker than it looks).
export function strength(pw: string): { bits: number; label: 'Weak' | 'Fair' | 'Good' | 'Strong' } {
  let pool = 0
  if (/[a-z]/.test(pw)) pool += 26
  if (/[A-Z]/.test(pw)) pool += 26
  if (/[0-9]/.test(pw)) pool += 10
  if (/[^a-zA-Z0-9]/.test(pw)) pool += 32
  const bits = Math.round(pw.length * Math.log2(pool || 1))
  return { bits, label: bits < 40 ? 'Weak' : bits < 60 ? 'Fair' : bits < 80 ? 'Good' : 'Strong' }
}
