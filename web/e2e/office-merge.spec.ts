// Mail merge and Compare with files from Hearth, against the real engine:
// the list is chosen in Hearth's picker, its first row names the fields,
// and the merged letters are saved as one file beside the letter; Compare
// shows the other document's differences as tracked changes. Skipped
// without the engine (E2E_OFFICE_URL). Which files may be used, and by
// whom: internal/httpapi officesource_test.go.
import { mkdirSync, writeFileSync } from 'node:fs'
import { expect, test, type Frame, type Page, type TestInfo } from '@playwright/test'
import { makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { dismiss, docText, editor, loaded, session, until, withParts, zip, zipPart } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
test.setTimeout(300_000)
test.use({ actionTimeout: 20_000 })

let bad: string[] = []
test.beforeEach(({ page }) => { bad = watchPolicy(page) })
test.afterEach(() => expect(bad, 'no policy violations on Hearth\'s pages').toEqual([]))

const FIRST = ['Ann', 'Ben', 'Cleo', 'Dan', 'Eve', 'Finn', 'Gia', 'Hal'], LAST = ['Moss', 'Núñez', 'O\'Hara', 'Price', 'Quinn']
const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December']
// Forty people, each with a visit five days after the last one's.
const people = Array.from({ length: 40 }, (_, i) => person(FIRST[i % 8], LAST[Math.floor(i / 8)], i))
function person(first: string, last: string, i: number) {
  const d = new Date(Date.UTC(2027, 0, 4 + i * 5))
  return { first, last, serial: Math.round(d.getTime() / 86_400_000) + 25569,
    iso: d.toISOString().slice(0, 10), visit: `${d.getUTCDate()} ${MONTHS[d.getUTCMonth()]} ${d.getUTCFullYear()}` }
}
// The most letters one file holds (the editor's maxRecords).
const MOST = 500
const HEAD = ['First name', 'Last name', 'Visit']
const letterTo = (p: (typeof people)[number]) => `Dear ${p.first} ${p.last}, your visit is on ${p.visit}.`
const xml = (s: string) => '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' + s
const part = (name: string, s: string) => ({ name, data: Buffer.from(s) })

// xlsx is the list as a spreadsheet, its visits real dates shown in words;
// null is a blank row.
function xlsx(list: (typeof people[number] | null)[] = people): Buffer {
  const MAIN = 'http://schemas.openxmlformats.org/spreadsheetml/2006/main', REL = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'
  const TYPE = 'application/vnd.openxmlformats-officedocument.spreadsheetml.', PKG = 'http://schemas.openxmlformats.org/package/2006'
  const text = (ref: string, s: string) => `<c r="${ref}" t="inlineStr"><is><t>${s}</t></is></c>`
  const rows = list.map((p, i) => !p ? `<row r="${i + 2}">${text('A' + (i + 2), '')}</row>` : `<row r="${i + 2}">${text('A' + (i + 2), p.first)}${text('B' + (i + 2), p.last)}<c r="C${i + 2}" s="1"><v>${p.serial}</v></c></row>`)
  return zip([
    part('[Content_Types].xml', xml(`<Types xmlns="${PKG}/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="${TYPE}sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="${TYPE}worksheet+xml"/><Override PartName="/xl/styles.xml" ContentType="${TYPE}styles+xml"/></Types>`)),
    part('_rels/.rels', xml(`<Relationships xmlns="${PKG}/relationships"><Relationship Id="rId1" Type="${REL}/officeDocument" Target="xl/workbook.xml"/></Relationships>`)),
    part('xl/workbook.xml', xml(`<workbook xmlns="${MAIN}" xmlns:r="${REL}"><sheets><sheet name="Patients" sheetId="1" r:id="rId1"/></sheets></workbook>`)),
    part('xl/_rels/workbook.xml.rels', xml(`<Relationships xmlns="${PKG}/relationships"><Relationship Id="rId1" Type="${REL}/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Type="${REL}/styles" Target="styles.xml"/></Relationships>`)),
    part('xl/styles.xml', xml(`<styleSheet xmlns="${MAIN}"><numFmts count="1"><numFmt numFmtId="164" formatCode="d\\ mmmm\\ yyyy"/></numFmts><fonts count="1"><font><sz val="11"/><name val="Calibri"/></font></fonts><fills count="1"><fill><patternFill patternType="none"/></fill></fills><borders count="1"><border/></borders><cellStyleXfs count="1"><xf/></cellStyleXfs><cellXfs count="2"><xf xfId="0"/><xf numFmtId="164" xfId="0" applyNumberFormat="1"/></cellXfs></styleSheet>`)),
    part('xl/worksheets/sheet1.xml', xml(`<worksheet xmlns="${MAIN}"><sheetData><row r="1">${HEAD.map((h, i) => text('ABC'[i] + 1, h)).join('')}</row>${rows.join('')}</sheetData></worksheet>`)),
  ])
}

// ods is the same list as LibreOffice's kind.
function ods(list = people): Buffer {
  const NS = 'urn:oasis:names:tc:opendocument:xmlns:', TYPE = 'application/vnd.oasis.opendocument.spreadsheet'
  const text = (s: string) => `<table:table-cell office:value-type="string"><text:p>${s}</text:p></table:table-cell>`
  const row = (cells: string) => `<table:table-row>${cells}</table:table-row>`
  const rows = list.map((p) => row(text(p.first) + text(p.last) + `<table:table-cell table:style-name="ce1" office:value-type="date" office:date-value="${p.iso}"><text:p>${p.visit}</text:p></table:table-cell>`))
  return zip([
    part('mimetype', TYPE),
    part('META-INF/manifest.xml', xml(`<manifest:manifest xmlns:manifest="${NS}manifest:1.0" manifest:version="1.2"><manifest:file-entry manifest:full-path="/" manifest:media-type="${TYPE}"/><manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml"/></manifest:manifest>`)),
    part('content.xml', xml(`<office:document-content xmlns:office="${NS}office:1.0" xmlns:style="${NS}style:1.0" xmlns:number="${NS}datastyle:1.0" xmlns:text="${NS}text:1.0" xmlns:table="${NS}table:1.0" office:version="1.2"><office:automatic-styles><number:date-style style:name="N1"><number:day/><number:text> </number:text><number:month number:style="long" number:textual="true"/><number:text> </number:text><number:year number:style="long"/></number:date-style><style:style style:name="ce1" style:family="table-cell" style:data-style-name="N1"/></office:automatic-styles><office:body><office:spreadsheet><table:table table:name="Patients">${row(HEAD.map(text).join(''))}${rows.join('')}</table:table></office:spreadsheet></office:body></office:document-content>`)),
  ])
}

const csv = (list = people) => Buffer.from([HEAD.join(','), ...list.map((p) => [p.first, p.last, p.visit].join(','))].join('\r\n'))

// says is a blank Word file with one paragraph of words in it.
const says = (blank: Buffer, words: string) =>
  withParts(blank, { 'word/document.xml': (x) => x.replace(/<w:body>/, `<w:body><w:p><w:r><w:t>${words}</w:t></w:r></w:p>`) })

const picker = (page: Page, name: string) => page.getByRole('dialog', { name })
const tab = (ed: Frame, name: string) => ed.locator('.ribtab', { hasText: new RegExp(`^\\s*${name}\\s*$`) }).click()
const menu = (ed: Frame, name: RegExp) => ed.locator('.dropdown-menu:visible li', { hasText: name })

async function open(page: Page, id: number) {
  await page.goto(`/office/${id}`)
  await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  return ed
}

// choose takes a file in Hearth's picker.
async function choose(page: Page, title: string, name: RegExp) {
  const dlg = picker(page, title)
  await dlg.getByRole('tab', { name: 'Folders' }).click()
  await dlg.getByRole('option', { name }).click()
  const button = dlg.getByRole('button', { name: 'Choose', exact: true })
  if (await button.isVisible().catch(() => false)) await button.click()
  await expect(dlg).toHaveCount(0)
}

// write puts words at the end of the document.
async function write(page: Page, words: string) {
  const box = (await page.locator('.office-frame').boundingBox())!
  await page.mouse.click(box.x + box.width * 0.4, box.y + box.height * 0.55)
  await page.keyboard.press('Control+End')
  await page.keyboard.type(words, { delay: 30 })
}

async function chooseList(page: Page, ed: Frame, name: RegExp) {
  await tab(ed, 'Collaboration')
  await ed.locator('#slot-btn-mailrecepients button').first().click()
  await menu(ed, /^\s*From Hearth\s*$/).click()
  await choose(page, 'Mail merge list', name)
  await expect(ed.locator('#mmerge-btn-ins-field')).toBeVisible({ timeout: 60_000 })
}

// writeLetter types the letter with its three fields.
async function writeLetter(page: Page, ed: Frame, info: TestInfo) {
  await ed.locator('#mmerge-btn-ins-field button').first().click()
  await shot(page, info, 'office-merge-fields')
  await expect(menu(ed, /«/)).toHaveText(HEAD.map((h) => new RegExp(`«${h}»`)))
  await page.keyboard.press('Escape')
  const field = async (name: string) => {
    await ed.locator('#mmerge-btn-ins-field button').first().click()
    await menu(ed, new RegExp(`^\\s*«${name}»\\s*$`)).click()
  }
  await write(page, 'Dear ')
  await field(HEAD[0])
  await write(page, ' ')
  await field(HEAD[1])
  await write(page, ', your visit is on ')
  await field(HEAD[2])
  await write(page, '.')
}

test('forty letters from a list in Hearth, saved as one file beside the letter', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'the desktop editor')
  const who = unique(info, 'omm'), other = unique(info, 'omo')
  await makeUser(baseURL!, who, { displayName: 'Alex Morgan' })
  await makeUser(baseURL!, other)
  const api = await session(baseURL!, who), stranger = await session(baseURL!, other)
  await api.json('POST', '/files/folder', { path: '/Recalls' })
  const list = await api.put('/Patients.xlsx', xlsx())
  await api.put('/Patients.ods', ods())
  await api.put('/Patients.csv', csv())
  await api.put('/Notes.txt', Buffer.from('words'))
  const doc = await api.json('POST', '/office/new', { folder: '/Recalls', kind: 'document', name: 'Letter' })
  await expect(stranger.json('POST', '/office/sources', { fileId: list.id, kind: 'spreadsheet' })).rejects.toThrow(/404/)
  await signIn(page, who, password)
  await signedIn(page)
  const ed = await open(page, doc.id)

  // Spreadsheets only.
  await tab(ed, 'Collaboration')
  await ed.locator('#slot-btn-mailrecepients button').first().click()
  await shot(page, info, 'office-merge-menu')
  await menu(ed, /^\s*From Hearth\s*$/).click()
  await picker(page, 'Mail merge list').getByRole('tab', { name: 'Folders' }).click()
  await expect(picker(page, 'Mail merge list').getByRole('option', { name: /Patients/ })).toHaveCount(3)
  await expect(picker(page, 'Mail merge list').getByRole('option', { name: /Notes\.txt/ })).toHaveCount(0)
  await shot(page, info, 'office-merge-picker')
  await page.keyboard.press('Escape')
  await expect(picker(page, 'Mail merge list')).toHaveCount(0)

  await chooseList(page, ed, /Patients\.xlsx/)
  await writeLetter(page, ed, info)
  await ed.locator('#mmerge-switcher-preview').click()
  await ed.locator('#mmerge-button-next button').click()
  await shot(page, info, 'office-mail-merge')

  // Word and PDF, saved in Files; no email.
  const mergeTo = ed.locator('#mmerge-combo-merge-to')
  await mergeTo.locator('button').first().click()
  await expect(mergeTo.locator('li')).toHaveText([/^\s*PDF\s*$/, /^\s*Docx\s*$/i])
  await mergeTo.locator('li', { hasText: /docx/i }).click()
  await expect(ed.locator('#mmerge-button-merge')).toBeHidden()
  const save = async (path: string) => {
    await ed.locator('#mmerge-button-portal').click()
    let got: Buffer | null = null
    expect(await until(async () => (got = await api.bytes(path).catch(() => null)) !== null, 90_000), path + ' is in Files').toBe(true)
    // As with any copy, Hearth asks for the folder; Cancel leaves it here.
    const chooser = page.getByRole('dialog', { name: `Save ${path.slice(path.lastIndexOf('/') + 1)} in` })
    await chooser.getByRole('button', { name: 'Cancel' }).click()
    await expect(chooser).toHaveCount(0)
    return got!
  }
  const docx = await save('/Recalls/Letter (merged).docx')
  const words = docText(docx)
  for (const p of people) expect(words, `${p.first} ${p.last}`).toContain(letterTo(p).replace('\'', words.includes('&apos;') ? '&apos;' : '\''))
  await shot(page, info, 'office-merge-saved')
  await page.waitForTimeout(3000)
  await mergeTo.locator('button').first().click()
  await mergeTo.locator('li', { hasText: /pdf/i }).click()
  const pdf = await save('/Recalls/Letter (merged).pdf')
  expect(pdf.subarray(0, 5).toString()).toBe('%PDF-')
  // Kept for reading in another office program.
  mkdirSync(info.outputDir, { recursive: true })
  writeFileSync(info.outputPath('merged.docx'), docx)
  writeFileSync(info.outputPath('merged.pdf'), pdf)
  await api.ctx.dispose()
  await stranger.ctx.dispose()
})

