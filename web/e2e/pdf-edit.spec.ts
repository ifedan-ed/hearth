// The one Edit mode (docs/decisions.md, "One Edit mode"; Maintainer,
// 2026-11-27: "Is this still needed, since you can just click and start
// editing, and add text as well?"). Clicked through at every width, as a
// person does: the panel has no modes to choose; a click on a picture
// selects it and its handles move, resize and crop it (by mouse on a
// computer, by finger on a phone: Chromium's own touch events, and
// touch pointer events on Safari's engine); Replace, Turn, Flip, Delete
// and Add a picture; text edited in place; new text on an empty spot,
// set like the text near it; undo and redo across all of it; on a phone
// the sheet takes the actions with 44-pixel targets and nothing covers
// the page; a swipe that scrolls opens nothing; the workspace's other
// tools are still there. Each step's picture goes to PDF_EDIT_SHOTS
// (default screenshots/pdf-edit).
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { differs, keep, open, panelOverlaps, person, settle, tool, toolButton, touchBar, editor, pageBox, type Rect } from './pdfpage'
import { oldEngine } from './old-engine'
import { makePdf } from './pdfgen'

// In the old-* projects, as an older engine (e2e/old-engine.ts).
oldEngine(test)

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
const A4 = 595.28
const shots = process.env.PDF_EDIT_SHOTS ?? 'screenshots/pdf-edit'
test.setTimeout(420_000)

type Pic = { image: number; rect: Rect; visible_rect: number[] | null; pixels: [number, number]; has_editor_crop?: boolean }
type Pt = { x: number; y: number }

// How the project's pointer works: a mouse, Chromium's touch screen
// (driven through its own input events, which make real touch pointer
// events), or Safari's engine, whose touch drags Playwright cannot make:
// there the drags are touch pointer events sent to the element under
// the finger, as the browser would send them.
function way(info: TestInfo): 'mouse' | 'touch' | 'webkit-touch' {
  if (!info.project.use.hasTouch) return 'mouse'
  return info.project.use.browserName === 'webkit' || info.project.use.defaultBrowserType === 'webkit' ? 'webkit-touch' : 'touch'
}

async function press(page: Page, info: TestInfo, p: Pt) {
  if (way(info) === 'mouse') await page.mouse.click(p.x, p.y)
  else await page.touchscreen.tap(p.x, p.y)
}

// dragBy drags from p by (dx, dy) CSS pixels.
async function dragBy(page: Page, info: TestInfo, p: Pt, dx: number, dy: number) {
  const steps = 8
  switch (way(info)) {
    case 'mouse':
      await page.mouse.move(p.x, p.y)
      await page.mouse.down()
      await page.mouse.move(p.x + dx, p.y + dy, { steps })
      await page.mouse.up()
      return
    case 'touch': {
      const cdp = await page.context().newCDPSession(page)
      const at = (i: number) => [{ x: p.x + (dx * i) / steps, y: p.y + (dy * i) / steps }]
      await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: at(0) })
      for (let i = 1; i <= steps; i++) await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: at(i) })
      await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
      await cdp.detach()
      return
    }
    case 'webkit-touch':
      await page.evaluate(([x, y, dx, dy, steps]) => {
        const el = document.elementFromPoint(x, y)!
        const init = { pointerId: 11, pointerType: 'touch', isPrimary: true, bubbles: true, cancelable: true, composed: true, button: 0, buttons: 1 }
        el.dispatchEvent(new PointerEvent('pointerdown', { ...init, clientX: x, clientY: y }))
        for (let i = 1; i <= steps; i++) el.dispatchEvent(new PointerEvent('pointermove', { ...init, button: -1, clientX: x + (dx * i) / steps, clientY: y + (dy * i) / steps }))
        el.dispatchEvent(new PointerEvent('pointerup', { ...init, buttons: 0, clientX: x + dx, clientY: y + dy }))
      }, [p.x, p.y, dx, dy, steps] as const)
  }
}

// The point of page 1 at a box's fractions (points).
async function at(page: Page, r: Rect | number[], fx = 0.5, fy = 0.5): Promise<Pt> {
  const b = await pageBox(page, 1)
  const k = b.width / A4
  return { x: b.x + (r[0] + (r[2] - r[0]) * fx) * k, y: b.y + (r[1] + (r[3] - r[1]) * fy) * k }
}

// reveal scrolls a box of page 1 into the middle of the pages' view.
async function reveal(page: Page, r: Rect | number[]) {
  // (A new version's pages are drawn again first.)
  await settle(page, 1)
  // Across too: a phone stays zoomed in after editing small text.
  await page.evaluate(([x0, y0, x1, y1, w]) => {
    const scroller = document.querySelector('.pdf-scroll') as HTMLElement
    const pg = document.querySelector('.page[data-page-number="1"]') as HTMLElement
    const k = pg.getBoundingClientRect().width / w
    const top = pg.getBoundingClientRect().top + y0 * k
    const left = pg.getBoundingClientRect().left + x0 * k
    const view = scroller.getBoundingClientRect()
    scroller.scrollTop += top - view.top - Math.max(8, (view.height - (y1 - y0) * k) / 2)
    scroller.scrollLeft += left - view.left - Math.max(8, (view.width - (x1 - x0) * k) / 2)
  }, [r[0], r[1], r[2], r[3], A4] as const)
  await page.waitForTimeout(150)
}

const center = (b: { x: number; y: number; width: number; height: number }): Pt => ({ x: b.x + b.width / 2, y: b.y + b.height / 2 })
const shown = (p: Pic): Rect => (p.visible_rect?.length === 4 ? p.visible_rect as Rect : p.rect)

test('a tick dragged to the second printed box stays there after saving', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'tickspot')
  const id = await s.upload('/Choice.pdf', makePdf([{ w: A4, h: 842, lines: ['[  ] By post', '[  ] In person'] }]))
  await open(page, id)
  await tool(page, 'Tick or cross')
  const guide = page.getByRole('toolbar', { name: 'Fill & Sign' })
  await guide.getByRole('button', { name: 'Add a tick' }).click()
  const mark = page.getByRole('group', { name: 'Tick', exact: true })
  await expect(mark).toBeInViewport()
  // makePdf starts the second line at x=50, baseline 74 points from
  // the top. Aim between its brackets, leaving the first box empty.
  const target: Rect = [50, 64, 62, 76]
  const to = await at(page, target)
  const from = center((await mark.boundingBox())!)
  await dragBy(page, info, from, to.x - from.x, to.y - from.y)
  await expect.poll(async () => {
    const p = center((await mark.boundingBox())!)
    return Math.hypot(p.x - to.x, p.y - to.y)
  }).toBeLessThan(3)
  await guide.getByRole('button', { name: 'Done' }).click()
  await expect(guide).toBeHidden({ timeout: 60_000 })
  await open(page, id)
  await expect(mark).toHaveCount(0)
  const pictures = (await s.json('GET', `/pdf/${id}/images?page=1`)).images as Pic[]
  expect(pictures).toHaveLength(1)
  pictures[0].rect.forEach((v, i) => expect(Math.abs(v - target[i])).toBeLessThan(3))
})

