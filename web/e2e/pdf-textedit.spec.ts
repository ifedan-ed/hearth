// Editing PDF text in place (docs/decisions.md, "Editing PDF text in
// place"), on a journal abstract made by LibreOffice (fixtures/abstract.pdf:
// justified paragraphs, two columns, subset fonts, kerned text): the caret
// lands on the clicked character; typing, selection by mouse and keys,
// copy and paste, bold, reflow inside the block's width, a block grown
// into the text below, undo and redo, saving and reopening; the outlines
// never cross the letters at three zooms; on phones the same in place,
// above the keyboard. Desktop and phone widths, in Chromium and WebKit
// (playwright.config.ts).
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { isPhone, shot, watchPolicy } from './helpers'
import { editor, open, person, pointIn, settle, startText, type Para } from './pdfpage'

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
test.setTimeout(240_000)
// US Letter: LibreOffice's page for the fixture.
const W = 612

let policy: string[] = []
test.beforeEach(({ page }) => {
  policy = watchPolicy(page)
  page.on('pageerror', (e) => console.log('pageerror:', e.message))
})
// In WebKit, pdf.js adds an inline stylesheet when its page is pressed
// (also outside text editing; docs/todo.md), which the page's policy
// refuses: that one is not this spec's to judge.
test.afterEach(({ browserName }) => expect(policy.filter((p) => browserName !== 'webkit' || !p.startsWith('Refused to apply a stylesheet')), 'no policy violations').toEqual([]))

// block is the first block whose text holds part.
const block = (ps: Para[], part: string) => ps.find((p) => p.text.includes(part))!

// begin opens the abstract with text editing on, ready to click.
async function begin(page: Page, baseURL: string, name: string) {
  const s = await person(page, test.info(), baseURL, name)
  const id = await s.upload('/abstract.pdf', fx('abstract.pdf'))
  await open(page, id)
  await startText(page)
  return { s, id, ps: await s.paragraphs(id) }
}

// value and selection of the editing field.
const field = (page: Page) => editor(page).evaluate((t: HTMLTextAreaElement) => ({ value: t.value, a: t.selectionStart, b: t.selectionEnd }))

// letterPoint is a point inside letter i of word in the pdf.js text layer
// (pdf.js's own placement of the page's text, independent of Hearth's
// engine): a click there must put the caret at that letter.
async function letterPoint(page: Page, word: string, i: number) {
  return page.evaluate(([word, i]) => {
    const layer = document.querySelector('.page[data-page-number="1"] .textLayer')
    if (!layer) return null
    const walk = document.createTreeWalker(layer, NodeFilter.SHOW_TEXT)
    for (let node = walk.nextNode(); node; node = walk.nextNode()) {
      const at = node.textContent?.indexOf(word) ?? -1
      if (at < 0) continue
      const r = document.createRange()
      r.setStart(node, at + i)
      r.setEnd(node, at + i + 1)
      const b = r.getBoundingClientRect()
      return { x: b.left + b.width * 0.3, y: b.top + b.height * 0.6 }
    }
    return null
  }, [word, i] as const)
}

