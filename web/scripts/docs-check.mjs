// The manual's check (npm run docs:check, part of npm run lint and CI):
//
// 1. Every setting internal/config (its non-test files) reads has an entry in the
//    configuration reference (docs/manual/admin/configuration.md, a
//    "### NAME" heading), and every entry there is a setting the code
//    reads, or a compose variable under "Deployment variables". Where the
//    code gives a plain default (a number, true or false, a string), the
//    entry's "Default: `...`" line must say the same.
// 2. Every link between the manual's pages resolves: the page exists and
//    so does the heading its #anchor names.
// 3. Every picture a page shows exists in docs/manual/images, and every
//    file there is shown by some page.
// 4. Every part has its index.md (the introduction); every page is
//    listed in its part's pages.txt, and every listed page exists.
// 5. The voice: no bold, and none of the words the manual's style rules
//    out (docs/manual/README.md).
//
// It prints every problem found and exits 1 when there is any.
import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { dirname, join, normalize, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { images, localLinks, manualRoot, pageAnchors, readManual, standalone } from './manual.mjs'

const repo = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const problems = []
const fail = (where, what) => problems.push(`${where}: ${what}`)

// ------------------------------------------------------ the settings --
// configKeys reads the settings the loader asks for, by the shapes the
// reader's calls take (r.int("NAME", ...), the all-or-nothing groups'
// []string{...} lists, pair("ID", "SECRET")), with the plain defaults.
function configKeys(src) {
  const keys = new Map()
  const add = (k, def) => {
    if (!keys.has(k)) keys.set(k, new Set())
    if (def !== undefined) keys.get(k).add(def)
  }
  for (const m of src.matchAll(/r\.(\w+)\(\s*"([A-Z][A-Z0-9_]+)"\s*(?:,\s*([^,)]+))?/g)) {
    const [, fn, k, a] = m
    let def
    if (['int', 'bool'].includes(fn) && a !== undefined) def = a.trim()
    if (['str', 'oneOf', 'zone'].includes(fn) && a !== undefined && /^"[^"]+"$/.test(a.trim())) def = JSON.parse(a.trim())
    add(k, def)
  }
  for (const m of src.matchAll(/\[\]string\{([^}]*)\}/g)) for (const k of m[1].matchAll(/"([A-Z][A-Z0-9_]+)"/g)) add(k[1])
  for (const m of src.matchAll(/\{\s*(?:key:\s*)?"([A-Z][A-Z0-9_]+)"\s*,/g)) add(m[1])
  for (const m of src.matchAll(/pair\("([A-Z0-9_]+)",\s*"([A-Z0-9_]+)"\)/g)) {
    add(m[1])
    add(m[2])
  }
  return keys
}

// referenceEntries reads the reference's "### NAME" entries, each with
// the default its first line states and whether it is a deployment
// variable (read by the compose file, not by Hearth).
function referenceEntries(md) {
  const out = new Map()
  let deployment = false
  let current = null
  for (const line of md.split('\n')) {
    const h2 = /^##\s+(.*)$/.exec(line)
    if (h2) {
      deployment = h2[1].trim() === 'Deployment variables'
      current = null
      continue
    }
    const h3 = /^###\s+([A-Z][A-Z0-9_]+)\s*$/.exec(line)
    if (h3) {
      current = { deployment, def: undefined, required: false, line: null }
      out.set(h3[1], current)
      continue
    }
    if (current && current.line === null && line.trim()) {
      current.line = line.trim()
      const d = /^Default: `([^`]*)`/.exec(current.line)
      if (d) current.def = d[1]
      current.required = /^Required\b/.test(current.line)
    }
  }
  return out
}

function checkSettings() {
  const where = 'admin/configuration.md'
  // Every file of the package, not config.go alone: a setting may be read
  // in a file of its own (mailconsole.go).
  const configDir = join(repo, 'internal/config')
  const code = configKeys(readdirSync(configDir).filter((f) => f.endsWith('.go') && !f.endsWith('_test.go')).sort()
    .map((f) => readFileSync(join(configDir, f), 'utf8')).join('\n'))
  const ref = referenceEntries(readFileSync(join(manualRoot, 'admin/configuration.md'), 'utf8'))
  for (const [k, defs] of code) {
    const e = ref.get(k)
    if (!e) {
      fail(where, `${k} is read by internal/config but has no entry`)
      continue
    }
    if (e.deployment) fail(where, `${k} is read by Hearth but listed under Deployment variables`)
    if (!e.line || !/^(Default|Required)\b/.test(e.line)) fail(where, `${k}: the entry's first line must start "Default:" or "Required"`)
    // One plain default in the code: the entry must state it, unless the
    // setting is required (its default is then never used).
    if (defs.size === 1 && !e.required) {
      const def = [...defs][0]
      if (def !== '' && e.def !== def) fail(where, `${k}: the code's default is ${def}, the entry says ${e.def === undefined ? 'none' : e.def}`)
    }
  }
  for (const [k, e] of ref) if (!code.has(k) && !e.deployment) fail(where, `${k} has an entry but internal/config does not read it`)
}

