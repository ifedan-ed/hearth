// Arrays changed by copy (toReversed, toSorted, toSpliced, with: ES2023,
// Chrome 110, Firefox 115, Safari 16) and RegExp.escape (ES2025, Chrome
// 136, Firefox 134, Safari 18.2). pdf.js's worker and viewer call them;
// Chrome 109 has none of them.
import { callable, install, lengthOf, toIntegerOrInfinity } from './define'

// A new array of the length the spec allows (ArrayCreate: a RangeError
// past 2^32 - 1).
function arrayOf(len: number) {
  if (len > 2 ** 32 - 1) throw new RangeError('Invalid array length')
  return new Array<unknown>(len)
}

// relative turns a relative index (negative from the end) into a place
// in 0..len.
function relative(v: unknown, len: number) {
  const i = toIntegerOrInfinity(v)
  return i < 0 ? Math.max(len + i, 0) : Math.min(i, len)
}

type Like = { length?: unknown; [k: number]: unknown }

install(Array.prototype, {
  toReversed(this: Like) {
    const o = Object(this) as Like
    const len = lengthOf(o)
    const a = arrayOf(len)
    for (let k = 0; k < len; k++) a[k] = o[len - k - 1]
    return a
  },
  toSorted(this: Like, comparefn?: unknown) {
    if (comparefn !== undefined) callable(comparefn, 'The comparison function')
    const o = Object(this) as Like
    const len = lengthOf(o)
    const a = arrayOf(len)
    // Holes are read as undefined, which sort() places last, as the spec does.
    for (let k = 0; k < len; k++) a[k] = o[k]
    return a.sort(comparefn as ((x: unknown, y: unknown) => number) | undefined)
  },
  toSpliced(this: Like, start?: unknown, skipCount?: unknown, ...items: unknown[]) {
    const o = Object(this) as Like
    const len = lengthOf(o)
    const from = relative(start, len)
    // No start: nothing removed; a start alone: everything after it.
    const skip = arguments.length === 0 ? 0 : arguments.length === 1 ? len - from : Math.min(Math.max(toIntegerOrInfinity(skipCount), 0), len - from)
    const newLen = len + items.length - skip
    if (newLen > Number.MAX_SAFE_INTEGER) throw new TypeError('Array too long')
    const a = arrayOf(newLen)
    let i = 0
    for (let k = 0; k < from; k++) a[i++] = o[k]
    for (const item of items) a[i++] = item
    for (let k = from + skip; k < len; k++) a[i++] = o[k]
    return a
  },
  with(this: Like, index: unknown, value: unknown) {
    const o = Object(this) as Like
    const len = lengthOf(o)
    const rel = toIntegerOrInfinity(index)
    const at = rel >= 0 ? rel : len + rel
    if (at >= len || at < 0) throw new RangeError('Invalid index')
    const a = arrayOf(len)
    for (let k = 0; k < len; k++) a[k] = k === at ? value : o[k]
    return a
  },
})

// RegExp.escape's table (the spec's EncodeForRegExpEscape): the syntax
// characters and "/" get a backslash, the control escapes their letter,
// other punctuators, white space and line terminators (and lone
// surrogates) a \x or \u escape.
const SYNTAX = '^$\\.*+?()[]{}|/'
const CONTROL: Record<string, string> = { '\t': 't', '\n': 'n', '\v': 'v', '\f': 'f', '\r': 'r' }
// (\s is exactly the spec's WhiteSpace and LineTerminator.)
const OTHER = /^[,\-=<>#&!%:;@~'`"\s]$/
const hex = (n: number, w: number) => n.toString(16).padStart(w, '0')

install(RegExp, {
  escape(s: unknown) {
    if (typeof s !== 'string') throw new TypeError('RegExp.escape takes a string')
    let out = ''
    // By code point; a lone surrogate comes out as one element on its own.
    for (const c of s) {
      const cp = c.codePointAt(0)!
      if (out === '' && /[0-9A-Za-z]/.test(c)) out += '\\x' + hex(cp, 2)
      else if (SYNTAX.includes(c)) out += '\\' + c
      else if (c in CONTROL) out += '\\' + CONTROL[c]
      else if (OTHER.test(c) || (cp >= 0xd800 && cp <= 0xdfff)) out += cp <= 0xff ? '\\x' + hex(cp, 2) : [...Array(c.length).keys()].map((i) => '\\u' + hex(c.charCodeAt(i), 4)).join('')
      else out += c
    }
    return out
  },
})
