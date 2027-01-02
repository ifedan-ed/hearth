// Writes web/src/screens/files/typst/completions.json: the names of
// typst's library (functions, elements, types), each with the first
// paragraph of its documentation and its parameters (with
// theirs), read from typst's own sources at the pinned version. The
// editor completes and explains them (autocomplete and hover, Editor.tsx's
// hints): the compiler in the browser (typst.ts 0.7.0) has no IDE
// functions, and these are the words typst.app's editor offers first.
// A name that is not one of its own at the top says where it belongs:
// scope "math" (a word inside $...$, math.frac elsewhere) or "inner" (a
// module's or an element's, calc.pow, table.cell, or the library's own).
//
//   node scripts/typst-docs/completions.mjs <typst checkout>
import { readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs'
import { join, relative, sep } from 'node:path'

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

// defined are the items a scope takes in, as folder/RustName, from the
// folders' mod.rs (global.define_elem::<LineElem>()). What only a feature
// Hearth leaves off brings (html's target) stands indented, and stays out.
const defined = (scope) => new Set(readdirSync(src).filter((d) => statSync(join(src, d)).isDirectory()).flatMap((d) =>
  [...readFileSync(join(src, d, 'mod.rs'), 'utf8').matchAll(new RegExp(`^    ${scope}\\.define.*?::<(?:\\w+::)*(\\w+)`, 'gm'))].map((m) => `${d}/${m[1]}`)))
const top = defined('global')
const math = defined('math')
// attrEnd is the last line of the attribute that starts at line i.
const attrEnd = (lines, i) => {
  for (let depth = 0; ; i++) {
    depth += (lines[i].match(/\[/g) ?? []).length - (lines[i].match(/\]/g) ?? []).length
    if (depth <= 0 || i === lines.length - 1) return i
  }
}

const out = new Map()
for (const file of walk(src)) {
  const lines = readFileSync(file, 'utf8').split('\n')
  for (let i = 0; i < lines.length; i++) {
    if (!/^\s*#\[(func|elem|ty)\b/.test(lines[i])) continue
    const attr = /^#\[(func|elem|ty)\b(.*)$/s.exec(lines.slice(i, attrEnd(lines, i) + 1).join('\n').trim())
    // Top-level items only, but the colour constructors (rgb, luma...) and
    // range, which typst defines at the top from Color's and Array's methods.
    const near = lines.slice(i, i + 3).join(' ')
    const method = (file.endsWith('color.rs') && /pub fn (rgb|luma|cmyk|oklab|oklch|linear_rgb|hsl|hsv)\(/.exec(near)) ||
      (file.endsWith('array.rs') && /pub fn (range)\(/.exec(near))
    if (lines[i].startsWith(' ') && !method) continue
    // The doc comment above the attribute.
    const doc = []
    for (let j = i - 1; j >= 0 && /^\s*\/\/\//.test(lines[j]); j--) doc.unshift(lines[j].replace(/^\s*\/\/\/ ?/, ''))
    // The item after it (other attributes may stand between).
    let k = attrEnd(lines, i) + 1
    while (k < lines.length && lines[k].trim().startsWith('#[')) k = attrEnd(lines, k) + 1
    const fn = /^pub fn ([a-z_0-9]+)/.exec(lines[k]?.trim() ?? '')
    const st = /^(?:pub )?(?:struct|enum|type) ([A-Za-z0-9]+)/.exec(lines[k]?.trim() ?? '')
    const named = /name = "([^"]+)"/.exec(attr[2])
    let name = named?.[1]
    if (!name && fn) name = fn[1].replace(/_/g, '-')
    if (!name && st) name = kebab(st[1].replace(/Elem$/, ''))
    if (!name) continue
    // linear-rgb, hsl and hsv are color's (color.hsl); the others of these
    // methods stand at the top too.
    const id = `${relative(src, file).split(sep)[0]}/${(fn ?? st)?.[1]}`
    const scope = (method ? !/linear_rgb|hsl|hsv/.test(method[1]) : top.has(id)) ? undefined : math.has(id) ? 'math' : 'inner'
    // Parameters: an element's documented fields, a function's documented
    // arguments.
    const params = []
    let depth = 0
    let pdoc = []
    for (let m = k; m < lines.length; m++) {
      const l = lines[m]
      if (l.trim().startsWith('#[')) { m = attrEnd(lines, m); continue }
      depth += (l.match(/[{(]/g) ?? []).length - (l.match(/[})]/g) ?? []).length
      const t = l.trim()
      if (t.startsWith('///')) pdoc.push(t.replace(/^\/\/\/ ?/, ''))
      else {
        const f = /^(?:pub )?([a-z_][a-z_0-9]*):\s/.exec(t)
        if (f && pdoc.length && !['engine', 'context', 'span', 'args', 'self'].includes(f[1])) {
          params.push({ name: f[1].replace(/_/g, '-'), doc: first(pdoc.join('\n')) })
        }
        pdoc = []
      }
      if (m > k && depth <= 0 && /[})]/.test(l)) break
    }
    // Of two with one name the top's is kept (line, not a paragraph's), then
    // the one of formulas (norm, not calc's).
    const had = out.get(name)
    if (!had || (had.scope && !scope) || (had.scope === 'inner' && scope === 'math')) out.set(name, { name, scope, kind: attr[1] === 'ty' ? 'type' : attr[1] === 'elem' ? 'element' : 'function', doc: first(doc.join('\n')), params })
  }
}
// Modules, which are not items with an attribute.
for (const [name, doc] of [['calc', 'Module for calculations and processing of numeric values.'], ['sym', 'Named general symbols.'],
  ['emoji', 'Named emoji.'], ['math', 'Typst\'s mathematical functions and elements.'], ['sys', 'Information about the system the document is compiled on.'],
  ['pdf', 'PDF-specific functionality.']]) if (!out.has(name)) out.set(name, { name, kind: 'module', doc, params: [] })
const list = [...out.values()].filter((x) => /^[a-z][a-z0-9-]*$/.test(x.name)).sort((a, b) => a.name.localeCompare(b.name))
writeFileSync(new URL('../../web/src/screens/files/typst/completions.json', import.meta.url), JSON.stringify(list) + '\n')
console.log(`${list.length} names, ${list.reduce((n, x) => n + x.params.length, 0)} parameters`)
