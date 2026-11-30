// The filled-in built-ins (lib/compat) against the spec: every one is
// deleted from the engine first, as an older browser lacks it, and
// compat installs its own. Where the test engine has the built-in
// natively (Node 22: iterator helpers, Set methods, arrays changed by
// copy, URL.parse, AbortSignal.any, transfer), the filled-in one must
// answer as the native did on the same cases; the rest are checked
// against the spec's own examples and edge cases.
//
// @vitest-environment node
// (Node's own globals: jsdom's realm has typed arrays and URL of its own.)
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
// @ts-expect-error: a plain .mjs list, shared with the build's check
import { builtins } from '../../../scripts/compat-list.mjs'

type Path = { path: string; owner: Record<string, unknown>; key: string; desc?: PropertyDescriptor }
const g = globalThis as unknown as Record<string, unknown>

// The paths compat fills, as owner objects and keys ("Map.prototype.x").
const paths: Path[] = (builtins as { filled?: string[] }[]).flatMap((b) => b.filled ?? []).map((p) => {
  const parts = p.split('.')
  const key = parts.pop()!
  const owner = parts.reduce<Record<string, unknown> | undefined>((o, k) => o?.[k] as Record<string, unknown>, g)
  return { path: p, owner: (owner ?? g) as Record<string, unknown>, key: parts.length ? key : p }
}).filter((p) => p.owner)

// The natives this engine has, kept to compare with and to put back.
const native: Record<string, unknown> = {}
const IterProto = Object.getPrototypeOf(Object.getPrototypeOf([][Symbol.iterator]()))
const nativeHelpers = { ...Object.fromEntries(['map', 'filter', 'take', 'drop', 'flatMap', 'reduce', 'toArray', 'forEach', 'some', 'every', 'find'].map((k) => [k, IterProto[k]])) }
const nativeSet = Object.fromEntries(['union', 'intersection', 'difference', 'symmetricDifference', 'isSubsetOf', 'isSupersetOf', 'isDisjointFrom'].map((k) => [k, (Set.prototype as unknown as Record<string, unknown>)[k]]))
const nativeArray = Object.fromEntries(['toSorted', 'toReversed', 'toSpliced', 'with'].map((k) => [k, (Array.prototype as unknown as Record<string, unknown>)[k]]))

beforeAll(async () => {
  for (const p of paths) {
    p.desc = Object.getOwnPropertyDescriptor(p.owner, p.key)
    if (p.desc) native[`${p.key}`] = p.desc.value
    delete p.owner[p.key]
  }
  await import('./index')
})

afterAll(() => {
  for (const p of paths) {
    delete p.owner[p.key]
    if (p.desc) Object.defineProperty(p.owner, p.key, p.desc)
  }
})

const isNative = (f: unknown) => /\[native code\]/.test(Function.prototype.toString.call(f))

describe('installed', () => {
  it('fills every listed built-in, not enumerable', () => {
    for (const p of paths) {
      // Looked up again: Iterator.from lives on the new global Iterator.
      const owner = p.path.split('.').slice(0, -1).reduce<Record<string, unknown>>((o, k) => o[k] as Record<string, unknown>, g)
      const d = Object.getOwnPropertyDescriptor(owner, p.key)
      expect(d, p.key).toBeTruthy()
      expect(d!.enumerable, p.key).toBe(false)
      if (p.key !== 'Iterator') expect(isNative(d!.value), p.key).toBe(false)
    }
    expect((globalThis as Record<symbol, unknown>)[Symbol.for('hearth.compat')]).toBe(true)
  })
})

