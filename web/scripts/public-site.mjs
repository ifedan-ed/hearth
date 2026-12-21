// A published space's stylesheet and icons (internal/spaces/site), taken
// from the app's own: the public pages are drawn by the server with the
// app's class names, and styled by the app's rules for those classes,
// lifted here from the stylesheets the app itself loads. One source: a
// change to the navigation, the space header, a page's blocks or the
// tokens reaches the public pages by running this again, and the check
// below fails a build whose public copy is behind.
//
//   node scripts/public-site.mjs           writes app.css and icons.json
//   node scripts/public-site.mjs --check   fails when they are not current
//
// What is lifted: every rule (in its @media and @supports) whose selector
// names only the classes listed in `classes`, and the base rules of
// styles.css that name no class (the tokens, light and dark by the
// visitor's system; body, headings, links, focus, the touch rules).
// Rules for a chosen theme or font ([data-theme], [data-font]) and for the
// native apps' web view are left out: a visitor has made no such choice.
// Comments are dropped and each rule is one line, so a change reads as a
// short diff.
//
// The icons are the app's paths (ui/icons.tsx and ui/iconsMore.ts) for
// the names in `icons`.
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const web = join(dirname(fileURLToPath(import.meta.url)), '..')
const out = join(web, '..', 'internal', 'spaces', 'site')

// The app's stylesheets the public pages draw from, in the order the app
// loads them (the frame first, a screen's own after it).
const sheets = [
  'src/styles.css',
  'src/ui/markdown/markdown.css',
  'src/screens/spaces/spaces.css',
  'src/screens/spaces/pages/pages.css',
  'src/screens/spaces/library.css',
  'src/screens/spaces/list.css',
]

// The classes the public pages use (internal/spaces/site/site.html), by
// the part of the app they come from.
const classes = new Set([
  // The frame and its navigation (ui/layout.tsx).
  'app-frame', 'no-nav', 'space-frame', 'app-navigation', 'app-navigation-top', 'app-navigation-list', 'app-navigation-footer', 'app-navigation-scrim', 'app-content',
  'nav-row', 'nav-item', 'active', 'nav-item-name', 'nav-caption', 'nav-toggle',
  // Shared pieces (ui/ui.tsx, ui/icons.tsx).
  'icon-btn', 'icon', 'muted', 'sr-only', 'badge', 'badge-accent', 'empty', 'row', 'btn', 'btn-primary', 'btn-ghost', 'hide-phone', 'only-phone', 'field',
  // The space's header and screens (screens/spaces).
  'space-nav-title', 'space-logo', 'big', 'space-header', 'space-head-row', 'space-head-text', 'space-title', 'space-sub', 'space-search', 'in-page',
  'space-search-btn', 'space-page', 'wide', 'space-page-head', 'quiet', 'bare', 'space-table', 'space-table-wrap', 'num', 'space-overview',
  'news-grid', 'news-card', 'news-noimg', 'news-card-body', 'news-meta',
  'space-hits', 'space-hit', 'hit-text', 'hit-title', 'hit-where', 'hit-snippet',
  // Pages, their blocks and the wiki (screens/spaces/pages).
  'pg-state', 'pg-grid', 'pg-blk', 'span-1', 'span-2', 'span-3', 'blk-section', 'blk-title', 'blk-divider', 'blk-image', 'blk-links', 'blk-rows',
  'blk-row-name', 'blk-more', 'wiki-layout', 'wiki-tree', 'wiki-row', 'wiki-twisty', 'wiki-icon', 'wiki-title', 'wiki-page', 'wiki-head', 'wiki-backlinks',
  // A library's folder and a table (library.css, list.css).
  'lib-crumbs', 'lib-table-wrap', 'lib-table', 'c-name', 'c-more', 'lib-cell', 'lib-name', 'lib-name-text', 'lib-icon', 'folder', 'list-desc', 'list-table',
  // Named by the touch rules beside the elements they size, or only to
  // be left alone (:not(...)): other screens' parts, which no public
  // page has.
  'pdf-shape', 'annotationLayer', 'textLayer', 'freeTextEditor', 'excalidraw', 'ed-stage', 'check-row', 'choice',
])
// Markdown's own classes (ui/markdown/markdown.css): all of them.
const allowed = (c) => classes.has(c) || c === 'md' || c.startsWith('md-')

// The icons the public pages draw, by the app's names.
const icons = ['home', 'library', 'pageEdit', 'news', 'wiki', 'table', 'panel', 'search', 'folder', 'file', 'link', 'spaces', 'chevron', 'account']

