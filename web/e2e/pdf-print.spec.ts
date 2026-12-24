// Print for a PDF: the dialog, the keys, who may, and the way every
// browser can print, pages drawn as pictures (screens/pdf/print/send.ts).
// The other way, a PDF of the chosen pages in a frame, needs Chromium's
// PDF viewer: pdf-print-frame.spec.ts.
import { readFileSync } from 'node:fs'
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { audit } from './a11y'
import { expectInside, isPhone, shot, shotThemes, watchPolicy } from './helpers'
import { open, person, toolButton } from './pdfpage'
import { makePdf, type PageSpec } from './pdfgen'
import { dialog, pressPrint, printed, record, send } from './pdfprint'

const fx = (n: string) => readFileSync(new URL(`fixtures/${n}`, import.meta.url))
const upright = (n: number): PageSpec => ({ w: 400, h: 600, lines: [`Page ${n} of the report`] })
const pagesOf = (n: number) => Array.from({ length: n }, (_, i) => upright(i + 1))
const chromium = (info: TestInfo) => (info.project.use.browserName ?? info.project.use.defaultBrowserType) === 'chromium'

test.setTimeout(180_000)

// handed is what is on the page for print: each picture's page and shape.
const handed = (page: Page) => page.locator('.pdf-print-pages img').evaluateAll((els) =>
  (els as HTMLImageElement[]).map((i) => ({ page: i.alt, upright: i.naturalHeight > i.naturalWidth })))
const names = async (page: Page) => (await handed(page)).map((h) => h.page)

// plainViewer makes Files open PDFs in its own viewer, as a server
// without the PDF engine does.
async function plainViewer(page: Page) {
  await page.route((u) => u.pathname.startsWith('/files'), async (route) => {
    const r = await route.fetch()
    const body = await r.text()
    await route.fulfill({ response: r, body: body.replace(/"pdf":\{[^{}]*\}/, '"pdf":null') })
  })
}

test('choosing pages in the workspace', async ({ page, baseURL }, info) => {
  await record(page, false)
  const csp = watchPolicy(page)
  const s = await person(page, info, baseURL!, 'print')
  const id = await s.upload('/Report.pdf', makePdf(pagesOf(12)))
  await open(page, id)
  await page.locator('.page[data-page-number="4"]').evaluate((el) => el.scrollIntoView({ block: 'start' }))
  await expect(page.locator('.pdf-pageno').first()).toHaveText(isPhone(info) ? '4 of 12' : 'of 12')
  if (!isPhone(info)) await expect(page.getByLabel('Page', { exact: true })).toHaveValue('4')
  await pressPrint(page, info)
  const d = dialog(page)
  await expect(d.getByRole('radio', { name: 'All pages' })).toBeChecked()
  await expect(d.getByRole('status')).toHaveText('12 pages')
  await d.getByRole('radio', { name: 'Pages', exact: true }).check()
  const field = d.getByLabel('Page numbers')
  const go = d.getByRole('button', { name: 'Print', exact: true })
  await expect(go).toBeDisabled()
  await field.fill('1-3, 14')
  await expect(d.getByRole('alert')).toHaveText('Pages 1 to 12')
  await expect(go).toBeDisabled()
  await field.fill('1-3, 5, 8-10')
  await expect(d.getByRole('status')).toHaveText('7 pages')
  await expectInside(d)
  // Hearth's own look, not that of pdf.js's stylesheet.
  const look = await d.evaluate((el) => { const c = getComputedStyle(el); return [c.fontFamily === getComputedStyle(document.body).fontFamily, c.paddingTop] })
  expect(look).toEqual([true, '0px'])
  expect((await audit(page, info, 'pdf print', [], 'dialog[open]')).fresh).toEqual([])
  await shotThemes(page, info, 'pdf-print')
  await send(page)
  expect(await names(page)).toEqual([1, 2, 3, 5, 8, 9, 10].map((n) => `Page ${n}`))

  // On paper: those pages, one to a sheet of the document's own size, and
  // nothing of Hearth around them.
  await page.emulateMedia({ media: 'print' })
  await expect(page.locator('#root')).toBeHidden()
  await expect(page.locator('.pdf-print-pages img').first()).toBeVisible()
  if (chromium(info)) {
    const pdf = (await page.pdf({ preferCSSPageSize: true })).toString('latin1')
    expect(pdf.match(/\/Type\s*\/Page\b/g)).toHaveLength(7)
    const sizes = [...pdf.matchAll(/\/MediaBox\s*\[([^\]]*)\]/g)].map((m) => m[1].trim().split(/\s+/).map((v) => Math.round(Number(v))).join(' '))
    expect(new Set(sizes)).toEqual(new Set(['0 0 400 600']))
  }
  await shot(page, info, 'pdf-print-paper')
  await page.emulateMedia({ media: null })

  // The keys open the same dialog; the page in view, whatever the side.
  await page.keyboard.press('ControlOrMeta+p')
  await d.getByRole('radio', { name: 'Current page (4)' }).check()
  await expect(d.getByLabel('Odd or even')).toHaveCount(0)
  await send(page)
  expect(await names(page)).toEqual(['Page 4'])

  await page.keyboard.press('ControlOrMeta+p')
  await d.getByLabel('Odd or even').selectOption('even')
  await send(page)
  expect(await names(page)).toEqual([2, 4, 6, 8, 10, 12].map((n) => `Page ${n}`))
  expect(await printed(page)).toBe(3)
  expect(csp).toEqual([])
})

