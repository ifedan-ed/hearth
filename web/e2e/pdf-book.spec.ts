// Editing a book's text in place, and comparing two PDFs (Maintainer,
// 2026-11-26, on a textbook's copyright page and a paper compared with a
// book).
//
// Editing: a paragraph told apart only by its indented first row (the
// copyright page) and a justified column (the preface) in bare CFF
// subsets (indented-book.pdf, made as pdf/text/testdata/README says). At
// 100 %, 125 % and 200 %: after typing, the draft is drawn (never "This
// text cannot be shown while editing"), the screen outside the block's
// outline is pixel for pixel what it was, and a note about the block
// stands outside the pages; saved, the page outside the block is pixel
// for pixel what it was. The same on a printed book's pages
// (book-pages.pdf: odd and even pages cropped inside a media box off the
// origin, pages shown turned). Local files (a real book, never committed)
// are added with PDF_BOOK_EXTRA='path|page|part;...' (the block on that
// page whose text holds part).
//
// Comparing: a revision of a file is marked with tints that leave its
// text readable, the changes listed by page in folding groups; two
// different documents are said to be mostly different, with no marks.
import { readFileSync } from 'node:fs'
import { basename } from 'node:path'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { isPhone, shot } from './helpers'
import { differs, editor, goToPage, keep, open, person, pointIn, settle, startText, tool, waitForChange, type Rect } from './pdfpage'

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
test.setTimeout(600_000)

type Case = { name: string; data: Buffer; page: number; part: string; local?: boolean }
const cases: Case[] = [
  { name: 'indented-book.pdf', data: fx('indented-book.pdf'), page: 1, part: 'No part of this publication' },
  { name: 'indented-book.pdf', data: fx('indented-book.pdf'), page: 1, part: 'This book and the contributions' },
  { name: 'indented-book.pdf', data: fx('indented-book.pdf'), page: 1, part: 'We would like to thank' },
  // A printed book's pages: one block on each (odd, even, turned a
  // quarter, turned three quarters and cropped).
  ...[1, 2, 3, 4].map((page) => ({ name: 'book-pages.pdf', data: fx('book-pages.pdf'), page, part: 'No part of this publication' })),
  ...(process.env.PDF_BOOK_EXTRA ?? '').split(';').filter(Boolean).map((spec) => {
    const [path, page, part] = spec.split('|')
    return { name: basename(path), data: readFileSync(path), page: Number(page), part, local: true }
  }),
]

// grab is the window's pixels, as a PNG. The whole window, never a part
// of it: Chromium leaves the workspace's rounded corner undrawn in a
// clipped capture taken while a block is open (30 transparent pixels at
// 200 %, where the page reaches that corner), which is the capture's
// fault and not the screen's.
async function grab(page: Page) {
  return (await page.screenshot({ animations: 'disabled', caret: 'hide' })).toString('base64')
}

type Box = { x: number; y: number; width: number; height: number }

// moved counts the pixels that differ between two grabs inside view (CSS
// pixels of the window) outside a hole (CSS pixels from view's corner),
// and those inside it.
async function moved(page: Page, a: string, b: string, view: Box, hole: [number, number, number, number], top = 0) {
  return page.evaluate(async ([a, b, view, hole, top]) => {
    const load = async (s: string) => {
      const img = new Image()
      img.src = `data:image/png;base64,${s}`
      await img.decode()
      const c = new OffscreenCanvas(img.width, img.height)
      const g = c.getContext('2d')!
      g.drawImage(img, 0, 0)
      return { d: g.getImageData(0, 0, img.width, img.height).data, w: img.width, h: img.height }
    }
    const [p, q] = [await load(a), await load(b)]
    // Device pixels per CSS pixel, from the capture itself.
    const k = p.w / window.innerWidth
    let outside = 0
    let inside = 0
    for (let y = Math.ceil(view.y * k); y < Math.min(p.h, Math.floor((view.y + view.height) * k)); y++) {
      for (let x = Math.ceil(view.x * k); x < Math.min(p.w, Math.floor((view.x + view.width) * k)); x++) {
        const i = (y * p.w + x) * 4
        if (Math.abs(p.d[i] - q.d[i]) + Math.abs(p.d[i + 1] - q.d[i + 1]) + Math.abs(p.d[i + 2] - q.d[i + 2]) < 24) continue
        const [cx, cy] = [x / k - view.x, y / k - view.y]
        if (cy < top) continue
        if (cx >= hole[0] && cx <= hole[2] && cy >= hole[1] && cy <= hole[3]) inside++
        else outside++
      }
    }
    return { outside, inside }
  }, [a, b, view, hole, top] as const)
}