test('one Edit mode: text, pictures and new text by a click; every action, undo and redo', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'editone')
  const id = await s.upload('/brochure.pdf', fx('brochure.pdf'))
  await s.upload('/photo.png', fx('photo.png'))
  await s.upload('/sunset.png', fx('sunset.png'))
  const images = async () => (await s.json('GET', `/pdf/${id}/images?page=1`)).images as Pic[]
  const etag = async () => (await s.json('GET', `/pdf/${id}`)).etag as string
  // A picture of the screen once the page is drawn again (a new version
  // redraws it).
  const snap = async (name: string) => {
    await settle(page, 1)
    await page.screenshot({ path: `${shots}/${info.project.name}-${name}.png` })
  }
  const touch = way(info) !== 'mouse'
  // The phone rules: the sheet's buttons are 44 pixels or more.
  const targets = async () => {
    if (!touch) return
    for (const b of await page.locator('aside.pdf-panel button:visible').all()) {
      expect((await b.boundingBox())!.height, `${await b.textContent()}`).toBeGreaterThanOrEqual(44)
    }
  }
  // On a phone nothing covers the page: the pages end above the sheet.
  const uncovered = async () => {
    if (!touch) return
    const stage = (await page.locator('.pdf-stage').boundingBox())!
    for (const sheet of [page.locator('aside.pdf-panel'), page.locator('.pdf-te-touchbar')]) {
      if (await sheet.isVisible()) expect(stage.y + stage.height, 'the sheet covers the page').toBeLessThanOrEqual((await sheet.boundingBox())!.y + 1)
    }
  }

  await open(page, id)
  const start = await images()
  expect(start.length).toBe(2)
  const photo = start.reduce((a, b) => ((a.rect[2] - a.rect[0]) > (b.rect[2] - b.rect[0]) ? a : b))
  await keep(page, 1, 'start')

  // The Edit panel: no modes to choose, Add a picture, text editing on.
  await tool(page, 'Edit text and pictures')
  const panel = page.locator('aside.pdf-panel')
  await expect(panel.getByRole('radiogroup')).toHaveCount(0)
  await expect(panel.getByRole('radio')).toHaveCount(0)
  await expect(panel.getByRole('button', { name: 'Add a picture' })).toBeVisible()
  await expect(page.locator('.pdf-textlayer')).toBeAttached({ timeout: 30_000 })
  await uncovered()
  await targets()
  await snap('01-edit')

  // A click on the picture selects it: four handles, its actions.
  await reveal(page, photo.rect)
  await press(page, info, await at(page, photo.rect, 0.5, 0.3))
  const sel = page.getByRole('group', { name: `Picture ${photo.image}`, exact: true })
  await expect(sel).toBeVisible()
  await expect(sel.locator('.pdf-handle')).toHaveCount(4)
  for (const name of ['Replace', 'Crop', 'Turn right', 'Flip', 'Delete']) await expect(panel.getByRole('button', { name, exact: true })).toBeVisible()
  await expect(panel.getByRole('button', { name: 'Add a picture' })).toHaveCount(0)
  expect(await panelOverlaps(page)).toEqual([])
  await targets()
  await uncovered()
  // A corner's target reaches 22 pixels from its middle (44 across).
  const se = (await sel.locator('.pdf-handle.se').boundingBox())!
  const hit = (dx: number) => page.evaluate(([x, y]) => { const e = document.elementFromPoint(x, y); return e ? `${e.tagName}.${e.className}` : '' }, [se.x + se.width / 2 + dx, se.y + se.height / 2] as const)
  expect(await hit(20)).toContain('pdf-handle')
  await snap('02-selected')

  // Moved by dragging it: where it was let go, its pixels the same, the
  // rest of the page untouched.
  let was = await etag()
  let box = (await sel.boundingBox())!
  const k = (await page.locator('.page[data-page-number="1"]').boundingBox())!.width / A4
  await dragBy(page, info, { x: box.x + box.width / 2, y: box.y + box.height * 0.3 }, 40, 30)
  await expect.poll(etag, { timeout: 30_000 }).not.toBe(was)
  let pic = (await images())[photo.image - 1]
  expect(Math.abs(pic.rect[0] - (photo.rect[0] + 40 / k))).toBeLessThan(1.5)
  expect(Math.abs(pic.rect[1] - (photo.rect[1] + 30 / k))).toBeLessThan(1.5)
  expect(pic.pixels).toEqual(photo.pixels)
  // (pdf.js on a phone's screen lets a picture's edge bleed a little past
  // its box: the file itself is checked by the fidelity harness.)
  const grow = (r: Rect): Rect => [r[0] - 2, r[1] - 2, r[2] + 2, r[3] + 2]
  const d = await differs(page, 1, 'start', [grow(photo.rect), grow(pic.rect)], A4)
  expect(d.outside, `pixels changed outside the moved picture, at ${d.where} (picture ${pic.rect}, was ${photo.rect})`).toBe(0)
  await expect(sel).toBeVisible({ timeout: 30_000 })
  await snap('03-moved')

  // Resized from a corner: smaller, in its own shape.
  was = await etag()
  const before = pic
  await expect(sel.locator('.pdf-handle.se')).toBeVisible()
  await dragBy(page, info, center((await sel.locator('.pdf-handle.se').boundingBox())!), -60, 0)
  await expect.poll(etag, { timeout: 30_000 }).not.toBe(was)
  pic = (await images())[photo.image - 1]
  const ratio = (r: Rect) => (r[2] - r[0]) / (r[3] - r[1])
  expect(pic.rect[2] - pic.rect[0]).toBeLessThan(before.rect[2] - before.rect[0] - 20)
  expect(Math.abs(ratio(pic.rect) - ratio(before.rect))).toBeLessThan(0.02)
  expect(Math.abs(pic.rect[0] - before.rect[0])).toBeLessThan(0.5)
  await expect(sel).toBeVisible({ timeout: 30_000 })
  await snap('04-resized')

  // Cropped: its own handles inside the picture, then Apply crop; and
  // the whole picture shown again.
  was = await etag()
  await panel.getByRole('button', { name: 'Crop', exact: true }).click()
  const crop = page.getByRole('group', { name: `Part of picture ${photo.image} to keep` })
  await expect(crop).toBeVisible()
  await dragBy(page, info, center((await crop.locator('.pdf-handle.nw').boundingBox())!), 30, 20)
  expect(await panelOverlaps(page)).toEqual([])
  await targets()
  await snap('05-cropping')
  await panel.getByRole('button', { name: 'Apply crop' }).click()
  await expect.poll(etag, { timeout: 30_000 }).not.toBe(was)
  pic = (await images())[photo.image - 1]
  expect(pic.visible_rect).not.toBeNull()
  expect(shown(pic)[0]).toBeGreaterThan(pic.rect[0] + 10)
  await expect(panel.getByRole('button', { name: 'Uncrop' })).toBeVisible({ timeout: 30_000 })
  await snap('05-cropped')
  was = await etag()
  await panel.getByRole('button', { name: 'Uncrop' }).click()
  await expect.poll(etag, { timeout: 30_000 }).not.toBe(was)
  await expect.poll(async () => {
    const p = (await images())[photo.image - 1]
    return !p.has_editor_crop && shown(p).every((v, i) => Math.abs(v - p.rect[i]) < 0.5)
  }, { timeout: 30_000 }).toBe(true)

  // Turned a quarter, then flipped.
  was = await etag()
  pic = (await images())[photo.image - 1]
  await expect(panel.getByRole('button', { name: 'Turn right' })).toBeEnabled({ timeout: 30_000 })
  await panel.getByRole('button', { name: 'Turn right' }).click()
  await expect.poll(etag, { timeout: 30_000 }).not.toBe(was)
  const turned = (await images())[photo.image - 1]
  expect(Math.abs(ratio(turned.rect) - 1 / ratio(pic.rect))).toBeLessThan(0.02)
  await snap('06-turned')
  was = await etag()
  await expect(panel.getByRole('button', { name: 'Flip' })).toBeEnabled({ timeout: 30_000 })
  await panel.getByRole('button', { name: 'Flip' }).click()
  await expect.poll(etag, { timeout: 30_000 }).not.toBe(was)

  // Replaced by another picture: its own pixels, in its own 3:2 shape
  // inside the old box.
  was = await etag()
  await expect(panel.getByRole('button', { name: 'Replace', exact: true })).toBeEnabled({ timeout: 30_000 })
  const old = (await images())[photo.image - 1]
  await panel.getByRole('button', { name: 'Replace', exact: true }).click()
  await page.getByRole('dialog', { name: 'Replace with' }).getByRole('option', { name: /sunset\.png/ }).click()
  await expect.poll(etag, { timeout: 30_000 }).not.toBe(was)
  pic = (await images())[photo.image - 1]
  expect(pic.pixels).toEqual([480, 320])
  expect(Math.abs(ratio(pic.rect) - 1.5)).toBeLessThan(0.02)
  expect(pic.rect[0]).toBeGreaterThanOrEqual(old.rect[0] - 0.1)
  expect(pic.rect[2]).toBeLessThanOrEqual(old.rect[2] + 0.1)
  await snap('07-replaced')

  // Undo and redo, from the toolbar.
  await tool(page, 'Undo')
  await expect.poll(async () => (await images())[photo.image - 1].pixels, { timeout: 30_000 }).toEqual(photo.pixels)
  await tool(page, 'Redo')
  await expect.poll(async () => (await images())[photo.image - 1].pixels, { timeout: 30_000 }).toEqual([480, 320])

  // Deleted (selected again first: undo lets go of the selection).
  await reveal(page, shown((await images())[photo.image - 1]))
  await press(page, info, await at(page, shown((await images())[photo.image - 1])))
  await expect(sel).toBeVisible()
  await panel.getByRole('button', { name: 'Delete', exact: true }).click()
  await expect.poll(async () => (await images()).length, { timeout: 30_000 }).toBe(1)
  await expect(sel).toHaveCount(0)
  await snap('08-deleted')

  // Add a picture: placed in its own shape, and selected.
  await panel.getByRole('button', { name: 'Add a picture' }).click()
  await page.getByRole('dialog', { name: 'Picture to add' }).getByRole('option', { name: /photo\.png/ }).click()
  await expect.poll(async () => (await images()).length, { timeout: 30_000 }).toBe(2)
  const added = (await images()).find((p) => p.pixels[0] === 640)!
  expect(Math.abs(ratio(added.rect) - 640 / 480)).toBeLessThan(0.02)
  await expect(page.getByRole('group', { name: `Picture ${added.image}`, exact: true })).toBeVisible({ timeout: 30_000 })
  await snap('09-added')
  if (!touch) {
    // On a computer the selected picture takes the keys: the arrows move
    // it a point each (saved once they rest), Delete deletes it.
    was = await etag()
    await expect(page.getByRole('group', { name: `Picture ${added.image}`, exact: true })).toBeFocused()
    for (let i = 0; i < 5; i++) await page.keyboard.press('ArrowRight')
    await expect.poll(etag, { timeout: 30_000 }).not.toBe(was)
    expect(Math.abs((await images()).find((p) => p.pixels[0] === 640)!.rect[0] - (added.rect[0] + 5))).toBeLessThan(0.1)
    await expect(page.getByRole('group', { name: `Picture ${added.image}`, exact: true })).toBeFocused({ timeout: 30_000 })
    await page.keyboard.press('Delete')
    await expect.poll(async () => (await images()).length, { timeout: 30_000 }).toBe(1)
    // Undo brings it back, then takes back the move, then the adding.
    await tool(page, 'Undo')
    await expect.poll(async () => (await images()).length, { timeout: 30_000 }).toBe(2)
    await tool(page, 'Undo')
    await expect.poll(async () => (await images()).find((p) => p.pixels[0] === 640)?.rect[0], { timeout: 30_000 }).toBeCloseTo(added.rect[0], 1)
  }
  // Undone: undo covers what was added too.
  await tool(page, 'Undo')
  await expect.poll(async () => (await images()).length, { timeout: 30_000 }).toBe(1)

  // Text edited where it is.
  const paras = await s.paragraphs(id)
  const opening = paras.find((p) => p.text.startsWith('The garden opens'))!
  await reveal(page, opening.rect)
  await press(page, info, await at(page, opening.rect, 0.1, 0.25))
  if (touch) {
    // In place, as on a computer, with the bar on the keyboard.
    await expect(editor(page)).toBeFocused()
    await expect(touchBar(page)).toBeVisible()
    // The Edit panel makes way for the bar; the pages end above it.
    await expect(panel).toBeHidden()
    await uncovered()
    await editor(page).fill((await editor(page).inputValue()).replace('first Saturday', 'second Saturday'))
    await snap('10-text')
    await touchBar(page).getByRole('button', { name: 'Done' }).click()
  } else {
    await expect(page.locator('textarea.pdf-te-input')).toBeFocused()
    await page.keyboard.press('Control+Home')
    await page.keyboard.insertText('This year ')
    await snap('10-text')
    await page.keyboard.press('Escape')
  }
  await expect.poll(async () => (await s.paragraphs(id)).some((p) => p.text.includes(touch ? 'second Saturday' : 'This year The garden')), { timeout: 30_000 }).toBe(true)
  await expect(panel).toBeVisible()

  // New text on an empty spot, set like the body text near it.
  const empty: Rect = [80, 520, 300, 540]
  await reveal(page, empty)
  await press(page, info, await at(page, empty, 0, 0.5))
  if (touch) {
    const field = panel.getByRole('textbox', { name: 'New text' })
    await expect(field).toBeVisible()
    await field.fill('Plot 12 is freex')
    await field.press('Backspace')
    await expect(field).toHaveValue('Plot 12 is free')
    // The page shows where the text goes.
    await expect(page.locator('.pdf-shape.newtext')).toBeVisible()
    expect(await panelOverlaps(page)).toEqual([])
    await targets()
    await uncovered()
    await snap('11-new-text')
    await panel.getByRole('button', { name: 'Add', exact: true }).click()
  } else {
    const field = page.getByRole('textbox', { name: 'New text' })
    await expect(field).toBeFocused()
    await page.keyboard.type('Plot 12 is freex')
    await page.keyboard.press('Backspace')
    await expect(field).toHaveValue('Plot 12 is free')
    await snap('11-new-text')
    await page.keyboard.press('Escape')
  }
  await expect.poll(async () => (await s.paragraphs(id)).find((p) => p.text.includes('Plot 12 is free'))?.size ?? 0, { timeout: 30_000 }).toBeGreaterThan(9.5)
  const plot = (await s.paragraphs(id)).find((p) => p.text.includes('Plot 12 is free'))!
  expect(plot.size).toBeLessThan(12.5)
  expect(Math.abs(plot.rect[0] - empty[0])).toBeLessThan(3)
  await reveal(page, plot.rect)
  await snap('12-new-text-added')
  // Undone: the new text goes, from the toolbar.
  await tool(page, 'Undo')
  await expect.poll(async () => (await s.paragraphs(id)).some((p) => p.text.includes('Plot 12')), { timeout: 30_000 }).toBe(false)

  // A swipe that scrolls the page opens nothing (a finger acts on a tap).
  if (way(info) === 'touch') {
    const body = paras.find((p) => p.text.startsWith('Bring gloves'))!
    await reveal(page, body.rect)
    await dragBy(page, info, await at(page, body.rect, 0.5, 0.5), 0, -120)
    await page.waitForTimeout(500)
    await expect(touchBar(page)).toHaveCount(0)
  }

  // The workspace's other tools are where they were.
  await tool(page, 'Prepare form')
  await expect(page.locator('aside.pdf-panel .pdf-panel-head h2')).toHaveText('Prepare form')
  await expect(page.locator('.pdf-textlayer')).toHaveCount(0)
  for (const name of ['Highlight', 'Draw', 'Comment', 'Redact', 'More tools', 'Pages']) await expect(await toolButton(page, name)).toBeVisible()
  await snap('13-other-tools')
})

