// The smaller built-ins: Promise.try (Chrome 128, Firefox 134, Safari
// 18.2), Promise.withResolvers (Chrome 119, Firefox 121, Safari 17.4),
// URL.parse (Chrome 126, Firefox 126, Safari 18) and URL.canParse
// (Chrome 120, Firefox 115, Safari 17), AbortSignal.any (Chrome 116,
// Firefox 124, Safari 17.4), Blob's and Response's bytes() (Chrome 132,
// Firefox 128, Safari 18) and Math.sumPrecise (Chrome 147, Firefox 137,
// Safari 26.2).
import { install, isObject } from './define'

type Ctor = new (executor: (resolve: (v: unknown) => void, reject: (e: unknown) => void) => void) => Promise<unknown>
function promiseCtor(c: unknown): Ctor {
  if (!isObject(c)) throw new TypeError('Promise method called on a non-object')
  return c as Ctor
}

install(Promise, {
  try(this: unknown, callbackfn: unknown, ...args: unknown[]) {
    const C = promiseCtor(this)
    // The executor runs at once, so the callback is called synchronously,
    // and what it throws rejects the promise (as does a non-function).
    return new C((resolve, reject) => {
      try {
        resolve((callbackfn as (...a: unknown[]) => unknown)(...args))
      } catch (e) {
        reject(e)
      }
    })
  },
  withResolvers(this: unknown) {
    const C = promiseCtor(this)
    let resolve!: (v: unknown) => void
    let reject!: (e: unknown) => void
    const promise = new C((a, b) => {
      resolve = a
      reject = b
    })
    return { promise, resolve, reject }
  },
})

install(URL, {
  // URL.parse is new URL() that answers null instead of throwing.
  parse(url: unknown, base?: unknown) {
    // The arguments' conversion may throw (a symbol); only parsing answers null.
    const u = String(url)
    const b = base === undefined ? undefined : String(base)
    try {
      return new URL(u, b)
    } catch {
      return null
    }
  },
})

install(URL, {
  canParse(url: unknown, base?: unknown) {
    return (URL as unknown as { parse: (u: unknown, b?: unknown) => URL | null }).parse(url, base) !== null
  },
})

install(AbortSignal, {
  // any: a signal that aborts, with that signal's reason, as soon as one
  // of the given signals does (at once if one already has). Its listeners
  // go when it aborts, so a long-lived input signal does not keep them.
  any(signals: Iterable<AbortSignal>) {
    const list = [...signals]
    const c = new AbortController()
    const hit = list.find((s) => s.aborted)
    if (hit) c.abort(hit.reason)
    else for (const s of list) s.addEventListener('abort', () => c.abort(s.reason), { once: true, signal: c.signal })
    return c.signal
  },
})

// bytes() is arrayBuffer() as a Uint8Array.
const bytes = {
  async bytes(this: { arrayBuffer(): Promise<ArrayBuffer> }) {
    return new Uint8Array(await this.arrayBuffer())
  },
}
for (const C of [globalThis.Blob, globalThis.Response, globalThis.Request]) if (C) install(C.prototype, bytes)

// The largest double and half the distance to the one below it: what
// sumPrecise rounds against when partial sums pass 2^1024.
const MAX_DOUBLE = 1.7976931348623157e308
const HALF_MAX_ULP = 2 ** (1023 - 52) / 2
const P1023 = 2 ** 1023

function twoSum(x: number, y: number) {
  const hi = x + y
  return { hi, lo: y - (hi - x) }
}

// exactSum adds finite doubles without rounding until the end (Shewchuk's
// partials, as Python's math.fsum, plus a count of the 2^1024s that
// overflowed so a sum that passes the largest double and comes back is
// still exact), then rounds once, ties to even.
function exactSum(values: number[]): number {
  const partials: number[] = []
  let overflow = 0
  for (let x of values) {
    let used = 0
    for (let y of partials) {
      if (Math.abs(x) < Math.abs(y)) [x, y] = [y, x]
      let { hi, lo } = twoSum(x, y)
      if (Math.abs(hi) === Infinity) {
        const sign = hi > 0 ? 1 : -1
        overflow += sign
        x = x - sign * P1023 - sign * P1023
        if (Math.abs(x) < Math.abs(y)) [x, y] = [y, x]
        ;({ hi, lo } = twoSum(x, y))
      }
      if (lo !== 0) partials[used++] = lo
      x = hi
    }
    partials.length = used
    if (x !== 0) partials.push(x)
  }

  let n = partials.length - 1
  let hi = 0
  let lo = 0
  if (overflow !== 0) {
    const next = n >= 0 ? partials[n] : 0
    n--
    if (Math.abs(overflow) > 1 || (overflow > 0 && next > 0) || (overflow < 0 && next < 0)) return overflow > 0 ? Infinity : -Infinity
    // Halved so the sum can be formed without overflowing.
    ;({ hi, lo } = twoSum(overflow * P1023, next / 2))
    lo *= 2
    if (Math.abs(2 * hi) === Infinity) {
      // Exactly half an ulp under 2^1024 rounds away (to infinity) unless
      // a smaller partial pulls the other way.
      if (hi > 0) return hi === P1023 && lo === -HALF_MAX_ULP && n >= 0 && partials[n] < 0 ? MAX_DOUBLE : Infinity
      return hi === -P1023 && lo === HALF_MAX_ULP && n >= 0 && partials[n] > 0 ? -MAX_DOUBLE : -Infinity
    }
    if (lo !== 0) {
      partials[++n] = lo
      lo = 0
    }
    hi *= 2
  }
  while (n >= 0) {
    ;({ hi, lo } = twoSum(hi, partials[n--]))
    if (lo !== 0) break
  }
  // A round-off of exactly half an ulp: the next partial decides the way.
  if (n >= 0 && ((lo < 0 && partials[n] < 0) || (lo > 0 && partials[n] > 0))) {
    const y = lo * 2
    const x = hi + y
    if (x - hi === y) hi = x
  }
  return hi
}

install(Math, {
  sumPrecise(items: unknown) {
    if (items === null || items === undefined) throw new TypeError('sumPrecise needs an iterable')
    // The spec's states: -0 until a finite non-zero value or an infinity
    // arrives; +Infinity and -Infinity together, or any NaN, make NaN.
    let state: 'minus-zero' | 'finite' | 'plus-inf' | 'minus-inf' | 'nan' = 'minus-zero'
    const finite: number[] = []
    // for-of closes the iterator when the TypeError is thrown.
    for (const x of items as Iterable<unknown>) {
      if (typeof x !== 'number') throw new TypeError('sumPrecise takes numbers only')
      if (state === 'nan') continue
      if (x !== x) state = 'nan'
      else if (x === Infinity) state = state === 'minus-inf' ? 'nan' : 'plus-inf'
      else if (x === -Infinity) state = state === 'plus-inf' ? 'nan' : 'minus-inf'
      else if ((state === 'minus-zero' || state === 'finite') && !Object.is(x, -0)) {
        state = 'finite'
        finite.push(x)
      }
    }
    if (state === 'nan') return NaN
    if (state === 'plus-inf') return Infinity
    if (state === 'minus-inf') return -Infinity
    if (state === 'minus-zero') return -0
    return exactSum(finite)
  },
})
