// Reading Hearth's stylesheets without a browser, for the static checks
// (lint-mobile.mjs: the phone rules; lint-tokens.mjs: the design system's
// tokens). One reader so both checks see the same rules, lines and media.
import { readdirSync, statSync } from 'node:fs'
import { join } from 'node:path'

/** Every file under dir with one of the extensions; node_modules, dist and dot folders left out. */
export function files(dir, exts) {
  const out = []
  for (const name of readdirSync(dir)) {
    if (name === 'node_modules' || name === 'dist' || name.startsWith('.')) continue
    const p = join(dir, name)
    if (statSync(p).isDirectory()) out.push(...files(p, exts))
    else if (exts.some((e) => name.endsWith(e))) out.push(p)
  }
  return out
}

/** The 1-based line of a character index. */
export const lineOf = (text, index) => text.slice(0, index).split('\n').length

/**
 * The style rules of a stylesheet, flat: each with its selector, its
 * declarations (property, value, line) and the @media conditions it sits
 * in. Comments are blanked first (kept as spaces, so lines stay true).
 */
export function rules(css) {
  const out = []
  const stack = []
  let i = 0
  let start = 0
  const text = css.replace(/\/\*[\s\S]*?\*\//g, (c) => c.replace(/[^\n]/g, ' '))
  while (i < text.length) {
    const c = text[i]
    if (c === '{') {
      const head = text.slice(start, i).trim()
      stack.push({ head, at: start })
      start = i + 1
    } else if (c === '}') {
      const top = stack.pop()
      if (top && !top.head.startsWith('@')) {
        const body = text.slice(start, i)
        const decls = []
        let off = start
        for (const part of body.split(';')) {
          const m = part.match(/^\s*([-\w]+)\s*:\s*([\s\S]*?)\s*$/)
          if (m) decls.push({ prop: m[1].startsWith('--') ? m[1] : m[1].toLowerCase(), value: m[2], line: lineOf(text, off + part.search(/\S/)) })
          off += part.length + 1
        }
        out.push({ selector: top.head, decls, media: stack.filter((s) => s.head.startsWith('@')).map((s) => s.head), line: lineOf(text, top.at + (text.slice(top.at).search(/\S/))) })
      }
      start = i + 1
    } else if (c === ';' && stack.length === 0) {
      start = i + 1
    }
    i++
  }
  return out
}

/**
 * The type ramp's sizes in px, read from the tokens in styles.css
 * (--font-size-100: 10px ...), so a check that needs a size in px can
 * resolve var(--font-size-N).
 */
export function fontSizes(stylesheet) {
  const out = {}
  for (const m of stylesheet.matchAll(/(--font-size-\d+):\s*([\d.]+)px/g)) out[m[1]] ??= Number(m[2])
  return out
}
