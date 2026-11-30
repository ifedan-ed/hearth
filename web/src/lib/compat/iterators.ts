// Iterator helpers (ES2025: the global Iterator, Iterator.from and
// Iterator.prototype's map, filter, take, drop, flatMap, reduce, toArray,
// forEach, some, every, find; Chrome 122, Firefox 131, Safari 18.4).
// pdf.js calls them on Map and Set iterators and reads
// `Iterator.prototype` as it loads, so an engine without the global
// stops at its first line.
//
// The lazy helpers are plain objects over one shared prototype rather
// than generators: a generator that has not started skips its finally
// block when return() is called, and the spec closes the underlying
// iterator even then.
import { callable, closeIterator, closeQuietly, install, isObject, toIntegerOrInfinity } from './define'

type Result = IteratorResult<unknown>
type Direct = { it: object; next: (this: object) => unknown }

// %IteratorPrototype%: what every built-in iterator inherits from.
const IteratorProto: object = Object.getPrototypeOf(Object.getPrototypeOf([][Symbol.iterator]()))

// direct is GetIteratorDirect: the iterator and its next method, read once.
const direct = (it: object): Direct => ({ it, next: (it as { next: Direct['next'] }).next })

// step is IteratorStep: the next result, or null when done.
function step(d: Direct): Result | null {
  const r = d.next.call(d.it)
  if (!isObject(r)) throw new TypeError('Iterator result is not an object')
  return (r as Result).done ? null : (r as Result)
}

// receiver checks `this` is an object (the helpers' step 2).
function receiver(o: unknown): object {
  if (!isObject(o)) throw new TypeError('Iterator helper called on a non-object')
  return o
}

// checkFn is the argument check that closes the iterator before throwing
// (the spec as amended in 2025: a bad argument closes what it was given).
function checkFn(it: object, fn: unknown) {
  if (typeof fn !== 'function') {
    closeQuietly(it)
    throw new TypeError(`${String(fn)} is not a function`)
  }
}

// guarded runs user code over the iterator, closing it if that code throws.
function guarded<T>(it: object, run: () => T): T {
  try {
    return run()
  } catch (e) {
    closeQuietly(it)
    throw e
  }
}

// flattenable is GetIteratorFlattenable with reject-primitives (flatMap)
// or iterate-string-primitives (Iterator.from).
function flattenable(o: unknown, strings: boolean): Direct {
  if (!isObject(o) && !(strings && typeof o === 'string')) throw new TypeError('Not an iterator or iterable')
  const method = (o as { [Symbol.iterator]?: unknown })[Symbol.iterator]
  let it: unknown = o
  if (method !== undefined && method !== null) {
    callable(method, 'Symbol.iterator')
    it = method.call(o)
  }
  if (!isObject(it)) throw new TypeError('Not an iterator')
  return direct(it)
}

// A helper's state: its underlying iterator, the step that makes its next
// result, and, for flatMap, the inner iterator it is reading.
type Helper = { d: Direct; pull: (h: Helper) => Result; inner: Direct | null; done: boolean; running: boolean }
const helpers = new WeakMap<object, Helper>()
const DONE = (): Result => ({ value: undefined, done: true })

function helperOf(o: unknown): Helper {
  const h = isObject(o) && helpers.get(o)
  if (!h) throw new TypeError('Not an iterator helper')
  if (h.running) throw new TypeError('Iterator helper is already running')
  return h
}

// %IteratorHelperPrototype%.
const HelperProto = Object.create(IteratorProto)
install(HelperProto, {
  next() {
    const h = helperOf(this)
    if (h.done) return DONE()
    h.running = true
    try {
      const r = h.pull(h)
      if (r.done) h.done = true
      return r
    } catch (e) {
      h.done = true
      throw e
    } finally {
      h.running = false
    }
  },
  return() {
    const h = helperOf(this)
    if (h.done) return DONE()
    h.done = true
    if (h.inner) {
      // flatMap: the inner iterator first; if closing it fails, the outer
      // one is closed quietly and that failure is thrown.
      const inner = h.inner.it
      h.inner = null
      guarded(h.d.it, () => closeIterator(inner))
    }
    closeIterator(h.d.it)
    return DONE()
  },
})
Object.defineProperty(HelperProto, Symbol.toStringTag, { value: 'Iterator Helper', configurable: true })

function helper(d: Direct, pull: Helper['pull']) {
  const o = Object.create(HelperProto)
  helpers.set(o, { d, pull, inner: null, done: false, running: false })
  return o
}

// limitOf is take's and drop's argument: a number that is not NaN and not
// negative (Infinity allowed), checked before the iterator is read.
function limitOf(it: object, limit: unknown) {
  let n: number
  try {
    n = Number(limit)
  } catch (e) {
    closeQuietly(it)
    throw e
  }
  const i = toIntegerOrInfinity(n)
  if (n !== n || i < 0) {
    closeQuietly(it)
    throw new RangeError(`${String(limit)} must be a positive number`)
  }
  return i
}

type Fn = (...a: unknown[]) => unknown