test('a click puts the caret on the clicked letter; typing, selecting, copy and paste, bold', async ({ page, baseURL, browserName }) => {
  test.skip(isPhone(test.info()), 'desktop editing')
  const { s, id, ps } = await begin(page, baseURL!, 'tecaret')
  const methods = block(ps, 'Methods:')
  // The caret: in "ordering", on its fourth letter.
  const p = (await letterPoint(page, 'ordering', 3))!
  await page.mouse.click(p.x, p.y)
  await expect(editor(page)).toBeFocused()
  const f = await field(page)
  const want = f.value.indexOf('ordering') + 3
  expect(Math.abs(f.a - want), `caret at ${f.a}, letter at ${want}`).toBeLessThanOrEqual(1)
  expect(f.a).toBe(f.b)
  // The caret: a line one letter high on the clicked letter's baseline.
  const caret = page.locator('.pdf-te-caret')
  await expect(caret).toBeAttached()
  expect((await caret.boundingBox())!.height).toBeGreaterThan(8)
  await expect(page.locator('.pdf-te-outline.edit')).toBeVisible()
  await shot(page, test.info(), `pdf-te-caret-${browserName}`)

  // Typing: the draft is drawn by the engine's layout, in the block.
  await page.keyboard.press('ControlOrMeta+ArrowLeft')
  await page.keyboard.insertText('carefully.x')
  await page.keyboard.press('Backspace')
  await page.keyboard.press('ArrowLeft')
  await page.keyboard.press('Delete')
  await page.keyboard.insertText(' ')
  await expect(page.locator('.pdf-te-page path').first()).toBeAttached({ timeout: 15_000 })
  expect((await field(page)).value).toContain('by carefully ordering')

  // Selection by keys: three letters.
  await page.keyboard.press('Shift+ArrowRight')
  await page.keyboard.press('Shift+ArrowRight')
  await page.keyboard.press('Shift+ArrowRight')
  let g = await field(page)
  expect(g.b - g.a).toBe(3)
  await expect(page.locator('.pdf-te-sel').first()).toBeVisible()
  // Selection by mouse: a drag across "three months".
  const t0 = (await letterPoint(page, 'three months', 0))!
  const t1 = (await letterPoint(page, 'three months', 11))!
  await page.mouse.move(t0.x - 1, t0.y)
  await page.mouse.down()
  await page.mouse.move(t1.x + 3, t1.y, { steps: 5 })
  await page.mouse.up()
  g = await field(page)
  expect(g.value.slice(g.a, g.b).trim()).toMatch(/^three month/)
  // A double click takes the word.
  await page.mouse.dblclick(t0.x + 2, t0.y)
  g = await field(page)
  expect(g.value.slice(g.a, g.b)).toBe('three')

  // Copy and paste, as plain text, in the field's own way.
  if (browserName === 'chromium') await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
  await page.keyboard.press('ControlOrMeta+c')
  await page.keyboard.press('ControlOrMeta+End')
  await page.keyboard.insertText(' ')
  await page.keyboard.press('ControlOrMeta+v')
  await expect.poll(async () => (await field(page)).value.trimEnd().endsWith('who books. three')).toBe(true)

  // Bold on "the" (the page embeds the serif's bold, a subset holding
  // the letters of the bold labels, t, h and e among them).
  const the = (await field(page)).value.indexOf('the cost')
  await editor(page).evaluate((t: HTMLTextAreaElement, at) => { t.setSelectionRange(at, at + 3); document.dispatchEvent(new Event('selectionchange')) }, the)
  const bold = page.locator('.pdf-te-bar').getByRole('button', { name: 'Bold' })
  await expect(bold).toBeEnabled()
  await bold.click()
  await expect(bold).toHaveAttribute('aria-pressed', 'true')
  await shot(page, test.info(), `pdf-te-typing-${browserName}`)

  // Leaving saves; the file has the new text after reopening.
  await page.keyboard.press('Escape')
  await expect.poll(async () => block(await s.paragraphs(id), 'Methods:')?.text ?? '', { timeout: 30_000 }).toContain('by carefully ordering')
  await page.reload()
  await settle(page, 1)
  expect(block(await s.paragraphs(id), 'Methods:').text).toContain('who books. three')
  expect(methods.text).not.toContain('carefully')
})