// nodes parses a stylesheet into rules and the at-rules that hold rules.
function nodes(text) {
  const list = []
  let i = 0
  while (i < text.length) {
    const open = text.indexOf('{', i)
    if (open < 0) break
    // A statement before the next block (@import ...;) is not a rule.
    const head = text.slice(i, open).split(';').pop().trim()
    let depth = 1
    let j = open + 1
    for (; j < text.length && depth > 0; j++) {
      if (text[j] === '{') depth++
      else if (text[j] === '}') depth--
    }
    const body = text.slice(open + 1, j - 1)
    if (/^@(media|supports)\b/.test(head)) list.push({ head, kids: nodes(body) })
    else if (!head.startsWith('@')) list.push({ head, body })
    i = j
  }
  return list
}

// parts splits a selector list at its top-level commas.
function parts(selector) {
  const list = []
  let depth = 0
  let from = 0
  for (let i = 0; i < selector.length; i++) {
    const c = selector[i]
    if (c === '(' || c === '[') depth++
    else if (c === ')' || c === ']') depth--
    else if (c === ',' && depth === 0) {
      list.push(selector.slice(from, i))
      from = i + 1
    }
  }
  list.push(selector.slice(from))
  return list.map((s) => s.trim().replace(/\s+/g, ' '))
}

// kept is the part of a selector list a public page can match: every
// class it names is one of the public pages'; a selector with no class
// is kept from the base sheet only.
function kept(selector, base) {
  return parts(selector).filter((s) => {
    // A chosen theme, font or the native apps' view; ":not([data-theme=
    // 'light'])" is the system's dark, which a visitor does get.
    if (/\[data-(theme|font|app)\b/.test(s.replace(/:not\(\[data-theme[^\]]*\]\)/g, ''))) return false
    const named = s.replace(/\[[^\]]*\]/g, '').match(/\.[A-Za-z_][\w-]*/g) ?? []
    if (named.length === 0) return base
    return named.every((c) => allowed(c.slice(1)))
  }).join(', ')
}

const tidy = (s) => s.replace(/\s+/g, ' ').trim()

function lift(list, base, indent = '') {
  const lines = []
  for (const n of list) {
    if (n.kids) {
      const inner = lift(n.kids, base, indent + '  ')
      if (inner.length) lines.push(`${indent}${tidy(n.head)} {`, ...inner, `${indent}}`)
      continue
    }
    const selector = kept(n.head, base)
    const body = tidy(n.body)
    if (selector && body) lines.push(`${indent}${selector} { ${body} }`)
  }
  return lines
}

function stylesheet() {
  const lines = ['/* Generated by web/scripts/public-site.mjs from the app\'s stylesheets. Do not edit: change the app\'s rules and run it again. */']
  for (const [i, file] of sheets.entries()) {
    const text = readFileSync(join(web, file), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')
    lines.push(`/* ${file} */`, ...lift(nodes(text), i === 0))
  }
  return lines.join('\n') + '\n'
}

// iconPaths reads the app's icon tables: ui/iconsMore.ts holds paths,
// ui/icons.tsx names paths of @mdi/js.
function iconPaths() {
  const more = readFileSync(join(web, 'src/ui/iconsMore.ts'), 'utf8')
  const core = readFileSync(join(web, 'src/ui/icons.tsx'), 'utf8')
  let mdi
  const paths = {}
  for (const name of icons) {
    const own = more.match(new RegExp(`^\\s*${name}:\\s*'([^']+)'`, 'm'))
    if (own) {
      paths[name] = own[1]
      continue
    }
    const named = core.match(new RegExp(`^\\s*${name}:\\s*(mdi\\w+)`, 'm'))
    if (!named) throw new Error(`public-site: the app has no icon "${name}"`)
    mdi ??= createRequire(join(web, 'package.json'))('@mdi/js')
    if (!mdi[named[1]]) throw new Error(`public-site: @mdi/js has no ${named[1]}`)
    paths[name] = mdi[named[1]]
  }
  return JSON.stringify(paths, null, 1) + '\n'
}

// The image's web stage holds web/ alone: there is no public site beside
// it to write or check.
if (!existsSync(out)) {
  console.log('public-site: no internal/spaces/site beside web/, nothing to do')
  process.exit(0)
}
const made = { 'app.css': stylesheet(), 'icons.json': iconPaths() }
let stale = false
for (const [name, text] of Object.entries(made)) {
  const file = join(out, name)
  if (process.argv.includes('--check')) {
    if (!existsSync(file) || readFileSync(file, 'utf8') !== text) {
      console.error(`public-site: internal/spaces/site/${name} is behind the app's styles: run "node scripts/public-site.mjs" in web/ and commit it`)
      stale = true
    }
  } else {
    writeFileSync(file, text)
    console.log(`public-site: wrote internal/spaces/site/${name} (${text.length} bytes)`)
  }
}
process.exit(stale ? 1 : 0)
