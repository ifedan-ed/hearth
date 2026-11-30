// The reader's chrome (docs/design.md, "The reader's chrome"), on a PDF
// and a book, at desktop, phone and iPhone (WebKit), light and dark: the
// bar's buttons are full size and apart; Text and display opens under its
// button (a sheet on a phone) without covering any of the bar, applies a
// change at once and closes on a press outside or Escape, with no Done;
// an empty Highlights panel is its icon alone, narrow on a computer and a
// sheet on a phone; selecting text shows the selection bar inside the
// window with 44 px targets on touch. The book is fixtures/book.epub; the
// PDF is made in the test (pdfgen.ts).
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique, uploadFile } from './helpers'
import { bookPages, makePdf } from './pdfgen'

const fx = (n: string) => fileURLToPath(new URL(`fixtures/${n}`, import.meta.url))

type Box = { x: number; y: number; width: number; height: number }
const overlaps = (a: Box, b: Box) => a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height

// barButtons are the bar's buttons' boxes, in order.
async function barButtons(page: Page) {
  return page.locator('.reader-bar button:visible').evaluateAll((els) => els.filter((e) => !e.closest('.reader-display')).map((e) => {
    const r = e.getBoundingClientRect()
    return { name: e.getAttribute('aria-label') ?? '', x: r.x, y: r.y, width: r.width, height: r.height }
  }))
}

// selectSome selects the first words of the first line of text below the
// bar, as a drag would.
async function selectSome(page: Page, root: string) {
  await page.evaluate((sel) => {
    const el = document.querySelector(sel)!
    const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
    for (let n = walk.nextNode(); n; n = walk.nextNode()) {
      const t = n as Text
      const box = t.parentElement!.getBoundingClientRect()
      if (t.data.trim().length < 12 || box.top < 160 || box.bottom > innerHeight - 40) continue
      const r = document.createRange()
      r.setStart(t, 0)
      r.setEnd(t, Math.min(t.data.length, 24))
      getSelection()!.removeAllRanges()
      getSelection()!.addRange(r)
      return
    }
    throw new Error('no text on screen')
  }, root)
}