describe('Map and WeakMap upsert', () => {
  it('getOrInsert and getOrInsertComputed', () => {
    const m = new Map<unknown, unknown>([['a', 1]])
    expect(m.getOrInsert('a', 2)).toBe(1)
    expect(m.getOrInsert('b', 2)).toBe(2)
    expect(m.get('b')).toBe(2)
    m.getOrInsert(-0, 'z')
    expect(Object.is([...m.keys()].at(-1), 0)).toBe(true)
    let calls = 0
    expect(m.getOrInsertComputed('a', () => calls++)).toBe(1)
    expect(calls).toBe(0)
    expect(m.getOrInsertComputed('c', (k) => `${String(k)}!`)).toBe('c!')
    // The callback's own set is overwritten by its answer.
    expect(m.getOrInsertComputed('d', () => (m.set('d', 'inner'), 'outer'))).toBe('outer')
    expect(m.get('d')).toBe('outer')
    expect(() => m.getOrInsertComputed('e', 5 as never)).toThrow(TypeError)
    expect(m.has('e')).toBe(false)
    expect(() => Map.prototype.getOrInsert.call({} as never, 1, 1)).toThrow(TypeError)
  })
  it('WeakMap refuses keys it cannot hold, before the callback', () => {
    const w = new WeakMap<object, unknown>()
    const k = {}
    expect(w.getOrInsert(k, 1)).toBe(1)
    expect(w.getOrInsertComputed(k, () => 2)).toBe(1)
    let called = false
    expect(() => w.getOrInsertComputed(1 as never, () => (called = true))).toThrow(TypeError)
    expect(called).toBe(false)
    expect(() => w.getOrInsert('s' as never, 1)).toThrow(TypeError)
  })
})

describe('Promise', () => {
  it('try calls at once, passes arguments, rejects what is thrown', async () => {
    let ran = false
    const p = Promise.try((a: number, b: number) => (ran = true, a + b), 1, 2)
    expect(ran).toBe(true)
    await expect(p).resolves.toBe(3)
    await expect(Promise.try(() => { throw new RangeError('x') })).rejects.toThrow(RangeError)
    await expect(Promise.try(5 as never)).rejects.toThrow(TypeError)
    await expect(Promise.try(() => Promise.resolve('later'))).resolves.toBe('later')
  })
  it('withResolvers', async () => {
    const { promise, resolve } = Promise.withResolvers<number>()
    resolve(4)
    await expect(promise).resolves.toBe(4)
  })
})

describe('Uint8Array base64 and hex', () => {
  const enc = (s: string) => new TextEncoder().encode(s)
  it("RFC 4648's vectors, both alphabets, padding", () => {
    const cases: [string, string][] = [['', ''], ['f', 'Zg=='], ['fo', 'Zm8='], ['foo', 'Zm9v'], ['foob', 'Zm9vYg=='], ['fooba', 'Zm9vYmE='], ['foobar', 'Zm9vYmFy']]
    for (const [plain, b64] of cases) {
      expect(enc(plain).toBase64()).toBe(b64)
      expect(Uint8Array.fromBase64(b64)).toEqual(enc(plain))
      expect(enc(plain).toBase64({ omitPadding: true })).toBe(b64.replace(/=+$/, ''))
    }
    const b = new Uint8Array([251, 255, 191])
    expect(b.toBase64()).toBe('+/+/')
    expect(b.toBase64({ alphabet: 'base64url' })).toBe('-_-_')
    expect(Uint8Array.fromBase64('-_-_', { alphabet: 'base64url' })).toEqual(b)
    expect(() => Uint8Array.fromBase64('+/+/', { alphabet: 'base64url' })).toThrow(SyntaxError)
    expect(() => b.toBase64({ alphabet: 'other' as never })).toThrow(TypeError)
  })
  it('whitespace, last chunks, bad text', () => {
    expect(Uint8Array.fromBase64(' Zm9v\nYg = = ')).toEqual(enc('foob'))
    expect(Uint8Array.fromBase64('Zm9vYg')).toEqual(enc('foob'))
    expect(() => Uint8Array.fromBase64('Zm9vYg', { lastChunkHandling: 'strict' })).toThrow(SyntaxError)
    expect(Uint8Array.fromBase64('Zm9vYg', { lastChunkHandling: 'stop-before-partial' })).toEqual(enc('foo'))
    // Extra bits set in a short final chunk: refused only when strict.
    expect(Uint8Array.fromBase64('Zh==')).toEqual(enc('f'))
    expect(() => Uint8Array.fromBase64('Zh==', { lastChunkHandling: 'strict' })).toThrow(SyntaxError)
    for (const bad of ['Z', 'Zm9v=', 'Zg=a', 'Z===', 'Zm9v!']) expect(() => Uint8Array.fromBase64(bad), bad).toThrow(SyntaxError)
    expect(() => Uint8Array.fromBase64(5 as never)).toThrow(TypeError)
  })
  it('setFromBase64 stops at the end of its target', () => {
    const into = new Uint8Array(4)
    expect(into.setFromBase64('Zm9vYmFy')).toEqual({ read: 4, written: 3 })
    expect(into.subarray(0, 3)).toEqual(enc('foo'))
    const exact = new Uint8Array(6)
    expect(exact.setFromBase64('Zm9vYmFy')).toEqual({ read: 8, written: 6 })
    // Bytes before the bad text are written, then the error is thrown.
    const part = new Uint8Array(6)
    expect(() => part.setFromBase64('Zm9v!!!!')).toThrow(SyntaxError)
    expect(part.subarray(0, 3)).toEqual(enc('foo'))
  })
  it('hex', () => {
    expect(new Uint8Array([0, 15, 16, 255]).toHex()).toBe('000f10ff')
    expect(Uint8Array.fromHex('000F10ff')).toEqual(new Uint8Array([0, 15, 16, 255]))
    expect(() => Uint8Array.fromHex('abc')).toThrow(SyntaxError)
    expect(() => Uint8Array.fromHex('zz')).toThrow(SyntaxError)
    const into = new Uint8Array(1)
    expect(into.setFromHex('abcd')).toEqual({ read: 2, written: 1 })
    expect(into[0]).toBe(0xab)
  })
  it('refuses what is not a Uint8Array', () => {
    expect(() => Uint8Array.prototype.toBase64.call(new Uint16Array(2) as never)).toThrow(TypeError)
    expect(() => Uint8Array.prototype.toHex.call([1, 2] as never)).toThrow(TypeError)
  })
})

