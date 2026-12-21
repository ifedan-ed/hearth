// The citing workflow on a running Hearth, as a researcher writes a paper
// (the go-live check's References walk, desktop only: the Office toolbar
// is the desktop editor's). With the first temporary account
// (web/golive.config.ts):
//
// 1. References: a RIS file imported, a collection made, a paper filed in
//    it, a duplicate found.
// 2. The Copilot saves a PubMed paper into the collection, on Confirm.
// 3. Office, the Citations tab: the libraries and collections browsed;
//    the search box's label and options menu (where, which fields); a
//    work's details card; a PubMed search with its abstract in the card
//    and a paper saved into the collection; one citation from the collection, then three works in
//    one citation; a citation edited (a work added, one taken out); the
//    bibliography; APA, then Vancouver again; the saved .docx checked
//    (the bibliography one field over a paragraph per work, with the
//    style's hanging indent).
//
// 4. A Word/Zotero-format .docx fixture (its bibliography five paragraphs,
//    web/e2e/fixtures/references/zotero-word.docx): Refresh, APA,
//    Vancouver again, saved and reopened, the bibliography one whole field
//    over a paragraph per work every time.
//
// Every step leaves a screenshot golive-refs-*.png to be looked at.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { inflateRawSync } from 'node:zlib'
import { expect, request, test, type Frame, type Page, type TestInfo } from '@playwright/test'
import { api, nav, sendChat, shot as save, signIn, signedIn } from '../e2e/helpers'
import { dismiss, editor, loaded, until, zipPart } from '../e2e/office-helpers'

const A = process.env.GOLIVE_A!
const PW = process.env.GOLIVE_PASSWORD!
const shot = (page: Page, info: TestInfo, name: string) => save(page, info, `golive-refs-${name}`)
const run = Date.now().toString(36).slice(-5)

test.skip(({ isMobile }) => isMobile, 'the Office toolbar tab is the desktop editor\'s')

// session is an API session of the account, with its CSRF token.
async function session() {
  const base = process.env.E2E_BASE_URL!
  const ctx = await request.newContext({ baseURL: base, extraHTTPHeaders: { Origin: base } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: A, password: PW } })).json()).csrf as string
  const call = async (method: string, path: string, data?: unknown) => {
    const r = await ctx.fetch('/api/v1' + path, { method, data, headers: { 'X-CSRF-Token': csrf } })
    expect(r.status(), `${method} ${path}: ${await r.text()}`).toBeLessThan(300)
    return r.status() === 204 ? null : r.json()
  }
  const bytes = async (path: string) => (await ctx.get('/api/v1/files/content?path=' + encodeURIComponent(path))).body()
  const put = async (path: string, data: Buffer) => {
    const r = await ctx.put('/api/v1/files/content?path=' + encodeURIComponent(path), { data, headers: { 'X-CSRF-Token': csrf } })
    expect(r.status(), `PUT ${path}: ${await r.text()}`).toBeLessThan(300)
    return r.json() as Promise<{ id: number }>
  }
  return { ctx, call, bytes, put }
}

// docxText is the text of a .docx's body, and its fields' results in order.
function docx(b: Buffer): { text: string; fields: string[] } {
  // The zip's document.xml, found by its local header (no unzip on the runner).
  const name = Buffer.from('word/document.xml')
  let at = 0
  for (;;) {
    at = b.indexOf(Buffer.from([0x50, 0x4b, 0x03, 0x04]), at)
    if (at < 0) return { text: '', fields: [] }
    const nlen = b.readUInt16LE(at + 26), xlen = b.readUInt16LE(at + 28), size = b.readUInt32LE(at + 18), method = b.readUInt16LE(at + 8)
    if (b.subarray(at + 30, at + 30 + nlen).equals(name)) {
      const raw = b.subarray(at + 30 + nlen + xlen, at + 30 + nlen + xlen + size)
      const xml = (method === 8 ? inflateRawSync(raw) : raw).toString()
      const fields: string[] = []
      let cur: string | null = null
      let inResult = false
      for (const m of xml.matchAll(/<w:fldChar w:fldCharType="(begin|separate|end)"\s*\/>|<w:t[^>]*>([^<]*)<\/w:t>/g)) {
        if (m[1] === 'begin') { cur = ''; inResult = false } else if (m[1] === 'separate') inResult = true
        else if (m[1] === 'end') { if (cur !== null) fields.push(cur); cur = null } else if (cur !== null && inResult) cur += m[2]
      }
      return { text: [...xml.matchAll(/<w:t[^>]*>([^<]*)<\/w:t>/g)].map((x) => x[1]).join(''), fields }
    }
    at += 4
  }
}

