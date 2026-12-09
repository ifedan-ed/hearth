// The PDF workspace's page and file tools, clicked through as a person
// would at desktop, phone and iPhone (WebKit): a watermark, a header and
// footer, page numbers (read back from the saved file), crop by margins,
// a turn by any angle, a fit to the other paper, reverse, blank pages found and picked, the Document panel (title, a first
// contents entry, an attachment added and saved to Files), a protected copy
// opened locked and its password removed, pages to pictures, a print
// layout, removing comments and hidden data, repair. Every form is
// checked for overlapping controls; screenshots go to the folder in
// PDF_TOOLS_SHOTS (default screenshots/pdf-tools/).
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { isPhone } from './helpers'
import { open, panelOverlaps, person, settle, tool, toolButton } from './pdfpage'

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
const shots = process.env.PDF_TOOLS_SHOTS ?? 'screenshots/pdf-tools'
test.setTimeout(300_000)

// The saved file's text, through the API's own export to plain text.
type S = Awaited<ReturnType<typeof person>>

async function textOf(s: S, id: number) {
  const f = await s.json('POST', `/pdf/${id}/export`, { format: 'txt' })
  return (await s.raw(f.path as string)).toString('utf8')
}

// openTool opens a tool of the More tools panel by its name.
async function openTool(page: Page, name: string) {
  const panel = page.locator('aside.pdf-panel')
  const head = panel.getByRole('button', { name, exact: true })
  if ((await head.getAttribute('aria-expanded')) !== 'true') await head.click()
  await expect(head).toHaveAttribute('aria-expanded', 'true')
  return panel
}

async function shot(page: Page, project: string, what: string) {
  await page.waitForTimeout(250)
  await page.screenshot({ path: `${shots}/${project}-${what}.png` })
}

async function noOverlaps(page: Page, what: string) {
  const panel = page.locator('aside.pdf-panel')
  for (const end of ['top', 'bottom'] as const) {
    await panel.evaluate((p, end) => { p.scrollTop = end === 'top' ? 0 : p.scrollHeight }, end)
    expect(await panelOverlaps(page), `${what} (${end})`).toEqual([])
  }
}

// done waits for a tool's status line.
const done = (page: Page, text: RegExp) => expect(page.locator('aside.pdf-panel [role=status]').filter({ hasText: text }).first()).toBeVisible({ timeout: 90_000 })

test('marks on the pages: watermark, header and footer, page numbers', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfmarks')
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Marks', from: 'text', text: 'One.\fTwo.\fThree.' })
  const id = made.id as number
  await open(page, id)
  await tool(page, 'More tools')

  let panel = await openTool(page, 'Watermark')
  await panel.getByLabel('Watermark text').fill('DRAFT')
  await noOverlaps(page, 'watermark')
  await shot(page, info.project.name, 'watermark-form')
  await panel.getByRole('button', { name: 'Add watermark' }).click()
  await done(page, /Watermark added/)
  await settle(page, 1)
  await shot(page, info.project.name, 'watermark-done')
  expect(await textOf(s, id)).toContain('DRAFT')
  // The toolbar's Undo takes it back.
  await tool(page, 'Undo')
  await expect.poll(async () => (await textOf(s, id)).includes('DRAFT'), { timeout: 30_000 }).toBe(false)

  panel = await openTool(page, 'Page numbers')
  await panel.getByLabel('Format').selectOption('<<1>> of <<n>>')
  await panel.getByLabel('Pages', { exact: true }).selectOption('notFirst')
  await panel.getByLabel('First number').fill('2')
  await noOverlaps(page, 'page numbers')
  await shot(page, info.project.name, 'numbers-form')
  await panel.getByRole('button', { name: 'Add page numbers' }).click()
  await done(page, /Page numbers added/)
  let text = await textOf(s, id)
  expect(text).toContain('2 of 3')
  expect(text).toContain('3 of 3')
  expect(text).not.toContain('1 of 3')

  panel = await openTool(page, 'Header and footer')
  await panel.getByLabel('Header, left').fill('Quarterly report')
  await panel.getByRole('checkbox', { name: 'Replace earlier headers and footers' }).uncheck()
  await noOverlaps(page, 'header')
  await shot(page, info.project.name, 'header-form')
  await panel.getByRole('button', { name: 'Add', exact: true }).click()
  await done(page, /Header and footer added/)
  text = await textOf(s, id)
  expect(text.split('Quarterly report').length - 1).toBe(3)
  await settle(page, 1)
  await shot(page, info.project.name, 'header-done')
})

