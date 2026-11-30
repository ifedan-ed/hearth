/**
 * The composer's formatting choices, in one place: the fonts, the text
 * sizes, the colour palette and the alignments, each with the class the
 * editor shows it by and the inline style a sent message carries.
 *
 * Why classes in the editor and styles only in the message: Hearth's
 * page refuses inline style attributes (Content-Security-Policy
 * style-src 'self'; measured 2026-11-27, Chromium and WebKit both drop
 * them), so the editor marks text with classes whose rules are made here
 * (installFormatStyles, a constructed stylesheet, which the policy
 * allows). Mail programs need the opposite: inline styles on each
 * element (Gmail drops most <style>, Outlook's Word engine ignores
 * classes), so core/mailhtml.ts writes the same choices as styles. A
 * fixed set is also what Gmail and Outlook offer; any other colour or
 * font in a pasted or reopened message is left out rather than guessed.
 *
 * FONTS and SIZES are the server's lists too (internal/mailapp
 * signatures.go ComposeFonts, ComposeSizes: the same keys, in the same
 * order).
 */

export interface Font {
  key: string
  label: string
  /** The CSS font-family list, web-safe first, a generic family last. */
  stack: string
}

export const FONTS: Font[] = [
  { key: 'sans', label: 'Sans Serif', stack: 'Arial, Helvetica, sans-serif' },
  { key: 'serif', label: 'Serif', stack: "'Times New Roman', Times, serif" },
  { key: 'fixed', label: 'Fixed width', stack: "'Courier New', Courier, monospace" },
  { key: 'wide', label: 'Wide', stack: "'Arial Black', Arial, sans-serif" },
  { key: 'narrow', label: 'Narrow', stack: "'Arial Narrow', Arial, sans-serif" },
  { key: 'arial', label: 'Arial', stack: 'Arial, sans-serif' },
  { key: 'calibri', label: 'Calibri', stack: 'Calibri, Carlito, Arial, sans-serif' },
  { key: 'comic', label: 'Comic Sans MS', stack: "'Comic Sans MS', 'Comic Neue', cursive" },
  { key: 'garamond', label: 'Garamond', stack: "Garamond, 'EB Garamond', serif" },
  { key: 'georgia', label: 'Georgia', stack: 'Georgia, serif' },
  { key: 'tahoma', label: 'Tahoma', stack: 'Tahoma, Verdana, sans-serif' },
  { key: 'times', label: 'Times New Roman', stack: "'Times New Roman', serif" },
  { key: 'trebuchet', label: 'Trebuchet MS', stack: "'Trebuchet MS', sans-serif" },
  { key: 'verdana', label: 'Verdana', stack: 'Verdana, Geneva, sans-serif' },
]

/** Text sizes in points: Outlook's list, which every mail program honours. */
export const SIZES = [8, 9, 10, 11, 12, 14, 16, 18, 20, 24, 28, 36, 48]

/**
 * The palette for text and highlight colours: the 8 by 8 grid Google's
 * editors use, so a colour picked here is one people know. Hex without
 * the hash, lower case; rows from greys to the darkest shades.
 */
export const PALETTE: string[][] = [
  ['000000', '434343', '666666', '999999', 'b7b7b7', 'cccccc', 'efefef', 'ffffff'],
  ['980000', 'ff0000', 'ff9900', 'ffff00', '00ff00', '00ffff', '4a86e8', '9900ff'],
  ['e6b8af', 'f4cccc', 'fce5cd', 'fff2cc', 'd9ead3', 'd0e0e3', 'c9daf8', 'd9d2e9'],
  ['dd7e6b', 'ea9999', 'f9cb9c', 'ffe599', 'b6d7a8', 'a2c4c9', 'a4c2f4', 'b4a7d6'],
  ['cc4125', 'e06666', 'f6b26b', 'ffd966', '93c47d', '76a5af', '6d9eeb', '8e7cc3'],
  ['a61c00', 'cc0000', 'e69138', 'f1c232', '6aa84f', '45818e', '3c78d8', '674ea7'],
  ['85200c', '990000', 'b45f06', 'bf9000', '38761d', '134f5c', '1155cc', '351c75'],
  ['5b0f00', '660000', '783f04', '7f6000', '274e13', '0c343d', '1c4587', '20124d'],
]
const COLOURS = new Set(PALETTE.flat())

/** The colours' names for screen readers and tooltips, by hex. */
export function colourName(hex: string): string {
  const [r, g, b] = [0, 2, 4].map((i) => parseInt(hex.slice(i, i + 2), 16))
  if (r === g && g === b) return r === 0 ? 'Black' : r === 255 ? 'White' : `Grey ${Math.round((1 - r / 255) * 100)}%`
  return `#${hex}`
}

export const ALIGNS = ['left', 'center', 'right', 'justify'] as const
export type Align = typeof ALIGNS[number]

/** Paragraph indents, in steps of 40 px (Outlook's). */
export const INDENT_MAX = 6
export const INDENT_PX = 40

export const fontByKey = (key: string | null | undefined) => FONTS.find((f) => f.key === key)
export const isSize = (n: unknown): n is number => typeof n === 'number' && SIZES.includes(n)
export const isColour = (hex: unknown): hex is string => typeof hex === 'string' && COLOURS.has(hex)