for (const kind of ['xlsx', 'ods', 'csv']) {
  test(`letters from a list as ${kind}`, async ({ page, baseURL }, info) => {
    test.skip(info.project.name !== 'desktop', 'the desktop editor')
    const who = unique(info, 'om' + kind)
    await makeUser(baseURL!, who)
    const api = await session(baseURL!, who)
    const list = [person('😀 Emo', '𠮷野', 0), ...people.slice(1)]
    await api.put(`/Patients.${kind}`, kind === 'xlsx' ? xlsx(list) : kind === 'ods' ? ods(list) : csv(list))
    const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Letter' })
    await signIn(page, who, password)
    await signedIn(page)
    const ed = await open(page, doc.id)
    await chooseList(page, ed, /Patients/)
    await writeLetter(page, ed, info)
    await ed.locator('#mmerge-combo-merge-to button').first().click()
    await ed.locator('#mmerge-combo-merge-to li', { hasText: /docx/i }).click()
    await ed.locator('#mmerge-button-portal').click()
    let words = ''
    expect(await until(async () => (words = docText(await api.bytes('/Letter (merged).docx').catch(() => Buffer.alloc(0)))) !== '', 90_000)).toBe(true)
    writeFileSync(info.outputPath('merged.docx'), await api.bytes('/Letter (merged).docx'))
    for (const p of [list[0], list[8], list[39]]) expect(words).toContain(letterTo(p))
    await api.ctx.dispose()
  })
}