// ------------------------------------------- links, pictures, indexes --
function checkPages() {
  const manual = readManual()
  const anchors = new Map()
  const all = []
  for (const part of manual) {
    if (part.index.md === null) fail(`${part.id}/index.md`, 'is missing (the guide\'s introduction)')
    if (!existsSync(join(manualRoot, part.id, 'pages.txt'))) fail(`${part.id}/pages.txt`, 'is missing (it lists the pages in order)')
    const listed = new Set(part.pages.map((p) => p.slug))
    for (const p of part.pages) if (p.md === null) fail(`${part.id}/pages.txt`, `lists ${p.slug}.md, which does not exist`)
    for (const f of readdirSync(join(manualRoot, part.id)).filter((f) => f.endsWith('.md'))) {
      const name = f.slice(0, -3)
      if (name !== 'index' && !listed.has(name)) fail(`${part.id}/${f}`, `is not listed in ${part.id}/pages.txt`)
    }
    for (const p of [part.index, ...part.pages]) {
      if (p.md === null) continue
      anchors.set(normalize(p.file), new Set(pageAnchors(p.md).map((a) => a.anchor)))
      all.push(p)
    }
  }
  for (const name of standalone) {
    const file = join(manualRoot, `${name}.md`)
    if (existsSync(file)) all.push({ file, md: readFileSync(file, 'utf8') })
  }
  const shown = new Set()
  for (const p of all) {
    const where = relative(manualRoot, p.file)
    if (!/^# \S/.test(p.md)) fail(where, 'must start with a "# " title')
    for (const href of localLinks(p.md)) {
      const [path, hash] = href.split('#')
      const target = path ? normalize(join(dirname(p.file), path)) : normalize(p.file)
      if (path && !path.endsWith('.md')) {
        fail(where, `links to ${href}: only other pages of the manual (.md) may be linked`)
        continue
      }
      if (!target.startsWith(manualRoot) || !anchors.has(target)) {
        fail(where, `links to ${href}, which is not a page of the manual`)
        continue
      }
      if (hash && !anchors.get(target).has(hash)) fail(where, `links to ${href}: no heading has the anchor #${hash}`)
    }
    for (const src of images(p.md)) {
      const file = normalize(join(dirname(p.file), src))
      if (!file.startsWith(join(manualRoot, 'images') + '/')) fail(where, `shows ${src}: pictures live in docs/manual/images`)
      else if (!existsSync(file)) fail(where, `shows ${src}, which does not exist`)
      shown.add(file)
    }
    checkVoice(where, p.md)
  }
  const dir = join(manualRoot, 'images')
  if (existsSync(dir)) for (const f of readdirSync(dir)) if (!shown.has(join(dir, f))) fail(`images/${f}`, 'is not shown by any page')
}

// The words the style rules out, as whole words, outside code.
const banned = ['seamless', 'seamlessly', 'robust', 'leverage', 'leverages', 'empower', 'empowers', 'effortless', 'effortlessly', 'delve', 'comprehensive', 'cutting-edge', 'game-changer', 'unleash', 'supercharge']

function checkVoice(where, md) {
  let fence = false
  md.split('\n').forEach((line, i) => {
    if (/^\s*(```|~~~)/.test(line)) fence = !fence
    if (fence) return
    const text = line.replace(/`[^`]*`/g, '')
    if (/\*\*[^*]+\*\*|__[^_]+__/.test(text)) fail(`${where}:${i + 1}`, 'bold text (the manual uses none)')
    for (const w of banned) if (new RegExp(`\\b${w}\\b`, 'i').test(text)) fail(`${where}:${i + 1}`, `"${w}"`)
  })
}

checkSettings()
checkPages()
if (problems.length) {
  console.error(`docs check: ${problems.length} problem${problems.length === 1 ? '' : 's'}\n` + problems.map((p) => '  ' + p).join('\n'))
  process.exit(1)
}
console.log('docs check: the manual and the settings agree')
