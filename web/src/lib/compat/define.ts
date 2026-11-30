// The one way the polyfills add a built-in: only where the engine lacks
// it (feature detection by name), and with the attributes a built-in
// method has (writable, configurable, not enumerable), so code that
// lists an object's keys sees no difference between a native and a
// filled-in method.

// install adds each method of `methods` to `target` that `target` lacks.
// The methods are written as object-literal methods so their `name` and
// `length` match the built-in's and none of them is a constructor.
export function install(target: object, methods: object) {
  for (const key of Reflect.ownKeys(methods)) {
    if (key in target) continue
    const { value } = Object.getOwnPropertyDescriptor(methods, key)!
    Object.defineProperty(target, key, { value, writable: true, configurable: true, enumerable: false })
  }
}

// The spec's small conversions, shared by the files in this folder.

// isObject is the spec's "is an Object" (functions included).
export const isObject = (v: unknown): v is object => (typeof v === 'object' && v !== null) || typeof v === 'function'

// callable throws the TypeError a built-in throws for a non-function
// argument.
export function callable(fn: unknown, what: string): asserts fn is (...a: unknown[]) => unknown {
  if (typeof fn !== 'function') throw new TypeError(`${what} is not a function`)
}

// toIntegerOrInfinity is ToIntegerOrInfinity: NaN and -0 become 0,
// fractions truncate toward zero, infinities stay.
export function toIntegerOrInfinity(v: unknown): number {
  const n = Number(v)
  if (n !== n || n === 0) return 0
  return Math.trunc(n)
}

// toIndex is ToIndex: undefined is 0, anything outside 0..2^53-1 a
// RangeError.
export function toIndex(v: unknown): number {
  if (v === undefined) return 0
  const n = toIntegerOrInfinity(v)
  if (n < 0 || n > Number.MAX_SAFE_INTEGER) throw new RangeError('Invalid index')
  return n
}

// lengthOf is LengthOfArrayLike: ToLength of the "length" property.
export function lengthOf(o: { length?: unknown }): number {
  const n = toIntegerOrInfinity(o.length)
  return n <= 0 ? 0 : Math.min(n, Number.MAX_SAFE_INTEGER)
}

// closeIterator is IteratorClose after a normal completion: the
// iterator's return() is called if it has one, and its error, or a
// result that is not an object, is thrown.
export function closeIterator(it: object) {
  const ret = (it as { return?: unknown }).return
  if (ret === undefined || ret === null) return
  callable(ret, 'return')
  if (!isObject(ret.call(it))) throw new TypeError('Iterator result is not an object')
}

// closeQuietly is IteratorClose after a throw completion: the iterator
// is closed, and anything going wrong in doing so is dropped so the first
// error is the one thrown.
export function closeQuietly(it: object) {
  try {
    const ret = (it as { return?: unknown }).return
    if (typeof ret === 'function') ret.call(it)
  } catch {
    // The original error wins (spec: IteratorClose with a throw completion).
  }
}