test('text reflows inside the block; grown into the text below it asks; undo and redo', async ({ page, baseURL, browserName }) => {
  test.skip(isPhone(test.info()), 'desktop editing')
  const { s, id, ps } = await begin(page, baseURL!, 'tereflow')
  // The abstract's block: the heading "1. Introduction" lies below it.
  const col = block(ps, 'Background:')
  const before = (await s.json('GET', `/pdf/${id}`)).etag as string
  const at = await pointIn(page, 1, col.rect, 0.2, 0.05, W)
  await page.mouse.click(at.x, at.y)
  await expect(editor(page)).toBeFocused()
  const box0 = (await page.locator('.pdf-te-outline.edit').boundingBox())!
  await page.keyboard.press('ControlOrMeta+End')
  await page.keyboard.insertText(' Scheduling by hand costs every department far more than it knows, in idle hours and in long queues, and the queues grow every week while the instruments stand idle.')
  // The block grows downward inside its width: same left, right and top.
  await expect.poll(async () => (await page.locator('.pdf-te-outline.edit').boundingBox())!.height, { timeout: 15_000 }).toBeGreaterThan(box0.height + 8)
  const box1 = (await page.locator('.pdf-te-outline.edit').boundingBox())!
  expect(Math.abs(box1.x - box0.x)).toBeLessThan(1.5)
  expect(box1.x + box1.width).toBeLessThanOrEqual(box0.x + box0.width + 1.5)
  expect(Math.abs(box1.y - box0.y)).toBeLessThan(1.5)
  // It runs into the paragraph below it: asked at the block, nothing moved.
  const note = page.locator('.pdf-te-note')
  await expect(note).toContainText('Runs into the text below')
  await shot(page, test.info(), `pdf-te-overlap-${browserName}`)
  await page.keyboard.press('Escape')
  await expect(note).toHaveClass(/urgent/)
  await note.getByRole('button', { name: 'Shrink to fit' }).click()
  await expect(note).toHaveCount(0)
  const box2 = (await page.locator('.pdf-te-outline.edit').boundingBox())!
  expect(box2.y + box2.height).toBeLessThanOrEqual(box0.y + box0.height + 3)
  await shot(page, test.info(), `pdf-te-shrunk-${browserName}`)
  await editor(page).press('Escape')
  await expect.poll(async () => (await s.paragraphs(id)).some((p) => p.text.includes('the instruments stand idle.')), { timeout: 30_000 }).toBe(true)

  // Undo writes back the file as it was; redo saves the change again.
  const undo = page.getByRole('button', { name: 'Undo' })
  await expect(undo).toBeEnabled({ timeout: 30_000 })
  await undo.click()
  await expect.poll(async () => (await s.paragraphs(id)).some((p) => p.text.includes('the instruments stand idle')), { timeout: 30_000 }).toBe(false)
  const raw = await s.raw('/abstract.pdf')
  expect(raw.equals(fx('abstract.pdf')), 'undo gives back the original bytes').toBe(true)
  expect((await s.json('GET', `/pdf/${id}`)).etag).not.toBe(before)
  await page.getByRole('button', { name: 'Redo' }).click()
  await expect.poll(async () => (await s.paragraphs(id)).some((p) => p.text.includes('the instruments stand idle')), { timeout: 30_000 }).toBe(true)
  // And by the keys, with no field focused.
  await page.locator('.pdf-scroll').focus()
  await page.keyboard.press('ControlOrMeta+z')
  await expect.poll(async () => (await s.paragraphs(id)).some((p) => p.text.includes('the instruments stand idle')), { timeout: 30_000 }).toBe(false)
})

test('outlines never cross the letters, at three zooms', async ({ page, baseURL, browserName }) => {
  test.skip(isPhone(test.info()), 'desktop editing')
  const { ps } = await begin(page, baseURL!, 'teoutline')
  const results = block(ps, 'Results:')
  for (const zoom of [0, 1, 2]) {
    if (zoom) {
      await page.getByRole('button', { name: 'Zoom in' }).click()
      await settle(page, 1)
    }
    const at = await pointIn(page, 1, results.rect, 0.4, 0.5, W)
    await page.mouse.move(at.x, at.y)
    const outline = page.locator('.pdf-te-outline.hover')
    await expect(outline).toBeVisible()
    if (zoom === 1) await shot(page, test.info(), `pdf-te-hover-${browserName}`)
    // The ring the outline is drawn on, and the block's ink inside it:
    // no dark pixel of the page on the ring, and dark pixels inside.
    const r = await page.evaluate(() => {
      const o = document.querySelector('.pdf-te-outline.hover')!.getBoundingClientRect()
      const c = document.querySelector('.page[data-page-number="1"] .canvasWrapper canvas') as HTMLCanvasElement
      const cb = c.getBoundingClientRect()
      const k = c.width / cb.width
      const data = c.getContext('2d')!.getImageData(0, 0, c.width, c.height).data
      const dark = (x: number, y: number) => {
        const px = Math.round((x - cb.left) * k)
        const py = Math.round((y - cb.top) * k)
        if (px < 0 || py < 0 || px >= c.width || py >= c.height) return false
        return data[(py * c.width + px) * 4] < 140
      }
      let ring = 0
      let inside = 0
      for (let x = o.left; x <= o.right; x += 0.5) { if (dark(x, o.top + 0.5) || dark(x, o.bottom - 0.5)) ring++ }
      for (let y = o.top; y <= o.bottom; y += 0.5) { if (dark(o.left + 0.5, y) || dark(o.right - 0.5, y)) ring++ }
      for (let y = o.top + 2; y < o.bottom - 2; y += 1) for (let x = o.left + 2; x < o.right - 2; x += 1) if (dark(x, y)) inside++
      return { ring, inside }
    })
    expect(r.ring, `zoom step ${zoom}: letters under the outline`).toBe(0)
    expect(r.inside).toBeGreaterThan(50)
  }
})

// keyboard lays a simulated on-screen keyboard of h px over the page, as
// iOS Safari does: the visual viewport shrinks and nothing else changes
// (h 0 shuts it). Hearth's own watch (lib/viewport.ts) and the editor
// hear it as they hear a real one.
async function keyboard(page: Page, h: number) {
  await page.evaluate((h) => {
    const vv = window.visualViewport!
    Object.defineProperty(vv, 'height', { configurable: true, get: () => innerHeight - h })
    vv.dispatchEvent(new Event('resize'))
  }, h)
  await page.waitForTimeout(400)
}

