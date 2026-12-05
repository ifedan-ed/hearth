// The PDF reader's zoom (screens/reader/Pdf.tsx, zoom.ts, Zoom.tsx), at
// desktop, phone and iPhone (WebKit): the bar's buttons and zoom menu
// (Fit width, Fit page, 50-400 %), Ctrl with + - 0 and with the wheel
// (the point under the cursor stays there), the zoom kept per file with
// one's place; highlights and a new selection on their words at 200 %;
// two fingers' pinch with a pan (the point under them stays there), a
// pan while zoomed and a double tap (to a column, then back to Fit
// width) on a phone, through Chromium's touch input (CDP); on an iPhone
// in WebKit, real taps for the double tap, a pinch of touch events, and
// the canvases' sizes and the detail's sharpness at 400 %. The PDFs are
// made in the test (pdfgen.ts).
import { expect, test, type Page } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique, uploadFile } from './helpers'
import { bookPages, makePdf, type PageSpec } from './pdfgen'

// twoColumns are n A4 pages of two columns of short lines, the right
// one's lines starting "Right".
const twoColumns = (n: number): PageSpec[] => Array.from({ length: n }, (_, i) => ({
  w: 595, h: 842,
  lines: Array.from({ length: 50 }, (_, j) => `Left ${i + 1}.${j + 1} quick brown fox`),
  right: Array.from({ length: 50 }, (_, j) => `Right ${i + 1}.${j + 1} lazy dog`),
}))

// open signs a new person in and opens a PDF of these pages.
async function open(page: Page, baseURL: string, info: Parameters<typeof unique>[0], base: string, pages: PageSpec[]) {
  const name = unique(info, base)
  await makeUser(baseURL, name)
  const id = await uploadFile(baseURL, name, '/zoom.pdf', makePdf(pages))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached()
  return id
}

// value is the factor shown, as the zoom control says it.
const value = (page: Page) => page.getByRole('group', { name: 'Zoom' }).locator('.reader-zoom-value')

// pick chooses a zoom from the zoom menu: in the bar, or (on a phone) in
// Text and display, closed again after.
async function pick(page: Page, label: string) {
  const inBar = await page.locator('.reader-bar .reader-zoom').isVisible()
  if (!inBar) await page.getByRole('button', { name: 'Text and display' }).click()
  await value(page).click()
  await page.getByRole('menuitemcheckbox', { name: label, exact: true }).click()
  if (!inBar) await page.keyboard.press('Escape')
}

// pageWidth is page n's width on screen.
const pageWidth = (page: Page, n = 1) => page.locator(`.rpdf-page[data-page="${n}"]`).evaluate((el) => el.getBoundingClientRect().width)

// spotUnder is the page and the fractions across and down it under a
// point of the window.
const spotUnder = (page: Page, x: number, y: number) => page.evaluate(([x, y]) => {
  for (const el of document.querySelectorAll<HTMLElement>('.rpdf-page')) {
    const r = el.getBoundingClientRect()
    if (x >= r.left && x <= r.right && y >= r.top && y <= r.bottom) return { page: Number(el.dataset.page), x: (x - r.left) / r.width, y: (y - r.top) / r.height }
  }
  return null
}, [x, y] as const)

// textBox is where words are on page n, as the text layer has them.
const textBox = (page: Page, n: number, words: string) => page.evaluate(([n, words]) => {
  const root = document.querySelector(`.rpdf-page[data-page="${n}"] .textLayer`)!
  const walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  for (let t = walk.nextNode(); t; t = walk.nextNode()) {
    const at = (t as Text).data.indexOf(words)
    if (at < 0) continue
    const r = document.createRange()
    r.setStart(t, at)
    r.setEnd(t, at + words.length)
    const b = r.getBoundingClientRect()
    return { left: b.left, top: b.top, width: b.width, height: b.height }
  }
  throw new Error('not found: ' + words)
}, [n, words] as const)

// select selects words on page n, as a drag over them would.
const select = (page: Page, n: number, words: string) => page.evaluate(([n, words]) => {
  const root = document.querySelector(`.rpdf-page[data-page="${n}"] .textLayer`)!
  const walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  for (let t = walk.nextNode(); t; t = walk.nextNode()) {
    const at = (t as Text).data.indexOf(words)
    if (at < 0) continue
    const r = document.createRange()
    r.setStart(t, at)
    r.setEnd(t, at + words.length)
    getSelection()!.removeAllRanges()
    getSelection()!.addRange(r)
    return
  }
  throw new Error('not found: ' + words)
}, [n, words] as const)

