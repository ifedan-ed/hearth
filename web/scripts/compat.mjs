// The browser-target check over the built app (npm run compat; the
// Dockerfile's web stage runs it after the build, so neither a new use in
// Hearth's code nor a dependency update can ship a built-in that Hearth's
// older target browsers lack).
//
// Every script in the build is searched for the built-ins in
// scripts/compat-list.mjs that are newer than the targets. A use passes
// when it is one of the reviewed `allowed` cases, or when the built-in is
// filled in by web/src/lib/compat and the script is sure to run after it:
//
//   - it runs compat before its own code: it begins with the compat code
//     (pdf.js's worker, which the build prepends it to), or its first
//     import (after the bundler's runtime) is the compat chunk or a chunk
//     that runs compat first, or
//   - every way to it, by static or dynamic import or as a worker, passes
//     through a script that runs compat first. Preload lists
//     (__vite__mapDeps) only fetch, so they are not ways in.
//
// A first-page script never passes that way: it has no importer, and
// compat is never on the first page.
//
//   npm run compat            the check (exit 1 on a failure)
//   npm run compat -- --list  also print every use found and why it passes
//   --dist DIR                another built app (its tests: compat-check.test.ts)
import { readdirSync, readFileSync } from 'node:fs'
import { beyond, builtins, targets } from './compat-list.mjs'

const at = process.argv.indexOf('--dist')
const dist = at > 0 ? new URL(`file://${process.argv[at + 1].replace(/\/?$/, '/')}`) : new URL('../../internal/web/dist/', import.meta.url)
const assets = new URL('assets/', dist)
const list = process.argv.includes('--list')
// The mark web/src/lib/compat sets (as the bundler writes it), and the
// banner the build puts before the compat code it prepends to a worker
// (vite.config.ts, PREPENDED there too).
const MARK = 'Symbol.for(`hearth.compat`)'
const MARK2 = 'Symbol.for("hearth.compat")'
const PREPENDED = '/*hearth.compat*/'

const files = readdirSync(assets).filter((f) => /\.m?js$/.test(f))
const text = new Map(files.map((f) => [f, readFileSync(new URL(f, assets), 'utf8')]))
const hasMark = (s) => s.includes(MARK) || s.includes(MARK2)

// The compat chunk: the file with the mark and nothing else (the build
// keeps it a chunk of its own; the worker has the mark too, prepended).
const compat = files.filter((f) => hasMark(text.get(f)) && !text.get(f).startsWith(PREPENDED))
if (compat.length !== 1) {
  console.error(`compat: expected one chunk holding web/src/lib/compat, found ${compat.length} (${compat.join(', ')}); vite.config.ts keeps it a chunk of its own`)
  process.exit(1)
}
const compatFile = compat[0]

