// The PDF workspace end to end, at desktop and phone width: opening from
// Files, search and zoom; drawing, filling in a form and commenting,
// saved as versions; organising pages, extracting and splitting; editing
// text, adding text and form fields, flattening; redaction checked in the
// saved file; OCR, compression, export to Word, comparing versions; the
// PDF home (new PDF, merge, convert); Files' PDF tab; a read-only share.
//
// fixtures/fw9.pdf is the IRS's Form W-9 (a US government work, public
// domain); fixtures/scan.png a page of text drawn as a scan would show it
// (internal/pdfengine/pdftest.TextPNG). The speed test (desktop) opens the
// 244-page Think Python and the 756-page PDF reference from
// E2E_PDF_SAMPLES when given. Conversion goes through the office engine
// (scripts/office-engines.sh, whose settings scripts/e2e-server.sh takes);
// without it that step is skipped. Its .docx, .xlsx and .pptx are the
// repair corpus's originals (internal/officerepair/testdata/originals.json).
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, request, test, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, password, shot, section, signIn, signedIn, unique, watchPolicy, placeShare } from './helpers'
import { oldEngine } from './old-engine'
import { editor, inView, toolButton, touchBar } from './pdfpage'

// In the old-* projects, as an older engine (e2e/old-engine.ts).
oldEngine(test)

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
test.setTimeout(180_000)

// session is a person's API client, for set-up and checks.
async function session(baseURL: string, login: string) {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login, password } })
  const csrf = (await res.json()).csrf as string
  const h = { 'X-CSRF-Token': csrf }
  const json = async (method: string, path: string, data?: unknown) => {
    const r = await ctx.fetch('/api/v1' + path, { method, data, headers: h })
    if (r.status() >= 400) throw new Error(`${method} ${path}: ${r.status()} ${await r.text()}`)
    return r.json()
  }
  return {
    json,
    upload: async (path: string, data: Buffer) => {
      const r = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data, headers: h })
      expect(r.status(), await r.text()).toBeLessThan(300)
      return (await r.json()).id as number
    },
    lines: async (id: number, page = 1) => ((await json('GET', `/pdf/${id}/paragraphs?page=${page}`)).paragraphs as { text: string }[]).map((l) => l.text).join('\n'),
    dispose: () => ctx.dispose(),
  }
}

// person makes an account, signs it in in the browser and returns its
// API client.
async function person(page: Page, info: TestInfo, baseURL: string, base: string) {
  const name = unique(info, base)
  await makeUser(baseURL, name)
  await signIn(page, name, password)
  await signedIn(page)
  return { name, s: await session(baseURL, name) }
}

// open goes to the workspace and waits for the first page to be drawn.
async function open(page: Page, id: number) {
  await page.goto(`/pdf/${id}`)
  await expect(page.locator('.page[data-page-number="1"] .canvasWrapper canvas').first()).toBeVisible({ timeout: 30_000 })
}

// tool presses a toolbar button.
const tool = async (page: Page, label: string) => (await toolButton(page, label)).click()

// drag draws a box on a page, as fractions of the page's size.
async function drag(page: Page, n: number, from: [number, number], to: [number, number]) {
  const p = page.locator(`.page[data-page-number="${n}"]`)
  // The whole page across the view (a phone keeps the zoom it had after a
  // block was edited), so the box is drawn where it is meant to be.
  const wide = async () => (await p.boundingBox())!.width > (await page.locator('.pdf-scroll').boundingBox())!.width
  let zoomed = false
  for (let i = 0; i < 8 && await wide(); i++) { await tool(page, 'Zoom out'); zoomed = true }
  // (Zoom is under More on a phone: closed again.)
  if (zoomed && await page.getByRole('group', { name: 'More' }).isVisible()) await tool(page, 'More')
  await p.scrollIntoViewIfNeeded()
  await inView(page, n, (from[0] + to[0]) / 2, (from[1] + to[1]) / 2)
  const b = (await p.boundingBox())!
  await page.mouse.move(b.x + b.width * from[0], b.y + b.height * from[1])
  await page.mouse.down()
  await page.mouse.move(b.x + b.width * (from[0] + to[0]) / 2, b.y + b.height * (from[1] + to[1]) / 2, { steps: 4 })
  await page.mouse.move(b.x + b.width * to[0], b.y + b.height * to[1], { steps: 4 })
  await page.mouse.up()
}