describe('Math.sumPrecise', () => {
  it("the proposal's cases", () => {
    expect(Object.is(Math.sumPrecise([]), -0)).toBe(true)
    expect(Object.is(Math.sumPrecise([-0, -0]), -0)).toBe(true)
    expect(Object.is(Math.sumPrecise([-0, 0]), 0)).toBe(true)
    expect(Math.sumPrecise([1e20, 0.1, -1e20])).toBe(0.1)
    expect(Math.sumPrecise([0.1, 0.2, 0.3])).toBe(0.6)
    expect(Math.sumPrecise([1e308, 1e308, 0.1, 0.1, 1e30, 0.1, -1e30, -1e308, -1e308])).toBe(0.30000000000000004)
    expect(Math.sumPrecise([1e308, 1e308, -1e308])).toBe(1e308)
    expect(Math.sumPrecise([1.7976931348623157e308, 1.7976931348623157e308])).toBe(Infinity)
    expect(Math.sumPrecise([2 ** 53, 1, 1])).toBe(2 ** 53 + 2)
    expect(Math.sumPrecise([Infinity, 1])).toBe(Infinity)
    expect(Math.sumPrecise([Infinity, -Infinity])).toBeNaN()
    expect(Math.sumPrecise([NaN, Infinity])).toBeNaN()
    expect(Math.sumPrecise(new Set([1, 2, 3]))).toBe(6)
    expect(() => Math.sumPrecise([1, '2'] as never)).toThrow(TypeError)
    expect(() => Math.sumPrecise(null as never)).toThrow(TypeError)
  })
  it('agrees with an exact sum of integers', () => {
    // Integer sums below 2^53 are exact in plain addition too.
    for (let r = 0; r < 200; r++) {
      const xs = Array.from({ length: 50 }, () => Math.round((Math.random() - 0.5) * 2 ** 40))
      expect(Math.sumPrecise(xs)).toBe(xs.reduce((a, b) => a + b, 0))
    }
  })
})

