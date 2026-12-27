// PDF editing fidelity in the browser (docs/decisions.md, "PDF editing
// fidelity"): a person edits a paragraph in place in the middle of a
// justified two-column page, places and replaces a picture, fills and
// flattens a form, redacts a word and moves pages, and the page as pdf.js
// draws it afterwards is compared pixel by pixel with the page before,
// outside the edited boxes: nothing else may move or change. Also: a
// signed PDF asks before a change that breaks its signature, and a letter
// the paragraph's font lacks is asked about at the paragraph rather than
// drawn in another face. On phones (Maintainer: edit on a desktop) only that
// an edit in the sheet applies and nothing breaks.
//
// fixtures/two-columns.pdf is LibreOffice's export of a two-column page
// written for the tests (internal/pdfops/fidelity/testdata); signed.pdf is
// that file signed with a throwaway test certificate by the fidelity
// harness; fw9.pdf is the IRS's Form W-9 (public domain).
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test } from '@playwright/test'
import { isPhone, shot, watchPolicy } from './helpers'
import { canvasOf, differs, editor, goToPage, keep, open, person, pointIn, settle, showLine, startText, tool, touchBar, waitForChange, type Para, type Rect } from './pdfpage'

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
test.setTimeout(180_000)


// middleBlock is a block of the first column's running text that occurs
// once on the page (the page repeats a paragraph), nearest the middle.
// (LibreOffice tags every line of this page as a paragraph of its own, so
// its blocks are lines.)
function middleBlock(ps: Para[]) {
  const once = (t: string) => ps.filter((p) => p.text === t).length === 1
  const body = ps.filter((p) => p.rect[0] < 200 && p.text.split(/\s+/).length >= 5 && once(p.text))
  return body[Math.floor(body.length / 2)]
}

// swap exchanges two words in the middle of a line (no new letters).
function swap(text: string) {
  const w = text.split(/\s+/)
  const k = Math.floor(w.length / 2)
  ;[w[k - 1], w[k]] = [w[k], w[k - 1]]
  return w.join(' ')
}

let policy: string[] = []
test.beforeEach(({ page }) => {
  policy = watchPolicy(page)
  page.on('pageerror', (e) => console.log('pageerror:', e.message))
})
test.afterEach(() => expect(policy, 'no policy violations').toEqual([]))

const A4 = 595.3

test('editing a block in a justified column changes nothing else', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'desktop editing')
  const s = await person(page, info, baseURL!, 'fidblock')
  const id = await s.upload('/two-columns.pdf', fx('two-columns.pdf'))
  await open(page, id)
  const target = middleBlock(await s.paragraphs(id))
  await showLine(page, target.rect, A4)
  await keep(page, 1, 'before')
  await startText(page)
  // A click in the block's first row puts the caret there; nothing on
  // the page moves while the block is open.
  const at = await pointIn(page, 1, target.rect, 0.5, 0.5, A4)
  await page.mouse.click(at.x, at.y)
  await expect(editor(page)).toBeFocused()
  await shot(page, info, 'pdf-fidelity-block-editing')
  expect((await differs(page, 1, 'before', [], A4)).outside).toBe(0)
  const text = swap(target.text)
  await page.keyboard.press('ControlOrMeta+a')
  await page.keyboard.insertText(text)
  await page.keyboard.press('Escape')
  await expect.poll(async () => (await s.paragraphs(id)).map((p) => p.text), { timeout: 30_000 }).toContain(text)
  await waitForChange(page, 1, 'before', A4)
  const after = (await s.paragraphs(id)).find((p) => p.text === text)!
  const d = await differs(page, 1, 'before', [target.rect, after.rect], A4)
  expect(d.sized).toBe(true)
  expect(d.outside, 'pixels changed outside the edited block').toBe(0)
  expect(d.inside).toBeGreaterThan(0)
  await showLine(page, target.rect, A4)
  await shot(page, info, 'pdf-fidelity-block-after')
  // Reopened, the page is drawn exactly as it was after the edit.
  const picture = () => page.evaluate((sel) => (document.querySelector(sel) as HTMLCanvasElement).toDataURL(), canvasOf(1))
  const edited = await picture()
  await page.reload()
  await expect(page.locator(canvasOf(1)).first()).toBeVisible({ timeout: 30_000 })
  await settle(page, 1)
  expect(await picture() === edited, 'the reopened page differs').toBe(true)
})