test('a page lying the other way is turned to fill the paper', async ({ page, baseURL }, info) => {
  await record(page, false)
  const s = await person(page, info, baseURL!, 'printturn')
  const id = await s.upload('/Mixed.pdf', makePdf([upright(1), { w: 600, h: 400, lines: ['Wide'] }, { w: 600, h: 400, rotate: 90, lines: ['Turned'] }]))
  await open(page, id)
  await pressPrint(page, info)
  await send(page)
  expect(await handed(page)).toEqual([1, 2, 3].map((n) => ({ page: `Page ${n}`, upright: true })))
})

test('marks and what is not saved', async ({ page, baseURL }, info) => {
  await record(page, false)
  const s = await person(page, info, baseURL!, 'printmarks')
  const plain = await s.upload('/Plain.pdf', makePdf([upright(1)]))
  const id = await s.upload('/Marked.pdf', makePdf([upright(1)]))
  const etag = (await s.json('GET', `/pdf/${id}`)).etag
  await s.json('POST', `/pdf/${id}/edit`, { etag, ops: [{ op: 'stamp', page: 1, rect: [60, 200, 300, 260], stamp: 'approved' }] })
  // ink is how many pixels of the picture are not near white.
  const ink = () => page.locator('.pdf-print-pages img').evaluate(async (img: HTMLImageElement) => {
    const c = document.createElement('canvas')
    c.width = 400
    c.height = 600
    const x = c.getContext('2d')!
    x.drawImage(img, 0, 0, 400, 600)
    return x.getImageData(0, 0, 400, 600).data.filter((v, i) => i % 4 === 1 && v < 230).length
  })
  await open(page, plain)
  await pressPrint(page, info)
  await send(page)
  const bare = await ink()
  await open(page, id)
  await pressPrint(page, info)
  await send(page)
  expect(await ink()).toBeGreaterThan(bare + 200)
  await pressPrint(page, info)
  await dialog(page).getByRole('checkbox', { name: 'Comments and marks' }).uncheck()
  await send(page)
  expect(Math.abs(await ink() - bare)).toBeLessThan(20)
  // The file and the workspace are as they were.
  expect((await s.json('GET', `/pdf/${id}`)).etag).not.toBe(etag)
  await expect((await toolButton(page, 'Select and fill in'))).toBeVisible()

  // A form's value typed and not saved is on paper, and still to be saved.
  const form = await s.upload('/W-9.pdf', fx('fw9.pdf'))
  await open(page, form)
  await pressPrint(page, info)
  await dialog(page).getByRole('radio', { name: /^Current page/ }).check()
  await send(page)
  const empty = await ink()
  await page.locator('.annotationLayer input[type="text"]').first().fill('MMMMMMMMMMMMMMMMMMMM')
  const save = page.getByRole('button', { name: 'Save', exact: true })
  await expect(save).toBeEnabled()
  await page.keyboard.press('ControlOrMeta+p')
  await dialog(page).getByRole('radio', { name: /^Current page/ }).check()
  await send(page)
  expect(await ink()).toBeGreaterThan(empty + 50)
  await expect(save).toBeEnabled()
})

test('hundreds of pages: the tab stays usable, and Cancel stops', async ({ page, baseURL }, info) => {
  await record(page, false)
  const s = await person(page, info, baseURL!, 'printlong')
  const id = await s.upload('/Long.pdf', fx('long-300.pdf'))
  await open(page, id)
  await pressPrint(page, info)
  const d = dialog(page)
  await expect(d.getByRole('status')).toHaveText('300 pages')
  // The longest the page went without drawing a frame.
  await page.evaluate(() => {
    const w = window as unknown as { gap: number }
    w.gap = 0
    let last = performance.now()
    const tick = (t: number) => { w.gap = Math.max(w.gap, t - last); last = t; requestAnimationFrame(tick) }
    requestAnimationFrame(tick)
  })
  await d.getByRole('button', { name: 'Print', exact: true }).click()
  await expect(d.getByRole('status')).toHaveText(/^Preparing page (1\d|2\d) of 300$/, { timeout: 60_000 })
  const gap = await page.evaluate(() => (window as unknown as { gap: number }).gap)
  console.log(`[${info.project.name}] printing 300 pages: longest frame ${Math.round(gap)} ms`)
  expect(gap).toBeLessThan(1000)
  await d.getByRole('button', { name: 'Cancel' }).click()
  await expect(d).toBeHidden()
  await page.waitForTimeout(1500)
  expect(await printed(page)).toBe(0)
  await expect(page.locator('.pdf-print-pages')).toHaveCount(0)
})

