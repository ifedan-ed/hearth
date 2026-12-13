// The manual (docs/manual) as data: its two parts, their pages in the
// order each part's pages.txt lists them, and each page's sections as
// plain text for search. One reader for the three that use it: the
// in-app Help (scripts/help-docs.mjs, a Vite plugin), the static site
// (scripts/docs-site.mjs) and the docs check (scripts/docs-check.mjs), so
// the three can never disagree about what a page is or what its
// headings' anchors are.
import { existsSync, readFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

export const manualRoot = resolve(dirname(fileURLToPath(import.meta.url)), '../../docs/manual')

// The parts, in the order Help shows them. `admin` is shown to admins
// only; its pages are still plain documentation (the public copy has
// both).
export const parts = [
  { id: 'user', title: 'User manual' },
  { id: 'admin', title: 'Administration manual' },
]

// standalone pages sit beside the two guides (docs/manual/<name>.md) and
// are published on the site at /<name>/ only: the apps' privacy page,
// which the app stores link to. Not in Help, not in either guide's list.
export const standalone = ['privacy']

// slug is a heading's anchor exactly as web/src/ui/markdown/lex.ts makes
// it (GitHub's rule: lower case, punctuation out, spaces to hyphens),
// without the repeat counter, which pageAnchors adds.
export function slug(text) {
  return text.toLowerCase().trim().replace(/[^\p{L}\p{N}\s_-]/gu, '').replace(/\s/g, '-').slice(0, 100)
}

// headingText is a heading line's text as the renderer reads it: inline
// code, emphasis and links reduced to their words.
function headingText(raw) {
  return raw.replace(/`([^`]*)`/g, '$1').replace(/\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/\*+/g, '').replace(/(^|\s)_+([^_]+)_+(?=\s|$)/g, '$1$2').trim()
}

// Fenced code is skipped wherever a page is read line by line: a "#" in
// a shell example is not a heading.
function* lines(md) {
  let fence = false
  for (const line of md.split('\n')) {
    if (/^\s*(```|~~~)/.test(line)) {
      fence = !fence
      yield { line, code: true }
      continue
    }
    yield { line, code: fence }
  }
}

// pageAnchors lists every heading's anchor in a page, a repeated
// heading getting "-1", "-2" as the renderer numbers them.
export function pageAnchors(md) {
  const seen = new Map()
  const out = []
  for (const { line, code } of lines(md)) {
    const m = !code && /^(#{1,6})\s+(.*?)\s*#*\s*$/.exec(line)
    if (!m) continue
    const base = slug(headingText(m[2]))
    const n = seen.get(base) ?? 0
    seen.set(base, n + 1)
    out.push({ level: m[1].length, text: headingText(m[2]), anchor: n ? `${base}-${n}` : base })
  }
  return out
}

// plain turns a section's Markdown into the words a search matches:
// links and pictures to their text, code fences and marks out.
function plain(md) {
  return md
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/[`*_>|#]/g, ' ')
    .replace(/^\s*[-+]\s+/gm, '')
    .replace(/\s+/g, ' ')
    .trim()
}

// sections splits a page at its "##" and "###" headings for search:
// each with its heading, anchor and text (code fences left out).
export function sections(md) {
  const anchors = pageAnchors(md)
  const out = []
  let cur = { heading: '', anchor: '', text: [] }
  let h = 0
  for (const { line, code } of lines(md)) {
    const m = !code && /^(#{1,6})\s+/.exec(line)
    if (m) {
      const a = anchors[h++]
      if (a.level >= 2 && a.level <= 3) {
        out.push(cur)
        cur = { heading: a.text, anchor: a.anchor, text: [] }
      }
      continue
    }
    if (!code) cur.text.push(line)
  }
  out.push(cur)
  return out.map((s) => ({ heading: s.heading, anchor: s.anchor, text: plain(s.text.join('\n')) })).filter((s) => s.heading || s.text)
}

// readPart reads one part: its index.md (the guide's introduction), then
// the pages its pages.txt names, in that order. The order is a file of
// its own, not a list in the introduction, so the introduction does not
// repeat the contents Help and the site already show beside it (Maintainer,
// 2026-12-06). A page's title is its first "#" line.
export function readPart(id, root = manualRoot) {
  const dir = join(root, id)
  const indexFile = join(dir, 'index.md')
  const index = existsSync(indexFile) ? readFileSync(indexFile, 'utf8') : ''
  const order = pageOrder(dir)
  const page = (slugName) => {
    const file = join(dir, `${slugName}.md`)
    const md = existsSync(file) ? readFileSync(file, 'utf8') : null
    const title = md && /^#\s+(.+)$/m.exec(md)?.[1].trim()
    return { part: id, slug: slugName, file, md, title: title || slugName }
  }
  return { id, index: { ...page('index'), md: existsSync(indexFile) ? index : null }, pages: order.map(page) }
}

// pageOrder reads a part's pages.txt: one page name per line, blank
// lines and "#" comments skipped, a repeat ignored.
export function pageOrder(dir) {
  const file = join(dir, 'pages.txt')
  if (!existsSync(file)) return []
  const order = []
  for (const line of readFileSync(file, 'utf8').split('\n')) {
    const name = line.trim()
    if (name && !name.startsWith('#') && !order.includes(name)) order.push(name)
  }
  return order
}

// readManual reads both parts.
export function readManual(root = manualRoot) {
  return parts.map((p) => ({ ...p, ...readPart(p.id, root) }))
}

// images lists the pictures a page refers to, as written ("../images/x.png").
export function images(md) {
  const out = []
  for (const { line, code } of lines(md)) if (!code) for (const m of line.matchAll(/!\[[^\]]*\]\(([^)\s]+)\)/g)) out.push(m[1])
  return out
}

// links lists a page's links that are not pictures and not to the web.
export function localLinks(md) {
  const out = []
  for (const { line, code } of lines(md)) {
    if (code) continue
    const text = line.replace(/`[^`]*`/g, '')
    for (const m of text.matchAll(/(?<!!)\[[^\]]*\]\(([^)\s]+)\)/g)) if (!/^[a-z]+:/i.test(m[1])) out.push(m[1])
  }
  return out
}

