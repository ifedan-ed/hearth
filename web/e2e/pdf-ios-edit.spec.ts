// Editing PDF text on an iPhone (Safari's engine at iPhone size), the
// three faults Maintainer met on 2026-12-06:
//
// 1. Safari: a paragraph opened after a short line ran off the screen's
//    right edge. The Edit mode had zoomed in for the short line (its
//    letters were small) and stayed there for the wide paragraph.
// 2. Brave: the page vanished while the keyboard was up, the bar on the
//    keyboard standing high up the screen. Simulated here as a browser
//    whose fixed layers stand on the foot of what is seen while its
//    innerHeight stays the whole window's (lib/viewport.ts fixedBottom).
// 3. Pinch zoom: the pages could not be pinched (in or out) by
//    themselves; the browser's pinch zooms the whole screen and never
//    below its scale. WebKit's touch input gives Playwright no second
//    finger, so the pinch is touch events sent to the pages, as
//    reader-zoom.spec does on an iPhone.
//
// The keyboard is simulated as the other phone specs do (pdf-textedit
// "phone"): the visual viewport shrinks and says so.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { shot } from './helpers'
import { editor, inView, open, person, pointIn, settle, startText, touchBar, type Para } from './pdfpage'

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
test.setTimeout(240_000)
// US Letter: LibreOffice's page for the fixture.
const W = 612
const H = 792

test.beforeEach(({ browserName }, info) => {
  test.skip(browserName !== 'webkit' || !info.project.use.hasTouch, 'an iPhone in WebKit')
})

const block = (ps: Para[], part: string) => ps.find((p) => p.text.includes(part))!

// tapIn taps a point of a paragraph (fractions of its box), brought into
// view first, and waits for its block to open with the keyboard's field.
async function tapIn(page: Page, p: Para, fx: number, fy: number) {
  const x = (p.rect[0] + (p.rect[2] - p.rect[0]) * fx) / W
  const y = (p.rect[1] + (p.rect[3] - p.rect[1]) * fy) / H
  await inView(page, 1, x, y)
  const at = await pointIn(page, 1, p.rect, fx, fy, W)
  await page.touchscreen.tap(at.x, at.y)
  await expect(editor(page)).toBeFocused({ timeout: 15_000 })
  await expect(page.locator('.pdf-te-outline.edit')).toBeVisible()
}

// pageWidth is page 1's width on screen (pdf.js's zoom).
const pageWidth = (page: Page) => page.locator('.page[data-page-number="1"]').evaluate((el) => el.getBoundingClientRect().width)

// keyboard lays a simulated keyboard of h px over the window. With
// fixedOnSeen, the browser is one that lays fixed layers out on the foot
// of what is seen (above the keyboard) while innerHeight stays the whole
// window's: what Brave on an iPhone showed.
async function keyboard(page: Page, h: number, fixedOnSeen = false) {
  await page.evaluate(([h, fixedOnSeen]) => {
    const vv = window.visualViewport!
    const real = document.documentElement.clientHeight
    if (fixedOnSeen) {
      // Fixed layers already stand on the seen foot (the true window's
      // foot here), and the window says it is h taller.
      Object.defineProperty(window, 'innerHeight', { configurable: true, get: () => real + h })
      Object.defineProperty(vv, 'height', { configurable: true, get: () => real })
    } else {
      Object.defineProperty(vv, 'height', { configurable: true, get: () => real - h })
    }
    vv.dispatchEvent(new Event('resize'))
  }, [h, fixedOnSeen] as const)
  await page.waitForTimeout(500)
}