// A tap places an editable PDF annotation. Tapping the page again after
// typing finishes that box. Only another tap should create the next one.
test('PDF navigation text places a box on one tap and finishes it on the next', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'navboxtap')
  const { id } = await s.json('POST', '/pdf/new', { folder: '/', name: 'Letter.pdf', from: 'text', text: 'June' })
  await open(page, id)
  await tool(page, 'Text box')
  const layer = page.locator('.page[data-page-number="1"] .annotationEditorLayer')
  await expect(layer).toHaveClass(/freetextEditing/)
  const first: Rect = [125, 210, 165, 230]
  const next: Rect = [255, 395, 295, 415]
  await reveal(page, first)
  const boxes = layer.locator('.freeTextEditor')
  const typing = boxes.locator('[contenteditable=true]')
  await press(page, info, await at(page, first))
  await expect(typing).toBeFocused()
  await page.keyboard.type('June')
  await expect(typing).toHaveText('June')
  await press(page, info, await at(page, next))
  await expect(typing).toHaveCount(0)
  await expect(boxes).toHaveCount(1)
  await expect(boxes.first()).toContainText('June')
  await press(page, info, await at(page, next))
  await expect(typing).toBeFocused()
  await page.keyboard.type('July')
  await expect(typing).toHaveText('July')
  await expect(boxes).toHaveCount(2)
  await expect(boxes.filter({ hasText: 'June' })).toHaveCount(1)
})