// bibParagraphs is the saved bibliography as Word and Zotero write it: the
// paragraphs from the one holding its field's begin to the one holding its
// end, each with its text and its w:ind; null when the bibliography is not
// a whole field (its begin, separator or end missing).
function bibParagraphs(b: Buffer): { text: string; ind: string }[] | null {
  const paras = zipPart(b, 'word/document.xml').split('</w:p>')
  const at = paras.findIndex((p) => p.includes('ZOTERO_BIBL'))
  if (at < 0 || !/fldCharType="begin"[\s\S]*ZOTERO_BIBL[\s\S]*fldCharType="separate"/.test(paras[at])) return null
  const out: { text: string; ind: string }[] = []
  for (let i = at; i < paras.length; i++) {
    const p = i === at ? paras[i].slice(paras[i].indexOf('fldCharType="separate"')) : paras[i]
    out.push({ text: [...p.matchAll(/<w:t[^>]*>([^<]*)<\/w:t>/g)].map((m) => m[1]).join(''), ind: /<w:ind [^>]*\/>/.exec(paras[i])?.[0] ?? '' })
    if (p.includes('fldCharType="end"')) return out
  }
  return null
}

async function panel(page: Page): Promise<Frame> {
  let f: Frame | undefined
  await expect.poll(() => (f = page.frames().find((x) => x.url().includes('/hearth-references/panel.html'))) !== undefined, { timeout: 30_000 }).toBe(true)
  return f!
}

async function tabButton(ed: Frame, name: string) {
  const tab = ed.locator('.ribtab', { hasText: /^\s*Citations\s*$/ })
  await expect(tab).toBeVisible({ timeout: 30_000 })
  await tab.click()
  const words = new RegExp('^\\s*' + name.split(' ').join('\\s*') + '\\s*$')
  await ed.locator('.btn-slot:visible').filter({ hasText: words }).first().click()
}

async function saveDoc(page: Page, ed: Frame) {
  const box = (await page.locator('.office-frame').boundingBox())!
  await page.mouse.click(box.x + box.width * 0.4, box.y + box.height * 0.8)
  await page.keyboard.press('Control+End')
  await expect(ed.getByText('All changes saved')).toBeVisible({ timeout: 30_000 }).catch(() => {})
  await page.waitForTimeout(1000)
  await page.keyboard.press('Control+s')
}