// clickAt clicks a point of a page, as fractions of its size.
async function clickAt(page: Page, n: number, x: number, y: number) {
  // After a save the file is drawn again: wait for its page.
  const pg = page.locator(`.page[data-page-number="${n}"]`)
  await expect(pg).toBeVisible()
  await inView(page, n, x, y)
  const b = (await pg.boundingBox())!
  await page.mouse.click(b.x + b.width * x, b.y + b.height * y)
}

const versions = async (s: Awaited<ReturnType<typeof session>>, path: string) =>
  ((await s.json('GET', `/files/versions?path=${encodeURIComponent(path)}`)).versions as unknown[]).length

let policy: string[] = []
test.beforeEach(({ page }) => {
  policy = watchPolicy(page)
  page.on('pageerror', (e) => console.log('pageerror:', e.message))
  page.on('console', (m) => { if (m.type() === 'error') console.log('console error:', m.text()) })
})
test.afterEach(() => expect(policy, 'no policy violations').toEqual([]))

test('opens from Files; search, zoom and pages', async ({ page, baseURL }, info) => {
  const { s } = await person(page, info, baseURL!, 'pdfview')
  await s.upload('/fw9.pdf', fx('fw9.pdf'))
  await page.goto('/files')
  await page.getByRole('link', { name: 'fw9.pdf', exact: true }).click()
  await expect(page).toHaveURL(/\/pdf\/\d+/)
  await expect(page.locator('.page[data-page-number="1"] .canvasWrapper canvas').first()).toBeVisible({ timeout: 30_000 })
  await expect(page.locator('.pdf-pageno')).toContainText('of 6')
  await shot(page, info, 'pdf-workspace')
  await tool(page, 'Search')
  await page.getByLabel('Find in the document').fill('Taxpayer')
  await page.getByRole('button', { name: 'Find', exact: true }).click()
  await expect(page.locator('.pdf-panel')).toContainText(/\d+ of \d+/)
  await shot(page, info, 'pdf-search')
  await tool(page, 'Search')
  // (On a phone the zoom is under More.)
  if (isPhone(info)) await tool(page, 'More')
  const before = await page.locator('.pdf-zoom').textContent()
  await tool(page, 'Zoom in')
  await expect(page.locator('.pdf-zoom')).not.toHaveText(before ?? '')
  await tool(page, 'Pages')
  await page.getByRole('button', { name: 'Page 3', exact: true }).click()
  // (On a phone the page number is under More.)
  if (isPhone(info)) await tool(page, 'More')
  await expect(page.getByLabel('Page', { exact: true })).toHaveValue('3')
  await shot(page, info, 'pdf-pages')
})