// drawn is page n of PDF id as the server's PDF engine draws it (PDFium,
// GET /pdf/{id}/background) without block para, as a PNG at 150 dpi: the
// same program on the same bytes gives the same pixels every time, which
// the browser's canvas does not (see the save test below).
async function drawn(s: Awaited<ReturnType<typeof person>>, id: number, n: number, para: number) {
  const etag = (await s.json('GET', `/pdf/${id}`)).etag as string
  return (await s.get(`/pdf/${id}/background?page=${n}&paragraph=${para}&dpi=150&v=${encodeURIComponent(etag)}`)).toString('base64')
}

// unlike counts the pixels that differ at all between two PNGs of a page
// (pageWidth points wide, as shown) outside the boxes (points from the
// page's top-left, grown by 2 points as differs does), with where they
// are (points), or sized false when the pictures' sizes differ.
async function unlike(page: Page, a: string, b: string, boxes: Rect[], pageWidth: number) {
  return page.evaluate(async ([a, b, boxes, pageWidth]) => {
    const load = async (s: string) => {
      const img = new Image()
      img.src = `data:image/png;base64,${s}`
      await img.decode()
      const c = new OffscreenCanvas(img.width, img.height)
      const g = c.getContext('2d')!
      g.drawImage(img, 0, 0)
      return { d: g.getImageData(0, 0, img.width, img.height).data, w: img.width, h: img.height }
    }
    const [p, q] = [await load(a), await load(b)]
    if (p.w !== q.w || p.h !== q.h) return { sized: false, outside: -1, where: [] as number[] }
    const k = p.w / pageWidth
    const inBox = (x: number, y: number) => boxes.some((r) => x >= (r[0] - 2) * k && x <= (r[2] + 2) * k && y >= (r[1] - 2) * k && y <= (r[3] + 2) * k)
    let outside = 0
    const where = [Infinity, Infinity, -Infinity, -Infinity]
    for (let y = 0; y < p.h; y++) {
      for (let x = 0; x < p.w; x++) {
        const i = (y * p.w + x) * 4
        if (p.d[i] === q.d[i] && p.d[i + 1] === q.d[i + 1] && p.d[i + 2] === q.d[i + 2] && p.d[i + 3] === q.d[i + 3]) continue
        if (inBox(x, y)) continue
        outside++
        where[0] = Math.min(where[0], x / k); where[1] = Math.min(where[1], y / k)
        where[2] = Math.max(where[2], x / k); where[3] = Math.max(where[3], y / k)
      }
    }
    return { sized: true, outside, where: outside ? where.map((v) => Math.round(v)) : [] }
  }, [a, b, boxes, pageWidth] as const)
}

// typeAtEnd opens block p of page n by a click into its first row, at
// its middle, and types one letter at the end of the block's text (its
// last row, which has room: the block keeps its rows and nothing runs
// into the text below).
async function typeAtEnd(page: Page, n: number, p: { rect: Rect; size: number }, pageWidth: number) {
  const at = await pointIn(page, n, p.rect, 0.5, Math.min(0.4, 0.5 * p.size / Math.max(1, p.rect[3] - p.rect[1])), pageWidth)
  await page.mouse.click(at.x, at.y)
  await expect(editor(page)).toBeFocused()
  await editor(page).evaluate((t: HTMLTextAreaElement) => { t.setSelectionRange(t.value.length, t.value.length); t.dispatchEvent(new Event('select')) })
  await page.keyboard.type('e')
}