describe('iterator helpers, against the native ones', () => {
  // A counted iterator that records whether it was closed.
  function counted(n: number) {
    const log = { closed: 0, nexts: 0 }
    const it = {
      i: 0,
      next() {
        log.nexts++
        return this.i < n ? { value: this.i++, done: false } : { value: undefined, done: true }
      },
      return() {
        log.closed++
        return { value: undefined, done: true }
      },
      __proto__: IterProto,
    }
    return { it: it as unknown as Iterator<number> & Record<string, (...a: unknown[]) => unknown>, log }
  }
  const run = (helpers: Record<string, unknown>, name: string, args: unknown[], n = 5, consume = Infinity) => {
    const { it, log } = counted(n)
    let out: unknown
    let error: unknown
    try {
      out = (helpers[name] as (...a: unknown[]) => unknown).apply(it, args)
      if (out && typeof (out as Iterator<unknown>).next === 'function') {
        const seen: unknown[] = []
        for (let k = 0; k < consume; k++) {
          const r = (out as Iterator<unknown>).next()
          if (r.done) break
          seen.push(r.value)
        }
        if (consume !== Infinity) (out as Iterator<unknown>).return?.()
        out = seen
      }
    } catch (e) {
      error = (e as Error).constructor.name
    }
    return { out, error, log }
  }
  const mine = () => Object.fromEntries(Object.keys(nativeHelpers).map((k) => [k, IterProto[k]]))
  const cases: [string, unknown[], number?, number?][] = [
    ['map', [(x: number, i: number) => x * 10 + i]],
    ['map', [(x: number) => { if (x === 2) throw new Error('x'); return x }]],
    ['map', [5]],
    ['filter', [(x: number) => x % 2]],
    ['take', [2]], ['take', [0]], ['take', [Infinity]], ['take', [-1]], ['take', [NaN]],
    ['drop', [2]], ['drop', [10]], ['drop', [-1]],
    ['flatMap', [(x: number) => [x, x]]],
    ['flatMap', [(x: number) => x]],
    ['flatMap', [(x: number) => [x, x]], 5, 3],
    ['map', [(x: number) => x], 5, 1],
    ['map', [(x: number) => x], 5, 0],
    ['reduce', [(a: number, b: number) => a + b]], ['reduce', [(a: number, b: number) => a + b, 100]], ['reduce', [(a: number, b: number) => a + b], 0],
    ['toArray', []], ['forEach', [() => {}]],
    ['some', [(x: number) => x === 2]], ['some', [(x: number) => x === 99]],
    ['every', [(x: number) => x < 2]], ['every', [(x: number) => x < 99]],
    ['find', [(x: number) => x === 3]], ['find', [() => false]],
  ]
  for (const [name, args, n, consume] of cases) {
    it(`${name}(${args.map(String).join(', ').slice(0, 40)}) n=${n ?? 5} consume=${consume ?? 'all'}`, () => {
      const ours = run(mine(), name, args, n, consume)
      const theirs = run(nativeHelpers, name, args, n, consume)
      if (ours.error && ours.log.nexts === 0) {
        // A bad argument: the same error, and the iterator closed, as the
        // spec has done since 2025 (Node 22's helpers predate that).
        expect(ours.error).toBe(theirs.error)
        expect(ours.log.closed).toBe(1)
      } else expect(ours).toEqual(theirs)
    })
  }
  it('closes the underlying iterator on return() before the first next()', () => {
    const { it: src, log } = counted(3)
    const h = (IterProto.map as (f: unknown) => Iterator<unknown>).call(src, (x: unknown) => x)
    expect(h.return!()).toEqual({ value: undefined, done: true })
    expect(log.closed).toBe(1)
    expect(h.next()).toEqual({ value: undefined, done: true })
    expect(Object.prototype.toString.call(h)).toBe('[object Iterator Helper]')
  })
  it('Iterator.from wraps a plain iterator and keeps a proper one', () => {
    const I = (globalThis as unknown as { Iterator: { from: (o: unknown) => Iterator<unknown> & { toArray(): unknown[] } } }).Iterator
    const plain = { i: 0, next() { return this.i < 2 ? { value: this.i++, done: false } : { done: true, value: undefined } } }
    expect(I.from(plain).toArray()).toEqual([0, 1])
    const arr = [1, 2][Symbol.iterator]()
    expect(I.from(arr)).toBe(arr)
    expect(I.from('ab').toArray()).toEqual(['a', 'b'])
    expect(() => I.from(5)).toThrow(TypeError)
  })
  it('works on Map and Set iterators as pdf.js uses them', () => {
    const m = new Map([['a', 1], ['b', 2]])
    expect(m.keys().find((k: string) => k === 'b')).toBe('b')
    expect(m.values().some((v: number) => v > 1)).toBe(true)
    expect(new Set([1, 2, 3]).values().filter((x: number) => x > 1).toArray()).toEqual([2, 3])
  })
})

