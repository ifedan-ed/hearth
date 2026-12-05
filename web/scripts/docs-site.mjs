// The manual as a static web site (the public docs, docs.hearthsuite.cloud):
//
//   node scripts/docs-site.mjs [out-folder]     (default ../.work/docs-site)
//
// One HTML page per Markdown page, in the same order and with the same
// titles and anchors as Help in the app (scripts/manual.mjs reads both);
// links between pages become links between the HTML files; the pictures
// are copied; a search over every section runs in the visitor's browser
// from an index built here. Hearth's look (its colours, type and mark),
// light and dark by the visitor's setting, and the phone layout of the
// app: the contents fold behind a button. Nothing is loaded from
// elsewhere, so the folder can be served by any web server.
import { cpSync, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { basename, join, resolve } from 'node:path'
import { Marked } from 'marked'
import { manualRoot, pageAnchors, readManual, sections, standalone } from './manual.mjs'

const out = resolve(process.argv[2] ?? join(manualRoot, '../../.work/docs-site'))
const manual = readManual()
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
        return `<img src="${esc(href)}" alt="${esc(text)}" loading="lazy">`
      },
      html({ text }) {
        return esc(text)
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

// Hearth's mark (web/src/screens/signin/parts.tsx): the flame in the
// brand colour, the heart warm.
const mark = `<svg class="mark" viewBox="0 0 64 64" aria-hidden="true"><defs><linearGradient id="mf" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#2895d1"/><stop offset="1" stop-color="#0070ad"/></linearGradient><linearGradient id="mh" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#ffd166"/><stop offset="1" stop-color="#ff8a1f"/></linearGradient></defs><path fill="url(#mf)" d="M34 5C35 15 51 22 51 38C51 49.6 42.5 59 32 59C21.5 59 13 50.5 13 40C13 32 16.5 27 19 21C20.5 25 22.5 27.8 25.5 29C25 20 28 11.5 34 5Z"/><path fill="url(#mh)" d="M33 31.5C34 37.5 40.5 40.5 40.5 47C40.5 51.7 36.7 55 32 55C27.3 55 23.5 51.6 23.5 47C23.5 44 25 41.8 26.8 40C27.2 42.2 28.4 43.6 30 44C29.4 39.6 30.6 35 33 31.5Z"/></svg>`

function nav(current, up) {
  return manual.map((part) => `<h2>${esc(part.title)}</h2><ul>` +
    [{ slug: 'index', title: 'Contents' }, ...part.pages].map((p) => {
      const href = up + hrefOf(part.id, p.slug)
      return `<li><a href="${esc(href)}"${current === `${part.id}/${p.slug}` ? ' aria-current="page"' : ''}>${esc(p.title)}</a></li>`
    }).join('') + '</ul>').join('')
}

function page({ title, body, current, depth, description }) {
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
<header class="top">
<button class="toc-btn" type="button" aria-controls="toc" aria-expanded="false" aria-label="Contents"><svg viewBox="0 0 24 24" aria-hidden="true"><path fill="currentColor" d="M3 6h18v2H3zm0 5h18v2H3zm0 5h18v2H3z"/></svg></button>
<a class="brand" href="${up}index.html">${mark}<span>Hearth <span class="muted">documentation</span></span></a>
<input type="search" id="q" placeholder="Search" aria-label="Search the documentation" autocomplete="off" data-root="${up}">
</header>
<div class="frame">
<nav id="toc" aria-label="Contents">${nav(current, up)}</nav>
<main id="main">${body}</main>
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
    writeFileSync(join(out, hrefOf(part.id, p.slug)), page({ title: p.title, body: render(p.md), current: `${part.id}/${p.slug}`, depth: 1, description: first.slice(0, 160) }))
    if (p.slug !== 'index') for (const s of sections(p.md)) index.push({ h: hrefOf(part.id, p.slug) + (s.anchor ? '#' + s.anchor : ''), p: p.title, g: part.title, s: s.heading, t: s.text })
  }
}
const landing = `<h1>Hearth documentation</h1><p class="lead">How to use Hearth, and how to install and run it.</p><div class="cards">` +
  manual.map((part) => `<section class="card"><h2><a href="${hrefOf(part.id, 'index')}">${esc(part.title)}</a></h2><ul>${part.pages.map((p) => `<li><a href="${hrefOf(part.id, p.slug)}">${esc(p.title)}</a></li>`).join('')}</ul></section>`).join('') + '</div>'