// In-place edits and PDF text boxes can both hold live text before
// Escape or Done. Browser Back must ask about that text before leaving.
for (const annotation of [false, true]) {
  test(`PDF navigation text keeps the active ${annotation ? 'text box' : 'paragraph'} until Discard`, async ({ page, baseURL }, info) => {
    const s = await person(page, info, baseURL!, 'navdraft')
    const { id } = await s.json('POST', '/pdf/new', { folder: '/', name: 'Letter.pdf', from: 'text', text: 'The garden opens on Monday morning.' })
    await page.goto('/pdf')
    await open(page, id)
    const prompts: string[] = []
    page.on('dialog', async (d) => { prompts.push(d.type()); await d.dismiss() })
    await tool(page, annotation ? 'Text box' : 'Edit text and pictures')
    const text = page.locator('.freeTextEditor')
    if (annotation) {
      await expect(page.locator('.annotationEditorLayer.freetextEditing')).toBeAttached()
      const box: Rect = [125, 210, 165, 230]
      await reveal(page, box)
      await press(page, info, await at(page, box))
      const field = text.locator('[contenteditable=true]')
      await expect(field).toBeFocused()
      // Letter is 612 points wide. The 10pt text box keeps its document
      // size across phone, desktop and PDF zoom.
      await expect(field).toHaveAccessibleName('Text box')
      await expect(field).toHaveAttribute('default-content', 'Type here')
      const size = await field.evaluate((el) => parseFloat(getComputedStyle(el).fontSize))
      expect(Math.abs(size * 612 / (await pageBox(page, 1)).width - 10)).toBeLessThan(0.5)
      await page.keyboard.type('June 2027x')
      await page.keyboard.press('Backspace')
      await expect(text).toContainText('June 2027')
    } else {
      await expect(page.locator('.pdf-textlayer')).toBeAttached({ timeout: 30_000 })
      const line = (await s.paragraphs(id)).find((p) => p.text.startsWith('The garden'))!
      await reveal(page, line.rect)
      await press(page, info, await at(page, line.rect))
      await expect(editor(page)).toHaveValue(/^The garden/, { timeout: 30_000 })
      // Send Back from the first input, before the next paint.
      await editor(page).evaluate((field) => {
        window.addEventListener('input', () => queueMicrotask(() => {
          field.setAttribute('data-back', history.state?.overlay ? 'armed' : 'late')
          history.back()
        }), { once: true })
      })
      await editor(page).fill('The garden opens on Friday morning.')
    }
    const prompt = page.getByRole('dialog', { name: 'Discard' })
    if (annotation) await page.goBack({ timeout: 15_000 })
    else expect(await editor(page).getAttribute('data-back')).toBe('armed')
    await expect(prompt).toBeVisible()
    await prompt.getByRole('button', { name: 'Cancel' }).click()
    await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`))
    if (annotation) await expect(text).toContainText('June 2027')
    else await expect(editor(page)).toHaveValue('The garden opens on Friday morning.')
    await page.goBack({ timeout: 15_000 })
    await prompt.getByRole('button', { name: 'Discard' }).click()
    await expect(page).toHaveURL(/\/pdf$/)
    expect(await s.versions('/Letter.pdf')).toBe(0)
    expect(prompts).toEqual([])
  })
}

// A click on a toolbar link can blur the field before the link runs.
// A cancelled navigation must not commit, and a refused save must be
// retriable without retyping the draft.
test('PDF navigation text keeps new text on Cancel and a failed save before Sign', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'navnew')
  const { id } = await s.json('POST', '/pdf/new', { folder: '/', name: 'Note.pdf', from: 'blank', pages: 1 })
  await open(page, id)
  await tool(page, 'Edit text and pictures')
  await expect(page.locator('.pdf-textlayer')).toBeAttached({ timeout: 30_000 })
  const box: Rect = [100, 160, 150, 180]
  await reveal(page, box)
  await press(page, info, await at(page, box))
  const field = page.getByRole('textbox', { name: 'New text', exact: true })
  await expect(field).toBeFocused()
  await page.keyboard.type('June 2027x')
  await page.keyboard.press('Backspace')
  await expect(field).toHaveValue('June 2027')
  const sign = async () => {
    if (way(info) === 'mouse') await page.getByRole('link', { name: 'Sign', exact: true }).click()
    else await tool(page, 'Sign')
  }
  const prompt = page.getByRole('dialog', { name: 'Save and continue' })
  const save = prompt.getByRole('button', { name: 'Save and continue' })
  await sign()
  await prompt.getByRole('button', { name: 'Cancel' }).click()
  await expect(field).toHaveValue('June 2027')
  expect(await s.versions('/Note.pdf')).toBe(0)

  await page.route(`**/api/v1/pdf/${id}/edit`, (r) =>
    r.fulfill({ status: 503, json: { message: 'Text could not be saved' } }), { times: 1 })
  await sign()
  await save.click()
  await expect(page.getByRole('alert').filter({ hasText: 'Text could not be saved' })).toBeVisible()
  await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`))
  await expect(field).toHaveValue('June 2027')
  await sign()
  await save.click()
  await expect(page).toHaveURL(new RegExp(`/pdf/signing/sign\\?file=${id}$`), { timeout: 30_000 })
  await expect(page.getByTestId('page-1')).toBeVisible()
  expect((await s.paragraphs(id)).filter((p) => p.text.includes('June 2027'))).toHaveLength(1)
  expect(await s.versions('/Note.pdf')).toBe(1)
})

