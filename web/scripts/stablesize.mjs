// The first page's script measured so that its figure depends on code
// only (web/scripts/size.mjs; docs/decisions.md, 2026-12-03, "The first
// page measured without chunk names").
//
// The first page's script names the chunks it loads later by their
// hashed file names ("Customize-C5OkEFql.js"). A hash changes whenever
// that chunk's content does, and random letters compress differently, so
// a change to a screen that never loads on the first page moved the
// gzipped figure by a couple of dozen bytes either way: on 2026-12-02 a
// branch whose first-page code was byte for byte main's measured 23 bytes
// more and failed the ceiling, with main 1.8 bytes under it.
//
// So, before compressing, every name of a file in the build's assets is
// written with a steady hash in place of its own: the first characters of
// the SHA-256 of the chunk's name and extension, in the same alphabet
// ("Customize-3fV0Qz1a.js" for every build of Customize). The same length
// and as random-looking as a real hash, so the figure stays the size of
// what is sent (a run of one repeated character instead compressed 2.6 KB
// away on main and would have loosened the ceiling), yet the same for any
// two builds whose code is the same. Only names of files the build holds
// are replaced, so text that merely looks like a file name stays as it is.
import { createHash } from 'node:crypto'
import { gzipSync } from 'node:zlib'

// A hashed asset name: the chunk's name, a dash, the build's 8-character
// hash (letters, digits, - and _), the extension.
const hashed = /^(.+)-([A-Za-z0-9_-]{8})(\.[a-z0-9]+)$/
// What can be such a name inside code: the longest run of name characters
// ending in an extension; looked up in the build's own list before it is
// changed.
const candidate = /[\w.-]+-[A-Za-z0-9_-]{8}\.[a-z0-9]+/g

/** placeholders maps each hashed file name of a build to its name with a
 *  fixed hash. */
export function placeholders(names) {
  const out = new Map()
  for (const n of names) {
    const m = hashed.exec(n)
    if (m) out.set(n, `${m[1]}-${steadyHash(m[1] + m[3], m[2].length)}${m[3]}`)
  }
  return out
}

/** steadyHash is n characters of base64url SHA-256 of key: the alphabet of
 *  the build's own hashes, fixed for a name. */
function steadyHash(key, n) {
  return createHash('sha256').update(key).digest('base64url').slice(0, n)
}

/** steady is code with the build's hashed file names given fixed hashes. */
export function steady(code, names) {
  return code.replace(candidate, (s) => names.get(s) ?? s)
}

/** stableGzip is code's gzipped size (level 9, as the check measures) once
 *  its chunk names are steady. */
export function stableGzip(code, names) {
  return gzipSync(Buffer.from(steady(code, names)), { level: 9 }).length
}
