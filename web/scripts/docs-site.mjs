// The manual as a static web site, for a public copy of the docs:
//
//   node scripts/docs-site.mjs [out-folder]     (default ../.work/docs-site)
//
// One HTML page per Markdown page, the same order and titles as Help in
// the app (scripts/manual.mjs reads both), links between pages turned
// into links between the HTML files, the pictures copied, and a small
// search over every section that runs in the visitor's browser. Nothing
// is loaded from elsewhere, so the folder can be served by any web
// server or opened from disk.
import { cpSync, existsSync, mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { Marked } from 'marked'
import { manualRoot, pageAnchors, readManual, sections } from './manual.mjs'

const out = resolve(process.argv[2] ?? join(manualRoot, '../../.work/docs-site'))
const manual = readManual()

const esc = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
const hrefOf = (part, slug) => `${part}/${slug}.html`

// render turns one page into HTML: headings get the same anchors as in
// the app, links to other pages point at their HTML files.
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
      // Raw HTML in a page is shown as text: the pages are Markdown only.
      html({ text }) {
        return esc(text)
      },
    },
  })
  return marked.parse(md)
}

function nav(current, depth) {
  const up = depth ? '../' : ''
  return manual.map((part) => `<h2>${esc(part.title)}</h2><ul>` +
    [{ slug: 'index', title: 'Contents' }, ...part.pages].map((p) => {
      const href = up + hrefOf(part.id, p.slug)
      return `<li><a href="${esc(href)}"${current === `${part.id}/${p.slug}` ? ' aria-current="page"' : ''}>${esc(p.title)}</a></li>`
    }).join('') + '</ul>').join('')
}

function page({ title, body, current, depth }) {
  const up = depth ? '../' : ''
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>${esc(title)} - Hearth documentation</title>
<link rel="stylesheet" href="${up}style.css">
</head>
<body>
<header><a class="home" href="${up}index.html">Hearth documentation</a>
<input type="search" id="q" placeholder="Search" aria-label="Search the documentation" data-root="${up}"></header>
<div class="frame">
<nav aria-label="Contents">${nav(current, depth)}</nav>
<main id="main">${body}</main>
</div>
<script src="${up}search.js"></script>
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
    writeFileSync(join(out, hrefOf(part.id, p.slug)), page({ title: p.title, body: render(p.md), current: `${part.id}/${p.slug}`, depth: 1 }))
    if (p.slug !== 'index') for (const s of sections(p.md)) index.push({ h: hrefOf(part.id, p.slug) + (s.anchor ? '#' + s.anchor : ''), p: p.title, s: s.heading, t: s.text })
  }
}
const landing = manual.map((part) => `<h2><a href="${hrefOf(part.id, 'index')}">${esc(part.title)}</a></h2><ul>${part.pages.map((p) => `<li><a href="${hrefOf(part.id, p.slug)}">${esc(p.title)}</a></li>`).join('')}</ul>`).join('')
writeFileSync(join(out, 'index.html'), page({ title: 'Contents', body: `<h1>Hearth documentation</h1>${landing}`, current: '', depth: 0 }))
if (existsSync(join(manualRoot, 'images'))) cpSync(join(manualRoot, 'images'), join(out, 'images'), { recursive: true })
writeFileSync(join(out, 'search-index.js'), `window.HEARTH_DOCS=${JSON.stringify(index)}`)

writeFileSync(join(out, 'style.css'), `:root{--bg:#fff;--text:#242424;--muted:#616161;--line:#e0e0e0;--accent:#0f6cbd;--code:#f5f5f5}
@media (prefers-color-scheme:dark){:root{--bg:#1f1f1f;--text:#f0f0f0;--muted:#adadad;--line:#3d3d3d;--accent:#479ef5;--code:#2b2b2b}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--text);font:16px/1.6 system-ui,-apple-system,"Segoe UI",sans-serif}
header{display:flex;gap:16px;align-items:center;padding:12px 16px;border-bottom:1px solid var(--line);position:sticky;top:0;background:var(--bg)}
.home{font-weight:600;color:var(--text);text-decoration:none}#q{margin-left:auto;font:inherit;padding:6px 10px;border:1px solid var(--line);border-radius:4px;background:var(--bg);color:var(--text);width:min(320px,50vw)}
.frame{display:flex;max-width:1200px;margin:0 auto}nav{width:260px;flex:none;padding:16px;border-right:1px solid var(--line);font-size:14px}
nav h2{font-size:12px;text-transform:uppercase;letter-spacing:.04em;color:var(--muted);margin:16px 0 4px}nav ul{list-style:none;margin:0;padding:0}
nav a{display:block;padding:3px 6px;border-radius:4px;color:var(--text);text-decoration:none}nav a[aria-current]{background:var(--code);font-weight:600}
main{flex:1;min-width:0;padding:16px 32px 64px;max-width:820px}a{color:var(--accent)}img{max-width:100%;height:auto;border:1px solid var(--line);border-radius:4px}
code{background:var(--code);padding:1px 4px;border-radius:3px;font-size:.9em}pre{background:var(--code);padding:12px;border-radius:4px;overflow:auto}pre code{padding:0;background:none}
table{border-collapse:collapse;display:block;overflow:auto}th,td{border:1px solid var(--line);padding:6px 10px;text-align:left;vertical-align:top}
.results{list-style:none;padding:0}.results li{margin:0 0 16px}.results small{display:block;color:var(--muted)}
@media (max-width:800px){.frame{display:block}nav{width:auto;border-right:0;border-bottom:1px solid var(--line)}main{padding:16px}}
`)

// The search: every word must be in a section; a word in its heading or
// page title counts five times. Results replace the page until the
// field is emptied.
writeFileSync(join(out, 'search.js'), `(function(){var q=document.getElementById('q'),main=document.getElementById('main'),root=q.dataset.root,page=main.innerHTML,idx=null;
function esc(s){return s.replace(/[&<>"]/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]})}
function load(cb){if(idx)return cb();var s=document.createElement('script');s.src=root+'search-index.js';s.onload=function(){idx=window.HEARTH_DOCS;cb()};document.head.appendChild(s)}
q.addEventListener('input',function(){var v=q.value.trim().toLowerCase();if(!v){main.innerHTML=page;return}load(function(){var w=v.split(/\\s+/),hits=[];
idx.forEach(function(e){var head=(e.s+' '+e.p).toLowerCase(),t=e.t.toLowerCase(),sc=0;for(var i=0;i<w.length;i++){var a=head.indexOf(w[i])>=0;if(!a&&t.indexOf(w[i])<0)return;sc+=a?5:1}hits.push([sc,e])});
hits.sort(function(a,b){return b[0]-a[0]});main.innerHTML='<h1>Search</h1>'+(hits.length?'<ul class="results">'+hits.slice(0,40).map(function(h){var e=h[1];return '<li><a href="'+root+esc(e.h)+'">'+esc(e.s||e.p)+'</a><small>'+esc(e.s?e.p:'')+'</small>'+esc(e.t.slice(0,180))+'</li>'}).join('')+'</ul>':'<p>No results</p>')})})})()
`)
console.log(`docs site: ${out}`)