// A line grown longer stays one row (Maintainer, 2026-11-27: a certificate's
// name wrapped and ran into the line under it): its box widens into the
// free room beside it, both ways for a centred line, to the right for one
// set left, to the left for one set right.
test('a longer line stays on one row: centred, left and right', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'oneline')
  const id = await s.upload('/certificate.pdf', fx('certificate.pdf'))
  const touch = way(info) !== 'mouse'
  const snap = async (name: string) => {
    await settle(page, 1)
    await page.screenshot({ path: `${shots}/${info.project.name}-${name}.png` })
  }
  // The server asks about letters the font lacks when the save came
  // before the strip's question was answered: a similar font for them.
  const letters = async () => {
    const q = page.getByRole('dialog', { name: 'Letters not in this font' })
    if (await q.waitFor({ timeout: 4000 }).then(() => true, () => false)) await q.getByRole('button', { name: 'Use a similar font for them' }).click()
  }
  await open(page, id)
  await tool(page, 'Edit text and pictures')
  await expect(page.locator('.pdf-textlayer')).toBeAttached({ timeout: 30_000 })
  const cases: { from: string; to: string; edge: 'centre' | 'left' | 'right' }[] = [
    { from: 'Ngozi Okafor', to: 'Ngozichukwu Okafor', edge: 'centre' },
    { from: 'Date: 27 November 2026', to: 'Date: 27 November 2026, at the hall', edge: 'left' },
    { from: 'Secretary', to: 'Club Secretary and Treasurer', edge: 'right' },
  ]
  for (const c of cases) {
    const p = (await s.paragraphs(id)).find((q) => q.text === c.from)!
    await reveal(page, p.rect)
    await press(page, info, await at(page, p.rect, 0.5, 0.5))
    // Letters the name's subset lacks are asked about: a similar font.
    const similar = page.getByRole('button', { name: 'Use a similar font' })
    if (touch) {
      await expect(editor(page)).toBeFocused()
      // The tap focuses the field at once (so a phone's keyboard opens);
      // its text comes as the block opens. Filled before, fill's
      // select-all found an empty field and its text went in at the caret
      // the block then set ("Ngozi Ngozichukwu OkaforOkafor").
      await expect(editor(page)).toHaveValue(c.from)
      await editor(page).fill(c.to)
      await page.waitForTimeout(1500)
      if (await similar.isVisible()) await similar.click()
      await snap(`20-one-row-${c.edge}`)
      await touchBar(page).getByRole('button', { name: 'Done' }).click()
    } else {
      await expect(page.locator('textarea.pdf-te-input')).toBeFocused()
      await page.keyboard.press('Control+a')
      await page.keyboard.insertText(c.to)
      await page.waitForTimeout(1500)
      if (await similar.isVisible()) await similar.click()
      await snap(`20-one-row-${c.edge}`)
      await page.keyboard.press('Escape')
    }
    await letters()
    await expect.poll(async () => (await s.paragraphs(id)).some((q) => q.text === c.to), { timeout: 30_000 }).toBe(true)
    // The editor lets go once the new version is drawn.
    await expect(page.locator('.pdf-te-outline.edit')).toHaveCount(0, { timeout: 30_000 })
    await settle(page, 1)
    const after = (await s.paragraphs(id)).find((q) => q.text === c.to)!
    expect(after.editor_text.includes('\n'), `${c.to}: one row`).toBe(false)
    expect(after.rect[3] - after.rect[1], `${c.to}: one row high`).toBeLessThan((p.rect[3] - p.rect[1]) * 1.3)
    const mid = (r: Rect) => (r[0] + r[2]) / 2
    if (c.edge === 'centre') expect(Math.abs(mid(after.rect) - mid(p.rect))).toBeLessThan(1.5)
    if (c.edge === 'left') expect(Math.abs(after.rect[0] - p.rect[0])).toBeLessThan(1)
    if (c.edge === 'right') expect(Math.abs(after.rect[2] - p.rect[2])).toBeLessThan(1.5)
  }
  await snap('21-one-row-saved')

  // A centred title over a smaller line under it is one block of two
  // sizes: the line grown longer keeps its own row, centred, and the
  // title's row is untouched.
  const similar = page.getByRole('button', { name: 'Use a similar font' })
  const region = (await s.paragraphs(id)).find((q) => q.text.startsWith('Garden Club'))!
  expect(region.editor_text).toBe('Garden Club\nCertificate of Membership')
  await reveal(page, region.rect)
  await press(page, info, await at(page, region.rect, 0.5, 0.85))
  const longer = 'Garden Club\nCertificate of Membership and Service'
  if (touch) {
    await expect(editor(page)).toBeFocused()
    await expect(editor(page)).toHaveValue(region.editor_text)
    await editor(page).fill(longer)
    await page.waitForTimeout(1500)
    if (await similar.isVisible()) await similar.click()
    await snap('23-region')
    await touchBar(page).getByRole('button', { name: 'Done' }).click()
  } else {
    await expect(page.locator('textarea.pdf-te-input')).toBeFocused()
    await page.keyboard.press('Control+End')
    await page.keyboard.insertText(' and Service')
    await page.waitForTimeout(1000)
    if (await similar.isVisible()) await similar.click()
    await snap('23-region')
    await page.keyboard.press('Escape')
  }
  await letters()
  await expect.poll(async () => (await s.paragraphs(id)).find((q) => q.text.startsWith('Garden Club'))?.editor_text, { timeout: 30_000 }).toBe(longer)
  const grown = (await s.paragraphs(id)).find((q) => q.text.startsWith('Garden Club'))!
  expect(Math.abs((grown.rect[0] + grown.rect[2]) / 2 - (region.rect[0] + region.rect[2]) / 2), 'still centred').toBeLessThan(1.5)
  await snap('24-region-saved')
})

