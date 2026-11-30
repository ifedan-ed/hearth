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
// stands outside the pages. Local files (a real book, never committed)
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
import { editor, open, person, pointIn, settle, startText, tool, type Rect } from './pdfpage'

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
test.setTimeout(600_000)

type Case = { name: string; data: Buffer; page: number; part: string; local?: boolean }
const cases: Case[] = [
  { name: 'indented-book.pdf', data: fx('indented-book.pdf'), page: 1, part: 'No part of this publication' },
  { name: 'indented-book.pdf', data: fx('indented-book.pdf'), page: 1, part: 'This book and the contributions' },
  { name: 'indented-book.pdf', data: fx('indented-book.pdf'), page: 1, part: 'We would like to thank' },
  ...(process.env.PDF_BOOK_EXTRA ?? '').split(';').filter(Boolean).map((spec) => {
    const [path, page, part] = spec.split('|')
    return { name: basename(path), data: readFileSync(path), page: Number(page), part, local: true }
  }),
]

// grab is the screen's pixels in a box (CSS pixels), as RGBA.
async function grab(page: Page, box: { x: number; y: number; width: number; height: number }) {
  return (await page.screenshot({ clip: box, animations: 'disabled', caret: 'hide' })).toString('base64')
}

// moved counts the pixels that differ between two grabs of the same box
// outside a hole (CSS pixels from the box's corner), and those inside.
async function moved(page: Page, a: string, b: string, w: number, hole: [number, number, number, number], top = 0) {
  return page.evaluate(async ([a, b, w, hole, top]) => {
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
    const k = p.w / w
    let outside = 0
    let inside = 0
    for (let y = 0; y < p.h; y++) {
      for (let x = 0; x < p.w; x++) {
        const i = (y * p.w + x) * 4
        if (Math.abs(p.d[i] - q.d[i]) + Math.abs(p.d[i + 1] - q.d[i + 1]) + Math.abs(p.d[i + 2] - q.d[i + 2]) < 24) continue
        const [cx, cy] = [x / k, y / k]
        if (cy < top) continue
        if (cx >= hole[0] && cx <= hole[2] && cy >= hole[1] && cy <= hole[3]) inside++
        else outside++
      }
    }
    return { outside, inside }
  }, [a, b, w, hole, top] as const)
}

const overlap = (a: { x: number; y: number; width: number; height: number }, b: { x: number; y: number; width: number; height: number }) =>
  a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height

test('a book page edits in place: drawn, nothing else moves, notes beside the pages', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'desktop editing; the phone edits in a sheet (pdf-textedit.spec.ts)')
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
      if (c.page > 1) {
        await page.locator('.pdf-pageno input').fill(String(c.page))
        await page.waitForTimeout(500)
      }
      await settle(page, c.page)
      await startText(page)
      const pageWidth = await page.evaluate((n) => {
        const v = document.querySelector(`.page[data-page-number="${n}"]`) as HTMLElement
        return v.getBoundingClientRect().width / (parseFloat(getComputedStyle(v).getPropertyValue('--scale-factor')) || 1)
      }, c.page)
      // The block a third of the way down the window.
      const top = await pointIn(page, c.page, p!.rect as Rect, 0, 0, pageWidth)
      await page.locator('.pdf-scroll').evaluate((el, dy) => { el.scrollTop += dy }, top.y - 300)
      await settle(page, c.page)
      const stage = (await page.locator('.pdf-scroll').boundingBox())!
      // What is on screen of the page, inside the pages' area.
      const nowPage = (await page.locator(`.page[data-page-number="${c.page}"]`).boundingBox())!
      const x0 = Math.max(nowPage.x, stage.x)
      const y0 = Math.max(nowPage.y, stage.y)
      const view = { x: x0, y: y0, width: Math.min(nowPage.x + nowPage.width, stage.x + stage.width) - x0, height: Math.min(nowPage.y + nowPage.height, stage.y + stage.height) - y0 }
      const before = await grab(page, view)
      // Into the first row, at its middle; one letter typed at the end of
      // the block's text (its last row, which has room: the block keeps its
      // rows and nothing runs into the text below).
      const at = await pointIn(page, c.page, p!.rect as Rect, 0.5, Math.min(0.4, 0.5 * p!.size / Math.max(1, p!.rect[3] - p!.rect[1])), pageWidth)
      await page.mouse.click(at.x, at.y)
      await expect(editor(page)).toBeFocused()
      await editor(page).evaluate((t: HTMLTextAreaElement) => { t.setSelectionRange(t.value.length, t.value.length); t.dispatchEvent(new Event('select')) })
      await page.keyboard.type('e')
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
      const after = await grab(page, view)
      const pad = 4
      const hole: [number, number, number, number] = [outline.x - view.x - pad, outline.y - view.y - pad, outline.x + outline.width - view.x + pad, outline.y + outline.height - view.y + pad]
      // A strip opened above the pages (a note) covers their top: that
      // part is not compared (the pages under it did not move: their
      // scroll follows the strip).
      const nowStage = (await page.locator('.pdf-scroll').boundingBox())!
      const d = await moved(page, before, after, view.width, hole, Math.max(0, nowStage.y - view.y))
      // A few dozen pixels of anti-aliasing where pdf.js draws a tile of
      // the page again at a high zoom; a moved row is thousands.
      expect(d.outside, `${what}: pixels changed outside the block (${d.inside} inside)`).toBeLessThanOrEqual(80)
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

test('a note about the block stands beside the pages, never over their text', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the phone shows notes in its sheet')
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
