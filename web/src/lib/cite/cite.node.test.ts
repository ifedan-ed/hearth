// Citation formatting against known-good output for the three styles
// Maintainer named: NLM/Vancouver, AMA 11th edition and APA 7th edition, each
// checked by hand against its own rules (Vancouver: six authors then
// "et al.", numbers in brackets in order of first citation; AMA: three
// authors then "et al." past six, superscript numbers, the page inside the
// citation; APA: up to twenty authors, "&", author-date with "p.", a
// hanging indent). Real records (fixtures.ts). The style files are read
// from web/public/csl as the browser would fetch them.
import { readFileSync } from 'node:fs'
import { beforeAll, describe, expect, test, vi } from 'vitest'
import { format, resolveStyle, type Cluster } from './engine'
import { bnt, genbank, who } from './fixtures'
import { decode, htmlRuns } from './runs'

beforeAll(() => {
  vi.stubGlobal('fetch', async (url: string) => {
    const body = readFileSync(new URL('../../../public' + url, import.meta.url), 'utf8')
    return { ok: true, text: async () => body, json: async () => JSON.parse(body) }
  })
})

const doc: Cluster[] = [
  { citationID: 'a', citationItems: [{ key: 'g', itemData: genbank }] },
  { citationID: 'b', citationItems: [{ key: 'b', itemData: bnt, locator: '2605', label: 'page' }, { key: 'w', itemData: who }] },
  { citationID: 'c', citationItems: [{ key: 'g', itemData: genbank }] },
]
const z = (s: string) => 'http://www.zotero.org/styles/' + s

describe('the named styles', () => {
  test('Vancouver (NLM, citation-sequence)', async () => {
    const r = await format(z('nlm-citation-sequence'), doc, true)
    expect(r.kind).toBe('numeric')
    expect(r.citations.map((c) => c.plain)).toEqual(['(1)', '(2,3)', '(1)'])
    expect(r.bibliography!.plain.split('\n')).toEqual([
      '1. Benson DA, Cavanaugh M, Clark K, Karsch-Mizrachi I, Lipman DJ, Ostell J, et al. GenBank. Nucleic Acids Res. 2013 Jan;41(Database issue):D36-42. doi:10.1093/nar/gks1195 PubMed PMID: 23193287.',
      '2. Polack FP, Thomas SJ, Kitchin N, Absalon J, Gurtman A, Lockhart S, et al. Safety and Efficacy of the BNT162b2 mRNA Covid-19 Vaccine. N Engl J Med. 2020 Dec 31;383(27):2603–15. doi:10.1056/NEJMoa2034577 PubMed PMID: 33301246.',
      '3. World Health Organization. Rheumatic fever and rheumatic heart disease. Geneva: World Health Organization; 2004.',
    ])
    // Numbered entries hang by the widest number (Zotero's own 120 twips a character).
    expect(r.bibliography!.paragraphs[0]).toMatchObject({ IndLeft: 240, IndFirstLine: -240 })
  })

  test('AMA 11th edition', async () => {
    const r = await format(z('american-medical-association'), doc, true)
    expect(r.citations.map((c) => c.html)).toEqual(['<sup>1</sup>', '<sup>2(p2605),3</sup>', '<sup>1</sup>'])
    expect(r.citations[1].paragraphs).toEqual([{ Runs: [{ Text: '2(p2605),3', VertAlign: 'superscript' }] }])
    expect(r.bibliography!.plain.split('\n')).toEqual([
      '1. Benson DA, Cavanaugh M, Clark K, et al. GenBank. Nucleic Acids Res. 2013;41(Database issue):D36-42. doi:10.1093/nar/gks1195',
      '2. Polack FP, Thomas SJ, Kitchin N, et al. Safety and Efficacy of the BNT162b2 mRNA Covid-19 Vaccine. N Engl J Med. 2020;383(27):2603-2615. doi:10.1056/NEJMoa2034577',
      '3. World Health Organization. Rheumatic Fever and Rheumatic Heart Disease. World Health Organization; 2004.',
    ])
    // The journal in italics, as its own run.
    expect(r.bibliography!.paragraphs[0].Runs[1]).toEqual({ Text: 'Nucleic Acids Res', Italic: true })
  })

  test('APA 7th edition', async () => {
    const r = await format(z('apa'), doc, true)
    expect(r.kind).toBe('author-date')
    expect(r.citations.map((c) => c.plain)).toEqual(['(Benson et al., 2013)', '(Polack et al., 2020, p. 2605; World Health Organization, 2004)', '(Benson et al., 2013)'])
    expect(r.bibliography!.plain.split('\n')).toEqual([
      'Benson, D. A., Cavanaugh, M., Clark, K., Karsch-Mizrachi, I., Lipman, D. J., Ostell, J., & Sayers, E. W. (2013). GenBank. Nucleic Acids Research, 41(Database issue), D36-42. https://doi.org/10.1093/nar/gks1195',
      'Polack, F. P., Thomas, S. J., Kitchin, N., Absalon, J., Gurtman, A., Lockhart, S., & Perez, J. L. (2020). Safety and Efficacy of the BNT162b2 mRNA Covid-19 Vaccine. The New England Journal of Medicine, 383(27), 2603–2615. https://doi.org/10.1056/NEJMoa2034577',
      'World Health Organization. (2004). Rheumatic fever and rheumatic heart disease. World Health Organization.',
    ])
    expect(r.bibliography!.paragraphs[0]).toMatchObject({ IndLeft: 720, IndFirstLine: -720 })
  })
})

