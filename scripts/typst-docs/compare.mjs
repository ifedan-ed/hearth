// Compares the documentation suite's three legs (scripts/test-typst-docs.sh):
//   ref     typst itself, unconfined, with the documentation's fonts and
//           files and its experimental features on (what typst's own
//           documentation shows);
//   server  Hearth's export (internal/typst, in the jail, Hearth's fonts);
//   browser Hearth's preview compiler (typst.ts in Node, Hearth's fonts).
// Parity is server against ref; agreement is browser against server. Each
// PDF's first page is drawn by pdftoppm at 72 dpi in grey; two pages
// match when they are the same size and under LIMIT of their pixels
// differ by more than 40 levels. Pages are counted too.
//
// Usage: node compare.mjs <suite folder> <known.json>
// Writes <suite>/report.json and prints a summary; exits 1 when a case
// outside known.json does not compile or match, a known case no
// longer compiles or has other pages, or a known case is fixed (so the list never keeps a stale entry).
import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

const [dir, knownFile] = process.argv.slice(2)
const LIMIT = 0.002
const known = JSON.parse(readFileSync(knownFile, 'utf8'))
const cases = JSON.parse(readFileSync(join(dir, 'cases', 'cases.json'), 'utf8'))

// page1 draws a PDF's first page as a grey bitmap (PGM, parsed here).
function page1(pdf) {
  const pgm = execFileSync('pdftoppm', ['-r', '72', '-f', '1', '-l', '1', '-gray', pdf], { maxBuffer: 64 << 20, stdio: ['ignore', 'pipe', 'ignore'] })
  // "P5\n<w> <h>\n255\n" then the bytes.
  let i = 0
  const fields = []
  while (fields.length < 4) {
    while (/\s/.test(String.fromCharCode(pgm[i]))) i++
    let s = ''
    while (!/\s/.test(String.fromCharCode(pgm[i]))) s += String.fromCharCode(pgm[i++])
    fields.push(s)
  }
  i++
  return { w: +fields[1], h: +fields[2], px: pgm.subarray(i) }
}

function pages(pdf) {
  const info = execFileSync('pdfinfo', [pdf], { stdio: ['ignore', 'pipe', 'ignore'] }).toString()
  return +(/Pages:\s+(\d+)/.exec(info)?.[1] ?? 0)
}

// same says how two PDFs differ: '' when they match.
function same(a, b) {
  if (!existsSync(a)) return 'reference failed'
  if (!existsSync(b)) return 'did not compile'
  const [na, nb] = [pages(a), pages(b)]
  if (na !== nb) return `pages ${na} vs ${nb}`
  const [pa, pb] = [page1(a), page1(b)]
  if (pa.w !== pb.w || pa.h !== pb.h) return `size ${pa.w}x${pa.h} vs ${pb.w}x${pb.h}`
  let n = 0
  for (let i = 0; i < pa.px.length; i++) if (Math.abs(pa.px[i] - pb.px[i]) > 40) n++
  const frac = n / pa.px.length
  return frac > LIMIT ? `${(frac * 100).toFixed(2)} % of pixels` : ''
}

const report = []
let bad = 0
for (const c of cases) {
  const pdf = (leg) => join(dir, leg, `${c.id}.pdf`)
  const parity = same(pdf('ref'), pdf('server'))
  const agreement = existsSync(pdf('server')) ? same(pdf('server'), pdf('browser')) : (existsSync(pdf('browser')) ? 'only the browser compiled' : '')
  const k = known[c.id]
  const differs = !!(parity || agreement)
  // A known difference is one of looks or of the browser's or the server's
  // fonts: the case still compiles, with as many pages, unless its reason
  // is a feature that is off here.
  const broken = [parity, agreement].some((d) => /compile|pages|failed/.test(d)) && !/experimental/.test(k ?? '')
  let verdict = 'same'
  if (differs && k && !broken) verdict = 'known'
  else if (differs) { verdict = 'NEW'; bad++ }
  else if (k) { verdict = 'FIXED (remove from known.json)'; bad++ }
  report.push({ ...c, parity, agreement, verdict, reason: k ?? '' })
}
writeFileSync(join(dir, 'report.json'), JSON.stringify(report, null, 1))
const count = (v) => report.filter((r) => r.verdict === v).length
console.log(`${report.length} examples: ${count('same')} the same as typst's documentation, ${count('known')} known differences, ${bad} new`)
for (const r of report) if (r.verdict !== 'same' && r.verdict !== 'known') console.log(`  ${r.id} ${r.file}:${r.line}: ${r.verdict}: parity ${r.parity || 'ok'}, agreement ${r.agreement || 'ok'}`)
process.exit(bad ? 1 : 0)