// markBox is a highlight's first box on screen.
const markBox = (page: Page, color: string) => page.locator(`.rpdf-mark.c-${color}`).first().evaluate((el) => {
  const b = el.getBoundingClientRect()
  return { left: b.left, top: b.top, width: b.width, height: b.height }
})

// lies says the highlight's box lies on the words' (within 2 px and 4 %).
function lies(m: { left: number; top: number; width: number; height: number }, w: typeof m) {
  expect(Math.abs(m.left - w.left)).toBeLessThan(2)
  expect(Math.abs(m.top + m.height / 2 - (w.top + w.height / 2))).toBeLessThan(2)
  expect(Math.abs(m.width - w.width) / w.width).toBeLessThan(0.04)
}

// canvases are the drawn canvases: their pixels, and the details'.
const canvases = (page: Page) => page.evaluate(() => {
  const cs = [...document.querySelectorAll<HTMLCanvasElement>('.rpdf-page canvas')]
  const px = (c: HTMLCanvasElement) => c.width * c.height
  const details = cs.filter((c) => c.classList.contains('rpdf-detail'))
  return {
    count: cs.length, total: cs.reduce((a, c) => a + px(c), 0), largest: Math.max(0, ...cs.map(px)),
    bases: Math.max(0, ...cs.filter((c) => !details.includes(c)).map(px)),
    details: details.length,
    // A detail's canvas pixels per CSS pixel, against the screen's.
    sharpness: details.length ? details[0].width / details[0].getBoundingClientRect().width / devicePixelRatio : 0,
  }
})