// The box's handles: dragging the right one in rewraps a paragraph into
// more rows (and saves it so).
test('a paragraph rewrapped by dragging its box narrower', async ({ page, baseURL }, info) => {
  test.skip(way(info) !== 'mouse', 'the handle drag by finger is in the stamp test; here, a computer')
  const s = await person(page, info, baseURL!, 'narrow')
  const id = await s.upload('/certificate.pdf', fx('certificate.pdf'))
  await open(page, id)
  await tool(page, 'Edit text and pictures')
  await expect(page.locator('.pdf-textlayer')).toBeAttached({ timeout: 30_000 })
  const p = (await s.paragraphs(id)).find((q) => q.text.startsWith('Members keep'))!
  // (A justified paragraph's wraps are not newlines: its right edge says.)
  const right = (q?: { rect: Rect }) => (q ? q.rect[2] : Infinity)
  await reveal(page, p.rect)
  await press(page, info, await at(page, p.rect, 0.3, 0.2))
  await expect(page.locator('textarea.pdf-te-input')).toBeFocused()
  const handle = page.locator('.pdf-te-handle.right')
  await expect(handle).toBeVisible()
  await dragBy(page, info, center((await handle.boundingBox())!), -160, 0)
  await page.keyboard.press('Escape')
  await expect.poll(async () => right((await s.paragraphs(id)).find((q) => q.text.startsWith('Members keep'))), { timeout: 30_000 })
    .toBeLessThan(right(p) - 60)
  await settle(page, 1)
  await page.screenshot({ path: `${shots}/${info.project.name}-22-narrowed.png` })
})

// The box's side handles sit just outside the text, never over its first
// and last letters while typing (they were centred on the sides, their
// 8 px bars over half a letter each) and never past the outline's own
// room over what is beside the block (centred 6 px out, they reached 10 px), and
// a drag moves the side by just as far as the pointer went, with no jump
// where it took hold.
test('the side handles leave the text clear and follow the pointer', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'handles')
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Handles', from: 'text', text: 'The garden opens on Monday morning.' })
  await open(page, made.id)
  const line = (await s.paragraphs(made.id)).find((q) => q.text.startsWith('The garden'))!
  await tool(page, 'Edit text and pictures')
  await expect(page.locator('.pdf-textlayer')).toBeAttached({ timeout: 30_000 })
  await reveal(page, line.rect)
  await press(page, info, await at(page, line.rect, 0.5, 0.5))
  const left = page.locator('.pdf-te-handle.left')
  const right = page.locator('.pdf-te-handle.right')
  await expect(right).toBeVisible({ timeout: 30_000 })
  await info.attach('handles', { body: await page.screenshot(), contentType: 'image/png' })
  await page.screenshot({ path: `${shots}/${info.project.name}-23-handles.png` })
  // The bars are 5 px wide in the middle of their 44 px targets
  // (TextLayer's FrameHandles, textedit.css). The edit outline's box is the
  // text's ink and 4 px around it (TextLayer's Outline), whatever the
  // page's size and zoom: each bar keeps 2 px clear of the ink and stays
  // inside the 4 px of room the outline itself takes (it ends a pixel
  // short of it), so no part of it stands on what is beside the block.
  const lb = (await left.boundingBox())!
  const rb = (await right.boundingBox())!
  const ol = (await page.locator('.pdf-te-outline.edit').boundingBox())!
  // A bar's box on screen: its target's, and the mark's place in it.
  const bar = async (h: typeof left, b: { x: number; y: number }) => {
    const m = await h.evaluate((el) => { const c = getComputedStyle(el, '::after'); return [c.left, c.top, c.width, c.height].map(parseFloat) })
    return { x0: b.x + m[0], x1: b.x + m[0] + m[2], y0: b.y + m[1], y1: b.y + m[1] + m[3] }
  }
  const [l, r] = [await bar(left, lb), await bar(right, rb)]
  expect(l.x1 - l.x0, 'a bar is 5 px wide').toBeCloseTo(5, 1)
  expect(l.x1, 'the left bar ends before the first letter').toBeLessThanOrEqual(ol.x + 2 + 0.5)
  expect(r.x0, 'the right bar starts after the last letter').toBeGreaterThanOrEqual(ol.x + ol.width - 2 - 0.5)
  expect(l.x0, 'the left bar stays in the outline\'s room').toBeGreaterThanOrEqual(ol.x - 4)
  expect(r.x1, 'the right bar stays in the outline\'s room').toBeLessThanOrEqual(ol.x + ol.width + 4)
  for (const b of [l, r]) {
    expect(b.y0, 'a bar is no taller than the outline').toBeGreaterThanOrEqual(ol.y - 0.5)
    expect(b.y1, 'a bar is no taller than the outline').toBeLessThanOrEqual(ol.y + ol.height + 0.5)
  }
  // Narrower by 40 px: the right handle ends 40 px further left.
  await dragBy(page, info, center(rb), -40, 0)
  await expect.poll(async () => (await right.boundingBox())!.x < rb.x - 30).toBe(true)
  expect(Math.abs((await right.boundingBox())!.x - (rb.x - 40)), 'the side moved as far as the pointer').toBeLessThanOrEqual(2)
})

// The Stamp tool (Maintainer, 2026-11-27: pdf.js's stamp "showed nothing"):
// its stamps listed at once, the chosen one put in the middle of the page
// in view, moved, sized and placed; a picture stamp the same.
test('stamps: Approved placed, moved and sized; a picture stamped', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'stamps')
  const id = await s.upload('/brochure.pdf', fx('brochure.pdf'))
  await s.upload('/photo.png', fx('photo.png'))
  const snap = async (name: string) => {
    await settle(page, 1)
    await page.screenshot({ path: `${shots}/${info.project.name}-${name}.png` })
  }
  const etag = async () => (await s.json('GET', `/pdf/${id}`)).etag as string
  await open(page, id)
  await tool(page, 'Stamp')
  const list = page.getByRole('menu', { name: 'Stamps' })
  await expect(list).toBeVisible()
  await snap('30-stamps')
  await list.getByRole('menuitem', { name: 'Approved', exact: true }).click()
  const stamp = page.getByRole('group', { name: 'Approved', exact: true })
  await expect(stamp).toBeVisible()
  const b0 = (await stamp.boundingBox())!
  await dragBy(page, info, center(b0), 30, 40)
  // WebKit can deliver the whole gesture before the next layout. Take the
  // handle from the moved stamp and check the rendered size before Place.
  await expect.poll(async () => {
    const moved = (await stamp.boundingBox())!
    return Math.hypot(moved.x - b0.x - 30, moved.y - b0.y - 40)
  }).toBeLessThan(2)
  await dragBy(page, info, center((await stamp.locator('.pdf-handle.se').boundingBox())!), 40, 0)
  await expect.poll(async () => (await stamp.boundingBox())!.width).toBeGreaterThan(b0.width + 20)
  await snap('31-stamp-placed')
  const was = await etag()
  await page.getByRole('group', { name: 'Stamp' }).getByRole('button', { name: 'Place' }).click()
  await expect.poll(etag, { timeout: 30_000 }).not.toBe(was)
  await expect(stamp).toHaveCount(0)
  await snap('32-stamp-saved')
  // A picture as a stamp.
  await tool(page, 'Stamp')
  await page.getByRole('menu', { name: 'Stamps' }).getByRole('menuitem', { name: 'Picture…' }).click()
  await page.getByRole('dialog', { name: 'Picture to stamp' }).getByRole('option', { name: /photo\.png/ }).click()
  await expect(page.getByRole('group', { name: 'Picture' })).toBeVisible()
  const was2 = await etag()
  await page.getByRole('group', { name: 'Stamp' }).getByRole('button', { name: 'Place' }).click()
  await expect.poll(etag, { timeout: 30_000 }).not.toBe(was2)
  await expect.poll(async () => ((await s.json('GET', `/pdf/${id}/images?page=1`)).images as Pic[]).length, { timeout: 30_000 }).toBe(3)
  await snap('33-picture-stamp')
})

