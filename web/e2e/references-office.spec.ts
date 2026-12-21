// References in Hearth Office's document editor (its tab is Citations:
// the editor has a References tab of its own), against the real engine
// (scripts/office-engines.sh, the image with the References add-in): the
// References tab; citing from the library and from PubMed in one search;
// browsing the libraries (a team's, collections, Unfiled), citing from a
// collection, a PubMed paper saved with Save and its abstract in the
// details card; several
// works in one citation and a citation edited (works added and removed);
// the bibliography, a paragraph of its own; a style change for the whole
// document; editing a citation; the saved .docx in Zotero's own field format (instructions in
// runs of at most 255 characters, as Word writes them; ZOTERO_PREF
// properties); a .docx made the Word and Zotero way opened, refreshed and
// edited; two people on one document; download and upload again; a
// document of 100 citations refreshed (timed); an .odt says citations
// stay plain text. Desktop width: the editor's toolbar tabs are a desktop
// editor's (the phone editor has none). Screenshots references-office-*.
import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { expect, test, type Frame, type Page } from '@playwright/test'
import { makeUser, password, shot, signIn, signedIn, unique, placeShare } from './helpers'
import { dismiss, editor, loaded, session, until, withParts } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engines (scripts/office-engines.sh up)')
test.skip(({ isMobile }) => isMobile, 'the toolbar tab is the desktop editor\'s')
test.setTimeout(240_000)

const fixture = (name: string) => fileURLToPath(new URL('./fixtures/references/' + name, import.meta.url))