test('the bar\'s zoom: buttons, the menu, keys and the wheel, kept per file', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the bar has the zoom on a computer')
  const id = await open(page, baseURL!, info, 'zb', bookPages(6))
  await expect(page.locator('.reader-bar').getByRole('group', { name: 'Zoom' })).toBeVisible()
  await expect(value(page)).toHaveText('100%')
  await page.getByRole('button', { name: 'Zoom in' }).click()
  await expect(value(page)).toHaveText('125%')
  await page.getByRole('button', { name: 'Zoom out' }).click()
  await expect(value(page)).toHaveText('100%')

  // Fit page: the whole page in view; Fit width: as wide as the column.
  await pick(page, 'Fit page')
  const sc = page.locator('.reader-scroll')
  const room = await sc.evaluate((el) => ({ w: el.clientWidth, h: el.clientHeight }))
  await expect.poll(() => page.locator('.rpdf-page[data-page="1"]').evaluate((el) => el.getBoundingClientRect().height)).toBeLessThanOrEqual(room.h)
  await pick(page, 'Fit width')
  await expect.poll(() => pageWidth(page)).toBeGreaterThan(room.w - 30)
  await shot(page, info, 'reader-zoom-1-fit-width')

  // Keys: the browser's own zoom is never reached (the press is taken).
  await page.evaluate(() => {
    (window as unknown as { taken: boolean[] }).taken = []
    window.addEventListener('keydown', (e) => { if (!['Control', 'Meta'].includes(e.key)) (window as unknown as { taken: boolean[] }).taken.push(e.defaultPrevented) })
  })
  await page.locator('.rpdf-page[data-page="1"]').click({ position: { x: 5, y: 5 } })
  await page.keyboard.press('Control+0')
  await expect(value(page)).toHaveText('100%')
  await page.keyboard.press('Control+Equal')
  await expect(value(page)).toHaveText('125%')
  await page.keyboard.press('Control+Minus')
  await page.keyboard.press('Control+Minus')
  await expect(value(page)).toHaveText('75%')
  await page.keyboard.press('Meta+0')
  await expect(value(page)).toHaveText('100%')
  expect(await page.evaluate(() => (window as unknown as { taken: boolean[] }).taken)).toEqual([true, true, true, true, true])

  // The wheel with Ctrl: a trackpad's pinch is the same. The point under
  // the cursor stays under it. The cursor is at the page's middle across:
  // while the page is narrower than the window it is centred, and grows
  // from its middle, so a point off the middle cannot stay put sideways
  // until the page is wider than the window. Chromium's notches come
  // within one pinch's pause and are laid out once, past that width;
  // Safari's engine sends them further apart, each laid out on its own,
  // and the first ones at a centred page moved the point (0.106 of the
  // page's width).
  const line = await textBox(page, 1, 'line 12')
  const pg = (await page.locator('.rpdf-page[data-page="1"]').boundingBox())!
  const x = pg.x + pg.width / 2
  const y = line.top + line.height / 2
  const before = (await spotUnder(page, x, y))!
  await page.mouse.move(x, y)
  await page.keyboard.down('Control')
  for (let i = 0; i < 6; i++) await page.mouse.wheel(0, -40)
  await page.keyboard.up('Control')
  await expect.poll(async () => parseInt(await value(page).innerText())).toBeGreaterThan(130)
  const after = (await spotUnder(page, x, y))!
  expect(after.page).toBe(before.page)
  expect(Math.abs(after.x - before.x)).toBeLessThan(0.01)
  expect(Math.abs(after.y - before.y)).toBeLessThan(0.01)
  expect(await page.evaluate(() => visualViewport?.scale ?? 1)).toBe(1)

  // Kept with the place: a factor, and a fit as a fit. The reload comes
  // while the place's request is still unanswered (held back here), which
  // the page's going away drops: leaving sends it again, so it is kept
  // (Safari's engine reloaded before the answer now and then and found
  // 100 %).
  let held = true
  await page.route(`**/api/v1/reader/${id}/progress`, async (route) => {
    if (held && route.request().method() === 'PUT') {
      held = false
      await new Promise((r) => setTimeout(r, 1500))
    }
    await route.continue().catch(() => {})
  })
  let sent = page.waitForRequest((r) => r.method() === 'PUT' && r.url().endsWith(`/reader/${id}/progress`) && (r.postDataJSON() as { position: { zoom?: unknown } }).position.zoom === 2)
  await pick(page, '200%')
  await sent
  await page.reload()
  await expect(value(page)).toHaveText('200%')
  sent = page.waitForRequest((r) => r.method() === 'PUT' && r.url().endsWith(`/reader/${id}/progress`) && (r.postDataJSON() as { position: { zoom?: unknown } }).position.zoom === 'width')
  await pick(page, 'Fit width')
  await sent
  await page.reload()
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached()
  await value(page).click()
  await expect(page.getByRole('menuitemcheckbox', { name: 'Fit width' })).toHaveAttribute('aria-checked', 'true')
  await shot(page, info, 'reader-zoom-2-menu')
  await page.keyboard.press('Escape')

  // 400 %: past the canvas cap, the part on screen is drawn sharp on its
  // detail, and the canvases stay within their limits.
  await pick(page, '400%')
  await expect.poll(async () => (await canvases(page)).details, { timeout: 15_000 }).toBeGreaterThan(0)
  const got = await canvases(page)
  expect(got.largest).toBeLessThanOrEqual(2 ** 24)
  expect(got.total).toBeLessThanOrEqual(3 * 2 ** 24)
  expect(got.sharpness).toBeGreaterThan(0.95)
  await shot(page, info, 'reader-zoom-3-400')
})

test('highlights and a new selection lie on their words at 200 %', async ({ page, baseURL }, info) => {
  await open(page, baseURL!, info, 'zh', bookPages(3))
  await select(page, 1, 'line 3: the quick')
  await page.getByRole('toolbar', { name: 'Highlight' }).getByRole('button', { name: 'Highlight yellow' }).click()
  await expect(page.locator('.rpdf-mark.c-yellow')).toHaveCount(1)
  lies(await markBox(page, 'yellow'), await textBox(page, 1, 'line 3: the quick'))

  const w100 = await pageWidth(page)
  await pick(page, '200%')
  await expect.poll(() => pageWidth(page)).toBeGreaterThan(w100 * 1.9)
  await page.locator('.rpdf-mark.c-yellow').first().evaluate((el) => el.scrollIntoView({ block: 'center', inline: 'start' }))
  lies(await markBox(page, 'yellow'), await textBox(page, 1, 'line 3: the quick'))

  // A selection made at 200 % becomes a highlight on its words, there and
  // back at 100 %.
  await page.locator('.rpdf-page[data-page="1"]').evaluate(() => {
    const t = [...document.querySelectorAll('.rpdf-page[data-page="1"] .textLayer span')].find((s) => s.textContent?.includes('line 5:'))!
    t.scrollIntoView({ block: 'center', inline: 'start' })
  })
  await select(page, 1, 'line 5: the quick brown')
  await page.getByRole('toolbar', { name: 'Highlight' }).getByRole('button', { name: 'Highlight green' }).click()
  await expect(page.locator('.rpdf-mark.c-green')).toHaveCount(1)
  lies(await markBox(page, 'green'), await textBox(page, 1, 'line 5: the quick brown'))
  await shot(page, info, 'reader-zoom-4-marks-200')
  if (isPhone(info)) {
    // On a phone the zoom control is in Text and display.
    await page.getByRole('button', { name: 'Text and display' }).click()
    await expect(page.getByRole('dialog', { name: 'Text and display' }).getByRole('group', { name: 'Zoom' })).toContainText('200%')
    await value(page).click()
    await shot(page, info, 'reader-zoom-9-phone-menu')
    await page.keyboard.press('Escape')
    await page.keyboard.press('Escape')
  }
  await pick(page, '100%')
  await expect.poll(() => pageWidth(page)).toBeLessThan(w100 * 1.05)
  lies(await markBox(page, 'green'), await textBox(page, 1, 'line 5: the quick brown'))
  lies(await markBox(page, 'yellow'), await textBox(page, 1, 'line 3: the quick'))
})