test('draws, fills in and comments, each saved as a version', async ({ page, baseURL }, info) => {
  const { s } = await person(page, info, baseURL!, 'pdfnote')
  const id = await s.upload('/fw9.pdf', fx('fw9.pdf'))
  await open(page, id)
  await tool(page, 'Draw')
  await drag(page, 1, [0.3, 0.5], [0.6, 0.55])
  const save = page.getByRole('button', { name: 'Save', exact: true })
  await expect(save).toBeEnabled()
  await shot(page, info, 'pdf-draw')
  await save.click()
  // Save is disabled from the click on (busy while the file goes up), so
  // being disabled does not say the save is done: the version is waited
  // for (Safari's engine read the versions before the upload ended).
  await expect(save).not.toHaveAttribute('aria-busy', 'true', { timeout: 30_000 })
  await expect(save).toBeDisabled()
  await expect.poll(() => versions(s, '/fw9.pdf'), { timeout: 30_000 }).toBe(1)

  await tool(page, 'Select and fill in')
  // The saved version is drawn again, which replaces the fields: find the
  // field afresh until the redraw is over.
  const field = page.locator('.page[data-page-number="1"] .textWidgetAnnotation input').first()
  await expect(async () => {
    await field.scrollIntoViewIfNeeded({ timeout: 2_000 })
    await field.fill('Jane Example', { timeout: 2_000 })
    await field.press('Tab', { timeout: 2_000 })
    await expect(save).toBeEnabled({ timeout: 2_000 })
  }).toPass({ timeout: 30_000 })
  await save.click()
  await expect(save).not.toHaveAttribute('aria-busy', 'true', { timeout: 30_000 })
  await expect(save).toBeDisabled()
  await expect.poll(async () => {
    const fields = (await s.json('GET', `/pdf/${id}/fields`)).fields as { value: unknown }[]
    return fields.some((f) => f.value === 'Jane Example' || (Array.isArray(f.value) && f.value.includes('Jane Example')))
  }, { timeout: 30_000 }).toBe(true)

  await tool(page, 'Comment')
  await clickAt(page, 1, 0.8, 0.3)
  await page.getByRole('textbox', { name: 'Text', exact: true }).fill('Check the address')
  await page.getByRole('button', { name: 'Comment', exact: true }).last().click()
  await expect(page.locator('.page[data-page-number="1"] .annotationLayer .textAnnotation, .page[data-page-number="1"] .annotationLayer [data-annotation-id]').first()).toBeAttached({ timeout: 30_000 })
  await shot(page, info, 'pdf-comment')
})

test('organises pages: delete, turn, blank, copy out, split', async ({ page, baseURL }, info) => {
  const { s } = await person(page, info, baseURL!, 'pdfpages')
  const id = await s.upload('/fw9.pdf', fx('fw9.pdf'))
  await open(page, id)
  await tool(page, 'Pages')
  const panel = page.locator('.pdf-panel')
  await panel.getByRole('button', { name: 'Page 6', exact: true }).click()
  await panel.getByRole('button', { name: 'Delete' }).click()
  await expect(page.locator('.pdf-pageno')).toContainText('of 5', { timeout: 30_000 })
  await panel.getByRole('button', { name: 'Page 1', exact: true }).click()
  await panel.getByRole('button', { name: 'Right' }).click()
  await expect.poll(async () => (await s.json('GET', `/pdf/${id}`)).etag, { timeout: 30_000 }).toBeTruthy()
  await panel.getByRole('button', { name: 'Page 2', exact: true }).click()
  await panel.getByRole('button', { name: 'Blank page', exact: true }).click()
  await expect(page.locator('.pdf-pageno')).toContainText('of 6', { timeout: 30_000 })
  await panel.getByRole('button', { name: 'Page 1', exact: true }).click()
  await panel.getByRole('button', { name: 'Copy to new PDF' }).click()
  await expect(page.getByText(/Made: fw9 \(pages 1\)\.pdf/)).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'pdf-organise')
  await panel.getByRole('button', { name: 'Split…' }).click()
  await page.getByLabel('Every few pages').check()
  await page.getByLabel('Pages in each file').fill('3')
  await page.getByRole('button', { name: 'Split', exact: true }).click()
  await expect(page.getByText(/Split into: .*part 2\)\.pdf/)).toBeVisible({ timeout: 30_000 })
  const names = ((await s.json('GET', '/files/list?path=/')).children as { name: string }[]).map((c) => c.name)
  expect(names).toEqual(expect.arrayContaining(['fw9 (pages 1).pdf', 'fw9 (part 1).pdf', 'fw9 (part 2).pdf']))
  const info2 = await s.json('GET', `/pdf/${id}`)
  expect(info2.pages).toBe(6)
})