test('References: RIS, a collection, duplicates; the Copilot saves into the collection', async ({ page }, info) => {
  test.setTimeout(900_000)
  page.on('pageerror', (e) => console.log(`pageerror: ${e.message}`))
  const s = await session()
  const lib = ((await s.call('GET', '/references/libraries')).libraries as { id: number; team?: number }[]).find((l) => !l.team)!.id
  const collName = `Echo ${run}`

  // 1. References: a RIS file, a collection, a paper filed in it, a duplicate.
  await signIn(page, A, PW)
  await signedIn(page)
  await page.goto(`/references/${lib}`)
  await (await nav(page, 'References')).getByRole('button', { name: 'Import' }).click()
  const d = page.getByRole('dialog', { name: 'Add references' })
  await d.locator('input[type=file]').setInputFiles(fileURLToPath(new URL('../e2e/fixtures/references/sample.ris', import.meta.url)))
  await expect(d.getByText(/3 references added|were already in the library/)).toBeVisible({ timeout: 60_000 })
  await shot(page, info, '1-ris-imported')
  await d.getByRole('button', { name: 'Done' }).click()
  const coll = (await s.call('POST', `/references/libraries/${lib}/collections`, { name: collName })).id as number
  await page.goto(`/references/${lib}/c/${coll}`)
  await expect(page.getByRole('heading', { level: 1, name: collName })).toBeVisible()
  // Five works to cite, filed in the collection; one entered twice.
  const ids: number[] = []
  void ids
  for (const [family, year] of [['Alpha', 2011], ['Bravo', 2012], ['Charlie', 2013], ['Delta', 2014], ['Echo', 2015]] as const) {
    ids.push((await s.call('POST', `/references/libraries/${lib}/items`, { collection: coll, csl: { type: 'article-journal', title: `Valve study ${run} by ${family}`,
      author: [{ family: `${family}${run}`, given: 'A' }], issued: { 'date-parts': [[year]] }, 'container-title': 'J Test' } })).id)
  }
  await s.call('POST', `/references/libraries/${lib}/items`, { csl: { type: 'article-journal', title: `Valve study ${run} by Alpha`,
    author: [{ family: `Alpha${run}`, given: 'A' }], issued: { 'date-parts': [[2011]] }, 'container-title': 'J Test' } })
  await page.goto(`/references/${lib}/duplicates`)
  await expect(page.getByText(`Valve study ${run} by Alpha`).first()).toBeVisible({ timeout: 30_000 })
  await shot(page, info, '1-duplicates')

  // 2. The Copilot saves a PubMed paper into the collection.
  await page.goto('/files/all')
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  const cp = page.getByRole('complementary', { name: 'Copilot' })
  await cp.getByRole('textbox', { name: 'Ask the Copilot' }).fill(`Save PMID 31194879 to my References collection "${collName}".`)
  await sendChat(page, cp.locator('.cp-composer'))
  const card = cp.getByRole('group', { name: new RegExp(`Save 1 paper to.*${collName}`) })
  await expect(card).toBeVisible({ timeout: 120_000 })
  await shot(page, info, '2-copilot-card')
  await card.getByRole('button', { name: 'Confirm' }).click()
  await expect(card.getByText('Done', { exact: true })).toBeVisible({ timeout: 60_000 })
  await shot(page, info, '2-copilot-saved')
  const inColl = (await s.call('GET', `/references/libraries/${lib}/items?collections=${coll}`)).items as { pmid?: string }[]
  expect(inColl.some((r) => r.pmid === '31194879')).toBe(true)

  await s.ctx.dispose()
})

