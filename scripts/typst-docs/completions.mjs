// Writes web/src/screens/files/typst/completions.json: the names typst's
// library offers at the top level (functions, elements, types), each
// with the first paragraph of its documentation and its parameters (with
// theirs), read from typst's own sources at the pinned version. The
// editor completes and explains them (autocomplete and hover, Editor.tsx's
// hints): the compiler in the browser (typst.ts 0.7.0) has no IDE
// functions, and these are the words typst.app's editor offers first.
//
//   node scripts/typst-docs/completions.mjs <typst checkout>
import { readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

const src = join(process.argv[2], 'crates', 'typst-library', 'src')
const kebab = (s) => s.replace(/([a-z0-9])([A-Z])/g, '$1-$2').toLowerCase()
// first is a doc comment's first paragraph, in plain words.
const first = (doc) => doc.split(/\n\s*\n/)[0].replace(/\[`?([^\]`]+)`?\]\([^)]*\)/g, '$1').replace(/`\{?([^`}]+)\}?`/g, '$1').replace(/\s+/g, ' ').trim()

function* walk(dir) {
  for (const n of readdirSync(dir).sort()) {
    const p = join(dir, n)
    if (statSync(p).isDirectory()) yield* walk(p)
    else if (n.endsWith('.rs')) yield p
  }
}

const out = new Map()
for (const file of walk(src)) {
  const lines = readFileSync(file, 'utf8').split('\n')
  for (let i = 0; i < lines.length; i++) {
    const attr = /^#\[(func|elem|ty)\b(.*)$/.exec(lines[i].trim())
    // Top-level items only, but the colour constructors (rgb, luma...),
    // which typst defines at the top from Color's methods.
    const colour = file.endsWith('color.rs') && /pub fn (rgb|luma|cmyk|oklab|oklch|linear_rgb|hsl|hsv)\(/.test(lines.slice(i, i + 3).join(' '))
    if (!attr || (lines[i].startsWith(' ') && !colour)) continue
    // The doc comment above the attribute.
    const doc = []
    for (let j = i - 1; j >= 0 && /^\s*\/\/\//.test(lines[j]); j--) doc.unshift(lines[j].replace(/^\s*\/\/\/ ?/, ''))
    // The item after it (other attributes may stand between).
    let k = i + 1
    while (k < lines.length && lines[k].trim().startsWith('#[')) k++
    const fn = /^pub fn ([a-z_0-9]+)/.exec(lines[k]?.trim() ?? '')
    const st = /^pub (?:struct|enum) ([A-Za-z0-9]+)/.exec(lines[k]?.trim() ?? '')
    const named = /name = "([^"]+)"/.exec(attr[2])
    let name = named?.[1]
    if (!name && fn) name = fn[1].replace(/_/g, '-')
    if (!name && st) name = kebab(st[1].replace(/Elem$/, ''))
    if (!name || name.startsWith('-') || attr[2].includes('scope')) {
      if (!name) continue
    }
    // Parameters: an element's documented fields, a function's documented
    // arguments.
    const params = []
    let depth = 0
    let pdoc = []
    for (let m = k; m < lines.length; m++) {
      const l = lines[m]
      depth += (l.match(/[{(]/g) ?? []).length - (l.match(/[})]/g) ?? []).length
      const t = l.trim()
      if (t.startsWith('///')) pdoc.push(t.replace(/^\/\/\/ ?/, ''))
      else if (t.startsWith('#[')) continue
      else {
        const f = /^(?:pub )?([a-z_][a-z_0-9]*):\s/.exec(t)
        if (f && pdoc.length && !['engine', 'context', 'span', 'args', 'self'].includes(f[1])) {
          params.push({ name: f[1].replace(/_/g, '-'), doc: first(pdoc.join('\n')) })
        }
        pdoc = []
      }
      if (m > k && depth <= 0 && /[})]/.test(l)) break
    }
    if (!out.has(name)) out.set(name, { name, kind: attr[1] === 'ty' ? 'type' : attr[1] === 'elem' ? 'element' : 'function', doc: first(doc.join('\n')), params })
  }
}
// Modules, which are not items with an attribute.
for (const [name, doc] of [['calc', 'Module for calculations and processing of numeric values.'], ['sym', 'Named general symbols.'],
  ['emoji', 'Named emoji.'], ['math', 'Typst\'s mathematical functions and elements.'], ['sys', 'Information about the system the document is compiled on.'],
  ['pdf', 'PDF-specific functionality.']]) if (!out.has(name)) out.set(name, { name, kind: 'module', doc, params: [] })
const list = [...out.values()].filter((x) => /^[a-z][a-z0-9-]*$/.test(x.name)).sort((a, b) => a.name.localeCompare(b.name))
writeFileSync(new URL('../../web/src/screens/files/typst/completions.json', import.meta.url), JSON.stringify(list) + '\n')
console.log(`${list.length} names, ${list.reduce((n, x) => n + x.params.length, 0)} parameters`)