test('edits text, adds text and form fields, flattens', async ({ page, baseURL }, info) => {
  const { s } = await person(page, info, baseURL!, 'pdfedit')
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Letter', from: 'text', text: 'Dear Ada,\nThe meeting is in Lagos.\nKind regards' })
  await open(page, made.id)
  await tool(page, 'Edit text and pictures')
  const panel = page.locator('.pdf-panel')
  // No find and replace across the document (decisions.md, 2026-12-02).
  await expect(panel.getByLabel('Replace with')).toHaveCount(0)
  await shot(page, info, 'pdf-edit')
  // Text in place: a click in the greeting, the word typed over (the
  // Edit panel's one mode: no choice to make first).
  await expect(panel.getByRole('radiogroup')).toHaveCount(0)
  const dear = (await s.json('GET', `/pdf/${made.id}/paragraphs?page=1`)).paragraphs.find((p: { text: string }) => p.text.startsWith('Dear'))
  const pg = (await page.locator('.page[data-page-number="1"]').boundingBox())!
  const k = pg.width / 595.3
  await expect(page.locator('.pdf-textlayer')).toBeAttached({ timeout: 30_000 })
  await page.mouse.click(pg.x + (dear.rect[0] + 4) * k, pg.y + (dear.rect[1] + 4) * k)
  if (isPhone(info)) {
    // On a phone the same, in place, with the bar on the keyboard.
    await expect(editor(page)).toBeFocused()
    await editor(page).fill((await editor(page).inputValue()).replace('Ada', 'Grace'))
    await touchBar(page).getByRole('button', { name: 'Done' }).click()
  } else {
    await expect(page.locator('textarea.pdf-te-input')).toBeFocused()
    await page.keyboard.press('Home')
    for (let i = 0; i < 5; i++) await page.keyboard.press('ArrowRight')
    for (let i = 0; i < 3; i++) await page.keyboard.press('Shift+ArrowRight')
    await page.keyboard.insertText('Grace')
    await page.keyboard.press('Escape')
  }
  await expect.poll(() => s.lines(made.id), { timeout: 30_000 }).toContain('Dear Grace,')
  // New text where one clicks on an empty spot: typed on the page on a
  // computer, in the sheet on a phone (the sheet made way for the block's
  // own and is back).
  await expect(panel).toBeVisible()
  await clickAt(page, 1, 0.2, 0.3)
  if (isPhone(info)) {
    await panel.getByRole('textbox', { name: 'New text' }).fill('Added by hand')
    await panel.getByRole('button', { name: 'Add', exact: true }).click()
  } else {
    await page.getByRole('textbox', { name: 'New text' }).fill('Added by hand')
    await page.keyboard.press('Escape')
  }
  await expect.poll(() => s.lines(made.id), { timeout: 30_000 }).toContain('Added by hand')

  await tool(page, 'Prepare form')
  const forms = page.locator('.pdf-panel')
  // A kind, then a box dragged on the page (pdf-forms.spec has the rest).
  await page.getByRole('toolbar', { name: 'Form fields' }).getByRole('button', { name: 'Text', exact: true }).click()
  await drag(page, 1, [0.2, 0.34], [0.6, 0.38])
  const props = isPhone(info) ? forms : page.getByRole('dialog', { name: 'Field properties' })
  await props.getByLabel('Name').fill('Reply')
  await props.getByLabel('Name').press('Enter')
  await expect(forms.getByRole('button', { name: /^Reply/ })).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'pdf-forms')
  page.once('dialog', (d) => d.accept())
  await forms.getByRole('button', { name: 'Flatten form' }).click()
  await page.getByRole('button', { name: 'Flatten', exact: true }).click()
  await expect.poll(async () => (await s.json('GET', `/pdf/${made.id}`)).fields, { timeout: 30_000 }).toBe(0)
})