test('pages: crop by margins, reverse, blank pages', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfpages')
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Pages', from: 'text', text: 'Alpha.\f\fGamma.' })
  const id = made.id as number
  await open(page, id)
  await tool(page, 'Pages')
  const panel = page.locator('aside.pdf-panel')
  await panel.getByRole('button', { name: 'Find blank pages' }).click()
  await done(page, /1 blank page picked/)
  await expect(panel.getByRole('button', { name: 'Page 2' })).toHaveAttribute('aria-pressed', 'true')
  await shot(page, info.project.name, 'blank-picked')
  await panel.getByRole('button', { name: 'Delete' }).click()
  await expect(page.locator('.pdf-pageno')).toContainText('of 2', { timeout: 30_000 })

  await panel.getByRole('button', { name: 'Reverse' }).click()
  await expect.poll(async () => { const t = await textOf(s, id); return t.indexOf('Gamma') < t.indexOf('Alpha') }, { timeout: 30_000 }).toBe(true)

  await panel.getByRole('button', { name: 'Crop…' }).click()
  await panel.getByRole('radio', { name: 'Margins (mm)' }).check()
  for (const side of ['Top', 'Bottom', 'Left', 'Right']) await panel.getByLabel(side, { exact: true }).fill('20')
  await noOverlaps(page, 'crop')
  await shot(page, info.project.name, 'crop-form')
  // Cropped by the same margin on every side, the page grows taller for
  // its width.
  const shape = async () => { const b = await page.locator('.page[data-page-number="1"]').boundingBox(); return b ? b.height / b.width : Number.NaN }
  const before = await shape()
  await panel.getByRole('button', { name: /^Crop all pages/ }).click()
  await expect.poll(shape, { timeout: 30_000 }).toBeGreaterThan(before + 0.03)
  await settle(page, 1)
  await shot(page, info.project.name, 'crop-done')
})

test('pages: turned by any angle, fitted to paper', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfreframe')
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Turn', from: 'text', text: 'Alpha beta gamma.' })
  const id = made.id as number
  await open(page, id)
  await tool(page, 'Pages')
  const panel = page.locator('aside.pdf-panel')
  const shape = async () => { const b = await page.locator('.page[data-page-number="1"]').boundingBox(); return b ? b.height / b.width : Number.NaN }
  const etag = async () => (await s.json('GET', `/pdf/${id}`)).etag as string

  await panel.getByRole('button', { name: 'Turn…' }).click()
  await panel.getByLabel('Degrees clockwise').fill('4.5')
  await expect(panel.getByRole('checkbox', { name: 'Keep whole page' })).toBeChecked()
  await noOverlaps(page, 'turn')
  await shot(page, info.project.name, 'turn-form')
  await expect.poll(shape).toBeGreaterThan(0)
  const before = await shape()
  const tag = await etag()
  await panel.getByRole('button', { name: 'Turn all pages' }).click()
  // Saved as a new version; the page keeps its size and its words.
  await expect.poll(etag, { timeout: 30_000 }).not.toBe(tag)
  // (The new version's page drawn first: none for a moment on a slow runner.)
  await expect.poll(shape).toBeGreaterThan(0)
  expect(Math.abs((await shape()) - before)).toBeLessThan(0.01)
  expect(await textOf(s, id)).toContain('gamma')
  await settle(page, 1)
  await shot(page, info.project.name, 'turn-done')

  await panel.getByRole('button', { name: 'Fit to paper…' }).click()
  const fit = panel.getByRole('form', { name: 'Fit to paper' })
  // To the other paper: a page's height for its width is 1.414 on A4,
  // 1.294 on Letter.
  const letter = before < 1.35
  await fit.getByRole('radio', { name: letter ? 'A4' : 'Letter' }).check()
  await fit.getByRole('radio', { name: 'Whole page' }).check()
  await noOverlaps(page, 'fit')
  await shot(page, info.project.name, 'fit-form')
  await fit.getByRole('button', { name: 'Fit all pages' }).click()
  if (letter) await expect.poll(shape, { timeout: 30_000 }).toBeGreaterThan(1.39)
  else await expect.poll(shape, { timeout: 30_000 }).toBeLessThan(1.33)
  expect(await textOf(s, id)).toContain('gamma')
  await settle(page, 1)
  await shot(page, info.project.name, 'fit-done')
})