// merge saves the letters of the panel's list as a Word file and gives its words.
async function merge(ed: Frame, api: Awaited<ReturnType<typeof session>>) {
  await toWord(ed)
  await ed.locator('#mmerge-button-portal').click()
  let words = ''
  expect(await until(async () => (words = docText(await api.bytes('/Letter (merged).docx').catch(() => Buffer.alloc(0)))) !== '', 120_000), 'the letters are in Files').toBe(true)
  return words
}
async function toWord(ed: Frame) {
  await ed.locator('#mmerge-combo-merge-to button').first().click()
  await ed.locator('#mmerge-combo-merge-to li', { hasText: /docx/i }).click()
}
// begin opens a new letter beside one list.
async function begin(page: Page, baseURL: string, info: TestInfo, name: string, list: Buffer) {
  const who = unique(info, 'omn')
  await makeUser(baseURL, who)
  const api = await session(baseURL, who)
  await api.put(`/${name}`, list)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Letter' })
  await signIn(page, who, password)
  await signedIn(page)
  const ed = await open(page, doc.id)
  await chooseList(page, ed, /Patients/)
  return { api, ed }
}
const letters = (words: string) => words.match(/Dear /g)?.length ?? 0

test('250 people and a blank row: a letter for each person, and From past To is said', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'the desktop editor')
  const many = Array.from({ length: 250 }, (_, i) => person(FIRST[i % 8], 'Moss' + i, i % 40))
  const { api, ed } = await begin(page, baseURL!, info, 'Patients.xlsx', xlsx([...many.slice(0, 10), null, ...many.slice(10)]))
  await writeLetter(page, ed, info)
  // Soft, so that each fault shows by itself.
  const words = await merge(ed, api)
  expect.soft(many.filter((p) => !words.includes(letterTo(p))).length, 'people without a letter').toBe(0)
  expect.soft(words, 'a letter to nobody').not.toContain('Dear  ,')
  expect.soft(letters(words)).toBe(250)
  await page.getByRole('dialog', { name: 'Save Letter (merged).docx in' }).getByRole('button', { name: 'Cancel' }).click()
  await expect(ed.locator('.asc-loadmask:visible')).toHaveCount(0)

  await ed.locator('#mmerge-radio-from-to').click()
  const to = ed.locator('#mmerge-field-to input'), from = ed.locator('#mmerge-field-from input')
  await expect.soft(to).toHaveValue('250')
  await from.fill('200')
  await from.press('Tab')
  await to.fill('150')
  await to.press('Tab')
  await ed.locator('#mmerge-button-portal').click()
  await expect(ed.locator('.asc-window.alert:visible')).toContainText('"From" value must be less than "To" value')
  await shot(page, info, 'office-merge-from-to')
  await api.ctx.dispose()
})