test('Office: browse, PubMed with its abstract and Save to, one and several citations, an edit, APA and Vancouver', async ({ page }, info) => {
  test.setTimeout(900_000)
  page.on('pageerror', (e) => console.log(`pageerror: ${e.message}`))
  const s = await session()
  const lib = ((await s.call('GET', '/references/libraries')).libraries as { id: number; team?: number }[]).find((l) => !l.team)!.id
  const collName = `Cite ${run}`
  const coll = (await s.call('POST', `/references/libraries/${lib}/collections`, { name: collName })).id as number
  for (const [family, year] of [['Alpha', 2011], ['Bravo', 2012], ['Charlie', 2013], ['Delta', 2014], ['Echo', 2015]] as const) {
    await s.call('POST', `/references/libraries/${lib}/items`, { collection: coll, csl: { type: 'article-journal', title: `Valve study ${run} by ${family}`,
      author: [{ family: `${family}${run}`, given: 'A' }], issued: { 'date-parts': [[year]] }, 'container-title': 'J Test' } })
  }
  await signIn(page, A, PW)
  await signedIn(page)

  // 3. Office.
  const name = `Paper ${run}.docx`
  const doc = await s.call('POST', '/office/new', { folder: '/', kind: 'document', name: name.replace(/\.docx$/, '') })
  await page.goto('/office/' + doc.id)
  await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  await page.keyboard.type('Screening finds early disease ')
  await tabButton(ed, 'Insert citation')
  const p = await panel(page)
  const places = p.getByRole('navigation', { name: 'Libraries and collections' })
  await expect(places.getByRole('button', { name: /^My library/ })).toBeVisible({ timeout: 30_000 })
  await shot(page, info, '3-browse')
  await places.getByRole('button', { name: new RegExp('^' + collName) }).click()
  const rowOf = (who: string) => p.locator('#listing .result', { hasText: `by ${who}` })
  await expect(rowOf('Alpha')).toBeVisible({ timeout: 30_000 })
  await shot(page, info, '3-collection')

  // The search box says what it searches; its menu searches every
  // library, in every field, and PubMed or not.
  const box = p.locator('#search')
  await expect(box).toHaveAttribute('placeholder', `Search ${collName}`)
  // A saved PubMed hit can itself contain the words "In your library".
  const libraryResults = p.locator('.group').filter({ has: p.getByRole('heading', { name: 'In your library', exact: true }) })
  await box.fill(`by Bravo`)
  await expect(libraryResults.locator('.result', { hasText: 'by Bravo' })).toBeVisible({ timeout: 30_000 })
  await p.getByRole('button', { name: 'Search options' }).click()
  await shot(page, info, '3-search-menu')
  await p.getByRole('menuitemradio', { name: 'All libraries' }).click()
  await expect(box).toHaveAttribute('placeholder', 'Search all libraries')
  await p.getByRole('button', { name: 'Search options' }).click()
  await p.getByRole('menuitemradio', { name: 'Title, Creator, Year' }).click()
  // Title, Creator, Year finds a work by its first author and year; the
  // journal's name (J Test) only in All Fields.
  await box.fill(`Alpha${run} 2011`)
  // (the first test made works of the same names: any of them)
  await expect(libraryResults.locator('.result', { hasText: 'by Alpha' }).first()).toBeVisible({ timeout: 30_000 })
  await box.fill(`"J Test" Bravo${run}`)
  await expect(libraryResults.getByText('No matches')).toBeVisible({ timeout: 30_000 })
  await p.getByRole('button', { name: 'Search options' }).click()
  await p.getByRole('menuitemradio', { name: 'All Fields' }).click()
  await expect(libraryResults.locator('.result', { hasText: 'by Bravo' }).first()).toBeVisible({ timeout: 30_000 })
  await shot(page, info, '3-search-all-fields')
  // A work's details: every author, the journal, the abstract; Esc
  // closes the card and leaves the panel open.
  await libraryResults.locator('.result', { hasText: 'by Bravo' }).first().locator('.title').click()
  const card = p.getByRole('dialog')
  await expect(card.locator('#details-authors')).toContainText(`Bravo${run}`, { timeout: 30_000 })
  await expect(card.locator('#details-where')).toContainText('J Test')
  await shot(page, info, '3-details-record')
  await page.keyboard.press('Escape')
  await expect(card).toBeHidden()
  await expect(box).toBeVisible()

  // PubMed: the details card with the abstract, Save into the collection.
  await box.fill('')
  await places.getByRole('button', { name: new RegExp('^' + collName) }).click()
  await box.fill('GenBank[ti] AND 2013[dp] AND Nucleic Acids Res[ta]')
  const pubmed = p.locator('.group').filter({ has: p.getByRole('heading', { name: 'PubMed', exact: true }) })
  const paper = pubmed.locator('.result', { hasText: /GenBank/ }).first()
  await expect(paper).toBeVisible({ timeout: 60_000 })
  await paper.locator('.title').click()
  await expect(card.locator('#details-abstract')).toContainText(/GenBank/, { timeout: 30_000 })
  await expect(card.getByRole('link', { name: /^PMID / })).toHaveAttribute('href', /pubmed\.ncbi\.nlm\.nih\.gov/)
  await shot(page, info, '3-abstract')
  // A press outside the card closes it.
  await p.locator('#details-scrim').click({ position: { x: 5, y: 5 } })
  await expect(card).toBeHidden()
  await expect(pubmed.getByLabel('Save PubMed papers to').locator('option:checked')).toHaveText(`My library / ${collName}`)
  await paper.getByRole('button', { name: new RegExp(`^Save to My library / ${collName}: `) }).click()
  await expect(p.getByRole('status')).toHaveText(`Saved to ${collName}`, { timeout: 60_000 })
  await expect(paper.getByRole('button', { name: new RegExp(`^Saved to My library / ${collName}: `) })).toHaveText('Saved')
  await shot(page, info, '3-pubmed-saved')
  expect(((await s.call('GET', `/references/libraries/${lib}/items?collections=${coll}`)).items as { title: string }[]).some((r) => /GenBank/.test(r.title))).toBe(true)
  await box.fill('')

  // One citation, then three works in one.
  await rowOf('Alpha').getByRole('button', { name: /^Insert/ }).click()
  await expect(p.getByText('Citation inserted')).toBeVisible({ timeout: 30_000 })
  await expect(p.getByText('Citation inserted')).toBeHidden({ timeout: 10_000 })
  await page.keyboard.type(' and in three more ')
  for (const w of ['Bravo', 'Charlie', 'Delta']) await rowOf(w).getByRole('button', { name: /^Add to the citation/ }).click()
  await shot(page, info, '3-three-gathered')
  await p.getByRole('button', { name: 'Insert 3 together' }).click()
  await expect(p.getByText('Citation inserted')).toBeVisible({ timeout: 30_000 })
  await tabButton(ed, 'Bibliography')
  await shot(page, info, '3-bibliography')
  await saveDoc(page, ed)
  let got = { text: '', fields: [] as string[] }
  expect(await until(async () => { got = docx(await s.bytes('/' + name)); return got.fields.length === 3 }, 60_000)).toBe(true)
  expect(got.fields[0]).toBe('(1)')
  expect(got.fields[1]).toMatch(/^\(2[–-]4\)$/)
  // The bibliography is one field over a paragraph per work, each with
  // Vancouver's hanging indent (a field of three paragraphs or more lost
  // its begin in engines before 2026-12-14).
  const bib = bibParagraphs(await s.bytes('/' + name))
  expect(bib, 'the bibliography is a whole field').not.toBeNull()
  expect(bib!.map((p) => p.text.replace(/^(\d+)\..*$/, '$1'))).toEqual(['1', '2', '3', '4'])
  for (const p of bib!) expect(p.ind).toMatch(/w:hanging="\d+"/)

  // Edit the first: Echo in, Alpha out; the numbers and the list follow.
  await tabButton(ed, 'Citation list')
  await p.getByRole('button', { name: /^Edit citation \(1\)/ }).click()
  await expect(p.locator('#cluster-title')).toHaveText('Edit citation: 1 work', { timeout: 30_000 })
  await rowOf('Echo').getByRole('button', { name: /^Add to the citation/ }).click()
  await p.locator('.picked', { hasText: 'by Alpha' }).getByRole('button', { name: 'Remove from the citation' }).click()
  await shot(page, info, '3-editing')
  await p.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(p.getByRole('status')).toHaveText('Citation saved', { timeout: 30_000 })
  await saveDoc(page, ed)
  expect(await until(async () => { got = docx(await s.bytes('/' + name)); return got.fields.length === 3 && got.fields[2].includes(`Echo${run}`) && !got.fields[2].includes(`Alpha${run}`) }, 60_000)).toBe(true)

  // APA, then Vancouver again.
  await tabButton(ed, 'Style')
  await p.getByLabel('Find a style').fill('APA')
  await p.getByRole('radio', { name: /APA Style 7th/ }).check()
  await expect(p.getByText('Style applied')).toBeVisible({ timeout: 60_000 })
  await saveDoc(page, ed)
  expect(await until(async () => { got = docx(await s.bytes('/' + name)); return got.fields.length === 3 && new RegExp(`Echo${run}.*2015`).test(got.fields[0]) }, 60_000)).toBe(true)
  await shot(page, info, '3-apa')
  const apa = bibParagraphs(await s.bytes('/' + name))
  expect(apa, 'the APA bibliography is a whole field').not.toBeNull()
  expect(apa!.length).toBe(4)
  for (const p of apa!) expect(p.ind).toMatch(/w:hanging="720"/)
  await p.getByLabel('Find a style').fill('Vancouver')
  await p.getByRole('radio', { name: /^NLM\/Vancouver: .* \(citation-sequence\)/ }).check()
  await expect(p.getByText('Style applied')).toBeVisible({ timeout: 60_000 })
  await tabButton(ed, 'Refresh')
  await saveDoc(page, ed)
  expect(await until(async () => { got = docx(await s.bytes('/' + name)); return got.fields.length === 3 && got.fields[0] === '(1)' }, 60_000)).toBe(true)
  await shot(page, info, '3-vancouver')
  expect(bibParagraphs(await s.bytes('/' + name))?.length, 'Vancouver again: a whole field, a paragraph per work').toBe(4)
  console.log('fields:', JSON.stringify(got.fields).slice(0, 600))

  // Leave nothing of the run: the document goes; the account is deleted after.
  await s.ctx.dispose()
  void api; void readFileSync
})