// showBlock scrolls a block of page n a third of the way down the
// window, and sideways into it when the page is wider than the window
// (a page shown turned, a high zoom) and the block is not all in view.
async function showBlock(page: Page, n: number, r: Rect, pageWidth: number) {
  const [a, b] = [await pointIn(page, n, r, 0, 0, pageWidth), await pointIn(page, n, r, 1, 1, pageWidth)]
  await page.locator('.pdf-scroll').evaluate((el, [x0, y0, x1]) => {
    el.scrollTop += y0 - 300
    const v = el.getBoundingClientRect()
    if (x0 < v.left + 24 || x1 > v.right - 24) el.scrollLeft += (x0 + x1) / 2 - (v.left + v.width / 2)
  }, [a.x, a.y, b.x] as const)
  await settle(page, n)
}

// widthOf is page n's width in points, as shown (cropped, turned).
const widthOf = (page: Page, n: number) => page.evaluate((n) => {
  const v = document.querySelector(`.page[data-page-number="${n}"]`) as HTMLElement
  return v.getBoundingClientRect().width / (parseFloat(getComputedStyle(v).getPropertyValue('--scale-factor')) || 1)
}, n)

// toPage brings page n into view and waits for it to be drawn.
async function toPage(page: Page, n: number) {
  if (n > 1) await goToPage(page, n)
  await settle(page, n)
}

const overlap = (a: { x: number; y: number; width: number; height: number }, b: { x: number; y: number; width: number; height: number }) =>
  a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height