test('the Document panel: properties, a first contents entry, an attachment', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfdoc')
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Book', from: 'text', text: 'Chapter one.\fChapter two.' })
  const id = made.id as number
  await s.upload('/data.csv', Buffer.from('a,b\n1,2\n'))
  await open(page, id)
  await tool(page, 'Document')
  const panel = page.locator('aside.pdf-panel')
  await panel.getByLabel('Title').fill('My book')
  await panel.getByLabel('Author').fill('Ada')
  await panel.getByRole('button', { name: 'Save', exact: true }).click()
  await expect.poll(async () => (await s.json('GET', `/pdf/${id}/properties`)).title, { timeout: 30_000 }).toBe('My book')
  // A PDF with no contents gets its first entry here; Contents then
  // stands in the toolbar, with the entry in it.
  await panel.getByRole('textbox', { name: /New contents entry at page/ }).fill('Start here')
  await panel.getByRole('button', { name: 'Add', exact: true }).click()
  await expect(panel.getByRole('textbox', { name: /New contents entry at page/ })).toHaveCount(0, { timeout: 30_000 })
  await expect(await toolButton(page, 'Contents')).toBeVisible()
  await panel.getByRole('button', { name: 'Attach a file…' }).click()
  const picker = page.getByRole('dialog', { name: 'Attach' })
  await picker.getByText('data.csv', { exact: true }).click()
  if (await picker.getByRole('button', { name: 'Attach' }).isVisible()) await picker.getByRole('button', { name: 'Attach' }).click()
  await expect(panel.getByText('data.csv')).toBeVisible({ timeout: 30_000 })
  await noOverlaps(page, 'document')
  await shot(page, info.project.name, 'document')
  await panel.getByRole('button', { name: 'Save data.csv to Files' }).click()
  await expect.poll(async () => (await s.raw('/data (2).csv')).toString(), { timeout: 30_000 }).toBe('a,b\n1,2\n')
})

test('a password: protected copy, opened locked, password removed', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfpass')
  const id = await s.upload('/abstract.pdf', fx('abstract.pdf'))
  await open(page, id)
  await tool(page, 'More tools')
  const panel = await openTool(page, 'Password')
  await panel.getByLabel('Password to open').fill('open sesame')
  await panel.getByLabel('Password again').fill('open sesame')
  await noOverlaps(page, 'password')
  await shot(page, info.project.name, 'password-form')
  await panel.getByRole('button', { name: 'Make protected copy' }).click()
  await done(page, /abstract \(protected\)\.pdf/)
  const copy = await s.json('GET', `/files/stat?path=${encodeURIComponent('/abstract (protected).pdf')}`)
  await page.goto(`/pdf/${copy.id}`)
  await expect(page.getByRole('heading', { name: 'This PDF has a password' })).toBeVisible({ timeout: 30_000 })
  await shot(page, info.project.name, 'locked')
  await page.getByLabel("The PDF's password").fill('open sesame')
  await page.getByRole('button', { name: 'Remove password' }).click()
  await expect(page.locator('.page[data-page-number="1"] canvas').first()).toBeVisible({ timeout: 60_000 })
  expect((await s.json('GET', `/pdf/${copy.id}`)).encrypted).toBe(false)
})

test('files out of a PDF: pictures, a print layout; cleaning and repair', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfout')
  const id = await s.upload('/abstract.pdf', fx('abstract.pdf'))
  await open(page, id)
  await tool(page, 'More tools')
  let panel = await openTool(page, 'Pages to pictures')
  await panel.getByLabel('Format').selectOption('webp')
  await noOverlaps(page, 'pictures')
  await shot(page, info.project.name, 'pictures-form')
  await panel.getByRole('button', { name: 'Make pictures' }).click()
  await done(page, /Made abstract/)
  panel = await openTool(page, 'Print layout')
  await panel.getByRole('radio', { name: 'Booklet' }).check()
  await noOverlaps(page, 'layout')
  await shot(page, info.project.name, 'layout-form')
  await panel.getByRole('button', { name: 'Make PDF' }).click()
  await done(page, /abstract \(booklet\)\.pdf/)
  panel = await openTool(page, 'Remove comments and hidden data')
  await expect(panel.locator('fieldset[aria-label="Remove"], p.muted').first()).toBeVisible({ timeout: 30_000 })
  await noOverlaps(page, 'sanitize')
  await shot(page, info.project.name, 'sanitize-form')
  panel = await openTool(page, 'Repair')
  await panel.getByRole('button', { name: 'Repair the file' }).click()
  await done(page, /Written anew|Repaired/)
  await shot(page, info.project.name, 'repair-done')
  if (isPhone(info)) await page.locator('aside.pdf-panel').getByRole('button', { name: 'Close panel' }).click()
})