// pinch sends two fingers over the middle of the pages, from d0 to d1
// pixels apart; it says whether Safari's own pinch (its gesture events)
// was refused there.
async function pinch(page: Page, d0: number, d1: number) {
  return page.locator('.pdf-scroll').evaluate((el, [d0, d1]) => {
    const r = el.getBoundingClientRect()
    const cx = r.left + r.width / 2
    const cy = r.top + r.height / 2
    const target = document.elementFromPoint(cx, cy) ?? el
    const real = typeof Touch === 'function' && (() => { try { return !!new Touch({ identifier: 0, target, clientX: 0, clientY: 0 }) } catch { return false } })()
    const points = (d: number) => [{ identifier: 1, target, clientX: cx - d, clientY: cy }, { identifier: 2, target, clientX: cx + d, clientY: cy }]
    const send = (type: string, pts: ReturnType<typeof points>) => {
      if (real) {
        const ts = pts.map((p) => new Touch(p))
        target.dispatchEvent(new TouchEvent(type, { touches: ts, targetTouches: ts, changedTouches: ts, bubbles: true, cancelable: true }))
        return
      }
      const e = new Event(type, { bubbles: true, cancelable: true })
      Object.defineProperty(e, 'touches', { value: pts })
      target.dispatchEvent(e)
    }
    const g = new Event('gesturestart', { bubbles: true, cancelable: true })
    target.dispatchEvent(g)
    send('touchstart', points(d0))
    const steps = 8
    for (let i = 1; i <= steps; i++) send('touchmove', points(d0 + ((d1 - d0) * i) / steps))
    send('touchend', [])
    target.dispatchEvent(new Event('gestureend', { bubbles: true, cancelable: true }))
    return { refused: g.defaultPrevented, touchAction: getComputedStyle(el).touchAction }
  }, [d0, d1] as const)
}

test('iPhone: a wide paragraph opened after a short line fits the screen', async ({ page, baseURL }) => {
  const s = await person(page, test.info(), baseURL!, 'iosfit')
  const id = await s.upload('/abstract.pdf', fx('abstract.pdf'))
  await open(page, id)
  await startText(page)
  const ps = await s.paragraphs(id)
  const view = page.viewportSize()!
  // The authors' line: small letters, short. The Edit mode zooms in on it.
  const w0 = await pageWidth(page)
  await tapIn(page, block(ps, 'Writer'), 0.5, 0.5)
  await expect.poll(() => pageWidth(page)).toBeGreaterThan(w0 * 1.5)
  // The paragraph under it, as wide as the page's text.
  await tapIn(page, block(ps, 'Background:'), 0.03, 0.2)
  await page.waitForTimeout(800)
  await keyboard(page, 336)
  await shot(page, test.info(), 'pdf-ios-1-wide-after-short')
  const o = (await page.locator('.pdf-te-outline.edit').boundingBox())!
  expect(o.x, 'the block\'s left edge on screen').toBeGreaterThanOrEqual(-1)
  expect(o.x + o.width, 'the block\'s right edge on screen').toBeLessThanOrEqual(view.width + 1)
  // The browser's pinch zoom stays untouched: nothing zoomed the page.
  expect(await page.evaluate(() => visualViewport?.scale ?? 1)).toBe(1)
  await touchBar(page).getByRole('button', { name: 'Cancel' }).click()
})

test('iPhone: two fingers zoom the pages, in and out, while a block is edited', async ({ page, baseURL }) => {
  const s = await person(page, test.info(), baseURL!, 'iospinch')
  const id = await s.upload('/abstract.pdf', fx('abstract.pdf'))
  await open(page, id)
  await startText(page)
  const ps = await s.paragraphs(id)
  await tapIn(page, block(ps, 'Background:'), 0.5, 0.3)
  await keyboard(page, 336)
  const tools = page.getByRole('toolbar', { name: 'PDF tools' })
  const toolsAt = (await tools.boundingBox())!
  const w0 = await pageWidth(page)
  // Apart: the pages grow; the tools above them do not.
  const out = await pinch(page, 40, 120)
  await page.waitForTimeout(1000)
  await shot(page, test.info(), 'pdf-ios-2-pinched-out')
  expect(out.refused, 'Safari\'s own pinch is refused over the pages').toBe(true)
  expect(out.touchAction).toBe('pan-x pan-y')
  await expect.poll(() => pageWidth(page)).toBeGreaterThan(w0 * 1.8)
  await settle(page, 1)
  // Together: back down, and below where it started (fit the width or less).
  await pinch(page, 120, 25)
  await expect.poll(() => pageWidth(page)).toBeLessThan(w0 * 0.9)
  expect((await tools.boundingBox())!).toEqual(toolsAt)
  expect(await page.evaluate(() => visualViewport?.scale ?? 1)).toBe(1)
  // Still editing, the field still has the keys.
  await expect(editor(page)).toBeFocused()
  await settle(page, 1)
  await shot(page, test.info(), 'pdf-ios-3-pinched-in')
  await touchBar(page).getByRole('button', { name: 'Cancel' }).click()
})