writeFileSync(join(out, 'index.html'), page({ title: 'Contents', body: landing, current: '', depth: 0, description: 'The Hearth user guide and administration guide.' }))
// The not-found page is served at any depth: its addresses start at the root.
writeFileSync(join(out, '404.html'), page({ title: 'Not found', body: '<h1>Not found</h1><p>This page is not in the documentation. <a href="index.html">See the contents</a>.</p>', current: '', depth: 0, description: '' }).replace(/(href|src)="(?!\/|https?:|#)/g, '$1="/').replace('data-root=""', 'data-root="/"'))
// Pages of their own, outside the two guides, at /<name>/ (the apps'
// privacy page, which the app stores link to): docs/manual/<name>.md.
for (const name of standalone) {
  const file = join(manualRoot, `${name}.md`)
  if (!existsSync(file)) continue
  const md = readFileSync(file, 'utf8')
  mkdirSync(join(out, name), { recursive: true })
  writeFileSync(join(out, name, 'index.html'), page({ title: /^#\s+(.+)$/m.exec(md)?.[1] ?? name, body: render(md), current: '', depth: 1, description: (sections(md)[0]?.text ?? '').slice(0, 160) }))
}
if (existsSync(imagesDir)) cpSync(imagesDir, join(out, 'images'), { recursive: true })
writeFileSync(join(out, 'search-index.js'), `window.HEARTH_DOCS=${JSON.stringify(index)}`)
writeFileSync(join(out, 'favicon.svg'), mark.replace('class="mark" ', 'xmlns="http://www.w3.org/2000/svg" ').replace(' aria-hidden="true"', ''))

// Hearth's tokens (web/src/styles.css): the same greys, the brand blue,
// Segoe UI or the system's font, 4 px spacing, the dark theme's values.
writeFileSync(join(out, 'style.css'), `:root{--brand:#0082c9;--accent:#006da9;--page:#f5f5f5;--surface:#fff;--surface-2:#f5f5f5;--text:#242424;--muted:#616161;--border:#e0e0e0;--code:#f0f0f0;--mark:#fff4ce;--danger:#c50f1f;--top:56px;--safe-l:env(safe-area-inset-left);--safe-r:env(safe-area-inset-right)}
@media (prefers-color-scheme:dark){:root{--accent:#2e99d3;--page:#141414;--surface:#1f1f1f;--surface-2:#292929;--text:#fff;--muted:#adadad;--border:#3d3d3d;--code:#2b2b2b;--mark:#5c4a00;--danger:#f1707b}}
*{box-sizing:border-box}html{-webkit-text-size-adjust:100%;scroll-padding-top:calc(var(--top) + 12px)}
body{margin:0;background:var(--page);color:var(--text);font:16px/1.6 "Segoe UI",-apple-system,BlinkMacSystemFont,Roboto,"Helvetica Neue",sans-serif}
a{color:var(--accent)}a:focus-visible,button:focus-visible,input:focus-visible{outline:2px solid var(--accent);outline-offset:2px}
.top{position:sticky;top:0;z-index:2;display:flex;align-items:center;gap:12px;height:var(--top);padding:0 max(16px,var(--safe-r)) 0 max(16px,var(--safe-l));background:var(--surface);border-bottom:1px solid var(--border)}
.brand{display:flex;align-items:center;gap:8px;color:var(--text);text-decoration:none;font-weight:600;font-size:18px;white-space:nowrap}.brand .muted{font-weight:400;color:var(--muted)}
.mark{width:28px;height:28px}.toc-btn{display:none;width:44px;height:44px;margin-left:-10px;border:0;border-radius:4px;background:transparent;color:var(--text);cursor:pointer}.toc-btn svg{width:24px;height:24px}
#q{margin-left:auto;font:inherit;font-size:16px;min-height:36px;padding:4px 12px;border:1px solid var(--border);border-radius:4px;background:var(--surface-2);color:var(--text);width:min(320px,45vw)}
.frame{display:flex;max-width:1280px;margin:0 auto}
nav{position:sticky;top:var(--top);align-self:flex-start;width:272px;flex:none;height:calc(100dvh - var(--top));overflow:auto;padding:8px 12px 32px;border-right:1px solid var(--border);background:var(--surface);font-size:14px}
nav h2{font-size:12px;font-weight:600;text-transform:uppercase;letter-spacing:.04em;color:var(--muted);margin:16px 8px 4px}nav ul{list-style:none;margin:0;padding:0}
nav a{display:block;padding:6px 8px;border-radius:4px;color:var(--text);text-decoration:none}nav a:hover{background:var(--surface-2)}
nav a[aria-current]{background:var(--surface-2);font-weight:600;box-shadow:inset 3px 0 0 var(--brand)}
main{flex:1;min-width:0;max-width:820px;padding:24px 40px 80px;overflow-wrap:anywhere}
h1{font-size:32px;line-height:1.25;font-weight:600;margin:8px 0 16px}h2{font-size:24px;line-height:1.3;font-weight:600;margin:40px 0 8px}h3{font-size:20px;line-height:1.35;font-weight:600;margin:28px 0 8px}h4{font-size:16px;margin:20px 0 4px}
p,ul,ol{margin:0 0 12px}li{margin:4px 0}img{display:block;max-width:100%;height:auto;margin:16px 0;border:1px solid var(--border);border-radius:4px}
code{font-family:"Cascadia Mono",Consolas,ui-monospace,monospace;background:var(--code);padding:1px 4px;border-radius:2px;font-size:.9em}
pre{background:var(--code);padding:12px 16px;border-radius:4px;overflow:auto;font-size:14px;line-height:1.5}pre code{padding:0;background:none}
table{border-collapse:collapse;display:block;overflow-x:auto;margin:12px 0;font-size:15px}th,td{border:1px solid var(--border);padding:6px 10px;text-align:left;vertical-align:top}th{background:var(--surface-2);font-weight:600}
.lead{font-size:18px;color:var(--muted)}.cards{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(280px,100%),1fr));gap:16px;margin-top:24px}
.card{background:var(--surface);border:1px solid var(--border);border-radius:8px;padding:4px 20px 16px}.card h2{margin-top:16px;font-size:20px}.card h2 a{color:var(--text);text-decoration:none}.card ul{padding-left:18px}
.results{list-style:none;padding:0}.results li{margin:0 0 20px}.results a{font-weight:600}.results small{display:block;color:var(--muted)}.results p{margin:2px 0 0;color:var(--muted);font-size:15px}mark{background:var(--mark);color:inherit}
blockquote{margin:12px 0;padding:4px 16px;border-left:3px solid var(--border);color:var(--muted)}
.callout{margin:16px 0;padding:8px 16px;border:1px solid var(--border);border-left:4px solid var(--accent);border-radius:4px;background:var(--surface)}.callout p{margin:4px 0}.callout-label{font-weight:600;font-size:14px;text-transform:uppercase;letter-spacing:.04em;color:var(--accent)}.callout.warning{border-left-color:var(--danger)}.callout.warning .callout-label{color:var(--danger)}
@media (max-width:860px){.toc-btn{display:inline-flex;align-items:center;justify-content:center}.brand .muted{display:none}
nav{display:none;position:fixed;left:0;right:0;top:var(--top);width:auto;height:calc(100dvh - var(--top));z-index:3;border-right:0;padding-bottom:calc(32px + env(safe-area-inset-bottom))}nav.open{display:block}
main{padding:16px max(16px,var(--safe-r)) 64px max(16px,var(--safe-l))}h1{font-size:28px}h2{font-size:22px}#q{width:auto;flex:1;min-width:0}}
@media print{.top,nav{display:none}main{max-width:none;padding:0}}
`)

// The contents button on phones, and the search: every word must be in a
// section; a word in its heading or page title counts five times. The
// results replace the page until the field is emptied (Escape empties it).
writeFileSync(join(out, 'site.js'), `(function(){var q=document.getElementById('q'),main=document.getElementById('main'),nav=document.getElementById('toc'),btn=document.querySelector('.toc-btn'),root=q.dataset.root,page=main.innerHTML,idx=null;
btn.addEventListener('click',function(){var o=nav.classList.toggle('open');btn.setAttribute('aria-expanded',o)});
nav.addEventListener('click',function(e){if(e.target.closest('a')){nav.classList.remove('open');btn.setAttribute('aria-expanded','false')}});
function esc(s){return s.replace(/[&<>"]/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]})}
function load(cb){if(idx)return cb();var s=document.createElement('script');s.src=root+'search-index.js';s.onload=function(){idx=window.HEARTH_DOCS;cb()};document.head.appendChild(s)}
function snip(t,w){var l=t.toLowerCase(),at=t.length;w.forEach(function(x){var i=l.indexOf(x);if(i>=0&&i<at)at=i});if(at===t.length)at=0;var st=Math.max(0,at-60),h=esc(t.slice(st,st+200));w.forEach(function(x){if(x.length>1)h=h.split(esc(x)).join('\\u0000'+esc(x)+'\\u0001')});h=h.replace(/\\u0000/g,'<mark>').replace(/\\u0001/g,'</mark>');return (st?'... ':'')+h+(st+200<t.length?' ...':'')}
function run(){var v=q.value.trim().toLowerCase();if(!v){main.innerHTML=page;return}load(function(){var w=v.split(/\\s+/),hits=[];
idx.forEach(function(e){var head=(e.s+' '+e.p).toLowerCase(),t=e.t.toLowerCase(),sc=0;for(var i=0;i<w.length;i++){var a=head.indexOf(w[i])>=0;if(!a&&t.indexOf(w[i])<0)return;sc+=a?5:1}hits.push([sc,e])});
hits.sort(function(a,b){return b[0]-a[0]});main.innerHTML='<h1>Search</h1>'+(hits.length?'<ul class="results">'+hits.slice(0,50).map(function(h){var e=h[1];return '<li><a href="'+root+esc(e.h)+'">'+esc(e.s||e.p)+'</a><small>'+esc((e.s?e.p+' · ':'')+e.g)+'</small><p>'+snip(e.t,w)+'</p></li>'}).join('')+'</ul>':'<p>No results</p>')})}
q.addEventListener('input',run);q.addEventListener('keydown',function(e){if(e.key==='Escape'){q.value='';run()}})})()
`)
console.log(`docs site: ${out}`)