// The editor's class names for each choice.
export const fontClass = (key: string) => `mf-${key}`
export const sizeClass = (pt: number) => `mz-${pt}`
export const colourClass = (hex: string) => `mc-${hex}`
export const highlightClass = (hex: string) => `mh-${hex}`
export const alignClass = (a: Align) => `ma-${a}`
export const indentClass = (n: number) => `mi-${n}`

/** A CSS colour as six lower-case hex digits, when it is one: rgb() and #rgb too. */
export function hexOf(value: string | null | undefined): string | null {
  if (!value) return null
  const v = value.trim().toLowerCase()
  let m = /^#([0-9a-f]{6})$/.exec(v)
  if (m) return m[1]
  m = /^#([0-9a-f])([0-9a-f])([0-9a-f])$/.exec(v)
  if (m) return m[1] + m[1] + m[2] + m[2] + m[3] + m[3]
  m = /^rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)\s*(?:,\s*([\d.]+)\s*)?\)$/.exec(v)
  if (m && (m[4] === undefined || Number(m[4]) > 0)) return [m[1], m[2], m[3]].map((n) => Math.min(255, Number(n)).toString(16).padStart(2, '0')).join('')
  return null
}

/** A palette colour from a CSS value, or null when it is not one of them. */
export const paletteColour = (value: string | null | undefined) => {
  const hex = hexOf(value)
  return hex && COLOURS.has(hex) ? hex : null
}

/**
 * A font from a CSS font-family list: the list exactly as this module
 * writes it (a reopened draft), else the first family that is the first
 * of one of ours (Sans Serif before Arial, Serif before Times New Roman).
 */
export function fontOfStack(value: string | null | undefined): string | null {
  if (!value) return null
  const norm = (s: string) => s.split(',').map((f) => f.trim().replace(/^['"]|['"]$/g, '').toLowerCase())
  const want = norm(value)
  const exact = FONTS.find((f) => norm(f.stack).join(',') === want.join(','))
  if (exact) return exact.key
  return FONTS.find((f) => norm(f.stack)[0] === want[0])?.key ?? null
}

/** A size in points from a CSS font-size (pt or px), when it is one of SIZES. */
export function sizeOf(value: string | null | undefined): number | null {
  const m = value ? /^([\d.]+)(pt|px)$/.exec(value.trim().toLowerCase()) : null
  if (!m) return null
  const pt = m[2] === 'pt' ? Number(m[1]) : Math.round(Number(m[1]) * 0.75)
  return isSize(pt) ? pt : null
}

/** One property's value from an inline style attribute (read as text: the page never applies it). */
export function styleValue(style: string | null, prop: string): string | null {
  if (!style) return null
  for (const decl of style.split(';')) {
    const i = decl.indexOf(':')
    if (i > 0 && decl.slice(0, i).trim().toLowerCase() === prop) return decl.slice(i + 1).trim().replace(/\s*!important$/i, '')
  }
  return null
}

/** Relative luminance (WCAG), 0 for black to 1 for white. */
function luminance(hex: string): number {
  const [r, g, b] = [0, 2, 4].map((i) => {
    const c = parseInt(hex.slice(i, i + 2), 16) / 255
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

/**
 * The rules for the editor's classes, scoped to `.mail-rich` (the
 * editor's text and the signature previews). In dark mode a dark text
 * colour is lifted towards the theme's text so it stays readable on the
 * dark page, and highlighted text turns dark on its light background;
 * the message keeps the colour as picked.
 */
export function formatRules(): string[] {
  const rules: string[] = []
  const scope = '.mail-rich'
  for (const f of FONTS) rules.push(`${scope} .${fontClass(f.key)}{font-family:${f.stack}}`)
  for (const pt of SIZES) rules.push(`${scope} .${sizeClass(pt)}{font-size:${pt}pt}`)
  for (const a of ALIGNS) rules.push(`${scope} .${alignClass(a)}{text-align:${a}}`)
  for (let n = 1; n <= INDENT_MAX; n++) rules.push(`${scope} .${indentClass(n)}{margin-left:${n * INDENT_PX}px}`)
  const dark: string[] = []
  for (const hex of COLOURS) {
    rules.push(`${scope} .${colourClass(hex)}{color:#${hex}}`)
    rules.push(`${scope} .${highlightClass(hex)}{background-color:#${hex}}`)
    if (luminance(hex) < 0.12) dark.push(`${scope} .${colourClass(hex)}{color:color-mix(in srgb,#${hex} 35%,var(--text))}`)
    if (luminance(hex) > 0.3) dark.push(`${scope} .${highlightClass(hex)}{color:#1d1d1f}`)
  }
  // The theme's dark modes, as mail.css chooses them.
  rules.push(`@media (prefers-color-scheme: dark){${dark.map((r) => `:root:not([data-theme='light']):not([data-theme='light-contrast']) ${r}`).join('')}}`)
  for (const theme of ['dark', 'dark-contrast']) rules.push(...dark.map((r) => `:root[data-theme='${theme}'] ${r}`))
  return rules
}

let installed = false

/**
 * Put the class rules into the page once, as a constructed stylesheet:
 * the page's policy refuses inline styles but not the style sheet
 * object model.
 */
export function installFormatStyles() {
  if (installed || typeof document === 'undefined') return
  installed = true
  const sheet = new CSSStyleSheet()
  sheet.replaceSync(formatRules().join('\n'))
  document.adoptedStyleSheets = [...document.adoptedStyleSheets, sheet]
}