test('a phone: two fingers zoom around them, pan, and a double tap fits a column', async ({ page, baseURL, browserName }, info) => {
  test.skip(!isPhone(info) || browserName !== 'chromium', 'touch through Chromium on a phone')
  await open(page, baseURL!, info, 'zp', twoColumns(3))
  const sc = (await page.locator('.reader-scroll').boundingBox())!
  const cdp = await page.context().newCDPSession(page)
  const touch = (type: string, pts: { x: number; y: number }[]) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints: pts.map((p, i) => ({ ...p, id: i + 1 })) })

  // A pinch that also moves: the point first under the fingers ends
  // under where they end.
  const m0 = { x: sc.x + sc.width * 0.4, y: sc.y + sc.height * 0.4 }
  const before = (await spotUnder(page, m0.x, m0.y))!
  const w0 = await pageWidth(page)
  await touch('touchStart', [{ x: m0.x - 40, y: m0.y }, { x: m0.x + 40, y: m0.y }])
  let m = m0
  for (let s = 1; s <= 10; s++) {
    m = { x: m0.x + 3 * s, y: m0.y + 4 * s }
    const d = 40 + 8 * s
    await touch('touchMove', [{ x: m.x - d, y: m.y }, { x: m.x + d, y: m.y }])
  }
  await touch('touchEnd', [])
  await expect.poll(() => pageWidth(page)).toBeGreaterThan(w0 * 1.6)
  const after = (await spotUnder(page, m.x, m.y))!
  expect(after.page).toBe(before.page)
  expect(Math.abs(after.x - before.x)).toBeLessThan(0.02)
  expect(Math.abs(after.y - before.y)).toBeLessThan(0.02)
  expect(await page.evaluate(() => visualViewport?.scale ?? 1)).toBe(1)
  await shot(page, info, 'reader-zoom-5-phone-pinched')

  // Zoomed in, one finger pans across the page, toward the side that has
  // room.
  const room = await page.locator('.reader-scroll').evaluate((el) => ({ left: el.scrollLeft, max: el.scrollWidth - el.clientWidth }))
  expect(room.max).toBeGreaterThan(100)
  const toRight = room.max - room.left > room.left
  const dir = toRight ? -1 : 1
  const cx = sc.x + sc.width / 2
  const cy = sc.y + sc.height / 2
  await touch('touchStart', [{ x: cx, y: cy }])
  for (let i = 1; i <= 10; i++) await touch('touchMove', [{ x: cx + dir * 12 * i, y: cy }])
  await touch('touchEnd', [])
  await expect.poll(async () => Math.abs((await page.locator('.reader-scroll').evaluate((el) => el.scrollLeft)) - room.left)).toBeGreaterThan(40)

  // A double tap while zoomed in goes back to Fit width.
  const tap2 = async (x: number, y: number) => {
    for (let i = 0; i < 2; i++) {
      await touch('touchStart', [{ x, y }])
      await touch('touchEnd', [])
      await page.waitForTimeout(80)
    }
  }
  await tap2(sc.x + sc.width / 2, sc.y + sc.height / 2)
  await expect.poll(() => pageWidth(page)).toBeLessThan(sc.width)
  // A double tap on the right column fits it to the screen, its left
  // edge at the screen's.
  const right = await textBox(page, 1, 'Right 1.10')
  await tap2(right.left + right.width / 2, right.top + right.height / 2)
  await expect.poll(() => pageWidth(page)).toBeGreaterThan(sc.width * 1.5)
  await page.waitForTimeout(300)
  const edge = await textBox(page, 1, 'Right 1.10')
  expect(Math.abs(edge.left - sc.x - 8)).toBeLessThan(12)
  expect(await page.evaluate(() => visualViewport?.scale ?? 1)).toBe(1)
  await shot(page, info, 'reader-zoom-6-phone-column')
})

