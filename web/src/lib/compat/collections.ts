// Map and WeakMap upsert (getOrInsert, getOrInsertComputed: ES2026,
// Chrome 145, Firefox 144, Safari 26.2) and the Set methods (union,
// intersection and the rest: Chrome 122, Firefox 127, Safari 17), as the
// spec writes them: argument checks first, -0 keys stored as +0, the
// other set read only through its size, has and keys.
import { callable, closeIterator, install, isObject, toIntegerOrInfinity } from './define'

// A Map treats -0 and +0 as one key already; the spec still turns -0
// into +0 before storing, which matters for what keys() hands back.
const canon = (k: unknown) => (k === 0 ? 0 : k)

// weakKey throws the TypeError WeakMap.prototype.set would, before the
// callback runs (CanBeHeldWeakly: an object or an unregistered symbol).
function weakKey(k: unknown) {
  if (!isObject(k) && (typeof k !== 'symbol' || Symbol.keyFor(k) !== undefined)) throw new TypeError('Invalid value used as weak map key')
}

type AnyMap = Map<unknown, unknown>
install(Map.prototype, {
  getOrInsert(this: AnyMap, key: unknown, value: unknown) {
    key = canon(key)
    if (this.has(key)) return this.get(key)
    this.set(key, value)
    return value
  },
  getOrInsertComputed(this: AnyMap, key: unknown, callbackfn: unknown) {
    Map.prototype.has.call(this, key) // a Map, or a TypeError before the callback check
    callable(callbackfn, 'getOrInsertComputed callback')
    key = canon(key)
    if (this.has(key)) return this.get(key)
    const value = callbackfn(key)
    // The callback may have set the key itself: the spec overwrites it.
    this.set(key, value)
    return value
  },
})

type AnyWeakMap = WeakMap<object, unknown>
install(WeakMap.prototype, {
  getOrInsert(this: AnyWeakMap, key: object, value: unknown) {
    WeakMap.prototype.has.call(this, key)
    weakKey(key)
    if (this.has(key)) return this.get(key)
    this.set(key, value)
    return value
  },
  getOrInsertComputed(this: AnyWeakMap, key: object, callbackfn: unknown) {
    WeakMap.prototype.has.call(this, key)
    callable(callbackfn, 'getOrInsertComputed callback')
    weakKey(key)
    if (this.has(key)) return this.get(key)
    const value = callbackfn(key)
    this.set(key, value)
    return value
  },
})

// setRecord is GetSetRecord: the other set is anything with a numeric
// size and callable has and keys, read once, in this order.
type SetRecord = { set: object; size: number; has: (v: unknown) => unknown; keys: () => unknown }
function setRecord(other: unknown): SetRecord {
  if (!isObject(other)) throw new TypeError('The argument must be an object')
  const raw = Number((other as { size?: unknown }).size)
  if (raw !== raw) throw new TypeError("The argument's size is not a number")
  const size = toIntegerOrInfinity(raw)
  if (size < 0) throw new RangeError("The argument's size is negative")
  const { has, keys } = other as { has?: unknown; keys?: unknown }
  callable(has, "The argument's has")
  callable(keys, "The argument's keys")
  return { set: other, size, has: has as SetRecord['has'], keys: keys as SetRecord['keys'] }
}

// eachKey walks the other set's keys() (GetIteratorFromMethod), stopping
// and closing the iterator when visit returns true.
function eachKey(rec: SetRecord, visit: (k: unknown) => boolean | void) {
  const it = rec.keys.call(rec.set) as Iterator<unknown>
  if (!isObject(it)) throw new TypeError('keys() did not return an object')
  const next = it.next
  for (;;) {
    const r = next.call(it)
    if (!isObject(r)) throw new TypeError('Iterator result is not an object')
    if (r.done) return
    if (visit(canon(r.value))) {
      closeIterator(it)
      return
    }
  }
}

// thisSet checks the receiver is a real Set (its size getter throws
// otherwise) and returns its size.
const sizeOf = Object.getOwnPropertyDescriptor(Set.prototype, 'size')!.get!
const thisSize = (s: unknown) => sizeOf.call(s) as number

type AnySet = Set<unknown>
install(Set.prototype, {
  union(this: AnySet, other: unknown) {
    thisSize(this)
    const rec = setRecord(other)
    const out = new Set(this)
    eachKey(rec, (k) => void out.add(k))
    return out
  },
  intersection(this: AnySet, other: unknown) {
    const size = thisSize(this)
    const rec = setRecord(other)
    const out = new Set()
    if (size <= rec.size) {
      for (const e of this) if (rec.has.call(rec.set, e)) out.add(e)
    } else {
      eachKey(rec, (k) => void (this.has(k) && out.add(k)))
    }
    return out
  },
  difference(this: AnySet, other: unknown) {
    const size = thisSize(this)
    const rec = setRecord(other)
    const out = new Set(this)
    if (size <= rec.size) {
      for (const e of [...this]) if (rec.has.call(rec.set, e)) out.delete(e)
    } else {
      eachKey(rec, (k) => void out.delete(k))
    }
    return out
  },
  symmetricDifference(this: AnySet, other: unknown) {
    thisSize(this)
    const rec = setRecord(other)
    const out = new Set(this)
    eachKey(rec, (k) => {
      // Membership is judged against this set as it is now, as the spec does.
      if (this.has(k)) out.delete(k)
      else out.add(k)
    })
    return out
  },
  isSubsetOf(this: AnySet, other: unknown) {
    const size = thisSize(this)
    const rec = setRecord(other)
    if (size > rec.size) return false
    for (const e of this) if (!rec.has.call(rec.set, e)) return false
    return true
  },
  isSupersetOf(this: AnySet, other: unknown) {
    const size = thisSize(this)
    const rec = setRecord(other)
    if (size < rec.size) return false
    let all = true
    eachKey(rec, (k) => !(all = this.has(k)))
    return all
  },
  isDisjointFrom(this: AnySet, other: unknown) {
    const size = thisSize(this)
    const rec = setRecord(other)
    let none = true
    if (size <= rec.size) {
      for (const e of this) if (rec.has.call(rec.set, e)) return false
    } else {
      eachKey(rec, (k) => !(none = !this.has(k)))
    }
    return none
  },
})