// Phones edit in place, as computers do (Maintainer, 2026-11-30: "can edit be
// directly and smoother?"): a tap opens the block where it is, with the
// keyboard; no sheet. The line stays in view above the keyboard and the
// slim bar on it; the page is not drawn again while typing; Done saves,
// and the text is kept after a reload; Cancel keeps it as it was.
test('phone: a tap edits the text in place, the line above the keyboard; Done saves it', async ({ page, baseURL, browserName }) => {
  test.skip(!isPhone(test.info()), 'phones')
  const { s, id, ps } = await begin(page, baseURL!, 'teinplace')
  const target = block(ps, 'Background:')
  const tools = page.getByRole('toolbar', { name: 'PDF tools' })
  const toolsAt = (await tools.boundingBox())!.y
  const save = tools.getByRole('button', { name: 'Save', exact: true })
  await expect(save).toBeDisabled()
  await shot(page, test.info(), `pdf-te-phone-1-before-${browserName}`)
  // The first tap edits.
  const at = await pointIn(page, 1, target.rect, 0.5, 0.3, W)
  await page.touchscreen.tap(at.x, at.y)
  await expect(editor(page)).toBeFocused({ timeout: 15_000 })
  await expect(page.locator('.pdf-te-outline.edit')).toBeVisible()
  // In place: no sheet, no dialog; the slim bar with Cancel and Done.
  await expect(page.locator('.pdf-te-sheet')).toHaveCount(0)
  await expect(page.getByRole('dialog')).toHaveCount(0)
  const bar = page.getByRole('toolbar', { name: 'Text on page 1' })
  await expect(bar.getByRole('button', { name: 'Done' })).toBeVisible()
  await expect(bar.getByRole('button', { name: 'Cancel' })).toBeVisible()
  // 16 px: the browser does not zoom in on focus.
  expect(parseFloat(await editor(page).evaluate((t) => getComputedStyle(t).fontSize))).toBeGreaterThanOrEqual(16)
  // Nothing above the pages moved.
  expect(Math.abs((await tools.boundingBox())!.y - toolsAt)).toBeLessThan(1)

  // The keyboard comes up: the bar stands on it, and the line being
  // edited shows above the bar, below the tools.
  await keyboard(page, 336)
  const view = page.viewportSize()!
  const caretInView = async () => {
    const c = await page.locator('.pdf-te-caret').boundingBox()
    const b = await bar.boundingBox()
    const top = (await page.locator('.pdf-stage').boundingBox())!.y
    return !!c && !!b && c.y >= top - 1 && c.y + c.height <= b.y + 1
  }
  await expect.poll(async () => { const b = (await bar.boundingBox())!; return Math.round(b.y + b.height) }).toBeLessThanOrEqual(view.height - 336 + 1)
  await expect.poll(caretInView, { timeout: 5_000 }).toBe(true)
  await shot(page, test.info(), `pdf-te-phone-2-keyboard-${browserName}`)

  // Typing: drawn on the page, in the block; the page itself is not drawn
  // again (its canvas stays the same element, once drawn at the zoom the
  // block opened at).
  await settle(page, 1)
  await page.evaluate(() => { (document.querySelector('.page[data-page-number="1"] canvas') as HTMLCanvasElement & { kept?: boolean }).kept = true })
  await editor(page).evaluate((t: HTMLTextAreaElement) => { const at = t.value.indexOf('long stretches') + 'long'.length; t.setSelectionRange(at, at); document.dispatchEvent(new Event('selectionchange')) })
  await page.keyboard.insertText(' and costlyx')
  await page.keyboard.press('Backspace')
  await expect(editor(page)).toBeFocused()
  await expect(page.locator('.pdf-te-page path').first()).toBeAttached({ timeout: 15_000 })
  expect(await editor(page).inputValue()).toContain('idle for long and costly stretches')
  expect(await page.evaluate(() => !!(document.querySelector('.page[data-page-number="1"] canvas') as HTMLCanvasElement & { kept?: boolean }).kept)).toBe(true)
  await expect.poll(caretInView, { timeout: 5_000 }).toBe(true)
  // Changes to save: Save is on.
  await expect(save).toBeEnabled()
  await shot(page, test.info(), `pdf-te-phone-3-typed-${browserName}`)

  await bar.getByRole('button', { name: 'Done' }).click()
  await keyboard(page, 0)
  await expect.poll(async () => block(await s.paragraphs(id), 'Background:').text, { timeout: 30_000 }).toContain('long and costly stretches')
  await expect(bar).toHaveCount(0, { timeout: 30_000 })
  await expect(editor(page)).not.toBeFocused()
  await settle(page, 1)
  await shot(page, test.info(), `pdf-te-phone-4-saved-${browserName}`)
  // Kept: the page's own text after a reload.
  await page.reload()
  await settle(page, 1)
  await expect(page.locator('.page[data-page-number="1"] .textLayer')).toContainText('long and costly', { timeout: 30_000 })

  // Cancel leaves the text as it was.
  await startText(page)
  const again = await pointIn(page, 1, block(await s.paragraphs(id), 'Background:').rect, 0.5, 0.3, W)
  await page.touchscreen.tap(again.x, again.y)
  await expect(editor(page)).toBeFocused({ timeout: 15_000 })
  await page.keyboard.insertText('zzz')
  await page.getByRole('toolbar', { name: 'Text on page 1' }).getByRole('button', { name: 'Cancel' }).click()
  await expect(page.locator('.pdf-te-outline.edit')).toHaveCount(0)
  await page.waitForTimeout(1000)
  expect(block(await s.paragraphs(id), 'Background:').text).not.toContain('zzz')
})