// part is one file of a .docx, as text.
function part(b: Buffer, name: string): string {
  const dir = mkdtempSync(join(tmpdir(), 'refs-e2e-'))
  try {
    writeFileSync(join(dir, 'd.docx'), b)
    return execFileSync('unzip', ['-p', join(dir, 'd.docx'), name], { maxBuffer: 1 << 26 }).toString()
  } catch {
    return ''
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
}

type Field = { instr: string; runs: number[]; result: string; superscript: boolean }

// fields reads a .docx's complex fields as Word stores them: begin,
// instrText in runs, separate, result, end.
function fields(xml: string): Field[] {
  const out: Field[] = []
  const re = /<w:fldChar w:fldCharType="(begin|separate|end)"\s*\/>|<w:instrText[^>]*>([^<]*)<\/w:instrText>|<w:t[^>]*>([^<]*)<\/w:t>|<w:vertAlign w:val="superscript"\s*\/>/g
  let cur: Field | null = null
  let state = ''
  let m: RegExpExecArray | null
  const named: Record<string, string> = { quot: '"', apos: "'", lt: '<', gt: '>', amp: '&' }
  const un = (s: string) => s.replace(/&(#x[0-9a-f]+|#\d+|\w+);/gi, (all, e: string) =>
    e[0] === '#' ? String.fromCodePoint(parseInt(e.slice(e[1] === 'x' || e[1] === 'X' ? 2 : 1), e[1] === 'x' || e[1] === 'X' ? 16 : 10)) : named[e] ?? all)
  while ((m = re.exec(xml))) {
    if (m[1] === 'begin') { cur = { instr: '', runs: [], result: '', superscript: false }; state = 'instr' }
    else if (m[1] === 'separate') state = 'result'
    else if (m[1] === 'end') { if (cur) out.push(cur); cur = null; state = '' }
    else if (m[2] !== undefined && cur && state === 'instr') { cur.instr += un(m[2]); cur.runs.push(un(m[2]).length) }
    else if (m[3] !== undefined && cur && state === 'result') cur.result += un(m[3])
    else if (m[0].startsWith('<w:vertAlign') && cur && state === 'result') cur.superscript = true
  }
  return out
}

// paragraphs are a document.xml's body paragraphs, as XML.
function paragraphs(xml: string): string[] {
  return xml.match(/<w:p[ >][\s\S]*?<\/w:p>/g) ?? []
}

// textBefore is the text a paragraph shows before the field whose
// instruction contains instr ('' when the field starts the paragraph).
function textBefore(para: string, instr: string): string {
  const at = para.indexOf(instr)
  const begin = para.lastIndexOf('w:fldCharType="begin"', at)
  return [...para.slice(0, begin).matchAll(/<w:t(?:\s[^>]*)?>([^<]*)<\/w:t>/g)].map((m) => m[1]).join('')
}

// refs is the References add-in's side panel.
async function panel(page: Page): Promise<Frame> {
  let f: Frame | undefined
  await expect.poll(() => {
    f = page.frames().find((x) => x.url().includes('/hearth-references/panel.html'))
    return !!f
  }, { timeout: 30_000 }).toBe(true)
  return f!
}

// button clicks a button of the References tab.
async function tabButton(ed: Frame, name: string) {
  const tab = ed.locator('.ribtab', { hasText: /^\s*Citations\s*$/ })
  await expect(tab).toBeVisible({ timeout: 30_000 })
  await tab.click()
  // A big button's caption is split over two lines (a line break, no
  // space between the words in its text).
  const words = new RegExp('^\\s*' + name.split(' ').join('\\s*') + '\\s*$')
  await ed.locator('.btn-slot:visible').filter({ hasText: words }).first().click()
}

async function openDoc(page: Page, id: number) {
  await page.goto('/office/' + id)
  await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  return ed
}

// save clicks into the page (the side panel may hold the keyboard) and
// presses Ctrl+S once the editor has sent the add-in's changes: while it
// is sending them it ignores a Save (apiBase asc_Save, canSave), as a
// person would see by the status line not yet saying all is saved.
async function save(page: Page, ed: Frame) {
  const box = (await page.locator('.office-frame').boundingBox())!
  await page.mouse.click(box.x + box.width * 0.4, box.y + box.height * 0.8)
  await page.keyboard.press('Control+End')
  await expect(ed.getByText('All changes saved')).toBeVisible({ timeout: 30_000 }).catch(() => {})
  await page.waitForTimeout(1000)
  await page.keyboard.press('Control+s')
}

async function cite(page: Page, ed: Frame, words: string, title: RegExp, opts: { fromPubMed?: boolean; page?: string } = {}) {
  await tabButton(ed, 'Insert citation')
  const p = await panel(page)
  await p.locator('#search').fill(words)
  const group = p.locator('.group', { hasText: opts.fromPubMed ? 'PubMed' : 'In your library' })
  const result = group.locator('.result', { hasText: title }).first()
  await expect(result).toBeVisible({ timeout: 30_000 })
  await result.getByRole('button', { name: /^Add to the citation/ }).click()
  if (opts.page) {
    await p.locator('.picked').last().getByText('Page, prefix, suffix').click()
    await p.locator('.picked').last().getByLabel('Page').fill(opts.page)
  }
  // The panel keeps "Citation inserted" up for three seconds: one left from
  // the citation before is gone first, or the wait below would take it for
  // this one's and the test would go on before this citation is in (on a
  // fast machine the bibliography then went in ahead of "(2)").
  await expect(p.getByText('Citation inserted')).toBeHidden({ timeout: 10_000 })
  const t0 = Date.now()
  await p.getByRole('button', { name: 'Insert', exact: true }).click()
  await expect(p.getByText('Citation inserted')).toBeVisible({ timeout: 30_000 })
  return Date.now() - t0
}

test('cite from the library and PubMed, a bibliography, a style, saved as Zotero fields', async ({ page, baseURL }, info) => {
  const who = unique(info, 'rof')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const lib = (await api.json('GET', '/references/libraries')).libraries[0].id
  await api.json('POST', `/references/libraries/${lib}/identifiers`, { text: '31194879' })
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Paper' })
  await signIn(page, who, password)
  await signedIn(page)
  const ed = await openDoc(page, doc.id)
  await page.keyboard.type('Inhaled steroids slow growth ')
  const t = await cite(page, ed, 'inhaled corticosteroids growth', /Inhaled corticosteroids in children/)
  info.annotations.push({ type: 'speed', description: `insert a citation: ${t} ms` })
  await page.keyboard.type(' and GenBank holds the sequences ')
  await cite(page, ed, 'GenBank[ti] AND 2013[dp] AND Nucleic Acids Res[ta]', /GenBank/, { fromPubMed: true })
  // No Enter first: the add-in itself puts the bibliography in a paragraph
  // of its own, as Word with Zotero does, never on after "(2)".
  await tabButton(ed, 'Bibliography')
  await shot(page, info, 'references-office-vancouver')

  // Saved: Zotero's own fields and preferences.
  await save(page, ed)
  let saved = Buffer.alloc(0)
  expect(await until(async () => {
    saved = await api.bytes('/Paper.docx')
    return fields(part(saved, 'word/document.xml')).length === 3
  })).toBe(true)
  const fs1 = fields(part(saved, 'word/document.xml'))
  // Words typed straight after a citation land in the document (the add-in
  // gives the keyboard back when it is done).
  expect(part(saved, 'word/document.xml')).toContain(' and GenBank holds the sequences ')
  expect(fs1[0].instr).toMatch(/^ ADDIN ZOTERO_ITEM CSL_CITATION \{"citationID":/)
  expect(fs1[0].result).toBe('(1)')
  expect(fs1[1].result).toBe('(2)')
  expect(fs1[2].instr).toBe(' ADDIN ZOTERO_BIBL {"uncited":[],"omitted":[],"custom":[]} CSL_BIBLIOGRAPHY ')
  expect(fs1[2].result).toContain('Axelsson I')
  // The bibliography is its own paragraph: the text and its citations end
  // in the paragraph before it, and nothing stands before the field.
  const paras = paragraphs(part(saved, 'word/document.xml'))
  const bib = paras.findIndex((x) => x.includes('ZOTERO_BIBL'))
  expect(bib).toBeGreaterThan(0)
  expect(textBefore(paras[bib], 'ZOTERO_BIBL')).toBe('')
  expect(paras.findIndex((x) => x.includes(' and GenBank holds the sequences '))).toBe(bib - 1)
  writeFileSync(info.outputPath('Paper.docx'), saved)
  for (const f of fs1) expect(Math.max(...f.runs)).toBeLessThanOrEqual(255)
  const c1 = JSON.parse(fs1[0].instr.replace(/^ ADDIN ZOTERO_ITEM CSL_CITATION /, '').trim())
  expect(c1.citationItems[0].uris[0]).toMatch(/\/references\/items\/[a-z0-9]{12}\/[2-9A-Z]{8}$/)
  expect(c1.citationItems[0].itemData.PMID).toBe('31194879')
  expect(c1.properties.noteIndex).toBe(0)
  expect(part(saved, 'docProps/custom.xml')).toContain('name="ZOTERO_PREF_1"')
  expect(part(saved, 'docProps/custom.xml')).toContain('styles/nlm-citation-sequence')
  // The paper found in PubMed went into the library.
  const rows = (await api.json('GET', `/references/libraries/${lib}/items?q=GenBank`)).items
  expect(rows.length).toBe(1)

  // AMA: superscript numbers; APA: author and year, the page in the citation.
  await tabButton(ed, 'Style')
  let p = await panel(page)
  await p.getByLabel('Find a style').fill('AMA')
  await p.getByRole('radio', { name: /AMA Manual of Style/ }).check()
  await expect(p.getByText('Style applied')).toBeVisible({ timeout: 30_000 })
  await save(page, ed)
  let ama = Buffer.alloc(0)
  const amaOK = await until(async () => {
    ama = await api.bytes('/Paper.docx')
    const f = fields(part(ama, 'word/document.xml'))
    return f.length === 3 && f[0].result === '1' && f[0].superscript
  })
  writeFileSync(info.outputPath('Paper-ama.docx'), ama)
  expect(amaOK).toBe(true)
  await shot(page, info, 'references-office-ama')
  await p.getByLabel('Find a style').fill('APA')
  await p.getByRole('radio', { name: /APA Style 7th/ }).check()
  await expect(p.getByText('Style applied')).toBeVisible({ timeout: 30_000 })
  await save(page, ed)
  expect(await until(async () => {
    const f = fields(part(await api.bytes('/Paper.docx'), 'word/document.xml'))
    return f.length === 3 && f[0].result === '(Axelsson et al., 2019)' && !f[0].superscript
  })).toBe(true)
  // The citation list finds each mark.
  await p.getByRole('tab', { name: 'Citations' }).click()
  await expect(p.locator('.doc-item')).toHaveCount(3)
  await shot(page, info, 'references-office-apa')
})

test('the Cite tab browses: libraries, a team library, collections, Unfiled; cite from a collection; PubMed saved with Save, its abstract', async ({ page, baseURL }, info) => {
  const who = unique(info, 'rob')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const team = (await api.json('POST', '/teams', { name: unique(info, 'Echo lab ') })).team as { id: number; name: string }
  const libs = (await api.json('GET', '/references/libraries')).libraries as { id: number; team?: number }[]
  const lib = libs.find((l) => !l.team)!.id
  const echo = (await api.json('POST', `/references/libraries/${lib}/collections`, { name: 'Handheld echo' })).id as number
  const kids = (await api.json('POST', `/references/libraries/${lib}/collections`, { name: 'Children', parent: echo })).id as number
  // One record in Handheld echo, one in Children under it, one unfiled.
  await api.json('POST', `/references/libraries/${lib}/items`, { collection: echo, csl: { type: 'article-journal', title: 'Handheld echocardiography for screening of rheumatic heart disease',
    author: [{ family: 'Beaton', given: 'Andrea' }], issued: { 'date-parts': [[2016]] }, 'container-title': 'Heart' } })
  await api.json('POST', `/references/libraries/${lib}/items`, { collection: kids, csl: { type: 'article-journal', title: 'Screening schoolchildren with portable ultrasound',
    author: [{ family: 'Okello', given: 'Emmy' }], issued: { 'date-parts': [[2021]] } } })
  await api.json('POST', `/references/libraries/${lib}/items`, { csl: { type: 'book', title: 'A loose book in no collection', author: [{ family: 'Nobody', given: 'N' }], issued: { 'date-parts': [[2010]] } } })
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Browse' })
  await signIn(page, who, password)
  await signedIn(page)
  const ed = await openDoc(page, doc.id)
  await page.keyboard.type('Handheld echo finds early disease ')
  await tabButton(ed, 'Insert citation')
  const p = await panel(page)
  // With no words: the libraries, the team's marked Shared, the tree.
  const places = p.getByRole('navigation', { name: 'Libraries and collections' })
  await expect(places.getByRole('button', { name: /My library\s*3/ })).toBeVisible({ timeout: 30_000 })
  await expect(places.getByRole('button', { name: new RegExp(team.name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '.*Shared') })).toBeVisible()
  await expect(places.getByRole('button', { name: 'Unfiled' })).toBeVisible()
  await expect(p.locator('#listing .result')).toHaveCount(3)
  await expect(p.locator('#listing .result').first().locator('.sub:not(.journal)')).toHaveText(/·/)
  // The collection lists its records and those of Children under it.
  await places.getByRole('button', { name: /^Handheld echo/ }).click()
  await expect(p.locator('#listing h2')).toHaveText('Handheld echo')
  await expect(p.locator('#listing .result')).toHaveCount(2)
  await places.getByRole('button', { name: 'Open Handheld echo' }).click()
  await expect(places.getByRole('button', { name: /Children\s*1/ })).toBeVisible()
  await shot(page, info, 'references-office-browse')
  await places.getByRole('button', { name: 'Unfiled' }).click()
  await expect(p.locator('#listing .result')).toHaveCount(1)
  await expect(p.locator('#listing .result')).toContainText('A loose book')
  // Cite from the collection: Insert on the row.
  await places.getByRole('button', { name: /^Handheld echo/ }).click()
  const row = p.locator('#listing .result', { hasText: 'Handheld echocardiography for screening' })
  await row.getByRole('button', { name: /^Insert/ }).click()
  await expect(p.getByText('Citation inserted')).toBeVisible({ timeout: 30_000 })
  // Words search the collection (the box says so), or every library
  // (the search menu's All libraries).
  const box = p.locator('#search')
  await expect(box).toHaveAttribute('placeholder', /^Search Handheld echo/)
  await box.fill('portable ultrasound')
  await p.getByRole('button', { name: 'Search options' }).click()
  await p.getByRole('menuitemradio', { name: 'All Fields' }).click()
  await expect(p.locator('.group', { hasText: 'In your library' }).locator('.result')).toHaveCount(1, { timeout: 30_000 })
  await box.fill('loose book')
  await expect(p.locator('.group', { hasText: 'In your library' }).getByText('No matches')).toBeVisible({ timeout: 30_000 })
  await p.getByRole('button', { name: 'Search options' }).click()
  await p.getByRole('menuitemradio', { name: 'All libraries' }).click()
  await expect(box).toHaveAttribute('placeholder', 'Search all libraries')
  await expect(p.locator('.group', { hasText: 'In your library' }).locator('.result')).toHaveCount(1, { timeout: 30_000 })
  // PubMed: the abstract in the details card; Save puts the paper in the
  // collection.
  await box.fill('')
  await places.getByRole('button', { name: /^Handheld echo/ }).click()
  await box.fill('GenBank[ti] AND 2013[dp] AND Nucleic Acids Res[ta]')
  const paper = p.locator('.group', { hasText: 'PubMed' }).locator('.result', { hasText: /GenBank/ }).first()
  await expect(paper).toBeVisible({ timeout: 45_000 })
  await paper.locator('.title').click()
  await expect(p.locator('#details-abstract')).toContainText(/GenBank/, { timeout: 30_000 })
  await page.keyboard.press('Escape')
  await expect(p.getByRole('dialog')).toBeHidden()
  const savedRecords: string[] = []
  page.on('request', r => {
    const u = new URL(r.url())
    if (r.method() === 'POST' && /\/references\/(?:resolve|libraries\/\d+\/pubmed)$/.test(u.pathname)) savedRecords.push(u.pathname + u.search)
  })
  await paper.getByRole('button', { name: /^Save to My library \/ Handheld echo:/ }).click()
  await expect(paper.getByRole('button', { name: /^Saved to My library \/ Handheld echo:/ })).toHaveText('Saved', { timeout: 45_000 })
  await expect(p.getByRole('status')).toHaveText('Saved to Handheld echo')
  await shot(page, info, 'references-office-pubmed-saved')
  const inColl = (await api.json('GET', `/references/libraries/${lib}/items?collections=${echo}`)).items as { title: string }[]
  expect(inColl.map((r) => r.title).join('|')).toMatch(/GenBank/)
  expect((await api.json('GET', '/references/search?q=GenBank&limit=5')).items.length).toBe(1)
  // The saved paper cited from the same row, then the bibliography.
  await paper.getByRole('button', { name: /^Insert/ }).click()
  await expect(p.getByText('Citation inserted')).toBeVisible({ timeout: 30_000 })
  // The save returned the citation in the same response. Citing it
  // should neither add a second copy nor fetch the record again.
  expect(savedRecords).toEqual([`/api/v1/references/libraries/${lib}/pubmed?cite=true`])
  await tabButton(ed, 'Bibliography')
  await save(page, ed)
  let saved = Buffer.alloc(0)
  expect(await until(async () => {
    saved = await api.bytes('/Browse.docx')
    return fields(part(saved, 'word/document.xml')).length === 3
  })).toBe(true)
  const fs = fields(part(saved, 'word/document.xml'))
  expect(fs[0].result).toBe('(1)')
  expect(fs[1].result).toBe('(2)')
  expect(fs[2].result).toContain('Beaton A')
  expect(fs[2].result).toMatch(/GenBank/)
  // The panel now opens on the document's own works.
  await tabButton(ed, 'Insert citation')
  await p.locator('#search').fill('')
  await expect(places.getByRole('button', { name: /In this document\s*2/ })).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'references-office-bibliography-from-collection')
})

test('several works in one citation, numbered as a range; a citation edited: a work added, one taken out; the bibliography follows', async ({ page, baseURL }, info) => {
  const who = unique(info, 'rom')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const lib = ((await api.json('GET', '/references/libraries')).libraries as { id: number; team?: number }[]).find((l) => !l.team)!.id
  for (const [family, year] of [['Alpha', 2011], ['Bravo', 2012], ['Charlie', 2013], ['Delta', 2014], ['Echo', 2015]] as const)
    await api.json('POST', `/references/libraries/${lib}/items`, { csl: { type: 'article-journal', title: `Study by ${family}`, author: [{ family, given: 'A' }], issued: { 'date-parts': [[year]] }, 'container-title': 'J Test' } })
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Cluster' })
  await signIn(page, who, password)
  await signedIn(page)
  const ed = await openDoc(page, doc.id)
  await page.keyboard.type('One study ')
  await tabButton(ed, 'Insert citation')
  const p = await panel(page)
  const rowOf = (name: string) => p.locator('#listing .result', { hasText: 'Study by ' + name })
  await expect(rowOf('Alpha')).toBeVisible({ timeout: 30_000 })
  await rowOf('Alpha').getByRole('button', { name: /^Insert/ }).click()
  await expect(p.getByText('Citation inserted')).toBeVisible({ timeout: 30_000 })
  await expect(p.getByText('Citation inserted')).toBeHidden({ timeout: 10_000 })
  await page.keyboard.type(' and three more ')
  // + on three works gathers them; a row's own Insert hides meanwhile.
  for (const n of ['Bravo', 'Charlie', 'Delta']) await rowOf(n).getByRole('button', { name: /^Add to the citation/ }).click()
  await expect(p.locator('#cluster-title')).toHaveText('One citation: 3 works')
  await expect(rowOf('Echo').getByRole('button', { name: /^Insert/ })).toBeHidden()
  const added = rowOf('Bravo').getByRole('button', { name: /^Add to the citation/ })
  await expect(added).toHaveAttribute('aria-pressed', 'true')
  await expect(added).toHaveText('Added')
  await shot(page, info, 'references-office-cluster-pending')
  await p.getByRole('button', { name: 'Insert 3 together' }).click()
  await expect(p.getByText('Citation inserted')).toBeVisible({ timeout: 30_000 })
  await tabButton(ed, 'Bibliography')
  await save(page, ed)
  let f: Field[] = []
  expect(await until(async () => {
    f = fields(part(await api.bytes('/Cluster.docx'), 'word/document.xml'))
    return f.length === 3 && /2/.test(f[1].result)
  })).toBe(true)
  expect(f[0].result).toBe('(1)')
  expect(f[1].result).toMatch(/^\(2[–-]4\)$/)
  expect(JSON.parse(f[1].instr.slice(f[1].instr.indexOf('{'))).citationItems).toHaveLength(3)
  expect(f[2].result).toMatch(/Alpha A[\s\S]*Bravo A[\s\S]*Charlie A[\s\S]*Delta A/)
  await shot(page, info, 'references-office-cluster-inserted')
  // Edit the first citation from the list: Echo added, Alpha taken out.
  await tabButton(ed, 'Citation list')
  await p.getByRole('button', { name: /^Edit citation \(1\)/ }).click()
  await expect(p.locator('#cluster-title')).toHaveText('Edit citation: 1 work', { timeout: 30_000 })
  await expect(rowOf('Echo')).toBeVisible({ timeout: 30_000 })
  await rowOf('Echo').getByRole('button', { name: /^Add to the citation/ }).click()
  await p.locator('.picked', { hasText: 'Study by Alpha' }).getByRole('button', { name: 'Remove from the citation' }).click()
  await expect(p.locator('#cluster-title')).toHaveText('Edit citation: 1 work')
  await shot(page, info, 'references-office-cluster-editing')
  await p.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(p.getByRole('status')).toHaveText('Citation saved', { timeout: 30_000 })
  await save(page, ed)
  expect(await until(async () => {
    f = fields(part(await api.bytes('/Cluster.docx'), 'word/document.xml'))
    return f.length === 3 && f[2].result.includes('Echo A') && !f[2].result.includes('Alpha A')
  })).toBe(true)
  expect(f[0].result).toBe('(1)')
  expect(f[1].result).toMatch(/^\(2[–-]4\)$/)
  expect(f[2].result).toMatch(/^1\.?\s*Echo A/)
  await shot(page, info, 'references-office-cluster-edited')
})

test('a Word and Zotero format .docx keeps its chapter, aliases and other fields through an edit', async ({ page, baseURL }, info) => {
  const who = unique(info, 'roz')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  // Include a chapter and a second URI. The generated fixture already
  // has a 255-character run here, so put the extra text in its own run.
  const source = withParts(readFileSync(fixture('zotero-word.docx')), {
    'word/document.xml': xml => xml.replace('ITEM0001"]', 'ITEM0001"</w:instrText></w:r><w:r><w:instrText xml:space="preserve">,"urn:study:1"],"label":"chapter","locator":"3"'),
  })
  const before = fields(part(source, 'word/document.xml'))
  expect(before[0].instr).toContain('"locator":"3"')
  const node = await api.put('/From Word.docx', source)
  await signIn(page, who, password)
  await signedIn(page)
  const ed = await openDoc(page, node.id)
  await tabButton(ed, 'Citation list')
  const p = await panel(page)
  await expect(p.locator('.doc-item')).toHaveCount(4)
  await shot(page, info, 'references-office-from-word')
  // Refresh with the document's own style (Zotero's old id for Vancouver).
  await p.getByRole('button', { name: 'Refresh' }).click()
  await expect(p.getByText(/Citations (updated|are up to date)/)).toBeVisible({ timeout: 60_000 })
  await save(page, ed)
  let after: Field[] = []
  let got = Buffer.alloc(0)
  const ok = await until(async () => {
    got = await api.bytes('/From Word.docx')
    after = fields(part(got, 'word/document.xml'))
    return after.length === 4 && after[0].result !== before[0].result
  })
  writeFileSync(info.outputPath('From Word.docx'), got)
  expect(ok).toBe(true)
  // Every field is still Zotero's, its JSON whole, in runs of 255 at most.
  for (const f of after.slice(0, 3)) {
    expect(f.instr).toMatch(/^ ADDIN ZOTERO_ITEM CSL_CITATION \{/)
    expect(() => JSON.parse(f.instr.slice(f.instr.indexOf('{')))).not.toThrow()
    expect(Math.max(...f.runs)).toBeLessThanOrEqual(255)
  }
  expect(after[3].instr).toContain('ZOTERO_BIBL')
  expect(part(await api.bytes('/From Word.docx'), 'docProps/custom.xml')).toContain('ZOTERO_PREF_1')

  // Edit an existing chapter in a work held only in the document.
  const first = JSON.parse(after[0].instr.slice(after[0].instr.indexOf('{')))
  await p.getByRole('tab', { name: 'Citations' }).click()
  await p.locator('.doc-list li').first().getByRole('button', { name: /^Edit citation/ }).click()
  await expect(p.locator('#cluster-title')).toHaveText(/^Edit citation: \d+ works?$/, { timeout: 30_000 })
  const chapter = p.locator('.picked').first().getByLabel('Chapter')
  await expect(chapter).toHaveValue('3')
  await chapter.fill('12')
  await p.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(p.getByRole('status')).toHaveText('Citation saved', { timeout: 30_000 })
  await save(page, ed)
  let edited: { citationItems: { locator?: string; label?: string; itemData: Record<string, unknown>; uris: string[] }[] } | null = null
  expect(await until(async () => {
    const f = fields(part(await api.bytes('/From Word.docx'), 'word/document.xml'))
    edited = f.length === 4 ? JSON.parse(f[0].instr.slice(f[0].instr.indexOf('{'))) : null
    return !!edited && edited.citationItems[0].locator === '12'
  })).toBe(true)
  expect(edited!.citationItems[0].label).toBe('chapter')
  expect(edited!.citationItems[0].uris).toEqual(first.citationItems[0].uris)
  expect(edited!.citationItems[0].uris).toHaveLength(2)
  expect(edited!.citationItems[0].itemData.title).toBe(first.citationItems[0].itemData.title)
  expect(edited!.citationItems[0].itemData.author).toEqual(first.citationItems[0].itemData.author)
  expect(edited!.citationItems[0].itemData['container-title']).toEqual(first.citationItems[0].itemData['container-title'])
})

test('two people on one document see the same citations; download and upload keep them', async ({ browser, baseURL }, info) => {
  const a = unique(info, 'roa'), b = unique(info, 'rob')
  await makeUser(baseURL!, a)
  const bu = await makeUser(baseURL!, b)
  const api = await session(baseURL!, a)
  const lib = (await api.json('GET', '/references/libraries')).libraries[0].id
  await api.json('POST', `/references/libraries/${lib}/identifiers`, { text: '31194879' })
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Shared paper' })
  const sh = await api.json('POST', '/shares', { path: '/Shared paper.docx', type: 'user', withId: bu.id, permissions: 3 })
  await placeShare(baseURL!, b, sh.id)
  const pages: Page[] = []
  for (const who of [a, b]) {
    const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 } })
    const page = await ctx.newPage()
    await signIn(page, who, password)
    await signedIn(page)
    pages.push(page)
  }
  const edA = await openDoc(pages[0], doc.id)
  const shared = await session(baseURL!, b)
  const bNode = await shared.json('GET', '/files/stat?path=' + encodeURIComponent('/Shared paper.docx'))
  const edB = await openDoc(pages[1], bNode.id)
  await pages[0].keyboard.type('Growth ')
  await cite(pages[0], edA, 'inhaled corticosteroids', /Inhaled corticosteroids/)
  // The second person's add-in reads a real field (from the document, not
  // their own library, which is empty).
  await tabButton(edB, 'Citation list')
  const pb = await panel(pages[1])
  await expect.poll(async () => {
    await pb.getByRole('button', { name: 'Refresh' }).click()
    return pb.locator('.doc-item').count()
  }, { timeout: 60_000 }).toBe(1)
  await shot(pages[1], info, 'references-office-coedit')
  await save(pages[0], edA)
  let bytes = Buffer.alloc(0)
  expect(await until(async () => {
    bytes = await api.bytes('/Shared paper.docx')
    return fields(part(bytes, 'word/document.xml')).length === 1
  })).toBe(true)
  // Downloaded and uploaded as a new file: the field is still there.
  await api.put('/Copy.docx', bytes)
  expect(fields(part(await api.bytes('/Copy.docx'), 'word/document.xml'))[0].instr).toContain('ZOTERO_ITEM CSL_CITATION')
  for (const p of pages) await p.context().close()
})

