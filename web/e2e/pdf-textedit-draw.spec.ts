// The draft of text edited in place is drawn where the text was, in its
// ink (Maintainer, 2026-11-25: clicking into a book's text and typing blanked
// it: the block was hidden and its draft drawn white, and the rows below
// moved). On several kinds of real files, at three zooms and at screen
// sharpness 1, 2 and 3: after one letter is typed, the block's region of
// the screen holds about as much ink as before, at the same rows.
//
// Files: abstract.pdf (LibreOffice, TrueType subsets), separation-book.pdf
// (ghostscript, bare CFF subsets, text in a Separation "Black" and a spot
// colour with sampled tints, as a book printer's file), long-300.pdf
// (Typst, CID-keyed CFF), doc.pdf (Helvetica, not embedded).
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { isPhone } from './helpers'
import { editor, open, person, pointIn, settle, startText } from './pdfpage'

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
test.setTimeout(600_000)

// Each file, the block to edit (a part of its text) and its page width in points.
const files = [
  { name: 'separation-book.pdf', part: 'To our children:', width: 488 },
  { name: 'separation-book.pdf', part: 'A line in a spot colour', width: 488 },
  { name: 'abstract.pdf', part: 'Methods:', width: 612 },
  { name: 'long-300.pdf', part: '', width: 0 },
  { name: 'doc.pdf', part: 'Hearth test PDF', width: 0 },
]

// ink measures the ink of the screen in a box (CSS pixels), as a
// screenshot of the page shows it: its amount, and the rows (CSS pixels
// from the box's top) where it is.
//
// The amount is the ink's mass, each pixel's darkness (0 for white paper,
// 1 for black) summed, never a count of pixels past a threshold. Before
// the edit the text is pdf.js's canvas text, which Chromium on GitHub's
// runners draws with colour fringes (subpixel antialiasing); the draft is
// SVG shapes in plain grey antialiasing. A count of pixels darker than a
// threshold counted the fringes and lost the draft's lighter edges: the
// spot colour's thin italic line, at device pixel ratio 1, came to 758
// pixels before and 579 to 592 while editing, though the same letters
// were drawn in the same place (pictures attached on run 46848324452);
// its mass is 402 and 370, within 8 % (2 % and 4 % at ratios 2 and 3).
async function ink(page: Page, box: { x: number; y: number; width: number; height: number }) {
  const png = await page.screenshot({ clip: box, animations: 'disabled', caret: 'hide' })
  return page.evaluate(async ([b64, w, h]) => {
    const img = new Image()
    img.src = `data:image/png;base64,${b64}`
    await img.decode()
    const c = new OffscreenCanvas(img.width, img.height)
    const g = c.getContext('2d')!
    g.drawImage(img, 0, 0)
    const d = g.getImageData(0, 0, img.width, img.height).data
    const k = img.width / w
    let mass = 0
    const rows = new Set<number>()
    for (let y = 0; y < img.height; y++) {
      for (let x = 0; x < img.width; x++) {
        const i = (y * img.width + x) * 4
        // Not the editor's own marks (the outline, the caret and the box's
        // handles, in the blue accent).
        if (d[i + 2] - d[i] > 60) continue
        mass += 1 - (d[i] + d[i + 1] + d[i + 2]) / 765
        // A row has ink when a pixel in it is well away from white paper
        // (any hue).
        if (Math.min(d[i], d[i + 1], d[i + 2]) < 150) rows.add(Math.round(y / k))
      }
    }
    // In CSS pixels' worth, so the figure does not grow with the ratio.
    return { n: Math.round(mass / (k * k)), top: Math.min(...rows), bottom: Math.max(...rows), h }
  }, [png.toString('base64'), box.width, box.height] as const)
}