test('numbers follow the order of first citation, after a reorder', async () => {
  const reordered = [doc[1], doc[0], doc[2]]
  const r = await format(z('nlm-citation-sequence'), reordered, false)
  expect(r.citations.map((c) => c.plain)).toEqual(['(1,2)', '(3)', '(3)'])
  expect(r.bibliography).toBeNull()
  expect(r.hasBibliography).toBe(true)
  // A citation removed: the others renumbered.
  const fewer = await format(z('nlm-citation-sequence'), [doc[2]], false)
  expect(fewer.citations[0].plain).toBe('(1)')
})

test('old and dependent style ids', async () => {
  expect((await resolveStyle(z('vancouver')))?.id).toBe(z('nlm-citation-sequence'))
  expect((await resolveStyle(z('jama')))?.parent).toBe(z('american-medical-association'))
  const r = await format(z('jama'), [doc[0]], false)
  expect(r.citations[0].html).toBe('<sup>1</sup>')
  expect(await resolveStyle(z('no-such-style'))).toBeNull()
})

test('a bibliography of 100 items', async () => {
  const many: Cluster[] = Array.from({ length: 100 }, (_, i) => ({
    citationID: 'c' + i,
    citationItems: [{ key: 'k' + i, itemData: { ...genbank, title: `Study ${i}`, issued: { 'date-parts': [[2000 + (i % 20)]] } } }],
  }))
  const t = performance.now()
  const r = await format(z('nlm-citation-sequence'), many, true)
  const ms = performance.now() - t
  expect(r.bibliography!.paragraphs).toHaveLength(100)
  expect(r.citations[99].plain).toBe('(100)')
  expect(r.bibliography!.paragraphs[99]).toMatchObject({ IndLeft: 480 })
  console.log(`100 citations and their bibliography: ${Math.round(ms)} ms`)
})

describe('runs from citeproc HTML', () => {
  test('formatting and entities', () => {
    const r = htmlRuns('Smith<sup>a</sup> <i>Nature</i> <b>12</b> <span style="font-variant:small-caps;">Anon</span> <i>A <span style="font-style:normal;">B</span></i> &#38; &amp; &lt;x&gt;')
    expect(r.paragraphs[0].Runs).toEqual([
      { Text: 'Smith' }, { Text: 'a', VertAlign: 'superscript' }, { Text: ' ' }, { Text: 'Nature', Italic: true }, { Text: ' ' },
      { Text: '12', Bold: true }, { Text: ' ' }, { Text: 'Anon', SmallCaps: true }, { Text: ' ' }, { Text: 'A ', Italic: true },
      { Text: 'B & & <x>' },
    ])
    expect(decode('&#x2013;&nbsp;')).toBe('– ')
  })
  test('nothing is read as markup', () => {
    const r = htmlRuns('<script>alert(1)</script><img src=x onerror=y>text')
    expect(r.plain).toBe('alert(1)text')
  })
})