test('redacts into a checked new file', async ({ page, baseURL }, info) => {
  const { s } = await person(page, info, baseURL!, 'pdfredact')
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Record', from: 'text', text: 'Patient record\nAccount 4711-0815 is closed.\nWrite to ada@example.org\nThe rest stays.' })
  await open(page, made.id)
  await tool(page, 'Redact')
  const panel = page.locator('.pdf-panel')
  await panel.getByLabel('Word or phrase to remove').fill('4711-0815')
  await panel.getByRole('button', { name: 'Add', exact: true }).click()
  await panel.getByLabel('Email addresses').check()
  await panel.getByRole('button', { name: 'Show matches' }).click()
  await expect(panel.getByText('1 match', { exact: false }).first()).toBeVisible({ timeout: 30_000 })
  // A box over the first line, "Patient record".
  await drag(page, 1, [0.1, 0.09], [0.26, 0.12])
  await expect(panel.getByText('Box on page 1')).toBeVisible()
  await shot(page, info, 'pdf-redact')
  await panel.getByRole('button', { name: 'Redact into a new file' }).click()
  await expect(panel.getByText(/Record \(redacted\)\.pdf/)).toBeVisible({ timeout: 60_000 })
  await expect(panel.locator('.bad')).toHaveCount(0)
  await shot(page, info, 'pdf-redacted')
  await panel.getByRole('button', { name: 'Open the redacted file' }).click()
  await expect(page.locator('.pdf-name')).toHaveText('Record (redacted).pdf')
  const id = Number(new URL(page.url()).pathname.split('/')[2])
  const text = await s.lines(id)
  expect(text).not.toContain('4711')
  expect(text).not.toContain('ada@example.org')
  expect(text).not.toContain('Patient record')
  expect(text).toContain('The rest stays.')
  expect(await s.lines(made.id)).toContain('4711-0815')
})

test('recognises text, compresses, exports and compares', async ({ page, baseURL }, info) => {
  const { s } = await person(page, info, baseURL!, 'pdftools')
  // Recognise text needs the text recognition helper; what follows
  // compares against the recognised text.
  const boot = await (await page.request.get('/api/v1/auth/me')).json()
  test.skip(!boot.pdf?.ocr, 'needs the text recognition helper (scripts/build-ocr-helper.sh)')
  const png = await s.upload('/scan.png', fx('scan.png'))
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Scan', from: 'images', images: [png] })
  await open(page, made.id)
  await tool(page, 'More tools')
  const panel = page.locator('.pdf-panel')
  // More tools is a list: a tool's heading opens it, its own button runs it.
  const run = async (name: string) => {
    await panel.getByRole('button', { name, exact: true }).first().click()
    await panel.getByRole('button', { name, exact: true }).last().click()
  }
  await run('Recognise text')
  // Queued, then done in the background: its notification's words.
  await expect(panel.getByText(/\d+ words on \d+ page/)).toBeVisible({ timeout: 90_000 })
  // The test picture's bitmap letters read back closely, not always exactly.
  expect((await s.lines(made.id)).toUpperCase()).toMatch(/EARCHABLE|HELLO/)
  await panel.getByRole('button', { name: 'Export', exact: true }).first().click()
  await panel.getByLabel('Format').selectOption('docx')
  await panel.getByRole('button', { name: 'Export', exact: true }).last().click()
  await expect(panel.getByText('Made Scan.docx next to this file')).toBeVisible({ timeout: 60_000 })
  await shot(page, info, 'pdf-tools')
  // Compare with the oldest version, the picture before the text was
  // recognised (versions saved close together are thinned, so the one
  // just before may already hold the text).
  await panel.getByRole('button', { name: 'Compare', exact: true }).first().click()
  const choice = panel.getByLabel('Version to compare with')
  await choice.selectOption({ index: (await choice.locator('option').count()) - 1 })
  await panel.getByRole('button', { name: 'Compare', exact: true }).last().click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByText('After')).toBeVisible({ timeout: 60_000 })
  await expect(dialog).toContainText(/added|SEARCHABLE/i)
  await shot(page, info, 'pdf-compare')
  await dialog.getByRole('button', { name: 'Close' }).click()
  // Compressing last: it saves a version too (lossless, so usually
  // smaller), which would thin away the version compared above.
  await panel.getByRole('button', { name: 'Make smaller', exact: true }).click()
  await panel.getByRole('button', { name: 'Compress' }).click()
  await expect(panel.getByText(/saved as a new version|cannot be made smaller/)).toBeVisible({ timeout: 60_000 })
})