// What each script loads: static imports in order, dynamic imports and
// workers (new URL("./x", import.meta.url), or an emitted asset's
// absolute address).
const staticImports = (s) => [...s.matchAll(/(?:^|[;\n}])\s*import\s*(?:[\w${},*\s]+from\s*)?["'`]\.\/([\w.-]+\.m?js)["'`]/g)].map((m) => m[1])
const otherLoads = (s) => [
  ...[...s.matchAll(/import\(\s*["'`]\.\/([\w.-]+\.m?js)["'`]\s*\)/g)].map((m) => m[1]),
  ...[...s.matchAll(/["'`](?:\.\/|\/assets\/)([\w.-]+\.m?js)["'`]/g)].map((m) => m[1]),
]
const importers = new Map(files.map((f) => [f, new Set()]))
const firstImport = new Map()
for (const [f, s] of text) {
  const own = staticImports(s)
  firstImport.set(f, own.find((x) => !x.startsWith('rolldown-runtime')))
  for (const x of new Set([...own, ...otherLoads(s)])) if (x !== f && importers.has(x)) importers.get(x).add(f)
}

// The first page's scripts (index.html), which no importer covers.
const html = readFileSync(new URL('../index.html', assets), 'utf8')
const first = new Set([...html.matchAll(/\/assets\/([\w.-]+\.m?js)/g)].map((m) => m[1]))

// runsCompatFirst: loading this script runs compat before anything else
// of its own (it is compat, begins with it, or its first import does).
const runsFirstMemo = new Map()
function runsCompatFirst(f, depth = 0) {
  if (runsFirstMemo.has(f)) return runsFirstMemo.get(f)
  const next = firstImport.get(f)
  const ok = f === compatFile || text.get(f).startsWith(PREPENDED) || (!!next && depth < 50 && text.has(next) && runsCompatFirst(next, depth + 1))
  runsFirstMemo.set(f, ok)
  return ok
}

// unsafe: the scripts that can run with compat not yet run. From every
// root (a first-page script, or one nothing loads) the walk goes down to
// what each script loads and stops at a script that runs compat first:
// what it loads comes after compat. What the walk never reaches is loaded
// only from behind such a script.
const unsafe = new Set()
const roots = files.filter((f) => first.has(f) || importers.get(f).size === 0)
const loads = new Map(files.map((f) => [f, []]))
for (const [f, by] of importers) for (const b of by) loads.get(b).push(f)
const queue = roots.filter((f) => !runsCompatFirst(f))
for (const f of queue) unsafe.add(f)
while (queue.length) {
  for (const x of loads.get(queue.pop())) {
    if (unsafe.has(x) || runsCompatFirst(x)) continue
    unsafe.add(x)
    queue.push(x)
  }
}
const covered = (f) => !unsafe.has(f)

const failures = []
const seen = []

// Never on the first page: compat is for the screens that need it.
const firstClosure = new Set()
const visit = (f) => {
  if (firstClosure.has(f) || !text.has(f)) return
  firstClosure.add(f)
  staticImports(text.get(f)).forEach(visit)
}
first.forEach(visit)
if (firstClosure.has(compatFile)) failures.push(`${compatFile} (web/src/lib/compat) is loaded by the first page; import it from the screens that need it`)
for (const b of builtins.filter(beyond)) {
  for (const [f, s] of text) {
    if (f === compatFile) continue
    for (const m of s.matchAll(b.find)) {
      const before = s.slice(Math.max(0, m.index - 200), m.index)
      const after = s.slice(m.index + m[0].length, m.index + m[0].length + 40)
      const where = `${f}: …${s.slice(Math.max(0, m.index - 50), m.index + m[0].length + 30).replace(/\s+/g, ' ')}…`
      const ok = (b.allowed ?? []).find((a) => (!a.file || a.file.test(f)) && (!a.near || a.near.test(before)) && (!a.after || a.after.test(after)) && (a.file || a.near))
      if (ok) {
        seen.push(`${b.name}  allowed (${ok.why})  ${where}`)
      } else if (b.filled && covered(f)) {
        seen.push(`${b.name}  filled in  ${where}`)
      } else {
        failures.push(`${b.name} (from ${Object.entries(b.since).map(([e, v]) => `${e} ${v}`).join(', ')}) ${b.filled ? 'used where web/src/lib/compat has not run first' : 'is not filled in by web/src/lib/compat'}:\n    ${where}`)
      }
    }
  }
}

if (list) for (const l of seen) console.log(l)
const t = Object.entries(targets).map(([e, v]) => `${e} ${v}`).join(', ')
if (failures.length) {
  console.error(`compat: ${failures.length} use(s) of built-ins newer than the targets (${t}):\n  ${failures.join('\n  ')}`)
  console.error('Fill the built-in in web/src/lib/compat and load it first where it is used, or list a reviewed use under `allowed` in web/scripts/compat-list.mjs (docs/design.md, "Browsers").')
  process.exit(1)
}
console.log(`compat: ${seen.length} use(s) of newer built-ins, each filled in or reviewed; targets ${t}`)