test('an iPhone: taps, a pinch, and the canvases at 400 %', async ({ page, baseURL, browserName }, info) => {
  test.skip(browserName !== 'webkit' || !info.project.use.hasTouch, 'an iPhone in WebKit')
  await open(page, baseURL!, info, 'zi', twoColumns(3))
  const sc = (await page.locator('.reader-scroll').boundingBox())!
  const w0 = await pageWidth(page)

  // A double tap (real taps) on the right column fits it to the screen.
  const right = await textBox(page, 1, 'Right 1.10')
  await page.touchscreen.tap(right.left + right.width / 2, right.top + right.height / 2)
  await page.waitForTimeout(60)
  await page.touchscreen.tap(right.left + right.width / 2, right.top + right.height / 2)
  await expect.poll(() => pageWidth(page)).toBeGreaterThan(w0 * 1.5)
  await page.waitForTimeout(300)
  expect(Math.abs((await textBox(page, 1, 'Right 1.10')).left - sc.x - 8)).toBeLessThan(12)
  expect(await page.evaluate(() => visualViewport?.scale ?? 1)).toBe(1)
  await shot(page, info, 'reader-zoom-7-iphone-column')

  // Two fingers drawn together. WebKit's touch input gives Playwright no
  // second finger, so the pinch is touch events sent to the pages: real
  // TouchEvents where WebKit can make them, else events carrying the same
  // touch lists (the view reads only those). The pages zoom, not the page.
  const w1 = await pageWidth(page)
  const how = await page.locator('.reader-scroll').evaluate((el) => {
    const r = el.getBoundingClientRect()
    const cx = r.left + r.width / 2
    const cy = r.top + r.height / 2
    const real = typeof Touch === 'function' && (() => { try { return !!new Touch({ identifier: 0, target: el, clientX: 0, clientY: 0 }) } catch { return false } })()
    const points = (d: number) => [{ identifier: 1, target: el, clientX: cx - d, clientY: cy }, { identifier: 2, target: el, clientX: cx + d, clientY: cy }]
    const send = (type: string, pts: ReturnType<typeof points>) => {
      if (real) {
        const ts = pts.map((p) => new Touch(p))
        el.dispatchEvent(new TouchEvent(type, { touches: ts, targetTouches: ts, changedTouches: ts, bubbles: true, cancelable: true }))
        return
      }
      const e = new Event(type, { bubbles: true, cancelable: true })
      Object.defineProperty(e, 'touches', { value: pts })
      el.dispatchEvent(e)
    }
    send('touchstart', points(40))
    for (let d = 36; d >= 20; d -= 2) send('touchmove', points(d))
    send('touchend', [])
    return real ? 'TouchEvent' : 'events with touch lists'
  })
  test.info().annotations.push({ type: 'pinch', description: how })
  await expect.poll(() => pageWidth(page)).toBeLessThan(w1 * 0.8)

  // 400 %: every canvas within iOS's 16.7 million pixels, all of them
  // within the budget, and the part on screen drawn sharp.
  await pick(page, '400%')
  await expect.poll(async () => (await canvases(page)).details, { timeout: 15_000 }).toBeGreaterThan(0)
  const got = await canvases(page)
  expect(got.largest).toBeLessThanOrEqual(2 ** 24)
  expect(got.bases).toBeLessThanOrEqual(2 ** 23)
  expect(got.total).toBeLessThanOrEqual(3 * 2 ** 24)
  expect(got.sharpness).toBeGreaterThan(0.95)
  // Drawn, not blank: ink on the detail.
  const ink = await page.evaluate(() => {
    const c = document.querySelector<HTMLCanvasElement>('canvas.rpdf-detail')!
    const d = c.getContext('2d')!.getImageData(0, 0, c.width, c.height).data
    let n = 0
    for (let i = 0; i < d.length; i += 16) if (d[i] < 128) n++
    return n
  })
  expect(ink).toBeGreaterThan(100)
  expect(await page.evaluate(() => visualViewport?.scale ?? 1)).toBe(1)
  await shot(page, info, 'reader-zoom-8-iphone-400')
})