test('iPhone: the bar stands on the keyboard and the page stays, where fixed layers stand above it (Brave)', async ({ page, baseURL }) => {
  const s = await person(page, test.info(), baseURL!, 'iosbrave')
  const id = await s.upload('/abstract.pdf', fx('abstract.pdf'))
  await open(page, id)
  await startText(page)
  const ps = await s.paragraphs(id)
  await tapIn(page, block(ps, 'Background:'), 0.5, 0.3)
  await keyboard(page, 336, true)
  await shot(page, test.info(), 'pdf-ios-4-fixed-on-seen-foot')
  const seenFoot = await page.evaluate(() => document.documentElement.clientHeight)
  const bar = (await touchBar(page).boundingBox())!
  // On the keyboard: the bar's foot is the foot of what is seen.
  expect(Math.abs(bar.y + bar.height - seenFoot), 'the bar on the keyboard').toBeLessThanOrEqual(2)
  // The pages keep their room above it.
  const stage = (await page.locator('.pdf-stage').boundingBox())!
  expect(stage.height, 'the pages\' room above the bar').toBeGreaterThan(150)
  // The line being edited shows between the tools and the bar.
  const c = (await page.locator('.pdf-te-caret').boundingBox())!
  expect(c.y).toBeGreaterThanOrEqual(stage.y - 1)
  expect(c.y + c.height).toBeLessThanOrEqual(bar.y + 1)
})

// Brave on an iPhone, as Maintainer's second picture showed it (2026-12-06,
// 8:16): with the keyboard up the browser had scrolled the document
// itself (the file's name row gone under the header), the page area was
// blank (the line edited out of sight) and the bar half under Brave's own
// bar. Simulated: a document that can scroll, scrolled 50 px, and a
// visual viewport panned 50 px over a keyboard and toolbar of 336 px.
test('iPhone: a browser that scrolls the document for the keyboard: put back, the line and the bar in sight', async ({ page, baseURL }) => {
  const s = await person(page, test.info(), baseURL!, 'iosdocscroll')
  const id = await s.upload('/abstract.pdf', fx('abstract.pdf'))
  await open(page, id)
  await startText(page)
  const ps = await s.paragraphs(id)
  await tapIn(page, block(ps, 'Background:'), 0.5, 0.3)
  const nameRow = page.getByText('abstract.pdf', { exact: true }).first()
  const nameAt = (await nameRow.boundingBox())!.y
  await page.evaluate(() => {
    const spacer = document.createElement('div')
    spacer.style.height = '400px'
    document.body.append(spacer)
    window.scrollTo(0, 50)
    const vv = window.visualViewport!
    const real = document.documentElement.clientHeight
    Object.defineProperty(vv, 'offsetTop', { configurable: true, get: () => 50 })
    Object.defineProperty(vv, 'height', { configurable: true, get: () => real - 336 - 50 })
    vv.dispatchEvent(new Event('resize'))
    vv.dispatchEvent(new Event('scroll'))
  })
  await page.waitForTimeout(600)
  await shot(page, test.info(), 'pdf-ios-5-document-scrolled')
  expect(await page.evaluate(() => document.scrollingElement!.scrollTop), 'the document back at its top').toBe(0)
  expect(Math.abs((await nameRow.boundingBox())!.y - nameAt), 'the name row where it was').toBeLessThanOrEqual(1)
  const seenFoot = await page.evaluate(() => visualViewport!.offsetTop + visualViewport!.height)
  const bar = (await touchBar(page).boundingBox())!
  expect(Math.abs(bar.y + bar.height - seenFoot), 'the bar on the keyboard').toBeLessThanOrEqual(2)
  const stage = (await page.locator('.pdf-stage').boundingBox())!
  const c = (await page.locator('.pdf-te-caret').boundingBox())!
  expect(c.y, 'the line below the tools').toBeGreaterThanOrEqual(stage.y - 1)
  expect(c.y + c.height, 'the line above the bar').toBeLessThanOrEqual(bar.y + 1)
})