for (const scheme of ['light', 'dark'] as const) {
  test(`the bar, Text and display, an empty panel and the selection bar (${scheme})`, async ({ page, baseURL }, info) => {
    await page.emulateMedia({ colorScheme: scheme })
    const name = unique(info, 'rc')
    await makeUser(baseURL!, name)
    const book = await uploadFile(baseURL!, name, '/book.epub', readFileSync(fx('book.epub')))
    const pdf = await uploadFile(baseURL!, name, '/plain.pdf', makePdf(bookPages(4)))
    await signIn(page, name, password)
    await signedIn(page)
    const phone = isPhone(info)
    const touch = await page.evaluate(() => matchMedia('(pointer: coarse)').matches)
    const least = touch ? 44 : 40

    for (const kind of ['pdf', 'epub'] as const) {
      await page.goto(kind === 'pdf' ? `/reader/${pdf}` : `/reader/${book}?chapter=2`)
      await expect(page.locator(kind === 'pdf' ? '.rpdf-page[data-page="1"] .textLayer span' : '.reader-page.epub :is(p, li)').first()).toBeVisible()
      await shot(page, info, `reader-chrome-${kind}-${scheme}-1-bar`)

      // The bar: every button full size, none touching another.
      const buttons = await barButtons(page)
      for (const b of buttons) {
        expect(b.width, b.name).toBeGreaterThanOrEqual(least)
        expect(b.height, b.name).toBeGreaterThanOrEqual(least)
      }
      for (let i = 1; i < buttons.length; i++) expect(overlaps(buttons[i - 1], buttons[i]), buttons[i].name).toBe(false)
      expect(buttons.map((b) => b.name)).toEqual(expect.arrayContaining(['Back', 'Highlights', 'Text and display', 'More']))

      // Text and display: under the bar, covering none of its buttons.
      const display = page.getByRole('button', { name: 'Text and display' })
      await display.click()
      const look = page.getByRole('dialog', { name: 'Text and display' })
      await expect(look).toBeVisible()
      const lookBox = (await look.boundingBox())!
      for (const b of await barButtons(page)) expect(overlaps(lookBox, b), `covers ${b.name}`).toBe(false)
      expect(lookBox.x).toBeGreaterThanOrEqual(0)
      expect(lookBox.x + lookBox.width).toBeLessThanOrEqual(page.viewportSize()!.width + 1)
      await expect(look.getByRole('button', { name: 'Done' })).toHaveCount(0)
      // A theme applies at once and the popover stays.
      await look.getByRole('radio', { name: 'Sepia' }).click()
      await expect(page.locator('.app-frame.reader')).toHaveClass(/theme-sepia/)
      await expect(look).toBeVisible()
      await shot(page, info, `reader-chrome-${kind}-${scheme}-2-display`)
      await look.getByRole('radio', { name: 'Light' }).click()
      // Closed by Escape, then by a press outside.
      await page.keyboard.press('Escape')
      await expect(look).toBeHidden()
      await display.click()
      await expect(look).toBeVisible()
      await page.locator('.reader-title').click()
      await expect(look).toBeHidden()

      // Highlights, empty: its icon, no sentence; narrow, or a sheet.
      await page.getByRole('button', { name: 'Highlights', exact: true }).click()
      const marks = page.getByRole('complementary', { name: 'Highlights' })
      await expect(marks.getByRole('img', { name: 'No highlights' })).toBeVisible()
      await expect(marks.locator('p')).toHaveCount(0)
      const panelBox = (await page.locator('.app-sidebar-slot').boundingBox())!
      if (phone) {
        const bar = (await page.locator('.reader-bar').boundingBox())!
        expect(panelBox.y).toBeGreaterThan(bar.y + bar.height)
      } else {
        expect(panelBox.width).toBeLessThanOrEqual(360)
      }
      await shot(page, info, `reader-chrome-${kind}-${scheme}-3-highlights`)
      await page.getByRole('button', { name: 'Close sidebar' }).click()
      await expect(marks).toBeHidden()

      // Selecting text: the bar inside the window, full-size targets on
      // touch, and nothing left on after it goes.
      await selectSome(page, kind === 'pdf' ? '.rpdf-page[data-page="1"] .textLayer' : '.reader-page.epub')
      const sel = page.getByRole('toolbar', { name: 'Highlight' })
      await expect(sel).toBeVisible()
      for (const action of ['Note', 'Copy', 'Style: Highlight']) await expect(sel.getByRole('button', { name: action })).toBeVisible()
      const selBox = (await sel.boundingBox())!
      expect(selBox.x).toBeGreaterThanOrEqual(0)
      expect(selBox.x + selBox.width).toBeLessThanOrEqual(page.viewportSize()!.width + 1)
      if (touch) {
        for (const b of await sel.getByRole('button').all()) expect((await b.boundingBox())!.height).toBeGreaterThanOrEqual(44)
      }
      await shot(page, info, `reader-chrome-${kind}-${scheme}-4-selection`)
      await sel.getByRole('button', { name: 'Highlight green' }).click()
      await expect(sel).toBeHidden()
      await expect(page.locator(kind === 'pdf' ? '.rpdf-mark.c-green' : 'mark.rmark.c-green').first()).toBeVisible()
      await expect(page.getByRole('button', { name: 'Highlights', exact: true })).not.toHaveAttribute('aria-pressed', 'true')

      // More: the bookmark, ticked once set, and marked in the bar.
      await page.getByRole('button', { name: 'More', exact: true }).click()
      await page.getByRole('menuitemcheckbox', { name: 'Bookmark' }).click()
      await expect(page.locator('.reader-bar').getByRole('img', { name: 'Bookmarked' })).toBeVisible()
      await page.getByRole('button', { name: 'More', exact: true }).click()
      await expect(page.getByRole('menuitemcheckbox', { name: 'Bookmark' })).toHaveAttribute('aria-checked', 'true')
      await shot(page, info, `reader-chrome-${kind}-${scheme}-5-more`)
      await page.keyboard.press('Escape')
    }
  })
}

