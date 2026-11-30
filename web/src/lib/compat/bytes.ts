// Bytes as text and buffers moved: Uint8Array's base64 and hex
// (fromBase64, fromHex, toBase64, toHex, setFromBase64, setFromHex: ES2026,
// Chrome 140, Firefox 133, Safari 18.2) and ArrayBuffer's transfer and
// transferToFixedLength (Chrome 114, Firefox 122, Safari 17.4), as the
// spec writes them: strict alphabets, whitespace skipped, the
// last-chunk handling options, SyntaxError for bad text.
import { install, isObject, toIndex } from './define'

const B64 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/'
// Each character's value in the standard alphabet, -1 for others.
const VALUE = new Int8Array(128).fill(-1)
for (let i = 0; i < 64; i++) VALUE[B64.charCodeAt(i)] = i

// The typed arrays' shared [Symbol.toStringTag] getter names a typed
// array's kind and answers undefined for anything else: the spec's
// ValidateUint8Array.
const tagOf = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(Uint8Array.prototype), Symbol.toStringTag)!.get!
function uint8(o: unknown): Uint8Array {
  if (tagOf.call(o) !== 'Uint8Array') throw new TypeError('Not a Uint8Array')
  const a = o as Uint8Array
  // A detached or shrunk-away buffer: the spec's out-of-bounds TypeError.
  if (a.byteOffset === 0 && a.length === 0 && isDetached(a.buffer)) throw new TypeError('The Uint8Array is detached')
  return a
}

// isDetached: a detached buffer cannot be sliced.
function isDetached(b: ArrayBufferLike) {
  try {
    b.slice(0, 0)
    return false
  } catch {
    return true
  }
}

// options reads the spec's options bag: undefined is empty, any other
// non-object a TypeError; each named option exactly one of its strings.
function options(o: unknown) {
  if (o === undefined) return {} as Record<string, unknown>
  if (!isObject(o)) throw new TypeError('Options must be an object')
  return o as Record<string, unknown>
}
function choice<T extends string>(opts: Record<string, unknown>, name: string, allowed: readonly T[]): T {
  const v = opts[name]
  if (v === undefined) return allowed[0]
  if (!allowed.includes(v as T)) throw new TypeError(`${name} must be one of ${allowed.join(', ')}`)
  return v as T
}
const alphabetOf = (opts: Record<string, unknown>) => choice(opts, 'alphabet', ['base64', 'base64url'] as const)
const lastChunkOf = (opts: Record<string, unknown>) => choice(opts, 'lastChunkHandling', ['loose', 'strict', 'stop-before-partial'] as const)

function str(s: unknown): string {
  if (typeof s !== 'string') throw new TypeError('The argument must be a string')
  return s
}

// The spec's ASCII whitespace: tab, line feed, form feed, return, space.
const isSpace = (c: number) => c === 9 || c === 10 || c === 12 || c === 13 || c === 32
function skipSpace(s: string, i: number) {
  while (i < s.length && isSpace(s.charCodeAt(i))) i++
  return i
}

type Decoded = { read: number; bytes: number[]; error: SyntaxError | null }

// decodeChunk is DecodeBase64Chunk: two to four values into one to three
// bytes; with `strict`, bits left over in a short chunk must be zero.
function decodeChunk(chunk: number[], strict: boolean, out: number[]): boolean {
  const n = chunk.length
  const v = (chunk[0] << 18) | (chunk[1] << 12) | ((chunk[2] ?? 0) << 6) | (chunk[3] ?? 0)
  const b = [(v >> 16) & 255, (v >> 8) & 255, v & 255]
  if (n === 2) {
    if (strict && b[1] !== 0) return false
    out.push(b[0])
  } else if (n === 3) {
    if (strict && b[2] !== 0) return false
    out.push(b[0], b[1])
  } else out.push(b[0], b[1], b[2])
  return true
}

// fromBase64 is the spec's FromBase64, step for step: it reads at most
// maxLength bytes and reports how many characters it consumed, so
// setFromBase64 can stop at the end of its target.
function fromBase64(s: string, alphabet: string, last: string, maxLength = Number.MAX_SAFE_INTEGER): Decoded {
  const bytes: number[] = []
  const fail = (read: number): Decoded => ({ read, bytes, error: new SyntaxError('Invalid base64 text') })
  if (maxLength === 0) return { read: 0, bytes, error: null }
  let read = 0
  let chunk: number[] = []
  let i = 0
  for (;;) {
    i = skipSpace(s, i)
    if (i === s.length) {
      if (chunk.length > 0) {
        if (last === 'stop-before-partial') return { read, bytes, error: null }
        if (last === 'loose') {
          if (chunk.length === 1) return fail(read)
          decodeChunk(chunk, false, bytes)
        } else return fail(read)
      }
      return { read: s.length, bytes, error: null }
    }
    let c = s[i++]
    if (c === '=') {
      if (chunk.length < 2) return fail(read)
      i = skipSpace(s, i)
      if (chunk.length === 2) {
        if (i === s.length) {
          if (last === 'stop-before-partial') return { read, bytes, error: null }
          return fail(read)
        }
        if (s[i] === '=') i = skipSpace(s, i + 1)
      }
      if (i < s.length) return fail(read)
      if (!decodeChunk(chunk, last === 'strict', bytes)) return fail(read)
      return { read: s.length, bytes, error: null }
    }
    if (alphabet === 'base64url') {
      if (c === '+' || c === '/') return fail(read)
      if (c === '-') c = '+'
      else if (c === '_') c = '/'
    }
    const code = c.charCodeAt(0)
    const value = code < 128 ? VALUE[code] : -1
    if (value < 0) return fail(read)
    const left = maxLength - bytes.length
    if ((left === 1 && chunk.length === 2) || (left === 2 && chunk.length === 3)) return { read, bytes, error: null }
    chunk.push(value)
    if (chunk.length === 4) {
      decodeChunk(chunk, false, bytes)
      chunk = []
      read = i
      if (bytes.length === maxLength) return { read, bytes, error: null }
    }
  }
}