test('a picture placed and replaced; the rest stays', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'desktop editing')
  const s = await person(page, info, baseURL!, 'fidpic')
  const id = await s.upload('/two-columns.pdf', fx('two-columns.pdf'))
  await s.upload('/photo.png', fx('photo.png'))
  await s.upload('/sunset.png', fx('sunset.png'))
  await open(page, id)
  await keep(page, 1, 'before')
  await tool(page, 'Edit text and pictures')
  const panel = page.locator('.pdf-panel')
  await panel.getByRole('button', { name: 'Add a picture' }).click()
  const pick = page.getByRole('dialog', { name: 'Picture to add' })
  await pick.getByRole('option', { name: /photo\.png/ }).click()
  await waitForChange(page, 1, 'before', A4)
  const pics = (await s.json('GET', `/pdf/${id}/images?page=1`)).images as { image: number; rect: Rect }[]
  expect(pics.length).toBe(1)
  let d = await differs(page, 1, 'before', [pics[0].rect], A4)
  expect(d.outside, 'pixels changed outside the placed picture').toBe(0)
  await keep(page, 1, 'placed')
  // The picture just placed is selected: Replace is the panel's.
  await expect(page.getByRole('group', { name: `Picture ${pics[0].image}` })).toBeVisible({ timeout: 30_000 })
  await panel.getByRole('button', { name: 'Replace', exact: true }).click()
  const repl = page.getByRole('dialog', { name: 'Replace with' })
  await repl.getByRole('option', { name: /sunset\.png/ }).click()
  await waitForChange(page, 1, 'placed', A4)
  d = await differs(page, 1, 'before', [pics[0].rect], A4)
  expect(d.outside, 'pixels changed outside the replaced picture').toBe(0)
  await shot(page, info, 'pdf-fidelity-picture')
})

test('a form filled and flattened; only the fields change', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'desktop editing')
  const s = await person(page, info, baseURL!, 'fidform')
  const id = await s.upload('/fw9.pdf', fx('fw9.pdf'))
  await open(page, id)
  await keep(page, 1, 'before')
  const field = page.locator('.page[data-page-number="1"] .annotationLayer input[type="text"]').first()
  await field.fill('Ada Lovelace')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect.poll(() => s.versions('/fw9.pdf'), { timeout: 30_000 }).toBeGreaterThan(0)
  await expect(page.locator('.page[data-page-number="1"] .annotationLayer input[type="text"]').first()).toHaveValue('Ada Lovelace', { timeout: 30_000 })
  // pdf.js draws fields above the page: the page itself is unchanged.
  expect((await differs(page, 1, 'before', [], 612)).outside).toBe(0)
  const fields = ((await s.json('GET', `/pdf/${id}/fields`)).fields as { page: number; rect: number[] }[]).filter((f) => f.page === 1 && f.rect?.length === 4)
  await tool(page, 'Prepare form')
  await page.locator('.pdf-panel').getByRole('button', { name: 'Flatten form' }).click()
  await page.getByRole('button', { name: 'Flatten', exact: true }).click()
  await waitForChange(page, 1, 'before', 612)
  const d = await differs(page, 1, 'before', fields.map((f) => f.rect as Rect), 612)
  expect(d.outside, 'pixels changed outside the fields').toBe(0)
  expect(d.inside).toBeGreaterThan(0)
  await shot(page, info, 'pdf-fidelity-flattened')
})

test('a redacted word; the rest of the page stays', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'desktop editing')
  const s = await person(page, info, baseURL!, 'fidredact')
  const id = await s.upload('/two-columns.pdf', fx('two-columns.pdf'))
  await open(page, id)
  await keep(page, 1, 'before')
  const found = (await s.json('POST', `/pdf/${id}/redact/preview`, { find: ['Genesis'] })).found as { matches: { page: number; rects: Rect[] }[] }[]
  const boxes = found[0].matches.filter((m) => m.page === 1).flatMap((m) => m.rects)
  expect(boxes.length).toBeGreaterThan(0)
  await tool(page, 'Redact')
  const panel = page.locator('.pdf-panel')
  await panel.getByLabel('Word or phrase to remove').fill('Genesis')
  await panel.getByRole('button', { name: 'Add', exact: true }).click()
  await panel.getByRole('button', { name: 'Redact into a new file' }).click()
  await expect(panel.getByText(/two-columns \(redacted\)\.pdf/)).toBeVisible({ timeout: 60_000 })
  await panel.getByRole('button', { name: 'Open the redacted file' }).click()
  await expect(page.locator('.pdf-name')).toHaveText('two-columns (redacted).pdf')
  await waitForChange(page, 1, 'before', A4)
  // Glyphs the box touches go whole: 2 points around each match.
  const d = await differs(page, 1, 'before', boxes.map((b) => [b[0] - 2, b[1] - 2, b[2] + 2, b[3] + 2] as Rect), A4)
  expect(d.outside, 'pixels changed outside the redacted words').toBe(0)
  await shot(page, info, 'pdf-fidelity-redacted')
})