test('a book page edits in place: drawn, nothing else moves, notes beside the pages', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'desktop editing; phones: pdf-textedit.spec.ts')
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(e.message))
  const s = await person(page, info, baseURL!, 'pdfbook')
  const ids = new Map<string, number>()
  for (const c of cases) {
    if (!ids.has(c.name)) ids.set(c.name, await s.upload(`/${c.name}`, c.data))
    const id = ids.get(c.name)!
    const ps = await s.paragraphs(id, c.page)
    const p = ps.find((q) => q.editor_text.replace(/\s+/g, ' ').includes(c.part))
    expect(p, `${c.name} p${c.page}: a block holding "${c.part}"`).toBeTruthy()
    for (const zoom of [100, 125, 200]) {
      await open(page, id)
      // The zoom asked for, by the zoom buttons (steps of 1.2).
      const zoomTo = async (want: number) => {
        for (let i = 0; i < 12; i++) {
          const now = Number((await page.locator('.pdf-zoom').innerText()).replace('%', ''))
          if (Math.abs(now - want) < 8) return
          await page.getByRole('button', { name: now < want ? 'Zoom in' : 'Zoom out' }).click()
        }
      }
      await zoomTo(zoom)
      await toPage(page, c.page)
      await startText(page)
      const pageWidth = await widthOf(page, c.page)
      await showBlock(page, c.page, p!.rect as Rect, pageWidth)
      const stage = (await page.locator('.pdf-scroll').boundingBox())!
      // What is on screen of the page, inside the pages' area.
      const nowPage = (await page.locator(`.page[data-page-number="${c.page}"]`).boundingBox())!
      const x0 = Math.max(nowPage.x, stage.x)
      const y0 = Math.max(nowPage.y, stage.y)
      const view = { x: x0, y: y0, width: Math.min(nowPage.x + nowPage.width, stage.x + stage.width) - x0, height: Math.min(nowPage.y + nowPage.height, stage.y + stage.height) - y0 }
      const before = await grab(page)
      await typeAtEnd(page, c.page, p!, pageWidth)
      const what = `${c.name} p${c.page} "${c.part}" at ${zoom}%`
      const unseen = page.getByText('This text cannot be shown while editing')
      await expect(page.locator('.pdf-te-page path.pdf-te-glyph').first().or(unseen)).toBeAttached({ timeout: 20_000 })
      await page.waitForTimeout(500)
      // The committed fixtures are always drawn. A local file may hold a
      // block the editor cannot draw yet (todo.md): then the page keeps
      // its text, the strip says so with the text being typed, and still
      // nothing else moves.
      const drawn = (await unseen.count()) === 0
      if (!c.local) expect(drawn, `${what}: the draft is drawn`).toBe(true)
      if (!drawn) {
        test.info().annotations.push({ type: 'not drawn', description: what })
        await expect(page.locator('.pdf-te-strip .pdf-te-typed')).toBeVisible()
      }
      // The outline around the block and its draft, from the screen.
      const outline = (await page.locator('.pdf-te-outline.edit, .pdf-te-outline').first().boundingBox())!
      const after = await grab(page)
      const pad = 4
      const hole: [number, number, number, number] = [outline.x - view.x - pad, outline.y - view.y - pad, outline.x + outline.width - view.x + pad, outline.y + outline.height - view.y + pad]
      // A strip opened above the pages (a note) covers their top: that
      // part is not compared (the pages under it did not move: their
      // scroll follows the strip).
      const nowStage = (await page.locator('.pdf-scroll').boundingBox())!
      const d = await moved(page, before, after, view, hole, Math.max(0, nowStage.y - view.y))
      // Not one pixel: the page under the draft is not drawn again, and
      // what the editor draws at the block (the outline, its handles)
      // stays in the outline's room. (80 were allowed here for a redrawn
      // tile's anti-aliasing, and hid the handles reaching out of it.)
      expect(d.outside, `${what}: pixels changed outside the block (${d.inside} inside)`).toBe(0)
      if (drawn) expect(d.inside, `${what}: the typed letter shows`).toBeGreaterThan(0)
      // Every note about the block stands outside the pages' area.
      for (const n of await page.locator('.pdf-te-note').all()) {
        const nb = (await n.boundingBox())!
        expect(overlap(nb, nowStage), `${what}: a note over the pages`).toBe(false)
      }
      await page.screenshot({ path: `screenshots/pdf-book/${info.project.name}-${c.name.replace('.pdf', '')}-p${c.page}-${p!.paragraph}-${zoom}.png` })
      // Leave without saving.
      await page.keyboard.press(process.platform === 'darwin' ? 'Meta+z' : 'Control+z')
      await page.keyboard.press('Escape')
    }
  }
  expect(errors, 'no page errors').toEqual([])
})