test('Office: a Word/Zotero-format .docx fixture, refreshed, APA and Vancouver, saved and reopened', async ({ page }, info) => {
  test.setTimeout(900_000)
  page.on('pageerror', (e) => console.log(`pageerror: ${e.message}`))
  const s = await session()
  const name = `From Word ${run}.docx`
  const node = await s.put('/' + name, readFileSync(fileURLToPath(new URL('../e2e/fixtures/references/zotero-word.docx', import.meta.url))))
  await signIn(page, A, PW)
  await signedIn(page)
  const open = async () => {
    await page.goto('/office/' + node.id)
    await loaded(page)
    const ed = await editor(page)
    await dismiss(page)
    return ed
  }
  // whole waits for the saved file to hold the bibliography as one field
  // of five paragraphs passing check, and returns them.
  const whole = async (check: (b: { text: string; ind: string }[]) => boolean) => {
    let bib: { text: string; ind: string }[] | null = null
    const ok = await until(async () => { bib = bibParagraphs(await s.bytes('/' + name)); return bib !== null && bib.length === 5 && check(bib) }, 60_000)
    console.log('bibliography:', JSON.stringify(bib).slice(0, 400))
    expect(ok, 'the bibliography is one field over five paragraphs').toBe(true)
    return bib!
  }
  let ed = await open()
  await tabButton(ed, 'Citation list')
  const p = await panel(page)
  await expect(p.locator('.doc-item')).toHaveCount(4, { timeout: 30_000 })
  await p.getByRole('button', { name: 'Refresh' }).click()
  await expect(p.getByText(/Citations (updated|are up to date)/)).toBeVisible({ timeout: 60_000 })
  await saveDoc(page, ed)
  await whole((b) => b.every((x) => /w:hanging="\d+"/.test(x.ind)))
  await shot(page, info, '4-word-refreshed')
  await tabButton(ed, 'Style')
  await expect(p.getByLabel('Find a style')).toBeVisible({ timeout: 30_000 })
  await p.getByLabel('Find a style').fill('APA')
  await p.getByRole('radio', { name: /APA Style 7th/ }).check()
  await expect(p.getByText('Style applied')).toBeVisible({ timeout: 60_000 })
  await saveDoc(page, ed)
  await whole((b) => /Adeyemi, T\./.test(b[0].text) && b.every((x) => /w:hanging="720"/.test(x.ind)))
  await shot(page, info, '4-word-apa')
  await p.getByLabel('Find a style').fill('Vancouver')
  await p.getByRole('radio', { name: /^NLM\/Vancouver: .* \(citation-sequence\)/ }).check()
  await expect(p.getByText('Style applied')).toBeVisible({ timeout: 60_000 })
  await saveDoc(page, ed)
  await whole((b) => /^1\./.test(b[0].text))
  await shot(page, info, '4-word-vancouver')
  // Reopen without Refresh. Check all three original citation identities,
  // the single bibliography and the marks the panel reads from the editor.
  await page.goto('/files/all')
  ed = await open()
  await expect.poll(() => ed.evaluate(() => {
    const { editor } = window as unknown as { editor: { pluginMethod_GetAllAddinFields: () => { Value: string }[] } }
    return editor.pluginMethod_GetAllAddinFields().map(({ Value }) =>
      Value.startsWith('ZOTERO_ITEM CSL_CITATION ') ? JSON.parse(Value.slice(Value.indexOf('{'))).citationID : Value.split(' ')[0])
  }), { timeout: 30_000 }).toEqual(['Ab1', 'Kq2', 'Zz9', 'ZOTERO_BIBL'])
  await tabButton(ed, 'Citation list')
  const reopened = await panel(page)
  await expect(reopened.locator('.doc-item .mark')).toHaveText(['(1)', '(2)', /^\(3[–-]5\)$/, 'Bibliography'], { timeout: 30_000 })
  await shot(page, info, '4-word-reopened')
  await s.ctx.dispose()
})