// ------------------------------------------------ technical reference --
// The technical reference: the site's third manual (not in Help), for
// people who write a client, extend Hearth or build it from source. Its
// introduction and its own pages are in docs/manual/reference; the rest
// are taken from the project's technical files in docs/, so a change to
// those files is published with the next deploy. Each page is made of
// parts, read in order:
//
//   { file }               a whole file (paths from docs/)
//   { file, omit }         without the "##" or "###" sections whose
//                          heading starts with one of the prefixes
//   { file, sections }     only the "##" sections named, whole; `retitle`
//                          gives the first one a heading of its own
//   { code, lang }         a source file of the repository as a code block
//
// `changing` marks an interface that may still change before 1.0: the
// page opens with a note saying so. scripts/docs-check.mjs reads this
// list too (links in the reference's own pages, and which pages count
// as an API's documentation).
export const reference = {
  id: 'reference',
  title: 'Technical reference',
  index: 'manual/reference/index.md',
  pages: [
    { slug: 'architecture', title: 'Architecture', parts: [{ file: 'manual/reference/architecture.md' }] },
    { slug: 'building', title: 'Building from source', parts: [{ file: 'manual/reference/building.md' }, { file: 'development.md', sections: ['Layout', 'Building'] }] },
    { slug: 'testing', title: 'Running the tests', parts: [{ file: 'manual/reference/testing.md' }] },
    { slug: 'modules', title: 'Adding a module', parts: [{ file: 'manual/reference/modules.md' }, { code: 'web/src/modules/help.ts', lang: 'ts' }, { file: 'design.md', sections: ['How to add a module'], retitle: 'Steps' }] },
    { slug: 'http-api', title: 'HTTP API', parts: [{ file: 'manual/reference/http-api.md' }] },
    { slug: 'dav', title: 'WebDAV, CalDAV and CardDAV', parts: [{ file: 'protocols.md' }] },
    { slug: 'sync-api', title: 'Sync API', changing: true, parts: [{ file: 'sync-api.md', omit: ['0.3', '11.3', '11.4', '18.', '19.', '20.'] }] },
    { slug: 'talk-format', title: 'Talk formats', changing: true, parts: [{ file: 'talk-format.md' }] },
    { slug: 'signup-hooks', title: 'Sign-up hooks', parts: [{ file: 'signup-hooks.md' }] },
  ],
}

// The generated page of every API operation (scripts/docs-site.mjs
// --openapi), placed after the HTTP API page.
export const apiOperationsSlug = 'api-operations'

// The files of the reference, from docs/: what a change to an API must
// touch (scripts/docs-check.mjs --against).
export function referenceFiles() {
  return [reference.index, ...reference.pages.flatMap((p) => p.parts.filter((x) => x.file).map((x) => x.file))]
}

// omitSections drops each "##" or "###" section whose heading starts
// with one of the prefixes, up to the next heading of the same or a
// higher level (fences respected), and the page's own contents line for
// a "##" one ("18. What the server must change").
export function omitSections(md, prefixes) {
  if (!prefixes?.length) return md
  const out = []
  let skip = 0
  for (const { line, code } of lines(md)) {
    const h = !code && /^(#{2,3}) (.*)$/.exec(line)
    if (h) {
      const level = h[1].length
      if (skip && level <= skip) skip = 0
      if (!skip && prefixes.some((p) => h[2].startsWith(p))) skip = level
    }
    const listed = !code && prefixes.some((p) => line.startsWith(`${p} `))
    if (!skip && !listed) out.push(line)
  }
  return out.join('\n')
}

// pickSections keeps only the "##" sections named (each up to the next
// "##"), in the file's order.
export function pickSections(md, names, retitle) {
  const out = []
  let keep = false
  let first = true
  for (const { line, code } of lines(md)) {
    const h = !code && /^## (.*)$/.exec(line)
    if (h) {
      keep = names.includes(h[1].trim())
      if (keep && retitle && first) {
        out.push(`## ${retitle}`)
        first = false
        continue
      }
    }
    if (keep) out.push(line)
  }
  return out.join('\n')
}

// referencePage makes one page of the reference from its parts, with the
// "may change" note under its title when the interface is not settled.
export function referencePage(page, docsRoot = join(manualRoot, '..')) {
  const repoRoot = join(docsRoot, '..')
  const md = page.parts.map((part) => {
    if (part.code) return '```' + (part.lang ?? '') + '\n' + readFileSync(join(repoRoot, part.code), 'utf8').trimEnd() + '\n```'
    let text = readFileSync(join(docsRoot, part.file), 'utf8')
    if (part.omit) text = omitSections(text, part.omit)
    if (part.sections) text = pickSections(text, part.sections, part.retitle)
    return text.trim()
  }).join('\n\n')
  if (!page.changing) return md
  return md.replace(/^(# .*\n)/, '$1\n> Note: This interface may change before 1.0.\n')
}
