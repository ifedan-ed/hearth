// Extracts every example typst's documentation compiles (the tutorial,
// the guides, the reference pages) from typst's own sources at the
// pinned tag, as typst's docs builder reads them (docs/src/html.rs,
// code_block): Markdown files under docs/, the reference's groups.yml,
// and the Rust doc comments of the crates the reference pages are made
// from. A block tagged example (or preview) is compiled; lines starting
// ">>>" are compiled but not shown, "<<< " shown but not compiled.
//
// Usage: node extract.mjs <typst checkout> <out folder>
// Writes <out>/<id>.typ and <out>/cases.json ([{id, file, line, single}]).
// The documentation compiles every example on a 240 pt wide page of
// automatic height with 15 pt margins; each case starts with that line.
import { mkdirSync, readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs'
import { join, relative } from 'node:path'

const [src, out] = process.argv.slice(2)
if (!src || !out) {
  console.error('usage: extract.mjs <typst checkout> <out folder>')
  process.exit(2)
}

// PAGE is the documentation's look (docs/src/lib.rs, LIBRARY).
export const PAGE = '#set page(width: 240pt, height: auto, margin: 15pt)\n'

function* walk(dir) {
  for (const name of readdirSync(dir).sort()) {
    const p = join(dir, name)
    if (statSync(p).isDirectory()) {
      if (name === 'target' || name === 'tests') continue
      yield* walk(p)
    } else yield p
  }
}

// blocks finds fenced blocks in lines of Markdown; a block's tag decides.
function* blocks(lines) {
  for (let i = 0; i < lines.length; i++) {
    const m = /^(\s*)```(\S+)\s*$/.exec(lines[i]) ?? /^(\s*)```((?:example|preview)\S*.*)$/.exec(lines[i])
    if (!m) continue
    const indent = m[1].length
    const tag = m[2]
    const body = []
    let j = i + 1
    for (; j < lines.length && !/^\s*```\s*$/.test(lines[j]); j++) body.push(lines[j].slice(Math.min(indent, lines[j].length - lines[j].trimStart().length)))
    const lang = tag.split(':')[0]
    if (lang === 'example' || lang === 'preview') yield { line: i + 1, tag, body }
    i = j
  }
}

// compiled is what the docs builder compiles from a block's lines.
function compiled(body) {
  const outLines = []
  for (const l of body) {
    if (l.startsWith('>>>')) outLines.push(l.slice(3))
    else if (l.startsWith('<<< ')) continue
    else outLines.push(l)
  }
  return outLines.join('\n') + '\n'
}

const cases = []
function add(file, b) {
  const id = String(cases.length + 1).padStart(4, '0')
  const single = /:(single|\d)/.test(b.tag)
  cases.push({ id, file: relative(src, file), line: b.line, single })
  writeFileSync(join(out, `${id}.typ`), PAGE + compiled(b.body))
}

mkdirSync(out, { recursive: true })
for (const f of walk(join(src, 'docs'))) {
  if (f.endsWith('.md') || f.endsWith('.yml')) {
    let text = readFileSync(f, 'utf8')
    // groups.yml holds Markdown in block scalars, indented.
    for (const b of blocks(text.split('\n'))) add(f, b)
  }
}
for (const f of walk(join(src, 'crates'))) {
  if (!f.endsWith('.rs')) continue
  const lines = readFileSync(f, 'utf8').split('\n')
  // Doc comments as Markdown, one run of /// lines at a time; a line's
  // number is kept so a case points back at its source.
  let run = []
  const flush = () => {
    if (!run.length) return
    const md = run.map((r) => r.text)
    for (const b of blocks(md)) add(f, { ...b, line: run[b.line - 1].n })
    run = []
  }
  lines.forEach((l, i) => {
    const m = /^\s*\/\/[\/!] ?(.*)$/.exec(l)
    if (m && !/^\s*\/\/\/\//.test(l)) run.push({ text: m[1], n: i + 1 })
    else flush()
  })
  flush()
}
writeFileSync(join(out, 'cases.json'), JSON.stringify(cases, null, 1))
console.log(`${cases.length} examples`)