test('a list longer than one file holds is told before anything is saved', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'the desktop editor')
  const list = [HEAD.join(','), ...Array.from({ length: MOST + 1 }, (_, i) => `Ann,Moss${i},soon`)].join('\n')
  const { api, ed } = await begin(page, baseURL!, info, 'Patients.csv', Buffer.from(list))
  await toWord(ed)
  await ed.locator('#mmerge-button-portal').click()
  await expect(ed.locator('.asc-window.alert:visible')).toContainText(`You chose ${MOST + 1} people, and one file holds letters for ${MOST} at most. Nothing was saved. Choose From 1 To ${MOST} and save, then go on from ${MOST + 1}.`)
  await shot(page, info, 'office-merge-too-many')
  await page.waitForTimeout(5000)
  await expect(api.bytes('/Letter (merged).docx')).rejects.toThrow()
  await api.ctx.dispose()
})

for (const [name, mark] of [['semicolons', ';'], ['tabs', '\t']]) {
  test(`letters from a .csv with ${name}`, async ({ page, baseURL }, info) => {
    test.skip(info.project.name !== 'desktop', 'the desktop editor')
    const list = [HEAD.join(mark), ...people.slice(0, 5).map((p) => [p.first, p.last, p.visit].join(mark))].join('\r\n')
    const { api, ed } = await begin(page, baseURL!, info, 'Patients.csv', Buffer.from(list))
    await writeLetter(page, ed, info)
    const words = await merge(ed, api)
    for (const p of people.slice(0, 5)) expect(words).toContain(letterTo(p))
    expect(letters(words)).toBe(5)
    await api.ctx.dispose()
  })
}

