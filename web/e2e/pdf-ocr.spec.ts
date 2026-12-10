// Recognise text on PP-OCR (docs/decisions.md, "Text recognition on
// PP-OCR"), at desktop, phone and iPhone (WebKit): a two-column scan and a
// photo of a page taken at an angle become PDFs with a text layer whose
// words read in the page's order, selectable in the viewer, and the
// panel says which model read them. The pictures are the quality check's
// public-domain samples (internal/ocrengine/testdata/quality). Skips
// without the recognition helper (scripts/build-ocr-helper.sh).
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { shot, watchPolicy } from './helpers'
import { open, person, tool } from './pdfpage'

const sample = (n: string) => readFileSync(fileURLToPath(new URL(`../../internal/ocrengine/testdata/quality/${n}`, import.meta.url)))
test.setTimeout(240_000)

// The policy is watched in Chromium; WebKit reports a stylesheet of the
// PDF viewer's own on every PDF page (todo.md), not this feature's.
let policy: string[] = []
test.beforeEach(({ page, browserName }) => {
  policy = browserName === 'chromium' ? watchPolicy(page) : []
})
test.afterEach(() => expect(policy, 'no policy violations').toEqual([]))

// recognise opens Recognise text in More tools, presses it and waits for
// its line (the background job's notification). The tool's heading and its button share the name: the heading
// is the one with aria-expanded.
async function recognise(page: Page) {
  await tool(page, 'More tools')
  const panel = page.locator('aside.pdf-panel')
  const head = panel.locator('button[aria-expanded]', { hasText: 'Recognise text' })
  if ((await head.getAttribute('aria-expanded')) !== 'true') await head.click()
  await panel.locator('button:not([aria-expanded])', { hasText: 'Recognise text' }).click()
  await expect(panel.getByText(/\d+ words on 1 page/)).toBeVisible({ timeout: 180_000 })
}

// COPIED are words of one line of the two-column scan (the second a tight
// line, whose words pdftotext -raw ran together before the layer wrote
// spaces and set them at the line's size), apart in what a copy from the
// viewer takes.
const COPIED = [/Nepheline\s+basalts\s+and\s+liparites/, /superficial\s+rocks\s+is\s+characteristic\s+of\s+certain\s+regions/]

// layer is the viewer's text layer of page 1, as the person can select it.
const layer = (page: Page) => page.locator('.page[data-page-number="1"] .textLayer')

test('a two-column scan and a tilted photo become searchable in reading order', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfocr')
  // Two columns: the left one is read to its end before the right one.
  const col = await s.upload('/twocol.jpg', sample('twocol.jpg'))
  const two = await s.json('POST', '/pdf/new', { folder: '/', name: 'Angola', from: 'images', images: [col] })
  test.skip(!(await s.json('GET', `/pdf/${two.id}`)).ocr, 'no recognition helper (scripts/build-ocr-helper.sh)')
  await open(page, two.id)
  await recognise(page)
  const text = (await s.paragraphs(two.id)).map((p) => p.text).join('\n')
  const at = (w: string) => text.indexOf(w)
  for (const w of ['Nepheline', 'Bushmen', 'Ambriz', 'Communications']) expect(at(w), w).toBeGreaterThanOrEqual(0)
  // Left column top, left bottom, right top, right bottom.
  expect(at('Nepheline')).toBeLessThan(at('Bushmen'))
  expect(at('Bushmen')).toBeLessThan(at('Ambriz'))
  expect(at('Ambriz')).toBeLessThan(at('Communications'))
  // The words are in the viewer's text layer, so they select and copy.
  await expect(layer(page).getByText('Ambriz', { exact: false }).first()).toBeAttached({ timeout: 30_000 })
  // What a copy from the viewer takes (the whole text layer selected): the
  // words apart, as the layer writes a space between a line's words, and
  // the left column before the right one.
  const copied = await layer(page).evaluate((el) => {
    const r = document.createRange()
    r.selectNodeContents(el)
    getSelection()!.removeAllRanges()
    getSelection()!.addRange(r)
    return getSelection()!.toString()
  })
  for (const words of COPIED) expect(copied, words.source).toMatch(words)
  expect(copied.indexOf('Nepheline')).toBeLessThan(copied.indexOf('Ambriz'))
  await shot(page, info, 'pdf-ocr-columns')

  // A page photographed at an angle: its words, in order.
  const pic = await s.upload('/photo.jpg', sample('photo.jpg'))
  const photo = await s.json('POST', '/pdf/new', { folder: '/', name: 'Photo', from: 'images', images: [pic] })
  await open(page, photo.id)
  await recognise(page)
  const words = (await s.paragraphs(photo.id)).map((p) => p.text).join(' ')
  expect(words).toMatch(/EDITORIAL INTRODUCTION/)
  expect(words.indexOf('Hogarth')).toBeGreaterThan(words.indexOf('Griffiths'))
  expect(words.indexOf('CHISHOLM')).toBeGreaterThan(words.indexOf('Hogarth'))
  await expect(layer(page).getByText('Hogarth', { exact: false }).first()).toBeAttached({ timeout: 30_000 })
  await shot(page, info, 'pdf-ocr-photo')
})