// Give the local library enough records to need real paging. Hold the
// first style file after the editor has started inserting the field, so
// a slow reply exposes a second click even on a fast test machine.
test('Word loads a page at a time and a delayed Insert writes one field after reopen', async ({ page, baseURL }, info) => {
  const who = unique(info, 'roword')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const lib = (await api.json('GET', '/references/libraries')).libraries[0].id
  const lines = Array.from({ length: 10000 }, (_, i) =>
    `TY  - JOUR\nAU  - Researcher${i % 71}, Ada\nTI  - Study ${i} in cohort ${i * 7919 % 10007}\nJO  - Journal ${i % 53}\nPY  - ${1990 + i % 35}\nER  - \n\n`)
  const imp = await api.json('POST', `/references/libraries/${lib}/import?name=trials.ris`, Buffer.from(lines.join('')))
  expect(imp.added).toBe(10000)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Trials' })
  await signIn(page, who, password)
  await signedIn(page)
  const ed = await openDoc(page, doc.id)
  await page.keyboard.type('The trial found an association ')
  const refs: string[] = []
  page.on('request', (r) => {
    const u = new URL(r.url())
    if (u.pathname.includes('/references/') || u.pathname.startsWith('/csl/')) refs.push(u.pathname + u.search)
  })
  const first = page.waitForResponse(r => r.url().includes(`/libraries/${lib}/page?`) && r.ok(), { timeout: 60_000 })
  const start = Date.now()
  await tabButton(ed, 'Insert citation')
  const p = await panel(page)
  const rows = p.locator('#listing .result')
  await expect(rows).toHaveCount(50, { timeout: 30_000 })
  const ready = Date.now() - start
  const res = await first
  const data = await res.json()
  expect(data.total).toBe(10000)
  expect(data.items).toHaveLength(50)
  expect(refs.filter(x => x.includes('/references/')).map(x => x.split('?')[0])).toEqual([
    '/api/v1/references/tree', `/api/v1/references/libraries/${lib}/page`,
  ])
  expect(refs.some(x => x.startsWith('/csl/'))).toBe(false)
  const bytes = (await res.body()).length
  expect(bytes).toBeLessThan(32 * 1024)
  console.log(`[references] Word opened 50 of 10000 in ${ready} ms, ${bytes} bytes for the records`)
  await p.getByRole('button', { name: 'Show more (9950)' }).click()
  await expect(rows).toHaveCount(100)
  expect(await rows.evaluateAll(rr => new Set(rr.map(r => r.getAttribute('data-rec'))).size)).toBe(100)
  const row = rows.nth(52)
  const title = await row.locator('.title').innerText()
  const insert = row.getByRole('button', { name: /^Insert:/ })
  let release!: () => void
  const paused = new Promise<void>(resolve => { release = resolve })
  const style = '**/csl/styles/nlm-citation-sequence.csl'
  const requested = page.waitForRequest(style, { timeout: 45_000 })
  await page.route(style, async route => { await paused; await route.continue() }, { times: 1 })
  try {
    await insert.click()
    await requested
    await expect(p.getByRole('status')).toHaveText('Inserting citation…')
    // The previous fixed 800 ms timer re-enabled Insert before the
    // document was ready. A retry in that interval queued a second field.
    await page.waitForTimeout(1000)
    await expect(p.locator('#view-cite')).toHaveAttribute('aria-busy', 'true')
    // Inert controls correctly leave the accessibility tree until the
    // editor acknowledges the write. Try a programmatic retry as well.
    const pending = row.locator('.insert-now')
    await expect(pending).toBeDisabled()
    await pending.evaluate(e => (e as HTMLButtonElement).click())
    // Also exercise the write guard independently of disabled controls.
    await rows.nth(53).locator('.insert-now').dispatchEvent('click')
    // Back during an unfinished citation must keep the original editor
    // and its worker alive. Cancelling leaves the field free to finish.
    await page.getByRole('button', { name: 'Back to files' }).click()
    const keep = page.getByRole('button', { name: 'Keep editing' })
    await expect(keep).toBeVisible({ timeout: 5000 })
    await expect(page.getByText('Saving changes…', { exact: true })).toBeVisible()
    await keep.click()
    await expect(keep).toBeHidden()
    await expect(page.locator('.office-stage')).toBeVisible()
    await expect(p.getByRole('status')).toHaveText('Inserting citation…')
  } finally { release() }
  await expect(p.getByText('Citation inserted')).toBeVisible({ timeout: 30_000 })
  await expect(insert).toBeEnabled()
  expect(refs.some(x => x.endsWith('/renamed.json'))).toBe(false)
  await tabButton(ed, 'Bibliography')
  await expect(p.locator('.doc-item')).toHaveCount(2, { timeout: 30_000 })
  await save(page, ed)
  let bytesSaved: Buffer = Buffer.alloc(0)
  expect(await until(async () => {
    bytesSaved = await api.bytes('/Trials.docx')
    const after = fields(part(bytesSaved, 'word/document.xml'))
    return after.length === 2 && after[0].result === '(1)' && after[1].result.includes(title)
  })).toBe(true)
  // Reopen the real saved bytes as another file, excluding reused views.
  const copy = await api.put('/Read again.docx', bytesSaved)
  const reopened = await openDoc(page, copy.id)
  await tabButton(reopened, 'Citation list')
  const again = await panel(page)
  await expect(again.locator('.doc-item')).toHaveCount(2)
  await expect(again.locator('.doc-item').first()).toContainText('(1)')
  await expect(again.locator('.doc-item').last()).toContainText('Bibliography')
  await api.ctx.dispose()
})

