// The phone rules as a static check (npm run lint; CI runs it): what can
// be read from the stylesheets and pages without a browser. The mobile
// audit (e2e/mobile.spec.ts) measures the rest on real screens.
//
// Fails on:
// - a viewport meta that limits zoom (maximum-scale, user-scalable=no) in
//   index.html or a page the server writes (internal/**/*.go);
// - a height in plain vh (100vh is taller than the visible page while
//   Safari's toolbar shows): use the --dvh token, calc(N * var(--dvh));
// - a font size under 16px on a form control inside a phone rule
//   (max-width under 1024px, pointer: coarse, hover: none), or with
//   !important anywhere (which would beat the shared 16px rule);
// - touch-action that pans without pinch-zoom (pinch zoom switched off);
// - a hover that reveals something (opacity, visibility, display) whose
//   target has no rule in a (hover: none) or (pointer: coarse) block;
// - a safe-area inset read with env() anywhere but the --safe-* tokens in
//   styles.css: the mobile audit simulates an iPhone's notch and home
//   indicator through those tokens (Playwright reports no insets), so a
//   rule that reads env() itself would escape it (a page the server
//   writes with its own stylesheet, under internal/, has no tokens);
// - the shared rules themselves going missing from styles.css.
//
// It cannot see: whether a field drawn larger than 16px (a title) set
// --control-font (it cannot tell a field's class from any other); sizes
// set from script or inline styles; stylesheets written inside Go strings
// (the login flow page); third-party styles in node_modules; tap target
// sizes; hover handled in script (onMouseEnter); what a :has() or sibling
// selector really reaches; whether a safe-area inset is used where it is
// needed. The audit measures those it can.
import { readFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { files, fontSizes, lineOf, rules } from './css-rules.mjs'

const root = new URL('..', import.meta.url).pathname
const repo = join(root, '..')
const errors = []
const fail = (file, line, msg) => errors.push(`${relative(repo, file)}:${line}: ${msg}`)

// 1. Zoom is never limited.
for (const f of [join(root, 'index.html'), ...files(join(repo, 'internal'), ['.go', '.html', '.tmpl'])]) {
  const t = readFileSync(f, 'utf8')
  for (const m of t.matchAll(/name=\\?["']?viewport\\?["']?\s+content=\\?["']([^"'\\]*)/g)) {
    if (/maximum-scale|user-scalable\s*=\s*(no|0)/i.test(m[1])) fail(f, lineOf(t, m.index), `viewport meta limits zoom: "${m[1]}"`)
  }
}

const phoneMedia = (media) => media.some((m) => /pointer:\s*coarse|hover:\s*none/.test(m) || (/max-width:\s*(\d+)px/.test(m) && Number(m.match(/max-width:\s*(\d+)px/)[1]) < 1024))
const touchMedia = (media) => media.some((m) => /pointer:\s*coarse|hover:\s*none/.test(m))
const controlSel = /(^|[\s>+~,(])(input|select|textarea)\b|contenteditable|\.ProseMirror|search-box/

// The type ramp's tokens (styles.css), so var(--font-size-N) is measured too.
const ramp = fontSizes(readFileSync(join(root, 'src/styles.css'), 'utf8'))

/** A font size in px (rem and em counted from 16px, the browser's default; a type ramp token by its value). */
function px(v) {
  const t = v.match(/^var\((--font-size-\d+)\)/)
  if (t) return ramp[t[1]] ?? null
  const m = v.match(/^([\d.]+)(px|rem|em)\b/)
  if (!m) return null
  return m[2] === 'px' ? Number(m[1]) : Number(m[1]) * 16
}

const cssFiles = [...files(join(root, 'src'), ['.css']), ...files(join(repo, 'internal'), ['.css'])]
const all = cssFiles.map((f) => ({ f, rules: rules(readFileSync(f, 'utf8')) }))
// Targets with a rule for touch screens (hover: none or pointer: coarse).
const touchTargets = new Set()
for (const { rules: rs } of all) for (const r of rs) if (touchMedia(r.media)) for (const s of r.selector.split(',')) touchTargets.add(lastCompound(s))

// Hover reveals with their own touch path, so no (hover: none) rule: each
// with where that path is.
const touchPath = {
  '.ph-check': 'a long press on a photo starts selecting, and every check then shows (photos/timeline)',
  '.ph-day-check': 'shown with the photos\' checks once selecting',
  '.ph-handle': 'shown while the scrubber is dragged (.dragging)',
}

// Surfaces that zoom themselves with two fingers, so the page's pinch is
// switched off over them on purpose: each with where its pinch is.
const ownPinch = {
  '.ty-pages': 'the Typst preview zooms its pages by pinch (files/typst/Preview.tsx)',
  '.rpdf': 'the reader zooms a PDF\'s pages by pinch (screens/reader/Pdf.tsx)',
  '.pdf-scroll': 'the PDF workspace zooms its pages by pinch on touch screens (screens/pdf/pinch.ts)',
}

/** The last compound of a selector, without pseudo-classes: what it styles. */
function lastCompound(sel) {
  const parts = sel.trim().split(/\s*[\s>+~]\s*/)
  return parts[parts.length - 1].replace(/:(hover|focus-visible|focus-within|focus|active|has\([^)]*\))/g, '').trim()
}

for (const { f, rules: rs } of all) {
  for (const r of rs) {
    for (const d of r.decls) {
      // 1b. Safe areas through the tokens only (styles.css defines them).
      if (/env\(safe-area-inset/.test(d.value) && !(f.endsWith('src/styles.css') && /^--safe-/.test(d.prop)) && !f.startsWith(join(repo, 'internal'))) fail(f, d.line, `${r.selector} { ${d.prop}: ${d.value} }: env(safe-area-inset-*) outside the tokens; use var(--safe-top/right/bottom/left)`)
      // 2. Plain vh. A fallback pair (vh, then the same property in
      // dvh/svh/lvh) is allowed, as is the --dvh token's own definition.
      if (/(^|[\s(*+,-])[\d.]+vh\b/.test(d.value) && d.prop !== '--dvh') {
        const later = r.decls.slice(r.decls.indexOf(d) + 1).some((e) => e.prop === d.prop && /[\d.]+[dsl]vh\b|var\(--dvh\)/.test(e.value))
        if (!later) fail(f, d.line, `${r.selector} { ${d.prop}: ${d.value} }: plain vh; use calc(N * var(--dvh))`)
      }
      // 2b. touch-action that pans but leaves out pinch-zoom turns pinch
      // zoom off over that element (none is for drawing surfaces).
      if (d.prop === 'touch-action' && /pan-/.test(d.value) && !/pinch-zoom/.test(d.value) && !r.selector.split(',').every((s) => ownPinch[lastCompound(s)])) fail(f, d.line, `${r.selector} { touch-action: ${d.value} }: blocks pinch zoom; add pinch-zoom`)
      // 3. Small type on a control in a phone rule, or forced anywhere.
      if (d.prop === 'font-size' && controlSel.test(r.selector)) {
        const size = px(d.value.replace(/\s*!important/, ''))
        if (size !== null && size < 16 && (phoneMedia(r.media) || /!important/.test(d.value))) fail(f, d.line, `${r.selector} { font-size: ${d.value} }: a control under 16px on a phone (iOS zooms the page on focus)`)
      }
    }
    // 4. Hover-only reveal.
    if (/:hover/.test(r.selector) && !touchMedia(r.media) && !/hover:\s*hover/.test(r.media.join(' '))) {
      const reveals = r.decls.some((d) => (d.prop === 'opacity' && Number(d.value) >= 0.5) || (d.prop === 'visibility' && d.value === 'visible') || (d.prop === 'display' && d.value !== 'none'))
      if (reveals) {
        for (const s of r.selector.split(',')) {
          if (!/:hover/.test(s)) continue
          const target = lastCompound(s)
          // The hovered element itself only brightening (an icon's opacity) is not a reveal.
          if (/:hover\s*$/.test(s.trim()) && r.decls.every((d) => d.prop === 'opacity')) continue
          if (!touchTargets.has(target) && !touchPath[target]) fail(f, r.line, `${s.trim()}: revealed on hover only; add a (hover: none) rule for ${target}`)
        }
      }
    }
  }
}

// 5. The shared rules are there (styles.css).
const base = readFileSync(join(root, 'src/styles.css'), 'utf8')
for (const [what, re] of [
  ['the 16px control rule', /@media \(pointer: coarse\)[\s\S]*?font-size:\s*max\(16px/],
  ['the --dvh token', /--dvh:\s*1vh[\s\S]*?--dvh:\s*1dvh/],
  ['the safe-area insets', /env\(safe-area-inset-top/],
]) if (!re.test(base)) fail(join(root, 'src/styles.css'), 1, `missing ${what}`)

if (errors.length) {
  console.error(errors.join('\n'))
  console.error(`\n${errors.length} phone rule fault(s): docs/design.md, "Phone"`)
  process.exit(1)
}
console.log(`phone rules: ${cssFiles.length} stylesheets clean`)
