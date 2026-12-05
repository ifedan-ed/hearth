// The look the sign-in page's collage was made from, as one short hash.
//
// The collage (web/src/screens/signin/collage) is a picture of the app's
// own screens, so it goes stale when the frame every screen stands in
// changes. Its manifest records this hash; the unit test beside the
// collage (collage.node.test.ts, run by `npm test`) fails when the hash
// of today's sources differs, and scripts/signin-collage.sh makes the
// pictures again.
//
// Only what changes the frame's look is hashed, so an ordinary edit of a
// shared rule does not fail every helper's `npm test`:
// - the design tokens: every custom property declared in styles.css
//   (colours, surfaces, radii, the font), read as declarations, so
//   rules, comments and whitespace around them do not count;
// - the Suite header and the app frame: shell/header.css, shell/Header.tsx
//   and ui/layout.tsx, whole but for their comments (code()), so a
//   reworded comment does not call for new pictures.
// A single app's own screen may change without the collage being wrong.
import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'

export const tokensFrom = 'src/styles.css'
export const sources = ['src/shell/header.css', 'src/shell/Header.tsx', 'src/ui/layout.tsx']

// tokens is every `--name: value` declaration of a stylesheet, in order,
// whitespace evened out.
export function tokens(css) {
  const noComments = css.replace(/\/\*[\s\S]*?\*\//g, '')
  return [...noComments.matchAll(/(--[\w-]+)\s*:\s*([^;{}]+);/g)].map((m) => `${m[1]}:${m[2].trim().replace(/\s+/g, ' ')}`).join('\n')
}

// code is a source without its comments (block comments, and lines that
// are only a line comment) and without blank lines. A `//` after code on
// the same line stays (it may be inside a string, as in an address), so
// the strip is never wrong about what is code.
export function code(src) {
  return src.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^[ \t]*\/\/.*$/gm, '').split('\n').filter((l) => l.trim() !== '').join('\n')
}

// look hashes the tokens and the frame's sources; `web` is the web folder.
export function look(web) {
  const h = createHash('sha256')
  h.update(tokensFrom).update('\0').update(tokens(readFileSync(`${web}/${tokensFrom}`, 'utf8'))).update('\0')
  for (const f of sources) h.update(f).update('\0').update(code(readFileSync(`${web}/${f}`, 'utf8'))).update('\0')
  return h.digest('hex').slice(0, 16)
}
