// The design system's tokens as a static check (npm run lint; CI runs it): component stylesheets take their colours,
// type sizes, corners, shadows and durations from the tokens in
// src/styles.css (docs/design-system.md), and their spacing from Fluent 2's
// 4 px ramp. Raw values crept in screen by screen (forty-odd font sizes,
// a dozen greys, shadows of every blur); this keeps them out.
//
// Fails, outside the token blocks of styles.css, on:
// - a colour written out: #hex, rgb(), hsl(), hwb(), lab(), oklch(), or a
//   colour name (white, black, red...). transparent, currentColor and
//   inherit are fine; color-mix() of tokens is fine.
// - a font size (font-size, or the size in a font shorthand) in px or
//   rem: use var(--font-size-N). em and % (relative to the parent) are
//   fine.
// - a font weight other than Fluent's regular, medium and semibold (400,
//   500, 600): no bold in the interface.
// - a corner (border-radius and its longhands) in px: use var(--radius-*);
//   0 and 50% are fine.
// - a drop shadow (a box-shadow with a blur) that is not var(--shadow-N);
//   rings and inset lines (no blur) are fine, their colours tokens.
// - a duration (transition, animation) in s or ms: use var(--duration-*);
//   0s is fine.
// - padding, margin or gap in px off the spacing ramp: 0, 1, 2, 4, 6, 8,
//   10, 12, then multiples of 4 (Fluent 2's spacing tokens, and their
//   multiples for larger gaps).
//
// An intended exception carries a comment on the same line naming why:
//   color: #fff; /* raw: white on the photo, whatever the theme */
// A whole stylesheet with its own palette (a picture's ink, a drawing
// the file defines) is listed in ownPalette below, with its reason.
// Stylesheets whose screens are being rebuilt are listed in waiting with
// the faults they had, and may not gain one; the list empties as they land.
//
// It cannot see: inline styles and colours set from script (a calendar's
// colour, a pen's ink: data, not design), third-party styles, or whether
// a token is the right one for its place. The /design catalogue and its
// screenshots (e2e/design-system.spec.ts) show that.
import { readFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { files, rules } from './css-rules.mjs'

const root = new URL('..', import.meta.url).pathname
const repo = join(root, '..')
const rel = (f) => relative(join(root, 'src'), f)

// Stylesheets with a look of their own (colours, type, corners), each with why.
const ownPalette = {
  'screens/signin/fonts/source-serif-4-display.css': 'a font face, no colours',
  'screens/signin/signin.css': 'the signed-out designs: their own type, corners, lights and grounds, drawn around the theme\'s colour (docs/design.md, "Theming")',
  'screens/signin/card.css': 'a signed-out design, as signin.css',
  'screens/signin/photo.css': 'a signed-out design, as signin.css; each photo\'s mean colour stands until it loads',
  'screens/signin/split.css': 'a signed-out design, as signin.css',
}

// Stylesheets of screens being rebuilt by other work (2026-11-28): the
// faults they had then; they may not gain one, and come off the list in
// the pass after their rebuilds land.
const waiting = {
  'screens/spaces/spaces.css': 26,
  'screens/spaces/pages/pages.css': 21,
  'screens/spaces/list.css': 11,
  'screens/spaces/library.css': 5,
  'screens/copilot/views/presentation.css': 16,
  'screens/copilot/views/doc.css': 7,
}

const named = /\b(white|black|red|green|blue|yellow|orange|purple|gray|grey|silver|maroon|navy|teal|olive|lime|aqua|fuchsia|pink|brown|gold)\b/i
const colourFn = /\b(rgba?|hsla?|hwb|lab|lch|oklab|oklch)\((?!\s*from\s+var\()/i
const hex = /#[0-9a-f]{3,8}\b/i

// Spacing: Fluent 2's ramp (0, 2, 4, 6, 8, 10, 12, 16, 20, 24, 32), the
// hairline 1, and multiples of 4 for larger gaps.
const onRamp = (n) => n <= 12 ? [0, 1, 2, 4, 6, 8, 10, 12].includes(n) : n % 4 === 0
const spacingProp = /^(padding|margin|gap|row-gap|column-gap|scroll-padding|scroll-margin)(-|$)/
const radiusProp = /^border(-(top|bottom|start|end)-(left|right|start|end))?-radius$/

/** The value with var(...) and color-mix of tokens taken out, so what is left is written by hand. */
const bare = (v) => v.replace(/var\([^()]*(\([^()]*\))?[^()]*\)/g, ' ')

/** The faults of one declaration, as messages. */
function faults(d) {
  const out = []
  const v = bare(d.value)
  if (d.prop.startsWith('--')) return out // a token of a screen's own is checked where it is used
  if (/url\(/.test(d.value)) return out // a picture (an inline SVG carries its own fill)
  if (/var\(--(bg|shadow|shadow-sm)\)/.test(d.value)) out.push('an old token name (--bg, --shadow, --shadow-sm); use --surface or a --shadow-N')
  if (hex.test(v) || colourFn.test(v) || (named.test(v) && !/^(font|font-family|grid|grid-template|grid-area|content|animation(-name)?|transition(-property)?|will-change)$/.test(d.prop))) out.push('a colour written out; use a colour token')
  if (d.prop === 'font-size' && /[\d.]+(px|rem)\b/.test(v)) out.push('a font size written out; use var(--font-size-N)')
  if (d.prop === 'font' && /(^|\s)[\d.]+(px|rem)\b/.test(v)) out.push('a font size written out; use var(--font-size-N)')
  if (d.prop === 'font-weight' && !/^(400|500|600|normal|inherit)$/.test(d.value.trim())) out.push('a weight off Fluent\'s (400, 500, 600)')
  if (radiusProp.test(d.prop) && /[1-9][\d.]*px\b/.test(v)) out.push('a corner written out; use var(--radius-*)')
  if (d.prop === 'box-shadow') {
    // Each shadow: offsets, blur, spread, colour. A blur over 0 is a drop shadow.
    for (const part of d.value.split(/,(?![^(]*\))/)) {
      if (/var\(--shadow-/.test(part)) continue
      const lengths = part.replace(/var\([^)]*\)/g, '').match(/-?[\d.]+px|\b0\b/g) ?? []
      if (lengths.length >= 3 && parseFloat(lengths[2]) > 0) { out.push('a drop shadow written out; use var(--shadow-N)'); break }
    }
  }
  if (/^(transition|animation)(-duration|-delay)?$/.test(d.prop)) {
    for (const m of v.matchAll(/(^|[\s,])([\d.]+)(m?s)\b/g)) if (Number(m[2]) > 0) { out.push('a duration written out; use var(--duration-*)'); break }
  }
  if (spacingProp.test(d.prop)) {
    for (const m of v.matchAll(/(-?)([\d.]+)px\b/g)) if (!onRamp(Number(m[2]))) { out.push(`${m[2]}px is off the spacing ramp (0, 1, 2, 4, 6, 8, 10, 12, then fours)`); break }
  }
  return out
}

/** Selectors of styles.css's token blocks (:root and its themes), where tokens are defined. */
const tokenBlock = (r) => r.selector.split(',').every((s) => /^:root(\[[^\]]*\]|:not\([^)]*\))*$/.test(s.trim()))

const errors = []
let checked = 0
for (const f of files(join(root, 'src'), ['.css'])) {
  const name = rel(f)
  if (ownPalette[name]) continue
  checked++
  const text = readFileSync(f, 'utf8')
  const lines = text.split('\n')
  const found = []
  for (const r of rules(text)) {
    if (name === 'styles.css' && tokenBlock(r)) continue
    for (const d of r.decls) {
      // An exception names its reason on the declaration's line.
      if (/\/\*\s*raw:\s*\S/.test(lines[d.line - 1] ?? '')) continue
      for (const msg of faults(d)) found.push(`web/src/${name}:${d.line}: ${r.selector.split(',')[0].trim()} { ${d.prop}: ${d.value} }: ${msg}`)
    }
  }
  if (name in waiting) {
    if (found.length > waiting[name]) errors.push(`web/src/${name}: ${found.length} token faults, more than the ${waiting[name]} it had while its screen is rebuilt:\n  ${found.join('\n  ')}`)
    continue
  }
  errors.push(...found)
}

if (process.argv.includes('--count')) {
  // A census for the waiting list: faults per stylesheet.
  const per = {}
  for (const e of errors) { const k = e.split(':')[0]; per[k] = (per[k] ?? 0) + 1 }
  console.log(Object.entries(per).sort((a, b) => b[1] - a[1]).map(([k, n]) => `${n}\t${k}`).join('\n'))
}
if (errors.length) {
  console.error(errors.join('\n'))
  console.error(`\n${errors.length} token fault(s): docs/design-system.md, "Tokens"`)
  // exitCode, not exit(): exit() cuts a long report short when stderr is a pipe.
  process.exitCode = 1
} else console.log(`tokens: ${checked} stylesheets clean`)