describe('Set methods, against the native ones', () => {
  const sets = [new Set<number>(), new Set([1]), new Set([1, 2, 3]), new Set([2, 3, 4, 5]), new Set([0]), new Set([-0, 7])]
  const others: unknown[] = [...sets, new Map([[1, 'a'], [9, 'b']])]
  for (const name of Object.keys(nativeSet)) {
    it(name, () => {
      for (const a of sets) {
        for (const b of others) {
          const mine = (Set.prototype as unknown as Record<string, (o: unknown) => unknown>)[name].call(a, b)
          const theirs = (nativeSet[name] as (o: unknown) => unknown).call(a, b)
          expect(mine instanceof Set ? [...mine] : mine).toEqual(theirs instanceof Set ? [...theirs] : theirs)
        }
      }
      expect(() => (Set.prototype as unknown as Record<string, (o: unknown) => unknown>)[name].call(new Set(), { size: NaN, has() {}, keys() {} })).toThrow(TypeError)
      expect(() => (Set.prototype as unknown as Record<string, (o: unknown) => unknown>)[name].call(new Set(), { size: -1, has() {}, keys() {} })).toThrow(RangeError)
      expect(() => (Set.prototype as unknown as Record<string, (o: unknown) => unknown>)[name].call(new Set(), [1])).toThrow(TypeError)
    })
  }
})

describe('arrays changed by copy, against the native ones', () => {
  const arrays = [[], [3, 1, 2], [, 1, , 2], ['b', undefined, 'a']] as unknown[][]
  const calls: [string, unknown[]][] = [['toReversed', []], ['toSorted', []], ['toSorted', [(a: number, b: number) => b - a]], ['toSpliced', []], ['toSpliced', [1]], ['toSpliced', [1, 1, 'x', 'y']], ['toSpliced', [-1, 0, 'z']], ['with', [0, 'w']], ['with', [-1, 'w']], ['with', [5, 'w']]]
  for (const [name, args] of calls) {
    it(`${name}(${args.length})`, () => {
      for (const a of [...arrays, { length: 2, 0: 'p', 1: 'q' }]) {
        const run = (f: unknown) => {
          try {
            return (f as (...x: unknown[]) => unknown).apply(a, args)
          } catch (e) {
            return (e as Error).constructor.name
          }
        }
        expect(run((Array.prototype as unknown as Record<string, unknown>)[name])).toEqual(run(nativeArray[name]))
      }
    })
  }
})

describe('the rest', () => {
  it('RegExp.escape', () => {
    const esc = (RegExp as unknown as { escape: (s: string) => string }).escape
    expect(esc('foo')).toBe('\\x66oo')
    expect(esc('.a*b')).toBe('\\.a\\*b')
    expect(esc('1+1')).toBe('\\x31\\+1')
    expect(esc('a b-c')).toBe('\\x61\\x20b\\x2dc')
    expect(esc('\n\u2028\ufeff')).toBe('\\n\\u2028\\ufeff')
    expect(esc('\u00fc\u{1f600}')).toBe('\u00fc\u{1f600}')
    expect(new RegExp(esc('(x)?[y]')).test('(x)?[y]')).toBe(true)
    expect(() => esc(5 as never)).toThrow(TypeError)
  })
  it('URL.parse and canParse', () => {
    const U = URL as unknown as { parse: (u: string, b?: string) => URL | null; canParse: (u: string, b?: string) => boolean }
    expect(U.parse('https://a.example/x')?.pathname).toBe('/x')
    expect(U.parse('y', 'https://a.example/x/')?.href).toBe('https://a.example/x/y')
    expect(U.parse('not a url')).toBeNull()
    expect(U.canParse('https://a.example')).toBe(true)
    expect(U.canParse('nope')).toBe(false)
  })
  it('AbortSignal.any', () => {
    const a = new AbortController()
    const b = new AbortController()
    const s = AbortSignal.any([a.signal, b.signal])
    expect(s.aborted).toBe(false)
    b.abort('why')
    expect(s.aborted).toBe(true)
    expect(s.reason).toBe('why')
    const done = new AbortController()
    done.abort('first')
    expect(AbortSignal.any([new AbortController().signal, done.signal]).reason).toBe('first')
  })
  it('ArrayBuffer transfer', () => {
    const buf = new Uint8Array([1, 2, 3]).buffer
    const moved = buf.transfer()
    expect(buf.byteLength).toBe(0)
    expect([...new Uint8Array(moved)]).toEqual([1, 2, 3])
    expect(() => buf.transfer()).toThrow(TypeError)
    const longer = moved.transferToFixedLength(5)
    expect([...new Uint8Array(longer)]).toEqual([1, 2, 3, 0, 0])
    expect([...new Uint8Array(longer.transfer(2))]).toEqual([1, 2])
  })
  it("Blob's bytes()", async () => {
    if (typeof Blob === 'undefined' || typeof Blob.prototype.arrayBuffer !== 'function') return
    expect([...(await new Blob([new Uint8Array([7, 8])]).bytes())]).toEqual([7, 8])
  })
})
