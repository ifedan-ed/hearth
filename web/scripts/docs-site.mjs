// The manual as a static web site (the public docs, docs.hearthsuite.cloud):
//
//   node scripts/docs-site.mjs [out-folder] [--openapi FILE] [--version TEXT]
//                                               (default ../.work/docs-site)
//
// One HTML page per Markdown page, in the same order and with the same
// titles and anchors as Help in the app (scripts/manual.mjs reads both);
// links between pages become links between the HTML files; the pictures
// are copied; a search over every section runs in the visitor's browser
// from an index built here. Nothing is loaded from elsewhere, so the
// folder can be served by any web server.
//
// The layout is a software manual's (Maintainer, 2026-12-06, after the
// Nextcloud administration manual): a full-height contents column against
// the left edge with the search at its top, the three manuals (user,
// administration, technical reference) as its headings, the open page's
// own sections unfolded under it; the page wide beside it, a breadcrumb
// at its top and the previous and next pages at its foot. The front page
// introduces the manuals instead of listing
// their pages a second time. On phones the column folds behind a menu
// button and the search stays in the top bar. Hearth's look: its tokens,
// type and mark, light and dark by the visitor's setting. The stylesheet
// and the script are files of their own (docs-site/), copied as they are.
import { cpSync, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { basename, dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { Marked, Renderer } from 'marked'
import { apiOperationsSlug, manualRoot, pageAnchors, readManual, reference, referencePage, sections, standalone } from './manual.mjs'

// node scripts/docs-site.mjs OUT [--openapi FILE] [--version TEXT]:
// --openapi adds the page of every API operation, drawn from that
// OpenAPI document, and the document itself as openapi.json to download;
// --version is the release the site describes, shown under its name.
const args = process.argv.slice(2)
const flag = (name) => {
  const i = args.indexOf(name)
  if (i < 0) return null
  const v = args[i + 1]
  if (!v) throw new Error(`${name} needs a value`)
  args.splice(i, 2)
  return v
}
const openapiFile = flag('--openapi')
const version = flag('--version') ?? 'local build'
const out = resolve(args[0] ?? join(manualRoot, '../../.work/docs-site'))
const assets = join(dirname(fileURLToPath(import.meta.url)), 'docs-site')
// The technical reference (manual.mjs, `reference`): its introduction
// and pages from docs/manual/reference and the project's technical files
// in docs/. Those files are written for the people who build Hearth, so
// on the way to the site they get the public copy's replacements, as
// every page does (scripts/export/public-replace.txt: the owner's name
// and hosts become neutral ones), and lose the parentheses that only
// cite the project's own working notes (uncite). scripts/docs-publish.sh
// then refuses the whole site if the public word scan finds anything left.
const docsRoot = join(manualRoot, '..')
const repoRoot = join(docsRoot, '..')

// publicRules reads the public copy's replacement rules: a Python
// regular expression, "==>", the replacement with \1 for groups.
function publicRules() {
  const file = join(repoRoot, 'scripts/export/public-replace.txt')
  return readFileSync(file, 'utf8').split('\n').filter((l) => l.includes('==>') && !l.startsWith('#')).map((l) => {
    const [re, to] = l.split('==>')
    return [new RegExp(re, 'g'), to.replace(/\\(\d)/g, '$$$1')]
  })
}

const rules = publicRules()
const clean = (md) => rules.reduce((s, [re, to]) => s.replace(re, to), md)

// uncite drops a parenthesis that does nothing but cite the project's
// working notes ("(docs/sync.md 3.17, R19)", "(decisions.md, "Talk")"):
// every comma- or semicolon-separated piece of it is such a citation.
// A parenthesis that also says something is left for its page to word.
const citation = /^(?:see |and |from |as in )?(?:(?:docs\/[\w./-]+|[\w-]+\.md|hearth-sync(?: docs\/[\w./-]+)?)(?: (?:section )?[\d.]+[a-z]?)?(?:,? "[^"]*")?|R\d+|[A-Z]?\d+(?:\.\d+)*|section \d+(?:\.\d+)*|"[^"]*"|I\d+|step \d+)$/
function uncite(md) {
  // Fenced code is kept as it is: the text between fences is worked on.
  return md.split(/(^\s*(?:```|~~~)[^\n]*\n[\s\S]*?^\s*(?:```|~~~)\s*$)/m).map((chunk, i) => i % 2 ? chunk
    : chunk
      // The working notes' changelog is not on the site: its letters go.
      .replace(/\(changelog(?: entry)? \([a-z]{1,2}\)\)/g, '').replace(/\(changelog(?: entry)? \([a-z]{1,2}\)[:;,] ?/g, '(')
      .replace(/[,;] changelog(?: entry)? \([a-z]{1,2}\)/g, '').replace(/ before changelog \([a-z]{1,2}\)/g, ' before version 1 was settled')
      .replace(/ ?\(([^()`]{3,200}?)\)/g, (all, inner) => {
      const pieces = inner.replace(/\s+/g, ' ').split(/[,;] | and /).map((x) => x.trim()).filter(Boolean)
      const cites = pieces.every((x) => citation.test(x))
      const names = pieces.some((x) => /docs\/|\.md\b|hearth-sync/.test(x))
      // A pointer to a section the site leaves out (the sync API's
      // working sections 0.3 and 18 to 20) goes too.
      const gone = pieces.every((x) => /^(?:0\.3|1[89](?:\.\d+)?|20(?:\.\d+)?)$/.test(x))
      return (cites && names) || gone ? '' : all
    })).join('')
}

function referencePart() {
  const fromDocs = (p) => p.parts.some((x) => x.file && !x.file.startsWith('manual/'))
  const pages = reference.pages.map((p) => {
    const md = clean(fromDocs(p) ? uncite(referencePage(p, docsRoot)) : referencePage(p, docsRoot))
    return { part: reference.id, slug: p.slug, md, title: p.title }
  })
  if (openapiFile) {
    const at = pages.findIndex((p) => p.slug === 'http-api') + 1
    pages.splice(at, 0, { part: reference.id, slug: apiOperationsSlug, md: clean(operationsPage(JSON.parse(readFileSync(openapiFile, 'utf8')))), title: 'API operations' })
  }
  const index = { part: reference.id, slug: 'index', md: clean(readFileSync(join(docsRoot, reference.index), 'utf8')) }
  return { id: reference.id, title: reference.title, index, pages }
}

// operationsPage writes the OpenAPI document as one page: an "##"
// section per tag (the areas of Hearth), a "###" per operation with its
// method and path, what it does, who may call it (x-access) and how it
// may be signed (security), and its parameters. Request and answer
// bodies are in the JSON document, linked at the top.
function operationsPage(doc) {
  const base = doc.servers?.[0]?.url ?? ''
  const byTag = new Map()
  for (const [path, item] of Object.entries(doc.paths ?? {})) {
    for (const [method, op] of Object.entries(item)) {
      if (!op || typeof op !== 'object' || !op.operationId) continue
      const tag = op.tags?.[0] ?? 'Other'
      if (!byTag.has(tag)) byTag.set(tag, [])
      byTag.get(tag).push({ path, method: method.toUpperCase(), op })
    }
  }
  const cell = (s) => String(s ?? '').replace(/\s+/g, ' ').replace(/\|/g, '\\|')
  const lines = ['# API operations', '',
    `Every operation of the HTTP API, version ${doc.info?.version ?? ''}, grouped by area. Paths are relative to \`${base}\`. Request and response bodies are defined in the OpenAPI document: [openapi.json](../openapi.json).`, '',
    'Each operation lists who may call it (Access, the document\'s `x-access`) and the ways a request may be signed (Signed by, the document\'s `security`). [HTTP API](http-api.md) explains both.', '']
  for (const tag of [...byTag.keys()].sort((a, b) => a.localeCompare(b))) {
    lines.push(`## ${tag}`, '')
    for (const { path, method, op } of byTag.get(tag).sort((a, b) => a.path.localeCompare(b.path) || a.method.localeCompare(b.method))) {
      lines.push(`### ${cell(op.summary || op.operationId)}`, '', `\`${method} ${base}${path}\``, '')
      if (op.description && op.description !== op.summary) lines.push(op.description.trim(), '')
      const signed = (op.security ?? []).flatMap((r) => Object.keys(r))
      lines.push(`Access: \`${op['x-access'] ?? 'unknown'}\`. Signed by: ${signed.length ? signed.map((x) => `\`${x}\``).join(', ') : 'no credentials'}.`, '')
      if (op.parameters?.length) {
        lines.push('| Parameter | In | Required | Description |', '| --- | --- | --- | --- |')
        for (const prm of op.parameters) lines.push(`| \`${cell(prm.name)}\` | ${cell(prm.in)} | ${prm.required ? 'yes' : 'no'} | ${cell(prm.description)} |`)
        lines.push('')
      }
    }
  }
  return lines.join('\n')
}

// The manual gets the same replacements as the public copy of the
// repository gives it, so the site and that copy say the same.
const cleanPage = (p) => (p.md === null ? p : { ...p, md: clean(p.md) })
const manual = [...readManual().map((part) => ({ ...part, index: cleanPage(part.index), pages: part.pages.map(cleanPage) })), referencePart()]
const imagesDir = join(manualRoot, 'images')

const esc = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
const hrefOf = (part, slug) => `${part}/${slug}.html`

// render turns one page into HTML: headings carry the app's anchors,
// links to other pages point at their HTML files, a picture not yet
// taken is left out (its page reads on without it), raw HTML is text.
function render(md) {
  const anchors = pageAnchors(md)
  let h = 0
  const marked = new Marked({ gfm: true })
  marked.use({
    renderer: {
      heading({ tokens, depth }) {
        const id = anchors[h++]?.anchor ?? ''
        return `<h${depth} id="${esc(id)}">${this.parser.parseInline(tokens)}</h${depth}>\n`
      },
      link({ href, title, tokens }) {
        const text = this.parser.parseInline(tokens)
        const local = !/^[a-z]+:/i.test(href) && !href.startsWith('#')
        const to = local ? href.replace(/\.md(#|$)/, '.html$1') : href
        const ext = /^https?:/i.test(href) ? ' rel="noopener noreferrer"' : ''
        return `<a href="${esc(to)}"${title ? ` title="${esc(title)}"` : ''}${ext}>${text}</a>`
      },
      image({ href, text }) {
        if (!existsSync(join(imagesDir, basename(href)))) return ''
        const img = `<img src="${esc(href)}" alt="${esc(text)}" loading="lazy">`
        // A drawing with a dark twin beside it (name-dark.svg) follows the
        // visitor's light or dark setting.
        const dark = href.replace(/\.svg$/, '-dark.svg')
        if (dark === href || !existsSync(join(imagesDir, basename(dark)))) return img
        return `<picture><source media="(prefers-color-scheme: dark)" srcset="${esc(dark)}">${img}</picture>`
      },
      html({ text }) {
        return esc(text)
      },
      // Every table in a box of its own that scrolls sideways on phones.
      table(token) {
        return `<div class="table-wrap">${Renderer.prototype.table.call(this, token)}</div>\n`
      },
      // Notes and warnings, as software manuals commonly set them: a quote
      // that starts "Note:" or "Warning:" becomes a labelled box.
      blockquote({ tokens }) {
        const body = this.parser.parse(tokens)
        const kind = /^<p>(Note|Warning|Tip):/.exec(body)?.[1]
        if (!kind) return `<blockquote>${body}</blockquote>\n`
        return `<aside class="callout ${kind.toLowerCase()}"><p class="callout-label">${kind}</p>${body.replace(/^<p>(Note|Warning|Tip):\s*/, '<p>')}</aside>\n`
      },
    },
  })
  return marked.parse(md)
}

// intro is a part's index.md without its title: the guide's own
// opening words (and its note), which the front page shows under the
// guide's name. The pages are listed in the contents column only.
const intro = (md) => md.replace(/^#\s+.*$/m, '').trim()

// Hearth's mark (web/src/screens/signin/parts.tsx): the flame in the
// brand colour, the heart warm.
const mark = `<svg class="mark" viewBox="0 0 64 64" aria-hidden="true"><defs><linearGradient id="mf" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#2895d1"/><stop offset="1" stop-color="#0070ad"/></linearGradient><linearGradient id="mh" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#ffd166"/><stop offset="1" stop-color="#ff8a1f"/></linearGradient></defs><path fill="url(#mf)" d="M34 5C35 15 51 22 51 38C51 49.6 42.5 59 32 59C21.5 59 13 50.5 13 40C13 32 16.5 27 19 21C20.5 25 22.5 27.8 25.5 29C25 20 28 11.5 34 5Z"/><path fill="url(#mh)" d="M33 31.5C34 37.5 40.5 40.5 40.5 47C40.5 51.7 36.7 55 32 55C27.3 55 23.5 51.6 23.5 47C23.5 44 25 41.8 26.8 40C27.2 42.2 28.4 43.6 30 44C29.4 39.6 30.6 35 33 31.5Z"/></svg>`

// nav is the contents column: each guide a heading (linking to its own
// page), its pages under it, and under the open page its "##" sections,
// so a long page (the configuration reference) can be crossed from the
// side as in a software manual. "###" stays in the page: the reference
// alone has 171 of them.
function nav(current, up, md) {
  const own = md ? pageAnchors(md).filter((a) => a.level === 2) : []
  return manual.map((part) => {
    const cap = current === `${part.id}/index` ? ' aria-current="page"' : ''
    const items = part.pages.map((p) => {
      const href = up + hrefOf(part.id, p.slug)
      if (current !== `${part.id}/${p.slug}`) return `<li><a href="${esc(href)}">${esc(p.title)}</a></li>`
      const subs = own.length ? `<ul class="here">${own.map((a) => `<li><a href="#${esc(a.anchor)}">${esc(a.text)}</a></li>`).join('')}</ul>` : ''
      return `<li class="open"><a href="${esc(href)}" aria-current="page">${esc(p.title)}</a>${subs}</li>`
    }).join('')
    return `<h2 class="cap"><a href="${esc(up + hrefOf(part.id, 'index'))}"${cap}>${esc(part.title)}</a></h2><ul>${items}</ul>`
  }).join('')
}

// crumbs is the trail at the top of a page: Home, the guide, the page.
// The front page has none (it is Home).
function crumbs(trail, up) {
  if (!trail.length) return ''
  const steps = [{ title: 'Home', href: up + 'index.html' }, ...trail]
  return `<nav class="crumbs" aria-label="Breadcrumb"><ol>${steps.map((s, i) => i === steps.length - 1
    ? `<li aria-current="page">${esc(s.title)}</li>`
    : `<li><a href="${esc(s.href)}">${esc(s.title)}</a></li>`).join('')}</ol></nav>`
}

// pager links the pages before and after this one in reading order (a
// guide's page, then its pages, then the next guide), as manuals end a page.
const order = manual.flatMap((part) => [{ key: `${part.id}/index`, title: part.title, href: hrefOf(part.id, 'index') },
  ...part.pages.map((p) => ({ key: `${part.id}/${p.slug}`, title: p.title, href: hrefOf(part.id, p.slug) }))])
function pager(current, up) {
  const i = order.findIndex((o) => o.key === current)
  if (i < 0) return ''
  const prev = order[i - 1]
  const next = order[i + 1]
  const link = (o, rel, label) => `<a class="${rel}" rel="${rel}" href="${esc(up + o.href)}"><small>${label}</small>${esc(o.title)}</a>`
  return `<nav class="pager" aria-label="Previous and next">${prev ? link(prev, 'prev', 'Previous') : '<span></span>'}${next ? link(next, 'next', 'Next') : ''}</nav>`
}

function page({ title, body, current = '', depth, description, md = null, trail = [] }) {
  const up = depth ? '../' : ''
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="color-scheme" content="light dark">
<title>${esc(title)} - Hearth documentation</title>
<meta name="description" content="${esc(description)}">
<link rel="icon" href="${up}favicon.svg" type="image/svg+xml">
<link rel="stylesheet" href="${up}style.css">
</head>
<body>
<a class="skip" href="#main">Skip to the page</a>
<aside class="side" aria-label="Documentation">
<div class="side-head">
<button class="toc-btn" type="button" aria-controls="toc" aria-expanded="false" aria-label="Contents"><svg viewBox="0 0 24 24" aria-hidden="true"><path fill="currentColor" d="M3 6h18v2H3zm0 5h18v2H3zm0 5h18v2H3z"/></svg></button>
<a class="brand" href="${up}index.html">${mark}<span>Hearth <span class="muted">documentation</span></span></a>
<p class="version">Version: ${esc(version)}</p>
<input type="search" id="q" placeholder="Search" aria-label="Search the documentation" autocomplete="off" data-root="${up}">
</div>
<nav id="toc" aria-label="Contents">${nav(current, up, md)}</nav>
</aside>
<div class="content">
<main id="main">${crumbs(trail, up)}<article>${body}</article>${pager(current, up)}</main>
</div>
<script src="${up}site.js"></script>
</body>
</html>
`
}

rmSync(out, { recursive: true, force: true })
for (const part of manual) mkdirSync(join(out, part.id), { recursive: true })
const index = []
for (const part of manual) {
  for (const p of [part.index, ...part.pages]) {
    if (p.md === null) continue
    const first = sections(p.md)[0]?.text ?? ''
    const trail = p.slug === 'index' ? [{ title: part.title }] : [{ title: part.title, href: '../' + hrefOf(part.id, 'index') }, { title: p.title }]
    writeFileSync(join(out, hrefOf(part.id, p.slug)), page({ title: p.title, body: render(p.md), current: `${part.id}/${p.slug}`, depth: 1, description: first.slice(0, 160), md: p.md, trail }))
    // The operations page is searched by each operation's name, method
    // and path only: its full text would triple the index phones fetch.
    const brief = p.slug === apiOperationsSlug
    if (p.slug !== 'index') for (const s of sections(p.md)) index.push({ h: hrefOf(part.id, p.slug) + (s.anchor ? '#' + s.anchor : ''), p: p.title, g: part.title, s: s.heading, t: brief ? s.text.split(' Access:')[0].slice(0, 120) : s.text })
  }
}

// The front page introduces the documentation: what it is, then each
// guide in its own words, its heading the way in. The pages themselves
// are listed once, in the contents column, never again in the body.
// The guides' openings are written for their own folder; a link in one
// is moved down into that folder.
const landing = `<h1>Hearth documentation</h1><p class="lead">How to use Hearth, how to install and run it, and how to build on it.</p><p class="release">Version: ${esc(version)}</p>` +
  manual.filter((part) => part.index.md !== null).map((part) => `<section class="guide"><h2><a href="${hrefOf(part.id, 'index')}">${esc(part.title)}</a></h2>${
    render(intro(part.index.md)).replace(/(href|src)="(?!\/|[a-z]+:|#|\.\.\/)/g, `$1="${part.id}/`).replace(/(href|src)="\.\.\//g, '$1="')}</section>`).join('')
writeFileSync(join(out, 'index.html'), page({ title: 'Home', body: landing, depth: 0, description: 'The Hearth user manual, administration manual and technical reference.' }))
// The not-found page is served at any depth: its addresses start at the root.
writeFileSync(join(out, '404.html'), page({ title: 'Not found', body: '<h1>Not found</h1><p>This page is not in the documentation. <a href="index.html">See the contents</a>.</p>', depth: 0, description: '', trail: [{ title: 'Not found' }] }).replace(/(href|src)="(?!\/|https?:|#)/g, '$1="/').replace('data-root=""', 'data-root="/"'))
// Pages of their own, outside the two guides, at /<name>/ (the apps'
// privacy page, which the app stores link to): docs/manual/<name>.md.
for (const name of standalone) {
  const file = join(manualRoot, `${name}.md`)
  if (!existsSync(file)) continue
  const md = clean(readFileSync(file, 'utf8'))
  const title = /^#\s+(.+)$/m.exec(md)?.[1] ?? name
  mkdirSync(join(out, name), { recursive: true })
  writeFileSync(join(out, name, 'index.html'), page({ title, body: render(md), depth: 1, description: (sections(md)[0]?.text ?? '').slice(0, 160), trail: [{ title }] }))
}
if (existsSync(imagesDir)) cpSync(imagesDir, join(out, 'images'), { recursive: true })
// The OpenAPI document itself, to download beside its page.
if (openapiFile) cpSync(openapiFile, join(out, 'openapi.json'))
writeFileSync(join(out, 'search-index.js'), `window.HEARTH_DOCS=${JSON.stringify(index)}`)
writeFileSync(join(out, 'favicon.svg'), mark.replace('class="mark" ', 'xmlns="http://www.w3.org/2000/svg" ').replace(' aria-hidden="true"', ''))
for (const f of ['style.css', 'site.js']) cpSync(join(assets, f), join(out, f))
console.log(`docs site: ${out}`)