// The owner's rule for every PDF edit: saved, nothing the edit did not
// change is anywhere else than it was. The page as drawn before, and as
// drawn from the saved file, differ only in the block (where it was and
// where it is now), on each of the book's pages: not one pixel, drawn by
// the server's engine from each version's bytes. The browser's canvas is
// not that judge: on 2026-12-08 the saved page's content stream was the
// same bytes in 15 runs out of 15, and pdf.js in Chromium drew it the
// same 14 times; once it drew the W of "We welcome" (page 3, its origin
// at 298.5 pt, exactly half a pixel at 5/3 pixels a point) one whole
// pixel along its line, every other pixel equal. The screen still shows
// the typed letter, keeps the page's size, and does not move the page.
test('a book page saved after an edit: nothing outside the block moved', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'desktop editing; phones: pdf-textedit.spec.ts')
  const s = await person(page, info, baseURL!, 'pdfbooksave')
  for (const [i, c] of cases.filter((c) => !c.local).entries()) {
    const what = `${c.name} p${c.page} "${c.part}"`
    // Its own copy: every case starts from the file as it was made.
    const id = await s.upload(`/${i}-${c.name}`, c.data)
    const holds = (q: { editor_text: string }) => q.editor_text.replace(/\s+/g, ' ').includes(c.part)
    const p = (await s.paragraphs(id, c.page)).find(holds)!
    expect(p, `${what}: the block`).toBeTruthy()
    const drawnBefore = await drawn(s, id, c.page, p.paragraph)
    await open(page, id)
    await toPage(page, c.page)
    const pageWidth = await widthOf(page, c.page)
    await startText(page)
    await showBlock(page, c.page, p.rect, pageWidth)
    await keep(page, c.page, 'before')
    await typeAtEnd(page, c.page, p, pageWidth)
    await expect(page.locator('.pdf-te-page path.pdf-te-glyph').first()).toBeAttached({ timeout: 20_000 })
    // Leaving the block saves it.
    const pageBox = () => page.locator(`.page[data-page-number="${c.page}"]`).boundingBox()
    const stood = (await pageBox())!
    await page.keyboard.press('Escape')
    let after = p
    await expect.poll(async () => {
      after = (await s.paragraphs(id, c.page)).find(holds)!
      return after.editor_text
    }, { timeout: 30_000 }).not.toBe(p.editor_text)
    await waitForChange(page, c.page, 'before', pageWidth)
    const d = await differs(page, c.page, 'before', [p.rect, after.rect], pageWidth)
    expect(d.sized, `${what}: the page kept its size`).toBe(true)
    expect(d.inside, `${what}: the typed letter is saved`).toBeGreaterThan(0)
    const e = await unlike(page, drawnBefore, await drawn(s, id, c.page, after.paragraph), [p.rect, after.rect], pageWidth)
    expect(e.sized, `${what}: the page kept its size (engine)`).toBe(true)
    expect(e.outside, `${what}: pixels changed outside the saved block, within ${e.where} (points)`).toBe(0)
    // The saved page stands where the page stood: the view did not
    // jump, up or sideways (a turned page wider than the window was
    // thrown back to its left side).
    const stands = (await pageBox())!
    expect(Math.abs(stands.x - stood.x), `${what}: the page moved sideways on the screen`).toBeLessThan(1)
    expect(Math.abs(stands.y - stood.y), `${what}: the page moved up or down on the screen`).toBeLessThan(1)
    await page.screenshot({ path: `screenshots/pdf-book/${info.project.name}-saved-${c.name.replace('.pdf', '')}-p${c.page}-${p.paragraph}.png` })
  }
})

test('a note about the block stands beside the pages, never over their text', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'desktop editing; phones: pdf-textedit.spec.ts')
  const s = await person(page, info, baseURL!, 'pdfnote')
  const id = await s.upload('/indented-book.pdf', fx('indented-book.pdf'))
  const ps = await s.paragraphs(id)
  const p = ps.find((q) => q.editor_text.includes('No part'))!
  await open(page, id)
  await startText(page)
  const at = await pointIn(page, 1, p.rect as Rect, 0.5, 0.1, 550)
  await page.mouse.click(at.x, at.y)
  await expect(editor(page)).toBeFocused()
  // Enough words that the block runs into the paragraph below: the block
  // asks what to do.
  const scroll = await page.locator('.pdf-scroll').evaluate((el) => el.scrollTop)
  const pageTop = (await page.locator('.page[data-page-number="1"]').boundingBox())!.y
  await page.keyboard.press('End')
  await page.keyboard.type(' and a good many more words besides, to make it run into the text below it on the page')
  const note = page.locator('.pdf-te-note', { hasText: 'Runs into the text below' })
  await expect(note).toBeVisible({ timeout: 20_000 })
  const stage = (await page.locator('.pdf-scroll').boundingBox())!
  expect(overlap((await note.boundingBox())!, stage), 'the note is outside the pages').toBe(false)
  // The strip opened above the pages, and the pages stayed where they
  // were on screen (their scroll followed).
  expect(Math.abs((await page.locator('.page[data-page-number="1"]').boundingBox())!.y - pageTop)).toBeLessThan(2)
  expect(await page.locator('.pdf-scroll').evaluate((el) => el.scrollTop)).toBeGreaterThan(scroll)
  await shot(page, info, 'pdf-book-note')
})