// drop takes the editor's own connection to the engine away for five seconds.
const drop = (ed: Frame) => ed.evaluate(() => {
  const socket = (window as any).editor.CoAuthoringApi._CoAuthoringApi.socketio
  socket.io.reconnectionDelay(5000)
  socket.io.reconnectionDelayMax(5000)
  socket.io.engine.close()
})
const cover = (ed: Frame) => ed.locator('.asc-loadmask:visible')

test('the connection drops as merged letters are saved: they are in Files and the cover goes', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'the desktop editor')
  const { api, ed } = await begin(page, baseURL!, info, 'Patients.csv', csv())
  await writeLetter(page, ed, info)
  await toWord(ed)
  await ed.locator('#mmerge-button-portal').click()
  await drop(ed)
  expect(await until(async () => (await api.bytes('/Letter (merged).docx').catch(() => null)) !== null, 60_000), 'the letters are in Files').toBe(true)
  await expect(cover(ed)).toHaveCount(0, { timeout: 30_000 })
  await api.ctx.dispose()
})

for (const when of ['before', 'after']) {
  test(`the connection drops just ${when} OK in Save Copy as: the copy is in Files and the cover goes`, async ({ page, baseURL }, info) => {
    test.skip(info.project.name !== 'desktop', 'the desktop editor')
    const who = unique(info, 'omd' + when[0])
    await makeUser(baseURL!, who)
    const api = await session(baseURL!, who)
    const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Report' })
    await signIn(page, who, password)
    await signedIn(page)
    const ed = await open(page, doc.id)
    await write(page, 'Some words')
    await tab(ed, 'File')
    await ed.locator('#fm-btn-save-copy').click()
    await ed.locator('.btn-doc-format[format-ext=".odt"]:visible').first().click()
    const ask = ed.locator('.asc-window:visible').last()
    await ask.locator('input[type=text]').first().fill('Copy')
    if (when === 'before') await drop(ed)
    await ask.getByRole('button', { name: 'OK' }).click()
    if (when === 'after') await drop(ed)
    expect(await until(async () => (await api.bytes('/Copy.odt').catch(() => null)) !== null, 60_000), 'the copy is in Files').toBe(true)
    await expect(cover(ed)).toHaveCount(0, { timeout: 30_000 })
    await api.ctx.dispose()
  })
}