test('Word Refresh completes a failed style load without inserting the citation twice', async ({ page, baseURL }, info) => {
  const who = unique(info, 'roretry')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const lib = (await api.json('GET', '/references/libraries')).libraries[0].id
  await api.json('POST', `/references/libraries/${lib}/items`, {
    csl: { type: 'book', title: 'The northern coast', author: [{ family: 'Brown' }], issued: { 'date-parts': [[2017]] } },
  })
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Coast' })
  await signIn(page, who, password)
  await signedIn(page)
  const ed = await openDoc(page, doc.id)
  await page.keyboard.type('Shorelines change ')
  await tabButton(ed, 'Insert citation')
  const p = await panel(page)
  const locale = '**/csl/locales/locales-en-US.xml'
  await page.route(locale, r => r.fulfill({ status: 503, body: 'Try again' }), { times: 1 })
  await p.getByRole('button', { name: /^Insert: The northern coast/ }).click()
  await expect(p.getByRole('alert')).toContainText('Citation saved. Use Citations → Refresh', { timeout: 30_000 })
  const retry = page.waitForResponse(r => r.url().endsWith('/csl/locales/locales-en-US.xml') && r.ok())
  await tabButton(ed, 'Refresh')
  await retry
  await expect(p.getByRole('alert')).toBeHidden({ timeout: 30_000 })
  await expect(p.locator('.doc-item')).toHaveCount(1)
  await expect(p.locator('.doc-item')).toContainText('(1)')
  await save(page, ed)
  expect(await until(async () => {
    const after = fields(part(await api.bytes('/Coast.docx'), 'word/document.xml'))
    return after.length === 1 && after[0].result === '(1)' && after[0].instr.includes('The northern coast')
  })).toBe(true)
  await api.ctx.dispose()
})