test('the PDF home: new PDF, merge, convert; the Files tab', async ({ page, baseURL }, info) => {
  const { s } = await person(page, info, baseURL!, 'pdfhome')
  await s.upload('/fw9.pdf', fx('fw9.pdf'))
  await s.json('POST', '/pdf/new', { folder: '/', name: 'Cover', from: 'text', text: 'Cover page' })
  await page.goto('/pdf')
  await expect(page.getByRole('heading', { name: 'Recent PDFs', level: 1 })).toBeVisible()
  await expect(page.getByRole('link', { name: /Cover\.pdf/ })).toBeVisible()
  await shot(page, info, 'pdf-home')
  // Opened from here, a PDF comes back here, not to its folder.
  await page.getByRole('link', { name: /Cover\.pdf/ }).click()
  await expect(page.locator('.pdf-name')).toHaveText('Cover.pdf', { timeout: 30_000 })
  await page.getByRole('button', { name: /^Back/ }).click()
  await expect(page).toHaveURL(/\/pdf$/)
  await page.getByRole('button', { name: /New PDF/ }).click()
  await page.getByRole('button', { name: 'Here' }).click()
  await page.getByLabel('Name').fill('Blank three')
  await page.getByLabel('Pages', { exact: true }).fill('3')
  await page.getByRole('button', { name: 'Create' }).click()
  await expect(page.locator('.pdf-name')).toHaveText('Blank three.pdf', { timeout: 30_000 })
  await expect(page.locator('.pdf-pageno')).toContainText('of 3')

  await page.goto('/pdf?tool=merge')
  const picker = page.getByRole('dialog', { name: 'PDFs to merge' })
  await picker.getByRole('option', { name: /Cover\.pdf/ }).click()
  await picker.getByRole('option', { name: /fw9\.pdf/ }).click()
  await picker.getByRole('button', { name: /^Add/ }).click()
  await page.getByLabel('Name of the new PDF').fill('Bundle')
  await shot(page, info, 'pdf-merge')
  await page.getByRole('button', { name: 'Merge', exact: true }).click()
  await expect(page.locator('.pdf-name')).toHaveText('Bundle.pdf', { timeout: 30_000 })
  await expect(page.locator('.pdf-pageno')).toContainText('of 7')

  if (process.env.E2E_OFFICE_RELAY && process.env.E2E_OFFICE_JWT_SECRET) {
    const original = (n: string) => readFileSync(fileURLToPath(new URL(`../../internal/officerepair/testdata/originals/${n}`, import.meta.url)))
    await s.upload('/notes.txt', Buffer.from('Plain notes for conversion'))
    await s.upload('/Letter.docx', original('word-sample.docx'))
    await s.upload('/Budget.xlsx', original('excel-sample.xlsx'))
    await s.upload('/Talk.pptx', original('powerpoint-sample.pptx'))
    for (const [from, to, pages] of [['notes.txt', 'notes.pdf', 1], ['Letter.docx', 'Letter.pdf', 2], ['Budget.xlsx', 'Budget.pdf', 2], ['Talk.pptx', 'Talk.pdf', 2]] as const) {
      await page.goto('/pdf?tool=convert')
      const option = page.getByRole('option', { name: new RegExp(from.replace('.', '\\.')) })
      await expect(option).toBeVisible()
      if (from === 'Letter.docx') await shot(page, info, 'pdf-convert')
      await option.click()
      await expect(page.locator('.pdf-name')).toHaveText(to, { timeout: 60_000 })
      await expect(page.locator('.pdf-pageno')).toContainText(`of ${pages}`)
    }
    await shot(page, info, 'pdf-converted')
  }

  // Files: the PDF tab of a PDF's details opens the workspace.
  await page.goto('/files')
  await page.getByRole('button', { name: 'Actions for fw9.pdf' }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const details = page.getByRole('complementary', { name: 'Details' })
  await section(details, 'PDF')
  await shot(page, info, 'pdf-files-tab')
  await details.getByRole('button', { name: 'Open in the PDF tools' }).click()
  await expect(page.locator('.pdf-name')).toHaveText('fw9.pdf')
})

test('a read-only share opens but changes nothing', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'pdfown')
  const u = await makeUser(baseURL!, owner)
  const { name: reader } = await (async () => {
    const r = unique(info, 'pdfro')
    const ru = await makeUser(baseURL!, r)
    const os = await session(baseURL!, owner)
    await os.json('POST', '/files/folder', { path: '/Shared' })
    const id = await os.upload('/Shared/fw9.pdf', fx('fw9.pdf'))
    const sh = await os.json('POST', '/shares', { path: '/Shared', type: 'user', withId: ru.id, permissions: 1 })
    await placeShare(baseURL!, r, sh.id)
    ;(info as unknown as { fileId: number }).fileId = id
    return { name: r }
  })()
  void u
  await signIn(page, reader, password)
  await signedIn(page)
  await open(page, (info as unknown as { fileId: number }).fileId)
  await expect(page.locator('.pdf-badge')).toHaveText('Read only')
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toHaveCount(0)
  await expect(page.getByRole('toolbar', { name: 'PDF tools' }).getByRole('button', { name: 'Draw' })).toHaveCount(0)
  await tool(page, 'Pages')
  await expect(page.locator('.pdf-panel').getByRole('button', { name: 'Delete' })).toHaveCount(0)
  await shot(page, info, 'pdf-readonly')
})