test('a PDF that does not allow printing', async ({ page, baseURL }, info) => {
  await record(page, false)
  const s = await person(page, info, baseURL!, 'printno')
  const made = await s.upload('/Open.pdf', makePdf(pagesOf(2)))
  const id = (await s.json('POST', `/pdf/${made}/protect`, { owner: 'owner-pw', printing: 'none', changes: 'any-except-extract' })).id as number
  const reason = (await s.json('GET', `/pdf/${id}`)).restricted.print as string
  expect(reason).toMatch(/^This PDF .*printing$/)
  await open(page, id)
  const button = isPhone(info) ? await toolButton(page, 'Print') : page.getByRole('button', { name: 'Print', exact: true })
  await expect(button).toHaveAttribute('aria-disabled', 'true')
  await button.click({ force: true })
  await expect(page.locator('.toast', { hasText: reason }).last()).toBeVisible()
  if (isPhone(info)) await page.keyboard.press('Escape')
  await page.keyboard.press('ControlOrMeta+p')
  await expect(dialog(page)).toBeHidden()

  // The same file in Files' own viewer and in Read.
  const says = async () => {
    await expect(dialog(page)).toContainText("This PDF doesn't allow printing")
    await expect(dialog(page).getByRole('button', { name: 'Print', exact: true })).toHaveCount(0)
    await dialog(page).getByRole('button', { name: 'Close' }).last().click()
  }
  await plainViewer(page)
  await page.goto(`/files/id/${id}`)
  await page.getByRole('link', { name: 'Open (protected).pdf', exact: true }).click()
  const viewer = page.locator('.viewer')
  await expect(viewer.getByLabel('Page 1')).toBeVisible({ timeout: 30_000 })
  await viewer.getByRole('button', { name: 'Print', exact: true }).click()
  await says()
  await page.goto(`/reader/${id}`)
  await expect(page.locator('.rpdf canvas').first()).toBeVisible({ timeout: 30_000 })
  await page.getByRole('button', { name: 'More', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Print' }).click()
  await says()
  expect(await printed(page)).toBe(0)
})

test("Files' viewer and Read", async ({ page, baseURL }, info) => {
  await record(page, false)
  const s = await person(page, info, baseURL!, 'printview')
  const id = await s.upload('/Report.pdf', makePdf(pagesOf(5)))
  await s.upload('/Second.pdf', makePdf(pagesOf(1)))
  await plainViewer(page)
  await page.goto('/files')
  await page.getByRole('link', { name: 'Report.pdf', exact: true }).click()
  const viewer = page.locator('.viewer')
  const third = viewer.getByLabel('Page 3', { exact: true })
  await expect(viewer.getByRole('button', { name: 'Print', exact: true })).toBeVisible({ timeout: 30_000 })
  await third.evaluate((c) => c.scrollIntoView({ block: 'start' }))
  await page.keyboard.press('ControlOrMeta+p')
  const d = dialog(page)
  await d.getByRole('radio', { name: 'Current page (3)' }).check()
  await shot(page, info, 'pdf-print-viewer')
  // The dialog's keys are its own: the viewer neither moves nor closes.
  await d.getByRole('radio', { name: 'Pages', exact: true }).check()
  await d.getByLabel('Page numbers').fill('2,4')
  await page.keyboard.press('ArrowRight')
  await expect(page.getByRole('dialog', { name: 'Report.pdf' })).toBeAttached()
  await send(page)
  expect(await names(page)).toEqual(['Page 2', 'Page 4'])
  await page.keyboard.press('ControlOrMeta+p')
  await expect(d).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(d).toBeHidden()
  await expect(viewer).toBeVisible()

  await page.goto(`/reader/${id}`)
  await expect(page.locator('.rpdf canvas').first()).toBeVisible({ timeout: 30_000 })
  await page.getByRole('button', { name: 'More', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Print' }).click()
  await d.getByLabel('Odd or even').selectOption('odd')
  await send(page)
  expect(await names(page)).toEqual(['Page 1', 'Page 3', 'Page 5'])
})

test('a public link prints only when it allows downloads', async ({ page, baseURL }, info) => {
  await record(page, false)
  const s = await person(page, info, baseURL!, 'printlink')
  await s.upload('/Report.pdf', makePdf(pagesOf(2)))
  const link = (more: object) => s.json('POST', '/shares', { path: '/Report.pdf', type: 'link', permissions: 1, ...more })
  const [free, hidden] = [await link({}), await link({ hideDownload: true })]
  await page.goto(`/s/${hidden.token}`)
  await expect(page.getByLabel('Page 1')).toBeVisible({ timeout: 30_000 })
  await expect(page.getByLabel('Page 1')).toHaveCSS('aspect-ratio', /400\s*\/\s*600/)
  await expect(page.getByRole('button', { name: 'Print' })).toHaveCount(0)
  await page.keyboard.press('ControlOrMeta+p')
  await expect(dialog(page)).toHaveCount(0)
  await page.goto(`/s/${free.token}`)
  await page.getByRole('button', { name: 'Print', exact: true }).click()
  await shot(page, info, 'pdf-print-link')
  await send(page)
  expect(await names(page)).toEqual(['Page 1', 'Page 2'])
})