// One click into text edits it (Maintainer, 2026-11-27: "first time the cursor
// moves, no edit; second click you can now start editing"): a press made
// while the text engine is still loading opens the block once it has come,
// with the caret where the press landed, and typing goes in at once.
test('one click into text edits it, even while the editor loads', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'oneclick')
  const id = await s.upload('/brochure.pdf', fx('brochure.pdf'))
  await open(page, id)
  // The engine held back for two seconds, as on a slow line.
  await page.route('**/*hearth_pdf_text_bg*.wasm', async (r) => { await new Promise((ok) => setTimeout(ok, 2000)); await r.continue() })
  const p = (await s.paragraphs(id)).find((q) => q.text.startsWith('Bring gloves'))!
  await tool(page, 'Edit text and pictures')
  // The press comes once the mode is on (and before its editor is there),
  // at the paragraph where it is shown above the phone's Edit sheet.
  await expect(page.getByRole('toolbar', { name: 'PDF tools' }).getByRole('button', { name: 'Edit text and pictures', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await reveal(page, p.rect)
  await press(page, info, await at(page, p.rect, 0, 0.25))
  // The brochure's font has no capital P: a similar one for it.
  const similar = page.getByRole('button', { name: 'Use a similar font' })
  if (way(info) !== 'mouse') {
    await expect(touchBar(page)).toBeVisible({ timeout: 30_000 })
    const field = editor(page)
    await expect(field).toBeFocused()
    await field.fill('Please bring' + (await field.inputValue()).slice('Bring'.length))
    if (await similar.waitFor({ timeout: 3000 }).then(() => true, () => false)) await similar.click()
    await touchBar(page).getByRole('button', { name: 'Done' }).click()
  } else {
    await expect(page.locator('textarea.pdf-te-input')).toBeFocused({ timeout: 30_000 })
    // The caret where the press landed: at the paragraph's start.
    await page.keyboard.insertText('Please ')
    if (await similar.waitFor({ timeout: 3000 }).then(() => true, () => false)) await similar.click()
    await page.keyboard.press('Escape')
  }
  await expect.poll(async () => (await s.paragraphs(id)).some((q) => q.text.startsWith('Please')), { timeout: 30_000 }).toBe(true)
})

// A click right after a block is saved edits the text clicked (Maintainer,
// 2026-11-29: "still happening: only second click starts working and
// editing"): while the block was being saved (Escape, or Done on a phone,
// a moment before), a press on other text was dropped.
test('a click right after a save edits the text clicked', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'aftersave')
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Letter', from: 'text', text: 'Dear Ada,\n\nThe garden opens on Monday morning.\n\nPlease bring your own gloves and water.' })
  await open(page, made.id)
  const ps = await s.paragraphs(made.id)
  const first = ps.find((q) => q.text.startsWith('The garden'))!
  const second = ps.find((q) => q.text.startsWith('Please bring'))!
  await tool(page, 'Edit text and pictures')
  await expect(page.locator('.pdf-textlayer')).toBeAttached({ timeout: 30_000 })
  await reveal(page, first.rect)
  await press(page, info, await at(page, first.rect, 0.02, 0.5))
  if (way(info) === 'mouse') {
    await expect(editor(page)).toBeFocused({ timeout: 30_000 })
    await page.keyboard.insertText('So: ')
    await page.keyboard.press('Escape')
  } else {
    await expect(touchBar(page)).toBeVisible({ timeout: 30_000 })
    // The block's text is in the field before it is read (it comes as the
    // block opens, after the tap's focus).
    await expect(editor(page)).toHaveValue(/^The garden/)
    await editor(page).fill('So: ' + (await editor(page).inputValue()))
    await touchBar(page).getByRole('button', { name: 'Done' }).click()
  }
  // At once, while the first block is still being saved.
  await press(page, info, await at(page, second.rect, 0.5, 0.5))
  if (way(info) === 'mouse') {
    await expect.poll(() => page.evaluate(() => {
      const e = document.querySelector('textarea.pdf-te-input') as HTMLTextAreaElement | null
      return e === document.activeElement ? e.value : null
    }), { timeout: 30_000 }).toContain('Please bring')
  } else {
    // The field kept the focus from the tap (the keyboard stays up).
    await expect.poll(() => page.evaluate(() => {
      const e = document.querySelector('textarea.pdf-te-input') as HTMLTextAreaElement | null
      return e === document.activeElement ? e.value : null
    }), { timeout: 30_000 }).toContain('Please bring')
  }
  await expect.poll(async () => (await s.paragraphs(made.id)).some((q) => q.text.includes('So:') && q.text.includes('garden opens')), { timeout: 30_000 }).toBe(true)
  if (way(info) !== 'mouse') return
  // With a changed block open, a click on other text saves it and opens
  // that text, which keeps the field (it was made anew as the save's new
  // version came, and typing went nowhere; a few seconds later the block
  // closed).
  await page.keyboard.press('Home')
  await page.keyboard.insertText('Do ')
  const dear = ps.find((q) => q.text.startsWith('Dear'))!
  await press(page, info, await at(page, dear.rect, 0.02, 0.5))
  const focused = () => page.evaluate(() => {
    const e = document.querySelector('textarea.pdf-te-input') as HTMLTextAreaElement | null
    return e === document.activeElement ? e.value : null
  })
  await expect.poll(focused, { timeout: 30_000 }).toContain('Dear Ada')
  // Past the save's redraw (and its four seconds), still open and typed into.
  await expect.poll(async () => (await s.paragraphs(made.id)).some((q) => q.text.startsWith('Do Please')), { timeout: 30_000 }).toBe(true)
  await page.waitForTimeout(5000)
  expect(await focused()).toContain('Dear Ada')
  await page.keyboard.press('End')
  await page.keyboard.insertText(' and Bo')
  await page.keyboard.press('Escape')
  await expect.poll(async () => (await s.paragraphs(made.id)).some((q) => q.text.includes('and Bo')), { timeout: 30_000 }).toBe(true)
})

