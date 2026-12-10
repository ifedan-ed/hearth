// The changes Hearth makes to pdf.js's page-side code (build/pdf.mjs and
// web/pdf_viewer.mjs) so that it works in Hearth's older target browsers
// (docs/design.md, "Browsers"), where no built-in can be filled in
// because the gap is in CSS or in the regular-expression syntax:
//
// 1. CSS round() (Chrome 125; Android WebView before 125): pdf.js sizes
//    every page, text and annotation layer with an inline
//    `round(down, ...)` width and height. An engine without round()
//    drops the declaration, the layers collapse to nothing and the PDF
//    workspace showed an empty grey stage on Chromium 109 (the reader's
//    text layer too). Where round() is missing the same size is given
//    with calc(), unrounded: a fraction of a pixel off, never empty.
// 2. The link finder's `v`-flag expression (Chrome 112): written with set
//    subtraction, which only the v flag reads, so Chromium before 112
//    threw on it and the workspace found no links. It is rewritten with
//    the u flag and a lookahead per subtraction, which matches the same
//    text in every engine, so one expression serves all.
//
// And one that is for speed, not for older browsers:
//
// 3. The search (PDFFindController) reads every page's text before it
//    can say where a word is, a page after the other from the first: a
//    word on the last page of a 4,500-page book was found only once all
//    4,500 had been read. The order is now asked for at each step: the
//    pages listed in the controller's hearthFirst (the workspace's Search
//    puts there the pages the content index names for the words) are
//    read first, then the rest in order as before. Nothing else of the
//    search changes: the same text, the same matches, the same count.
//
// As in pdfjs-worker-patches.mjs, each change names the exact code it
// replaces and how often it occurs; a pdf.js whose code no longer matches
// stops the build, so the changes are looked at again on every upgrade.

// The link finder's expression, with each [A--B] class written as
// (?:(?!B)A): \S that is not punctuation or <>; not [ or ]; not @, an
// opening or closing bracket or <>; not punctuation other than "-", or <>.
const notPunct = String.raw`(?:(?![\p{P}<>])\S)`
const notBracket = String.raw`[^\s\[\]]`
const notAtOrBracket = String.raw`(?:(?![@\p{Ps}\p{Pe}<>])\S)`
const domainChar = String.raw`(?:(?![<>]|(?!-)\p{P})\S)`
const linkRegexU = String.raw`/\b(?:https?:\/\/|mailto:|www\.)(?:${notPunct}|\/|${notBracket}+${notPunct})+|(?=\p{L})${notAtOrBracket}{1,64}@(${domainChar}{1,63}(?:\.${domainChar}{1,63})+)/gu`

const patches = {
  'build/pdf.mjs': [
    [
      'function setLayerDimensions(div, viewport, mustFlip = false, mustRotate = true) {',
      '// Hearth: CSS round() where the engine has it (scripts/pdfjs-page-patches.mjs).\n' +
        'const hearthCSSRound = typeof CSS !== "undefined" && CSS.supports("width", "round(down, 1px, 1px)");\n' +
        'function setLayerDimensions(div, viewport, mustFlip = false, mustRotate = true) {',
      1,
    ],
    [
      'const widthStr = `round(down, var(--total-scale-factor) * ${pageWidth}px, var(--scale-round-x))`,\n      heightStr = `round(down, var(--total-scale-factor) * ${pageHeight}px, var(--scale-round-y))`;',
      'const widthStr = hearthCSSRound ? `round(down, var(--total-scale-factor) * ${pageWidth}px, var(--scale-round-x))` : `calc(var(--total-scale-factor) * ${pageWidth}px)`,\n' +
        '      heightStr = hearthCSSRound ? `round(down, var(--total-scale-factor) * ${pageHeight}px, var(--scale-round-y))` : `calc(var(--total-scale-factor) * ${pageHeight}px)`;',
      1,
    ],
  ],
  'web/pdf_viewer.mjs': [
    [
      String.raw`this.#regex ??= /\b(?:https?:\/\/|mailto:|www\.)(?:[\S--[\p{P}<>]]|\/|[\S--[\[\]]]+[\S--[\p{P}<>]])+|(?=\p{L})[\S--[@\p{Ps}\p{Pe}<>]]{1,64}@([\S--[[\p{P}--\-]<>]]{1,63}(?:\.[\S--[[\p{P}--\-]<>]]{1,63})+)/gv;`,
      `this.#regex ??= ${linkRegexU};`,
      1,
    ],
    // 3. The order the search reads the pages' text in (below).
    [
      '    let deferred = Promise.resolve();\n    const textOptions = {\n      disableNormalization: true\n    };\n    const pdfDoc = this._pdfDocument;\n' +
        '    for (let i = 0, ii = this._linkService.pagesCount; i < ii; i++) {\n',
      '    let deferred = Promise.resolve();\n    const textOptions = {\n      disableNormalization: true\n    };\n    const pdfDoc = this._pdfDocument;\n' +
        '    // Hearth: the page read next is one the search is known to be on (hearthFirst), else the next in order (scripts/pdfjs-page-patches.mjs).\n' +
        '    const hearthResolvers = [], hearthRead = [];\n    let hearthAt = 0;\n' +
        '    const hearthNext = () => {\n      const first = this.hearthFirst;\n' +
        '      while (first?.length) {\n        const p = first.shift();\n        if (p >= 0 && p < hearthResolvers.length && !hearthRead[p]) {\n          hearthRead[p] = true;\n          return p;\n        }\n      }\n' +
        '      while (hearthRead[hearthAt]) hearthAt++;\n      hearthRead[hearthAt] = true;\n      return hearthAt;\n    };\n' +
        '    for (let i = 0, ii = this._linkService.pagesCount; i < ii; i++) {\n',
      1,
    ],
    [
      '      this._extractTextPromises[i] = promise;\n      deferred = deferred.then(async () => {\n',
      '      this._extractTextPromises[i] = promise;\n      hearthResolvers[i] = resolve;\n      deferred = deferred.then(async () => {\n' +
        '        const i = hearthNext(), resolve = hearthResolvers[i];\n',
      1,
    ],
  ],
}

// The original expression, for the test that the rewrite matches alike
// (src/lib/compat/pdfjs-patches.test.ts).
export const linkRegexV = String.raw`\b(?:https?:\/\/|mailto:|www\.)(?:[\S--[\p{P}<>]]|\/|[\S--[\[\]]]+[\S--[\p{P}<>]])+|(?=\p{L})[\S--[@\p{Ps}\p{Pe}<>]]{1,64}@([\S--[[\p{P}--\-]<>]]{1,63}(?:\.[\S--[[\p{P}--\-]<>]]{1,63})+)`
export const linkRegexUSource = linkRegexU.slice(1, -3)

// pagePatchFor says which file of pdfjs-dist a module id is, if one of
// those patched here.
export function pagePatchFor(id) {
  const path = id.replace(/\\/g, '/').split('?')[0]
  return Object.keys(patches).find((f) => path.endsWith(`/node_modules/pdfjs-dist/${f}`)) ?? null
}

// patchPage applies the changes for one file.
export function patchPage(code, file) {
  for (const [from, to, times] of patches[file]) {
    const found = code.split(from).length - 1
    if (found !== times) throw new Error(`pdf.js page patch: expected ${times} of ${from.slice(0, 80)}… in ${file}, found ${found}; pdf.js changed, look at web/scripts/pdfjs-page-patches.mjs`)
    code = code.replace(from, () => to)
  }
  return code
}