test('moved pages look exactly as before', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'desktop editing')
  const s = await person(page, info, baseURL!, 'fidmove')
  const id = await s.upload('/fw9.pdf', fx('fw9.pdf'))
  await open(page, id)
  await page.getByLabel('Page', { exact: true }).fill('6')
  await page.getByLabel('Page', { exact: true }).press('Enter')
  await expect(page.locator(canvasOf(6)).first()).toBeVisible({ timeout: 30_000 })
  await keep(page, 6, 'six')
  await page.getByLabel('Page', { exact: true }).fill('1')
  await page.getByLabel('Page', { exact: true }).press('Enter')
  await keep(page, 1, 'one')
  await tool(page, 'Pages')
  const panel = page.locator('.pdf-panel')
  await panel.getByRole('button', { name: 'Page 6', exact: true }).click()
  await panel.getByLabel('Move to page').fill('1')
  await panel.getByRole('button', { name: 'Move to' }).click()
  await expect.poll(() => s.versions('/fw9.pdf'), { timeout: 30_000 }).toBeGreaterThan(0)
  // The new version opens a moment later, where the view was left (page
  // 6): page 1 is gone to until it is the new version's, however the
  // opening and the jump fall in time.
  await expect.poll(async () => {
    await goToPage(page, 1)
    const d = await differs(page, 1, 'one', [], 612)
    return d.sized && d.outside > 0
  }, { timeout: 60_000, intervals: [300] }).toBe(true)
  expect((await differs(page, 1, 'six', [], 612)).outside, 'the old page 6, now first').toBe(0)
  await goToPage(page, 2)
  await expect(page.locator(canvasOf(2)).first()).toBeVisible({ timeout: 30_000 })
  expect((await differs(page, 2, 'one', [], 612)).outside, 'the old page 1, now second').toBe(0)
  await shot(page, info, 'pdf-fidelity-moved')
})

test('a signed PDF asks before a change that breaks its signature', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'desktop editing')
  const s = await person(page, info, baseURL!, 'fidsigned')
  const id = await s.upload('/signed.pdf', fx('signed.pdf'))
  await open(page, id)
  await tool(page, 'Pages')
  await page.locator('.pdf-panel').getByRole('button', { name: 'Right', exact: true }).click()
  const ask = page.getByRole('dialog', { name: 'Signed PDF' })
  await expect(ask).toContainText('This PDF is signed. This change makes its signature invalid.')
  await shot(page, info, 'pdf-fidelity-signed-ask')
  await ask.getByRole('button', { name: 'Cancel' }).click()
  expect(await s.versions('/signed.pdf')).toBe(0)
  await page.locator('.pdf-panel').getByRole('button', { name: 'Right', exact: true }).click()
  await page.getByRole('dialog', { name: 'Signed PDF' }).getByRole('button', { name: 'Change anyway' }).click()
  await expect.poll(() => s.versions('/signed.pdf'), { timeout: 30_000 }).toBe(1)
})

test('a letter the block\'s font lacks is asked about at the block', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'desktop editing')
  const s = await person(page, info, baseURL!, 'fidglyph')
  const id = await s.upload('/two-columns.pdf', fx('two-columns.pdf'))
  await open(page, id)
  const target = middleBlock(await s.paragraphs(id))
  await startText(page)
  await showLine(page, target.rect, A4)
  const at = await pointIn(page, 1, target.rect, 0.3, 0.5, A4)
  await page.mouse.click(at.x, at.y)
  await expect(editor(page)).toBeFocused()
  await page.keyboard.press('ControlOrMeta+End')
  await page.keyboard.insertText(' Žižek')
  const ask = page.locator('.pdf-te-note')
  await expect(ask).toContainText('Not in this font: Ž')
  await shot(page, info, 'pdf-fidelity-glyphs-ask')
  // Leaving waits for the answer: nothing is saved.
  await page.keyboard.press('Escape')
  await expect(ask).toHaveClass(/urgent/)
  expect(await s.versions('/two-columns.pdf')).toBe(0)
  await ask.getByRole('button', { name: 'Use a similar font' }).click()
  // A longer line wraps below itself, over the next line: kept as asked.
  const keepIt = page.locator('.pdf-te-note').getByRole('button', { name: 'Keep' })
  if (await keepIt.count()) await keepIt.click()
  await editor(page).press('Escape')
  await expect.poll(async () => (await s.paragraphs(id)).map((p) => p.text).join('\n'), { timeout: 30_000 }).toContain('Žižek')
})

test('phone: a block edited in place applies and nothing breaks', async ({ page, baseURL }, info) => {
  test.skip(!isPhone(info), 'the phone check')
  const s = await person(page, info, baseURL!, 'fidphone')
  const id = await s.upload('/two-columns.pdf', fx('two-columns.pdf'))
  await open(page, id)
  // A block near the top: the panel covers the lower part of a phone.
  const ps = await s.paragraphs(id)
  const target = ps.filter((p) => p.text.split(/\s+/).length >= 8 && ps.filter((o) => o.text === p.text).length === 1).sort((a, b) => a.rect[1] - b.rect[1])[0]
  const text = swap(target.text)
  await startText(page)
  const at = await pointIn(page, 1, target.rect, 0.5, 0.2, A4)
  await page.mouse.click(at.x, at.y)
  await expect(editor(page)).toBeFocused()
  await editor(page).fill(text)
  await touchBar(page).getByRole('button', { name: 'Done' }).click()
  await expect.poll(async () => (await s.paragraphs(id)).map((p) => p.text), { timeout: 30_000 }).toContain(text)
  await expect(page.locator(canvasOf(1)).first()).toBeVisible()
  await shot(page, info, 'pdf-fidelity-phone')
})
