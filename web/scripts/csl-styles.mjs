// Fetches the citation styles and locales Hearth bundles (web/public/csl),
// from the official Citation Style Language repositories at one pinned
// commit each, and writes their index. Run it by hand to change the set or
// move the pins (node scripts/csl-styles.mjs); its output is committed, so
// a build fetches nothing.
//
// The styles and locales are CC BY-SA 3.0 (their own headers name their
// authors); NOTICE.md in the output says so. Dependent styles (a journal
// that uses another style unchanged) are bundled with their parent.
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'

const STYLES_COMMIT = 'f123868a546e6e7cec10e808ae04ef0e52bf2210' // 2026-11-24
const LOCALES_COMMIT = '21a175a1d84cc1792dd73f5a627de004fba5b207' // 2026-11-18
const out = new URL('../public/csl/', import.meta.url).pathname

// Independent styles: medicine first (Vancouver is NLM's citation-sequence
// style, renamed in the repository), then the general ones people ask for.
const independent = [
  'nlm-citation-sequence', 'nlm-citation-sequence-superscript', 'nlm-citation-sequence-brackets', 'nlm-name-year',
  'american-medical-association', 'apa', 'harvard-cite-them-right', 'chicago-author-date', 'ieee', 'nature', 'science',
  'the-lancet', 'the-new-england-journal-of-medicine', 'bmj', 'plos', 'american-heart-association',
  'journal-of-the-american-college-of-cardiology', 'european-society-of-cardiology', 'biomed-central', 'frontiers',
  'multidisciplinary-digital-publishing-institute', 'springer-basic-author-date', 'springer-vancouver', 'elsevier-harvard',
  'elsevier-vancouver', 'elsevier-with-titles', 'cell', 'taylor-and-francis-national-library-of-medicine', 'sage-vancouver',
  'modern-language-association',
]
const dependent = ['jama', 'annals-of-internal-medicine', 'pediatrics', 'american-journal-of-epidemiology', 'the-journal-of-pediatrics', 'archives-of-disease-in-childhood']
const locales = ['en-US', 'en-GB', 'fr-FR', 'de-DE', 'es-ES', 'pt-PT']

async function get(url) {
  const r = await fetch(url)
  if (!r.ok) throw new Error(`${url}: ${r.status}`)
  return r.text()
}

const pick = (xml, re) => (re.exec(xml)?.[1] ?? '').replace(/&amp;/g, '&').trim()

rmSync(out, { recursive: true, force: true })
mkdirSync(out + 'styles', { recursive: true })
mkdirSync(out + 'locales', { recursive: true })
const base = `https://raw.githubusercontent.com/citation-style-language/styles/${STYLES_COMMIT}/`
const index = []
const ids = new Set()
for (const [name, path] of [...independent.map((n) => [n, n]), ...dependent.map((n) => [n, 'dependent/' + n])]) {
  const xml = await get(base + path + '.csl')
  const id = pick(xml, /<id>([^<]+)<\/id>/)
  const parent = pick(xml, /<link\s+href="([^"]+)"\s+rel="independent-parent"/) || pick(xml, /<link\s+rel="independent-parent"\s+href="([^"]+)"/)
  if (parent && !ids.has(parent)) throw new Error(`${name}: its parent ${parent} is not bundled`)
  const format = pick(xml, /<category\s+citation-format="([^"]+)"/)
  writeFileSync(`${out}styles/${name}.csl`, xml)
  ids.add(id)
  index.push({ id, file: name + '.csl', title: pick(xml, /<title>([^<]+)<\/title>/), kind: format === 'note' ? 'note' : format === 'numeric' ? 'numeric' : 'author-date', parent: parent || undefined })
}
writeFileSync(out + 'styles/index.json', JSON.stringify(index, null, 1) + '\n')
writeFileSync(out + 'styles/renamed.json', await get(base + 'renamed-styles.json'))
for (const l of locales) {
  writeFileSync(`${out}locales/locales-${l}.xml`, await get(`https://raw.githubusercontent.com/citation-style-language/locales/${LOCALES_COMMIT}/locales-${l}.xml`))
}
writeFileSync(out + 'NOTICE.md', `# Citation styles and locales

From the Citation Style Language project's repositories
(github.com/citation-style-language/styles at ${STYLES_COMMIT},
github.com/citation-style-language/locales at ${LOCALES_COMMIT}), under the
Creative Commons Attribution-ShareAlike 3.0 Unported licence
(creativecommons.org/licenses/by-sa/3.0/). Each file names its authors and
contributors in its own header. Fetched and indexed by
web/scripts/csl-styles.mjs; not changed.
`)
console.log(`${index.length} styles, ${locales.length} locales`)