test('compare: a revision is marked readably, changes by page; different documents in one line', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfcmp')
  const id = await s.upload('/abstract.pdf', fx('abstract.pdf'))
  const ps = await s.paragraphs(id)
  const p = ps.find((q) => q.editor_text.length > 80)!
  const text = p.editor_text.replace(/(\w{5,})/, 'Changed')
  const etag = (await s.json('GET', `/pdf/${id}`)).etag as string
  await s.json('POST', `/pdf/${id}/edit`, { etag, ops: [{ op: 'edit_block', page: 1, paragraph: p.paragraph, before: p.editor_text, text }] })
  await open(page, id)
  await tool(page, 'More tools')
  const panel = page.locator('.pdf-panel')
  // More tools is a list: Compare's heading opens it.
  await panel.getByRole('button', { name: 'Compare', exact: true }).first().click()
  const choice = panel.getByLabel('Version to compare with')
  await expect(choice.locator('option')).not.toHaveCount(0)
  await choice.selectOption({ index: (await choice.locator('option').count()) - 1 })
  await panel.getByRole('button', { name: 'Compare', exact: true }).last().click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByText('After', { exact: true })).toBeVisible({ timeout: 60_000 })
  await expect(dialog.locator('.pdf-cmp-marks.new rect').first()).toBeAttached()
  // The tint is light: a marked word's letters are still dark on screen.
  const first = dialog.locator('.pdf-cmp-marks.new .line rect').first()
  await first.scrollIntoViewIfNeeded()
  const mark = (await first.boundingBox())!
  const png = await page.screenshot({ clip: mark })
  const dark = await page.evaluate(async (b64) => {
    const img = new Image()
    img.src = `data:image/png;base64,${b64}`
    await img.decode()
    const c = new OffscreenCanvas(img.width, img.height)
    const g = c.getContext('2d')!
    g.drawImage(img, 0, 0)
    const d = g.getImageData(0, 0, img.width, img.height).data
    let n = 0
    for (let i = 0; i < d.length; i += 4) if (d[i] + d[i + 1] + d[i + 2] < 360) n++
    return n
  }, png.toString('base64'))
  expect(dark, 'the text under a mark is readable').toBeGreaterThan(10)
  // The tints are one group at a low opacity: never a solid block.
  expect(Number(await dialog.locator('.pdf-cmp-marks.new .tint').evaluate((g) => getComputedStyle(g).opacity))).toBeLessThan(0.3)
  // Changes by page, folding.
  const group = dialog.locator('.pdf-changes details').first()
  await expect(group.locator('summary')).toContainText('Page 1')
  await group.locator('summary').click()
  await expect(group).not.toHaveAttribute('open', '')
  await shot(page, info, 'pdf-compare-revision')
  await dialog.getByRole('button', { name: 'Close' }).click()

  // Another document altogether.
  await s.upload('/two-columns.pdf', fx('two-columns.pdf'))
  await panel.getByRole('button', { name: 'With another PDF…' }).click()
  const picker = page.getByRole('dialog', { name: 'Compare with' })
  await picker.getByText('two-columns.pdf').click()
  // A click on the file may pick it at once; otherwise the picker's own button.
  await picker.getByRole('button', { name: 'Compare', exact: true }).click({ timeout: 3_000 }).catch(() => {})
  const d2 = page.getByRole('dialog').filter({ hasText: 'two-columns.pdf' })
  await expect(d2.getByText(/Mostly different documents · \d+% of words in common/)).toBeVisible({ timeout: 60_000 })
  await expect(d2.locator('.pdf-cmp-marks')).toHaveCount(0)
  await shot(page, info, 'pdf-compare-different')
  await d2.getByRole('button', { name: 'Show changes' }).click()
  await expect(d2.getByText('After', { exact: true })).toBeVisible({ timeout: 30_000 })
})