test('refresh a document of 100 citations', async ({ page, baseURL }, info) => {
  const who = unique(info, 'ro100')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const node = await api.put('/Hundred.docx', readFileSync(fixture('zotero-100.docx')))
  await signIn(page, who, password)
  await signedIn(page)
  const ed = await openDoc(page, node.id)
  await tabButton(ed, 'Citation list')
  const p = await panel(page)
  await expect(p.locator('.doc-item')).toHaveCount(101, { timeout: 30_000 })
  const t0 = Date.now()
  await p.getByRole('button', { name: 'Refresh' }).click()
  await expect(p.getByText(/Citations (updated|are up to date)/)).toBeVisible({ timeout: 120_000 })
  const ms = Date.now() - t0
  info.annotations.push({ type: 'speed', description: `refresh 100 citations: ${ms} ms` })
  console.log(`[references] refresh of 100 citations: ${ms} ms`)
  expect(ms).toBeLessThan(15_000)
})

test('an .odt says its citations stay plain text', async ({ page, baseURL }, info) => {
  const who = unique(info, 'roo')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const doc = await api.put('/Draft.odt', readFileSync(fixture('blank.odt')))
  await signIn(page, who, password)
  await signedIn(page)
  const ed = await openDoc(page, doc.id)
  await tabButton(ed, 'Insert citation')
  const p = await panel(page)
  await expect(p.getByText('Citations in .odt documents are saved as plain text')).toBeVisible()
  await shot(page, info, 'references-office-odt')
})

test('the Zotero tab, kept beside References, asks for the key in Settings when none is set', async ({ page, baseURL }, info) => {
  const who = unique(info, 'rozk')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Zotero side' })
  await signIn(page, who, password)
  await signedIn(page)
  const ed = await openDoc(page, doc.id)
  await ed.locator('.ribtab', { hasText: /^\s*Plugins\s*$/ }).click()
  await ed.locator('.btn-slot:visible').filter({ hasText: /^\s*Zotero\s*$/ }).first().click()
  let z: Frame | undefined
  await expect.poll(() => {
    z = page.frames().find((x) => x.url().includes('/zotero/index.html'))
    return !!z
  }, { timeout: 30_000 }).toBe(true)
  await expect(z!.getByText('Set your Zotero API key in Hearth: Settings, Office.')).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'references-office-zotero')
})
