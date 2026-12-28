// What is typed last reaches the file, against the real engine: a cell
// still open for typing when its person leaves, and characters a cell has
// to be given whole (emoji, Japanese).
import { expect, test, type Page } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'
import { dismiss, docText, editor, loaded, session, until, zip, zipPart } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
test.setTimeout(240_000)
test.use({ actionTimeout: 20_000 })
test.beforeEach(({}, info) => test.skip(info.project.name !== 'desktop', 'the desktop editor'))

type Api = Awaited<ReturnType<typeof session>>

// begin opens a new file of one kind from Files, ready to type in.
async function begin(page: Page, baseURL: string, who: string, kind = 'spreadsheet') {
  await makeUser(baseURL, who)
  const api = await session(baseURL, who)
  await api.json('POST', '/office/new', { folder: '/', kind, name: 'Typed' })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files')
  await page.getByRole('link', { name: /^Typed\./ }).first().click()
  await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  return { api, ed }
}

// words is a workbook's text.
const words = async (api: Api) => {
  const b = await api.bytes('/Typed.xlsx')
  return zipPart(b, 'xl/sharedStrings.xml').replace(/<[^>]+>/g, '|')
}
// typed waits until the workbook has some text, and says it has this.
async function typed(api: Api, text: string) {
  await until(async () => (await words(api)) !== '', 30_000)
  expect(await words(api)).toContain(text)
}
const back = (page: Page) => page.getByRole('button', { name: 'Back to files' }).click()

for (const [i, text] of ['Plain', 'Dreié', 'Einsé😀', 'Vier😀', 'Fünf日本'].entries()) {
  test(`a sheet's only entry, ${text}, typed at once and closed`, async ({ page, baseURL }, info) => {
    const { api } = await begin(page, baseURL!, unique(info, 'oty' + i))
    await page.keyboard.type(text)
    await page.keyboard.press('Enter')
    await back(page)
    await expect(page.locator('.office-stage')).toHaveCount(0)
    await typed(api, text)
    await api.ctx.dispose()
  })
}

test('an emoji is kept as a cell is opened again and added to', async ({ page, baseURL }, info) => {
  const { api } = await begin(page, baseURL!, unique(info, 'otf'))
  await page.keyboard.type('Vier😀')
  // The first emoji's font is fetched, and the editor takes no key meanwhile.
  await page.waitForTimeout(3000)
  await page.keyboard.press('Enter')
  await page.keyboard.press('ArrowUp')
  await page.keyboard.press('F2')
  await page.keyboard.type('😀 fünf')
  await page.keyboard.press('Enter')
  await back(page)
  await typed(api, 'Vier😀😀 fünf')
  await api.ctx.dispose()
})

test('an emoji typed in an .ods is in the file', async ({ page, baseURL }, info) => {
  const who = unique(info, 'oto'), TYPE = 'application/vnd.oasis.opendocument.spreadsheet', NS = 'urn:oasis:names:tc:opendocument:xmlns:'
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const doc = await api.put('/Typed.ods', zip([
    { name: 'mimetype', data: Buffer.from(TYPE) },
    { name: 'META-INF/manifest.xml', data: Buffer.from(`<manifest:manifest xmlns:manifest="${NS}manifest:1.0" manifest:version="1.2"><manifest:file-entry manifest:full-path="/" manifest:media-type="${TYPE}"/><manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml"/></manifest:manifest>`) },
    { name: 'content.xml', data: Buffer.from(`<office:document-content xmlns:office="${NS}office:1.0" xmlns:table="${NS}table:1.0" office:version="1.2"><office:body><office:spreadsheet><table:table table:name="One"><table:table-row><table:table-cell/></table:table-row></table:table></office:spreadsheet></office:body></office:document-content>`) },
  ]))
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/office/' + doc.id)
  await loaded(page)
  await editor(page)
  await dismiss(page)
  await page.keyboard.type('Neu😀')
  await back(page)
  const text = async () => zipPart(await api.bytes('/Typed.ods'), 'content.xml')
  await until(async () => (await text()).includes('Neu'), 30_000)
  expect(await text()).toContain('Neu😀')
  await api.ctx.dispose()
})

// Leaving inside Hearth with the cell still open: the entry is taken.
const inside: Record<string, (page: Page, ed: Awaited<ReturnType<typeof editor>>) => Promise<void>> = {
  'Back': (page) => back(page),
  'the editor\'s X': (_, ed) => ed.locator('#slot-btn-close button').click(),
  'the app menu': async (page) => {
    await page.getByRole('button', { name: 'Apps', exact: true }).click()
    await page.getByRole('navigation', { name: 'All apps' }).getByRole('link', { name: 'Files' }).click()
  },
  'the browser\'s Back': async (page) => { await page.evaluate(() => history.back()) },
}
for (const [i, [name, go]] of Object.entries(inside).entries()) {
  test(`a cell still open is kept when leaving by ${name}`, async ({ page, baseURL }, info) => {
    const { api, ed } = await begin(page, baseURL!, unique(info, 'otl' + i))
    await page.keyboard.type('Unfinished')
    await page.waitForTimeout(2500)
    await go(page, ed)
    await expect(page.locator('.office-stage')).toHaveCount(0)
    await typed(api, 'Unfinished')
    await api.ctx.dispose()
  })
}

// Leaving the page itself: the browser asks first, and staying keeps the
// cell as it was. (A test's browser says yes to that question by itself
// unless the test answers it.)
const away: Record<string, (page: Page) => Promise<unknown>> = {
  'loading another page': (page) => page.goto('/files'),
  'loading it again': (page) => page.reload(),
  'closing the tab': (page) => page.close({ runBeforeUnload: true }),
}
for (const [i, [name, go]] of Object.entries(away).entries()) {
  test(`the browser asks before ${name} drops an open cell`, async ({ page, baseURL }, info) => {
    const { api } = await begin(page, baseURL!, unique(info, 'ota' + i))
    await page.keyboard.type('Unfinished')
    await page.waitForTimeout(2500)
    let asked = ''
    page.on('dialog', async (d) => { asked = d.type(); await d.dismiss() })
    // Not waited for: a load the person refused never ends.
    void go(page).catch(() => {})
    await expect.poll(() => asked, { timeout: 10_000 }).toBe('beforeunload')
    await page.waitForTimeout(1500)
    await page.keyboard.type(' business')
    await page.keyboard.press('Enter')
    await back(page)
    await typed(api, 'Unfinished business')
    await api.ctx.dispose()
  })
}

for (const [kind, ext, part] of [['document', 'docx', 'word/document.xml'], ['presentation', 'pptx', 'ppt/slides/slide1.xml']]) {
  test(`a ${kind} left straight after typing has the words`, async ({ page, baseURL }, info) => {
    const { api } = await begin(page, baseURL!, unique(info, 'otk' + ext[0]), kind)
    const box = (await page.locator('.office-frame').boundingBox())!
    await page.mouse.dblclick(box.x + box.width * 0.5, box.y + box.height * 0.5)
    await page.keyboard.type('Vier😀日本')
    await back(page)
    const text = async () => { const b = await api.bytes('/Typed.' + ext); return ext === 'docx' ? docText(b) : zipPart(b, part) }
    await until(async () => (await text()).includes('Vier'), 30_000)
    expect(await text()).toContain('Vier😀日本')
    await api.ctx.dispose()
  })
}
