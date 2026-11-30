/**
 * The mail screen's state store: plain objects and Maps that the ported
 * Tidings logic mutates as it did under Vue (`state.list = ...`,
 * `account.mailboxes = ...`, `emails.set(...)`), and React components that
 * re-render when anything changed.
 *
 * `observable()` wraps an object in a proxy that reports every write, deep
 * (nested objects and arrays are wrapped as they are read). `ObservableMap`
 * reports its own writes. A write bumps one version number; components
 * read it through `useMailVersion()` (useSyncExternalStore), batched to one
 * notification per microtask, so a burst of writes is one render.
 *
 * One version for everything is deliberate: the mail screen is a handful
 * of panes, the rows are memoised on the email object (entries are
 * replaced, never mutated, so a changed row has a new object), and a
 * finer-grained scheme would cost more code than the renders it saves.
 */
import { useSyncExternalStore } from 'react'

let version = 0
let queued = false
const listeners = new Set<() => void>()

/** Note a change; listeners hear of it once per microtask. */
export function bump() {
  version++
  if (queued) return
  queued = true
  queueMicrotask(() => {
    queued = false
    listeners.forEach((l) => l())
  })
}

/** Hear of changes (once per microtask); returns the way to stop. */
export function subscribe(l: () => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

/** Re-render on any change to the mail state; returns the version. */
export function useMailVersion(): number {
  return useSyncExternalStore(subscribe, () => version)
}

const proxies = new WeakMap<object, object>()
const targets = new WeakMap<object, object>()

function wrap<T>(value: T): T {
  if (value === null || typeof value !== 'object') return value
  if (value instanceof Map || value instanceof Set || value instanceof Date || value instanceof Blob || value instanceof File) return value
  if (targets.has(value as object)) return value
  const proto = Object.getPrototypeOf(value)
  if (proto !== Object.prototype && proto !== Array.prototype) return value
  let p = proxies.get(value as object)
  if (!p) {
    p = new Proxy(value as object, {
      get(t, k, r) {
        return wrap(Reflect.get(t, k, r))
      },
      set(t, k, v, r) {
        const old = Reflect.get(t, k, r)
        const ok = Reflect.set(t, k, raw(v), r)
        if (old !== v) bump()
        return ok
      },
      deleteProperty(t, k) {
        const ok = Reflect.deleteProperty(t, k)
        bump()
        return ok
      },
    })
    proxies.set(value as object, p)
    targets.set(p, value as object)
  }
  return p as T
}

/** An object whose writes, at any depth, re-render the mail screen. */
export function observable<T extends object>(value: T): T {
  return wrap(value)
}

/** The plain object behind a proxy (for structuredClone, postMessage). */
export function raw<T>(value: T): T {
  if (value !== null && typeof value === 'object') {
    const t = targets.get(value as object)
    if (t) return t as T
  }
  return value
}

/** A Map whose set, delete and clear re-render the mail screen. */
export class ObservableMap<K, V> extends Map<K, V> {
  set(k: K, v: V) {
    super.set(k, v)
    bump()
    return this
  }
  delete(k: K) {
    const had = super.delete(k)
    if (had) bump()
    return had
  }
  clear() {
    super.clear()
    bump()
  }
}