install(IteratorProto, {
  map(mapper: unknown) {
    const o = receiver(this)
    checkFn(o, mapper)
    let i = 0
    return helper(direct(o), (h) => {
      const r = step(h.d)
      if (!r) return DONE()
      return { value: guarded(h.d.it, () => (mapper as Fn)(r.value, i++)), done: false }
    })
  },
  filter(predicate: unknown) {
    const o = receiver(this)
    checkFn(o, predicate)
    let i = 0
    return helper(direct(o), (h) => {
      for (;;) {
        const r = step(h.d)
        if (!r) return DONE()
        if (guarded(h.d.it, () => (predicate as Fn)(r.value, i++))) return { value: r.value, done: false }
      }
    })
  },
  take(limit: unknown) {
    const o = receiver(this)
    let left = limitOf(o, limit)
    return helper(direct(o), (h) => {
      if (left === 0) {
        closeIterator(h.d.it)
        return DONE()
      }
      if (left !== Infinity) left--
      const r = step(h.d)
      return r ? { value: r.value, done: false } : DONE()
    })
  },
  drop(limit: unknown) {
    const o = receiver(this)
    let left = limitOf(o, limit)
    return helper(direct(o), (h) => {
      while (left > 0) {
        if (left !== Infinity) left--
        if (!step(h.d)) return DONE()
      }
      const r = step(h.d)
      return r ? { value: r.value, done: false } : DONE()
    })
  },
  flatMap(mapper: unknown) {
    const o = receiver(this)
    checkFn(o, mapper)
    let i = 0
    return helper(direct(o), (h) => {
      for (;;) {
        if (h.inner) {
          const inner = h.inner
          const r = guarded(h.d.it, () => step(inner))
          if (r) return { value: r.value, done: false }
          h.inner = null
          continue
        }
        const r = step(h.d)
        if (!r) return DONE()
        h.inner = guarded(h.d.it, () => flattenable((mapper as Fn)(r.value, i++), false))
      }
    })
  },
  reduce(reducer: unknown, ...init: unknown[]) {
    const o = receiver(this)
    checkFn(o, reducer)
    const d = direct(o)
    let acc: unknown
    let i = 0
    if (init.length) acc = init[0]
    else {
      const first = step(d)
      if (!first) throw new TypeError('Reduce of empty iterator with no initial value')
      acc = first.value
      i = 1
    }
    for (let r = step(d); r; r = step(d)) {
      const v = r.value
      acc = guarded(o, () => (reducer as Fn)(acc, v, i++))
    }
    return acc
  },
  toArray() {
    const d = direct(receiver(this))
    const out: unknown[] = []
    for (let r = step(d); r; r = step(d)) out.push(r.value)
    return out
  },
  forEach(fn: unknown) {
    const o = receiver(this)
    checkFn(o, fn)
    const d = direct(o)
    let i = 0
    for (let r = step(d); r; r = step(d)) {
      const v = r.value
      guarded(o, () => (fn as Fn)(v, i++))
    }
  },
  some(predicate: unknown) {
    return search(this, predicate, (hit) => (hit ? { found: true } : null)) ?? false
  },
  every(predicate: unknown) {
    return search(this, predicate, (hit) => (hit ? null : { found: false })) ?? true
  },
  find(predicate: unknown) {
    return search(this, predicate, (hit, v) => (hit ? { found: v } : null))
  },
})

// search is some, every and find: it stops at the first value whose
// answer `stop` turns into a result, closes the iterator (normally, so
// its error is seen) and returns that result's value. Done without one,
// it returns undefined.
function search(self: unknown, predicate: unknown, stop: (hit: boolean, v: unknown) => { found: unknown } | null): never | undefined | unknown {
  const o = receiver(self)
  checkFn(o, predicate)
  const d = direct(o)
  let i = 0
  for (let r = step(d); r; r = step(d)) {
    const v = r.value
    const s = stop(!!guarded(o, () => (predicate as Fn)(v, i++)), v)
    if (s) {
      closeIterator(o)
      return s.found
    }
  }
  return undefined
}

// %WrapForValidIteratorPrototype%: what Iterator.from wraps an iterator
// in that does not inherit from Iterator.prototype.
const wrapped = new WeakMap<object, Direct>()
const WrapProto = Object.create(IteratorProto)
const wrapOf = (o: unknown) => {
  const d = isObject(o) && wrapped.get(o)
  if (!d) throw new TypeError('Not a wrapped iterator')
  return d
}
install(WrapProto, {
  next() {
    const d = wrapOf(this)
    return d.next.call(d.it)
  },
  return() {
    const { it } = wrapOf(this)
    const ret = (it as { return?: unknown }).return
    if (ret === undefined || ret === null) return DONE()
    callable(ret, 'return')
    return ret.call(it)
  },
})

// The global Iterator: an abstract class (new Iterator() throws; a class
// that extends it may be made), with Iterator.prototype as its prototype.
if (typeof (globalThis as { Iterator?: unknown }).Iterator !== 'function') {
  const Iterator = function Iterator(this: unknown) {
    if (new.target === undefined || new.target === Iterator) throw new TypeError('Iterator cannot be constructed directly')
  } as unknown as { prototype: object }
  Object.defineProperty(Iterator, 'prototype', { value: IteratorProto, writable: false, enumerable: false, configurable: false })
  Object.defineProperty(IteratorProto, 'constructor', { value: Iterator, writable: true, configurable: true })
  if (!(Symbol.toStringTag in IteratorProto)) Object.defineProperty(IteratorProto, Symbol.toStringTag, { value: 'Iterator', writable: true, configurable: true })
  Object.defineProperty(globalThis, 'Iterator', { value: Iterator, writable: true, configurable: true })
}

install((globalThis as unknown as { Iterator: object }).Iterator, {
  from(o: unknown) {
    const d = flattenable(o, true)
    if (IteratorProto.isPrototypeOf(d.it)) return d.it
    const w = Object.create(WrapProto)
    wrapped.set(w, d)
    return w
  },
})