// A click on a second paragraph as Undo appears belongs to the saved
// version. The old page's listener can still be active here. A field
// could take the click but lose the engine's block on the next key.
test('a click when Undo appears opens the paragraph in the saved version', async ({ page, baseURL }, info) => {
  test.skip(way(info) !== 'mouse', 'Undo is in a menu on touch screens')
  const s = await person(page, info, baseURL!, 'thenblock')
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Letter', from: 'text', text: 'Dear Ada,\n\nThe garden opens on Monday morning.\n\nPlease bring your own gloves and water.' })
  await open(page, made.id)
  const ps = await s.paragraphs(made.id)
  const first = ps.find((q) => q.text.startsWith('The garden'))!
  const next = ps.find((q) => q.text.startsWith('Please bring'))!
  await tool(page, 'Edit text and pictures')
  await expect(page.locator('.pdf-textlayer')).toBeAttached({ timeout: 30_000 })
  await reveal(page, first.rect)
  await press(page, info, await at(page, first.rect))
  await expect(editor(page)).toHaveValue(/^The garden/, { timeout: 30_000 })
  await page.keyboard.press('End')
  await page.keyboard.insertText(' Bring seeds.')
  await expect(page.getByRole('button', { name: 'Undo', exact: true })).toHaveCount(0)
  // Press as soon as the toolbar offers Undo. The saved version has
  // arrived, but the new page's effects may still be waiting to run.
  await page.evaluate(({ x, y }) => {
    const seen = new MutationObserver(() => {
      if (!document.querySelector('button[aria-label="Undo"]')) return
      seen.disconnect()
      const under = document.elementFromPoint(x, y)!
      const at = { bubbles: true, cancelable: true, composed: true, clientX: x, clientY: y, button: 0, pointerType: 'mouse', isPrimary: true }
      under.dispatchEvent(new PointerEvent('pointerdown', at))
      under.dispatchEvent(new PointerEvent('pointerup', at))
    })
    seen.observe(document.body, { childList: true, subtree: true })
  }, await at(page, next.rect))
  // Paragraph 3 must be drawn from the version that includes edit 1.
  const versions: (string | null)[] = []
  page.on('request', (request) => {
    const u = new URL(request.url())
    if (u.pathname.endsWith('/' + made.id + '/background') && u.searchParams.get('paragraph') === '3') versions.push(u.searchParams.get('v'))
  })
  await page.keyboard.press('Escape')
  await expect(editor(page)).toHaveValue(/^Please bring/, { timeout: 30_000 })
  await expect(editor(page)).toBeFocused()
  await settle(page, 1)
  expect.soft(versions).toEqual([(await s.json('GET', '/pdf/' + made.id)).etag])
  await page.keyboard.press('End')
  await page.keyboard.insertText(' And a spade.')
  await page.keyboard.press('Escape')
  await expect.poll(async () => (await s.paragraphs(made.id)).map((q) => q.text).join(' '), { timeout: 15_000 }).toMatch(/Bring seeds\..*And a spade\./)
})

// Undo with a block open: what was typed is the newest change, and is what
// it takes back. The version an undo makes used to leave the open block
// unable to be saved, its text lost.
test('Undo while a paragraph is open takes back what was typed, and it opens again', async ({ page, baseURL }, info) => {
  test.skip(way(info) !== 'mouse', 'Undo is in a menu on touch screens')
  const s = await person(page, info, baseURL!, 'undoopen')
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Letter', from: 'text', text: 'Dear Ada,\n\nThe garden opens on Monday morning.\n\nPlease bring your own gloves and water.' })
  await open(page, made.id)
  const ps = await s.paragraphs(made.id)
  const text = async () => (await s.paragraphs(made.id)).map((q) => q.text).join(' ')
  const edit = async (start: string, add: string) => {
    const p = ps.find((q) => q.text.startsWith(start))!
    await reveal(page, p.rect)
    await press(page, info, await at(page, p.rect))
    await expect(editor(page)).toHaveValue(new RegExp('^' + start), { timeout: 30_000 })
    await page.keyboard.press('End')
    await page.keyboard.insertText(add)
  }
  await tool(page, 'Edit text and pictures')
  await expect(page.locator('.pdf-textlayer')).toBeAttached({ timeout: 30_000 })
  await edit('The garden', ' Bring seeds.')
  await page.keyboard.press('Escape')
  await expect.poll(text, { timeout: 30_000 }).toContain('Bring seeds.')
  const undo = page.getByRole('button', { name: 'Undo', exact: true })
  await expect(undo).toBeEnabled({ timeout: 30_000 })
  await settle(page, 1)
  await edit('Please bring', ' And a spade.')
  let undone = 0
  page.on('response', (r) => { if (r.url().endsWith(`/pdf/${made.id}/undo`) && r.ok()) undone++ })
  await undo.click()
  await expect.poll(() => undone, { timeout: 30_000 }).toBe(1)
  await expect.poll(text, { timeout: 30_000 }).not.toContain('And a spade.')
  expect(await text()).toContain('Bring seeds.')
  await expect(editor(page)).toHaveCount(0, { timeout: 30_000 })
  await settle(page, 1)
  await edit('Please bring', ' And a rake.')
  await page.keyboard.press('Escape')
  await expect.poll(text, { timeout: 30_000 }).toContain('And a rake.')
})

// A press in the moment the saved version's pages replace the old ones
// (pdf.js takes them away as it is given the new document and puts them
// back a moment later) edits the text there once the page is back. It
// was dropped: nothing but the scroller was under it (the test above
// failed so on phones now and then, 2026-12-10). The press is made in
// that moment, when the old pages go, by the events a tap or a click
// sends.
test('a press while the saved version\'s pages are drawn again edits the text there', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'redraw')
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Letter', from: 'text', text: 'Dear Ada,\n\nThe garden opens on Monday morning.\n\nPlease bring your own gloves and water.' })
  await open(page, made.id)
  const ps = await s.paragraphs(made.id)
  const first = ps.find((q) => q.text.startsWith('The garden'))!
  const second = ps.find((q) => q.text.startsWith('Please bring'))!
  await tool(page, 'Edit text and pictures')
  await expect(page.locator('.pdf-textlayer')).toBeAttached({ timeout: 30_000 })
  await reveal(page, first.rect)
  await press(page, info, await at(page, first.rect, 0.02, 0.5))
  await expect(editor(page)).toHaveValue(/^The garden/, { timeout: 30_000 })
  // Armed: the first time the viewer's pages are all gone, the press.
  const where = await at(page, second.rect, 0.5, 0.5)
  await page.evaluate(({ x, y, touch }) => {
    const pages = document.querySelector('.pdfViewer')!
    const seen = new MutationObserver(() => {
      if (pages.querySelector('.page')) return
      seen.disconnect()
      const under = document.elementFromPoint(x, y)!
      ;(window as unknown as { offPage: boolean }).offPage = !under.closest('.page')
      const at = { bubbles: true, cancelable: true, composed: true, clientX: x, clientY: y, button: 0 }
      under.dispatchEvent(new PointerEvent('pointerdown', { ...at, pointerType: touch ? 'touch' : 'mouse', isPrimary: true }))
      if (touch) under.dispatchEvent(new MouseEvent('click', { ...at, detail: 1 }))
    })
    seen.observe(pages, { childList: true })
  }, { x: where.x, y: where.y, touch: way(info) !== 'mouse' })
  if (way(info) === 'mouse') {
    await page.keyboard.insertText('So: ')
    await page.keyboard.press('Escape')
  } else {
    await editor(page).fill('So: ' + (await editor(page).inputValue()))
    await touchBar(page).getByRole('button', { name: 'Done' }).click()
  }
  // The press was made with no page under it.
  await expect.poll(() => page.evaluate(() => (window as unknown as { offPage?: boolean }).offPage ?? null), { timeout: 30_000 }).toBe(true)
  await expect.poll(() => page.evaluate(() => {
    const e = document.querySelector('textarea.pdf-te-input') as HTMLTextAreaElement | null
    return e === document.activeElement ? e.value : null
  }), { timeout: 30_000 }).toContain('Please bring')
  await expect.poll(async () => (await s.paragraphs(made.id)).some((q) => q.text.includes('So:') && q.text.includes('garden opens')), { timeout: 30_000 }).toBe(true)
})