test('another document from Hearth compared, as tracked changes', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'the desktop editor')
  const who = unique(info, 'omc')
  await makeUser(baseURL!, who, { displayName: 'Alex Morgan' })
  const api = await session(baseURL!, who)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Policy' })
  const blank = await api.bytes('/Policy.docx')
  await api.put('/Policy.docx', says(blank, 'Visitors sign in at the front desk before noon.'))
  await api.put('/Policy 2026.docx', says(blank, 'Visitors sign in at the side entrance before noon.'))
  await signIn(page, who, password)
  await signedIn(page)
  const ed = await open(page, doc.id)
  await tab(ed, 'Collaboration')
  await ed.locator('#slot-btn-compare button').last().click()
  await shot(page, info, 'office-merge-compare-menu')
  await menu(ed, /^\s*Document from Hearth\s*$/).click()
  await choose(page, 'Compare with', /Policy 2026/)
  let xml = ''
  expect(await until(async () => {
    await page.keyboard.press('Control+s')
    xml = zipPart(await api.bytes('/Policy.docx'), 'word/document.xml')
    return xml.includes('<w:ins ')
  }, 90_000), 'the changes in the saved file').toBe(true)
  const inside = (tag: string) => [...xml.matchAll(new RegExp(`<w:${tag} [^>]*>.*?</w:${tag}>`, 'gs'))].map((m) => m[0].replace(/<[^>]+>/g, '')).join(' ')
  expect(inside('del')).toMatch(/front|desk/)
  expect(inside('ins')).toMatch(/side|entrance/)
  await shot(page, info, 'office-merge-compared')
  await api.ctx.dispose()
})

test('Combine and Text from file take a document from Hearth', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'the desktop editor')
  const who = unique(info, 'omt')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Policy' })
  const blank = await api.bytes('/Policy.docx')
  await api.put('/Policy.docx', says(blank, 'Visitors sign in at the front desk.'))
  await api.put('/From Kim.docx', says(blank, 'Visitors sign in at the side entrance.'))
  await api.put('/Hours.docx', says(blank, 'Open from eight to five.'))
  await signIn(page, who, password)
  await signedIn(page)
  const ed = await open(page, doc.id)
  const saved = async (want: RegExp) => expect(await until(async () => {
    await page.keyboard.press('Control+s')
    return want.test(zipPart(await api.bytes('/Policy.docx'), 'word/document.xml'))
  }, 90_000), String(want)).toBe(true)
  await tab(ed, 'Collaboration')
  await ed.locator('#slot-btn-combine button').last().click()
  await menu(ed, /^\s*Document from Hearth\s*$/).click()
  await choose(page, 'Combine with', /From Kim/)
  await saved(/<w:ins /)
  await write(page, '')
  await tab(ed, 'Insert')
  await ed.locator('#slot-btn-text-from-file button').last().click()
  await menu(ed, /^\s*Text from a Hearth file\s*$/).click()
  await choose(page, 'Text from a file', /Hours/)
  await saved(/Open from eight to five/)
  await api.ctx.dispose()
})