// Two fingers on a PDF zoom its pages (Pdf.tsx), not the page around
// them: the reader keeps the browser's own pinch off over .rpdf
// (lint-mobile's ownPinch, the mobile audit's allow-list). Chromium's
// touch input (CDP) on the phone project.
test('a pinch zooms the PDF, not the page', async ({ page, baseURL, browserName }, info) => {
  test.skip(!isPhone(info) || browserName !== 'chromium', 'two-finger touch through Chromium on a phone')
  const name = unique(info, 'rp')
  await makeUser(baseURL!, name)
  const pdf = await uploadFile(baseURL!, name, '/plain.pdf', makePdf(bookPages(3)))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${pdf}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached()
  const width = () => page.locator('.rpdf-page[data-page="1"]').evaluate((el) => el.getBoundingClientRect().width)
  const before = await width()
  const box = (await page.locator('.reader-scroll').boundingBox())!
  const cx = box.x + box.width / 2
  const cy = box.y + box.height / 2
  const cdp = await page.context().newCDPSession(page)
  const touch = (type: string, d: number) => cdp.send('Input.dispatchTouchEvent', {
    type, touchPoints: type === 'touchEnd' ? [] : [{ x: cx - d, y: cy, id: 1 }, { x: cx + d, y: cy, id: 2 }],
  })
  await touch('touchStart', 40)
  for (let d = 50; d <= 120; d += 10) await touch('touchMove', d)
  await touch('touchEnd', 0)
  await expect.poll(width).toBeGreaterThan(before * 1.5)
  expect(await page.evaluate(() => visualViewport?.scale ?? 1)).toBe(1)
})

// The Library: a PDF's cover is its first page drawn (the preview), not a
// blank card, at every size; the shelves' pills show only when there are
// shelves, with Shelves and Highlights as labelled buttons.
test('a PDF cover in the Library, and the shelves row', async ({ page, baseURL }, info) => {
  const name = unique(info, 'rl')
  await makeUser(baseURL!, name)
  const pdf = await uploadFile(baseURL!, name, '/plain.pdf', makePdf(bookPages(2)))
  const me = await api(baseURL!, name, password)
  await me.call('POST', `/reader/${pdf}/open`)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files/library')
  const cover = page.locator('.library-item .library-cover img').first()
  await expect.poll(() => cover.evaluate((i: HTMLImageElement) => i.complete && i.naturalWidth)).toBeGreaterThan(0)
  // Ink on it: the first page's lines, drawn dark on white.
  const ink = await cover.evaluate((img: HTMLImageElement) => {
    const c = document.createElement('canvas')
    c.width = img.naturalWidth
    c.height = img.naturalHeight
    const g = c.getContext('2d')!
    g.drawImage(img, 0, 0)
    const d = g.getImageData(0, 0, c.width, c.height).data
    let dark = 0
    for (let i = 0; i < d.length; i += 4) if (d[i] + d[i + 1] + d[i + 2] < 384) dark++
    return dark
  })
  expect(ink).toBeGreaterThan(50)
  // No shelves: no pills, the two buttons.
  await expect(page.getByRole('radiogroup', { name: 'Shelf' })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Shelves', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Highlights', exact: true })).toBeVisible()
  await shot(page, info, 'reader-chrome-library-1-no-shelves')
  // A shelf: the pills, All shelves first.
  await me.call('POST', '/reader/library/shelves', { name: 'Stories' })
  await me.dispose()
  await page.reload()
  const pills = page.getByRole('radiogroup', { name: 'Shelf' })
  await expect(pills.getByRole('radio')).toHaveText(['All shelves', 'Stories'])
  await expect(pills.getByRole('radio', { name: 'All shelves' })).toHaveAttribute('aria-checked', 'true')
  await shot(page, info, 'reader-chrome-library-2-shelves')
})