// typeAndTime types into the block being edited, a letter at a time as a
// quick typist does, and gives the engine's layout times (median, p95).
async function typeAndTime(page: Page) {
  await page.evaluate(() => performance.clearMeasures('pdf-text-layout'))
  for (const ch of 'quickly and fairly ') {
    await page.keyboard.type(ch)
    await page.waitForTimeout(150)
  }
  // A keystroke that comes while a layout is under way joins the next one
  // (only the newest text is laid out), so a slow moment lays out fewer
  // than the 19 keys typed.
  await expect.poll(() => page.evaluate(() => performance.getEntriesByName('pdf-text-layout').length)).toBeGreaterThanOrEqual(10)
  const ms = (await page.evaluate(() => performance.getEntriesByName('pdf-text-layout').map((e) => e.duration))).sort((a, b) => a - b)
  return { median: ms[Math.floor(ms.length / 2)], p95: ms[Math.floor(ms.length * 0.95)], n: ms.length }
}

test('typing: the engine lays out each keystroke (a paragraph, and on a 300-page file)', async ({ page, baseURL, browserName }) => {
  test.skip(isPhone(test.info()) || browserName !== 'chromium', 'measured once, desktop Chromium')
  const { s, ps } = await begin(page, baseURL!, 'tespeed')
  const methods = block(ps, 'Methods:')
  const p = (await letterPoint(page, 'ordering', 0))!
  await page.mouse.click(p.x, p.y)
  await expect(editor(page)).toBeFocused()
  const one = await typeAndTime(page)
  await page.keyboard.press('ControlOrMeta+z')
  expect(methods).toBeTruthy()

  const id = await s.upload('/long.pdf', fx('long-300.pdf'))
  await page.goto(`/pdf/${id}`)
  await expect(page.locator('.page[data-page-number="1"] canvas').first()).toBeVisible({ timeout: 30_000 })
  // Page 150, its second paragraph.
  await page.getByLabel('Page', { exact: true }).fill('150')
  await page.getByLabel('Page', { exact: true }).press('Enter')
  await settle(page, 150)
  await startText(page)
  const target = (await s.paragraphs(id, 150)).find((p) => p.text.includes('We compared'))!
  const b = (await page.locator('.page[data-page-number="150"]').boundingBox())!
  const k = b.width / 595.3
  await page.mouse.click(b.x + (target.rect[0] + 20) * k, b.y + (target.rect[1] + 4) * k)
  await expect(editor(page)).toBeFocused({ timeout: 30_000 })
  const long = await typeAndTime(page)
  const line = (what: string, t: { median: number; p95: number; n: number }) => `${what}: median ${t.median.toFixed(1)} ms, p95 ${t.p95.toFixed(1)} ms over ${t.n}`
  console.log(line('layout per keystroke, abstract', one))
  console.log(line('layout per keystroke, 300 pages', long))
  test.info().annotations.push({ type: 'layout', description: `${line('abstract', one)}; ${line('300 pages', long)}` })
  // Recorded in performance.md; the guard here is loose (the test server
  // is shared and loaded), the budget there is 16 ms.
  expect(long.median, 'layout per keystroke, 300 pages (median)').toBeLessThan(150)
})