test('speed: large PDFs draw their first page quickly', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info) || !process.env.E2E_PDF_SAMPLES, 'desktop, with E2E_PDF_SAMPLES')
  const { s } = await person(page, info, baseURL!, 'pdfspeed')
  for (const [file, pages] of [['thinkpython2.pdf', 244], ['pdfref.pdf', 756]] as const) {
    const id = await s.upload('/' + file, readFileSync(`${process.env.E2E_PDF_SAMPLES}/${file}`))
    const t0 = Date.now()
    await page.goto(`/pdf/${id}`)
    await expect(page.locator('.page[data-page-number="1"] .canvasWrapper canvas').first()).toBeVisible({ timeout: 60_000 })
    await page.waitForFunction(() => {
      const c = document.querySelector('.page[data-page-number="1"] .canvasWrapper canvas') as HTMLCanvasElement | null
      return !!c && c.width > 100
    })
    const first = Date.now() - t0
    await expect(page.locator('.pdf-pageno')).toContainText(`of ${pages}`)
    const drawn = await page.locator('.page .canvasWrapper canvas').count()
    const mem = await page.evaluate(() => (performance as unknown as { memory?: { usedJSHeapSize: number } }).memory?.usedJSHeapSize ?? 0)
    console.log(`speed ${file}: first page drawn ${first} ms, pages with a canvas ${drawn} of ${pages}, JS heap ${(mem / 1048576).toFixed(0)} MB`)
    expect(drawn).toBeLessThan(20)
    await shot(page, info, `pdf-speed-${file.replace('.pdf', '')}`)
  }
})