for (const dpr of [1, 2, 3]) {
  test(`a typed letter leaves the block's text drawn, in place, at three zooms (device pixel ratio ${dpr})`, async ({ browser, baseURL }, info) => {
    test.skip(isPhone(info), 'desktop editing; phones: pdf-textedit.spec.ts')
    const context = await browser.newContext({ ...info.project.use, deviceScaleFactor: dpr, baseURL })
    const page = await context.newPage()
    const errors: string[] = []
    page.on('pageerror', (e) => errors.push(e.message))
    const s = await person(page, info, baseURL!, `tedraw${dpr}`)
    for (const f of files) {
      const id = await s.upload(`/${f.name}`, fx(f.name))
      const ps = await s.paragraphs(id)
      const p = ps.find((q) => q.text.includes(f.part)) ?? ps[0]
      for (const zoom of [0, 1, 4]) {
        await open(page, id)
        // pdf.js's own width of the page in points.
        const pageWidth = f.width || await page.evaluate(() => {
          const v = document.querySelector('.page[data-page-number="1"]') as HTMLElement
          return v.getBoundingClientRect().width / (parseFloat(getComputedStyle(v).getPropertyValue('--scale-factor')) || 1)
        })
        for (let i = 0; i < zoom; i++) await page.getByRole('button', { name: 'Zoom in' }).click()
        await settle(page, 1)
        await startText(page)
        // The block in view, its top a third of the way down the window
        // (zoomed in, a block lower on the page is below the window).
        const top = await pointIn(page, 1, p.rect, 0, 0, pageWidth)
        await page.locator('.pdf-scroll').evaluate((el, dy) => { el.scrollTop += dy }, top.y - 300)
        await settle(page, 1)
        const tl = await pointIn(page, 1, p.rect, 0, 0, pageWidth)
        const br = await pointIn(page, 1, p.rect, 1, 1, pageWidth)
        // Zoomed in, a block wider than the pages' area is not wholly on
        // screen: its ink cannot be counted, so that zoom is left to the
        // narrower blocks.
        const stage = (await page.locator('.pdf-scroll').boundingBox())!
        if (tl.x < stage.x || br.x > stage.x + stage.width || br.y > stage.y + stage.height) continue
        // The block's region and a point around it (the outline, drawn a
        // few pixels outside, stays out; the caret is left out by colour).
        const box = { x: Math.max(0, tl.x - 1), y: Math.max(0, tl.y - 1), width: br.x - tl.x + 2, height: br.y - tl.y + 2 }
        const before = await ink(page, box)
        // Into the first row, near its end, one letter of the row's own.
        const at = await pointIn(page, 1, p.rect, 0.5, 0.02 + 0.5 * (p.size / Math.max(1, p.rect[3] - p.rect[1])), pageWidth)
        await page.mouse.click(at.x, at.y)
        await expect(editor(page)).toBeFocused()
        await page.keyboard.press('End')
        const letter = (await editor(page).inputValue()).match(/[a-z]/)?.[0] ?? 'e'
        await page.keyboard.type(letter)
        await expect(page.locator('.pdf-te-page path.pdf-te-glyph').first()).toBeAttached({ timeout: 15_000 })
        await page.waitForTimeout(400)
        const after = await ink(page, box)
        await page.screenshot({ path: `screenshots/pdf-te-draw/${info.project.name}-dpr${dpr}-zoom${zoom}-${f.name.replace('.pdf', '')}-${p.paragraph}.png`, clip: box })
        const what = `${f.name} "${f.part}", zoom step ${zoom}, dpr ${dpr}`
        // The text is still there: about as much ink as before (one more
        // letter, never none).
        expect(after.n, `${what}: ink before ${before.n}, while editing ${after.n}`).toBeGreaterThan(before.n * 0.85)
        expect(after.n, `${what}: ink before ${before.n}, while editing ${after.n}`).toBeLessThan(before.n * 1.4 + 200)
        // At the same rows: the first and last row of ink where they were.
        expect(Math.abs(after.top - before.top), `${what}: top row ${before.top} -> ${after.top}`).toBeLessThanOrEqual(2)
        expect(Math.abs(after.bottom - before.bottom), `${what}: bottom row ${before.bottom} -> ${after.bottom}`).toBeLessThanOrEqual(2)
        // Leave the block without saving.
        await page.keyboard.press(process.platform === 'darwin' ? 'Meta+z' : 'Control+z')
        await page.keyboard.press('Escape')
      }
    }
    expect(errors, 'no page errors').toEqual([])
    await context.close()
  })
}