// fromHex is the spec's FromHex: pairs of hex digits, an odd length a
// SyntaxError before anything is read.
function fromHex(s: string, maxLength = Number.MAX_SAFE_INTEGER): Decoded {
  const bytes: number[] = []
  if (s.length % 2 !== 0) return { read: 0, bytes, error: new SyntaxError('Hex text must have an even length') }
  let read = 0
  while (read < s.length && bytes.length < maxLength) {
    const pair = s.slice(read, read + 2)
    if (!/^[0-9a-fA-F]{2}$/.test(pair)) return { read, bytes, error: new SyntaxError('Invalid hex text') }
    read += 2
    bytes.push(parseInt(pair, 16))
  }
  return { read, bytes, error: null }
}

// into writes what was decoded into the target, then throws the
// decoding's error if it had one (the spec writes first), and otherwise
// says how much was read and written.
function into(target: Uint8Array, r: Decoded) {
  target.set(r.bytes)
  if (r.error) throw r.error
  return { read: r.read, written: r.bytes.length }
}

function decoded(r: Decoded) {
  if (r.error) throw r.error
  return new Uint8Array(r.bytes)
}

install(Uint8Array, {
  fromBase64(string: unknown, opts?: unknown) {
    const s = str(string)
    const o = options(opts)
    return decoded(fromBase64(s, alphabetOf(o), lastChunkOf(o)))
  },
  fromHex(string: unknown) {
    return decoded(fromHex(str(string)))
  },
})

install(Uint8Array.prototype, {
  toBase64(this: Uint8Array, opts?: unknown) {
    const a = uint8(this)
    const o = options(opts)
    const url = alphabetOf(o) === 'base64url'
    const omit = !!o.omitPadding
    let bin = ''
    // In slices: one call with a whole large array overflows the stack.
    for (let i = 0; i < a.length; i += 0x8000) bin += String.fromCharCode.apply(null, a.subarray(i, i + 0x8000) as unknown as number[])
    let out = btoa(bin)
    if (url) out = out.replace(/\+/g, '-').replace(/\//g, '_')
    if (omit) out = out.replace(/=+$/, '')
    return out
  },
  toHex(this: Uint8Array) {
    const a = uint8(this)
    let out = ''
    for (let i = 0; i < a.length; i++) out += (a[i] < 16 ? '0' : '') + a[i].toString(16)
    return out
  },
  setFromBase64(this: Uint8Array, string: unknown, opts?: unknown) {
    uint8(this)
    const s = str(string)
    const o = options(opts)
    const alphabet = alphabetOf(o)
    const last = lastChunkOf(o)
    const a = uint8(this)
    return into(a, fromBase64(s, alphabet, last, a.length))
  },
  setFromHex(this: Uint8Array, string: unknown) {
    uint8(this)
    const s = str(string)
    const a = uint8(this)
    return into(a, fromHex(s, a.length))
  },
})

// transfer moves a buffer's bytes into a new one of the asked length and
// detaches the old one. structuredClone with a transfer list detaches it
// as the spec does (and moves the memory without copying when the length
// stays); a buffer that cannot be detached (a WebAssembly memory's) is a
// TypeError, as in the spec.
const byteLengthOf = Object.getOwnPropertyDescriptor(ArrayBuffer.prototype, 'byteLength')!.get!
function transfer(buf: ArrayBuffer, newLength: unknown, keepResizable: boolean): ArrayBuffer {
  const length = byteLengthOf.call(buf) as number // a TypeError for anything not an ArrayBuffer
  const to = newLength === undefined ? length : toIndex(newLength)
  if (isDetached(buf)) throw new TypeError('The ArrayBuffer is detached')
  const resizable = keepResizable && (buf as { resizable?: boolean }).resizable === true
  const max = resizable ? (buf as unknown as { maxByteLength: number }).maxByteLength : 0
  if (resizable && to > max) throw new RangeError('The new length is over the maximum')
  let moved: ArrayBuffer
  try {
    moved = structuredClone(buf, { transfer: [buf] })
  } catch (e) {
    throw new TypeError(`The ArrayBuffer cannot be detached: ${(e as Error).message}`)
  }
  if (to === length && resizable === ((moved as { resizable?: boolean }).resizable === true)) return moved
  const out = resizable ? new (ArrayBuffer as unknown as new (n: number, o: object) => ArrayBuffer)(to, { maxByteLength: max }) : new ArrayBuffer(to)
  new Uint8Array(out).set(new Uint8Array(moved, 0, Math.min(to, length)))
  return out
}

install(ArrayBuffer.prototype, {
  transfer(this: ArrayBuffer, newLength?: unknown) {
    return transfer(this, newLength, true)
  },
  transferToFixedLength(this: ArrayBuffer, newLength?: unknown) {
    return transfer(this, newLength, false)
  },
})