// Brave on an iPhone, the next blocks (Maintainer, 2026-12-06, 9:09: the
// first block was right, the next ones had the bar half under Brave's
// bar and the line out of sight). Simulated: the keyboard says so as it
// comes (a resize), then the browser's toolbar settles over it 40 px
// higher with no event at all. Both ways to the next block: Done and a
// tap on it, and a tap on another block straight from the first.
for (const how of ['Done, then the next block', 'straight to the next block'] as const) {
  test(`iPhone: the bar and the line follow a keyboard that changes unannounced (${how})`, async ({ page, baseURL }) => {
    const s = await person(page, test.info(), baseURL!, 'iosnext')
    const id = await s.upload('/abstract.pdf', fx('abstract.pdf'))
    await open(page, id)
    await startText(page)
    const ps = await s.paragraphs(id)
    await tapIn(page, block(ps, 'Background:'), 0.5, 0.3)
    await keyboard(page, 336)
    if (how === 'Done, then the next block') {
      await touchBar(page).getByRole('button', { name: 'Done' }).click()
      await expect(touchBar(page)).toHaveCount(0, { timeout: 30_000 })
    }
    await tapIn(page, block(await s.paragraphs(id), 'Methods:'), 0.5, 0.3)
    // The keyboard (back) up, announced; then 40 px more, unannounced.
    await keyboard(page, 336)
    await page.evaluate(() => {
      const vv = window.visualViewport!
      const real = document.documentElement.clientHeight
      Object.defineProperty(vv, 'height', { configurable: true, get: () => real - 376 })
    })
    const seenFoot = await page.evaluate(() => visualViewport!.offsetTop + visualViewport!.height)
    await expect.poll(async () => { const b = (await touchBar(page).boundingBox())!; return Math.round(b.y + b.height) }, { timeout: 3_000 }).toBeLessThanOrEqual(seenFoot + 1)
    await page.waitForTimeout(400)
    await shot(page, test.info(), `pdf-ios-6-next-block-${how === 'Done, then the next block' ? 'done' : 'tap'}`)
    const bar = (await touchBar(page).boundingBox())!
    expect(Math.abs(bar.y + bar.height - seenFoot), 'the bar on the keyboard').toBeLessThanOrEqual(2)
    const stage = (await page.locator('.pdf-stage').boundingBox())!
    const c = (await page.locator('.pdf-te-caret').boundingBox())!
    expect(c.y, 'the line below the tools').toBeGreaterThanOrEqual(stage.y - 1)
    expect(c.y + c.height, 'the line above the bar').toBeLessThanOrEqual(bar.y + 1)
  })
}

// A swipe with the keyboard up (Maintainer, 2026-12-06, a long note in
// Safari: "page vibrates"): the person pans the page over the keyboard,
// a frame at a time. Nothing is scrolled back against the finger: the
// pages' scroll stays where it was, only the bar follows to stay on the
// keyboard.
test('iPhone: panning over the keyboard while a block is edited pulls nothing back', async ({ page, baseURL }) => {
  const s = await person(page, test.info(), baseURL!, 'iospan')
  const id = await s.upload('/abstract.pdf', fx('abstract.pdf'))
  await open(page, id)
  await startText(page)
  const ps = await s.paragraphs(id)
  await tapIn(page, block(ps, 'Background:'), 0.5, 0.3)
  await keyboard(page, 336)
  const before = await page.locator('.pdf-scroll').evaluate((e) => e.scrollTop)
  const moves = await page.evaluate(async () => {
    const vv = window.visualViewport!
    const sc = document.querySelector('.pdf-scroll') as HTMLElement
    const seen: number[] = []
    const sizes: string[] = []
    for (let top = 0; top <= 300; top += 20) {
      Object.defineProperty(vv, 'offsetTop', { configurable: true, get: () => top })
      vv.dispatchEvent(new Event('scroll'))
      await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
      seen.push(sc.scrollTop)
      sizes.push(`${sc.clientHeight}/${(document.querySelector('.pdf-stage') as HTMLElement).style.marginBottom}/${document.documentElement.scrollTop}`)
    }
    await new Promise((r) => setTimeout(r, 600))
    seen.push(sc.scrollTop)
    return { seen, sizes }
  })
  expect(moves.seen.every((t) => Math.abs(t - before) < 1), `the pages' scroll during the pan: ${moves.seen.join(' ')} (was ${before}; scroller height/stage margin/document scroll: ${moves.sizes.join(' ')})`).toBe(true)
})
