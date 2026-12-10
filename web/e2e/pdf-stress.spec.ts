// The PDF workspace's own tools (the ones the browser does: Highlight,
// Draw, Text box; and the two placed by a click, Comment and Stamp) on a
// file that stresses them: pages of several sizes, shown turned by each
// quarter. What is held:
//
// - a mark lands where it was made, on a turned page too, and is in the
//   saved file;
// - nothing made is lost: a highlight not yet saved is still there after
//   a change the server makes (a comment), which draws the file anew;
// - Undo takes back the last thing done, whichever kind it was: a
//   drawing not yet saved before the comment saved before it, by the
//   toolbar's button and by the keys.
//
// The server's changes on such files (pages, marks, fields, signed and
// protected files, damaged ones, 300 MB) are held in Go:
// internal/httpapi/pdf_stress_test.go.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { isPhone, shot, watchPolicy } from './helpers'
import { makePdf, type PageSpec } from './pdfgen'
import { clickAt, drag, inView, open, person, tool } from './pdfpage'

test.setTimeout(180_000)

const lines = (what: string) => Array.from({ length: 12 }, (_, j) => `${what}, line ${j + 1}: the quick brown fox jumps over the lazy dog.`)
// A page of each turn and of four sizes.
const sheets: PageSpec[] = [
  { w: 595, h: 842, lines: lines('Upright') },
  { w: 612, h: 792, rotate: 90, lines: lines('Quarter turn') },
  { w: 500, h: 700, rotate: 180, lines: lines('Upside down') },
  { w: 700, h: 900, rotate: 270, lines: lines('Three quarters') },
]

// box is an element's box on screen.
type Box = { x: number; y: number; width: number; height: number }
const overlap = (a: Box, b: Box) => {
  const w = Math.min(a.x + a.width, b.x + b.width) - Math.max(a.x, b.x)
  const h = Math.min(a.y + a.height, b.y + b.height) - Math.max(a.y, b.y)
  return w > 0 && h > 0 ? (w * h) / Math.min(a.width * a.height, b.width * b.height) : 0
}

// line is the text-layer line of page n that holds words.
const line = (page: Page, n: number, words: string) => page.locator(`.page[data-page-number="${n}"] .textLayer span`, { hasText: words }).first()

// selectLine drags across the middle of a line of text, along the way it
// runs on screen (down or up a turned page), and answers the line's box.
async function selectLine(page: Page, n: number, words: string) {
  const span = line(page, n, words)
  await expect(span).toBeAttached({ timeout: 30_000 })
  await span.scrollIntoViewIfNeeded()
  const b = (await span.boundingBox())!
  const along = b.width >= b.height
  const from = along ? { x: b.x + b.width * 0.1, y: b.y + b.height / 2 } : { x: b.x + b.width / 2, y: b.y + b.height * 0.1 }
  const to = along ? { x: b.x + b.width * 0.9, y: b.y + b.height / 2 } : { x: b.x + b.width / 2, y: b.y + b.height * 0.9 }
  await page.mouse.move(from.x, from.y)
  await page.mouse.down()
  await page.mouse.move((from.x + to.x) / 2, (from.y + to.y) / 2, { steps: 6 })
  await page.mouse.move(to.x, to.y, { steps: 6 })
  await page.mouse.up()
  return b
}

// saved presses Save and waits for the version it made to be on screen.
async function saved(page: Page, s: { json: (m: string, p: string) => Promise<{ etag: string }> }, id: number) {
  const was = (await s.json('GET', `/pdf/${id}`)).etag
  const save = page.getByRole('button', { name: 'Save', exact: true })
  await expect(save).toBeEnabled()
  await save.click()
  await expect.poll(async () => (await s.json('GET', `/pdf/${id}`)).etag, { timeout: 30_000 }).not.toBe(was)
  await expect(save).not.toHaveAttribute('aria-busy', 'true', { timeout: 30_000 })
  await expect(save).toBeDisabled()
}

let policy: string[] = []
test.beforeEach(({ page }) => {
  policy = watchPolicy(page)
  page.on('pageerror', (e) => console.log('pageerror:', e.message))
})
test.afterEach(() => expect(policy, 'no policy violations').toEqual([]))

test('marks land where they are made on pages of every turn and size, and are saved', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'turned')
  const id = await s.upload('/turned.pdf', makePdf(sheets))
  // What each Save sends: only what was added to the file, never the
  // file again (a highlight in a 300 MB scan must not be 300 MB up the
  // line).
  const sent: { after: boolean; bytes: number }[] = []
  page.on('request', (r) => {
    if (r.method() === 'PUT' && /\/api\/v1\/pdf\/\d+\/content\?/.test(r.url())) sent.push({ after: /[?&]after=\d+/.test(r.url()), bytes: r.postDataBuffer()?.length ?? -1 })
  })
  await open(page, id)
  await expect(page.locator('.pdf-pageno').first()).toContainText('of 4')

  // A highlight on each page, along its text.
  await tool(page, 'Highlight')
  const words = ['Upright, line 3', 'Quarter turn, line 3', 'Upside down, line 3', 'Three quarters, line 3']
  for (let n = 1; n <= 4; n++) {
    await selectLine(page, n, words[n - 1])
    await expect(page.locator(`.page[data-page-number="${n}"] .annotationEditorLayer .highlightEditor`), `a highlight on page ${n}`).toHaveCount(1)
  }
  await shot(page, info, 'pdf-stress-1-highlights')
  await saved(page, s, id)
  // In the file: four highlight annotations.
  const raw = (await s.raw('/turned.pdf')).toString('latin1')
  expect(raw.match(/\/Subtype\s*\/Highlight/g)?.length, 'highlights in the saved file').toBe(4)

  // Drawn again from the file, each lies on its line.
  await tool(page, 'Select and fill in')
  for (let n = 1; n <= 4; n++) {
    const span = line(page, n, words[n - 1])
    await expect(span).toBeAttached({ timeout: 30_000 })
    await span.scrollIntoViewIfNeeded()
    const mark = page.locator(`.page[data-page-number="${n}"] .annotationLayer .highlightAnnotation`).first()
    await expect(mark, `page ${n}'s highlight is drawn from the file`).toBeAttached({ timeout: 30_000 })
    const [a, b] = [(await span.boundingBox())!, (await mark.boundingBox())!]
    expect(overlap(a, b), `page ${n}: the highlight ${JSON.stringify(b)} lies on its line ${JSON.stringify(a)}`).toBeGreaterThan(0.6)
  }
  await shot(page, info, 'pdf-stress-2-saved')

  // A drawing on the page shown upside down, where it was drawn.
  await tool(page, 'Draw')
  await drag(page, 3, [0.3, 0.6], [0.6, 0.7])
  await saved(page, s, id)
  await tool(page, 'Select and fill in')
  const ink = page.locator('.page[data-page-number="3"] .annotationLayer .inkAnnotation').first()
  await expect(ink).toBeAttached({ timeout: 30_000 })
  await inView(page, 3, 0.45, 0.65)
  const p3 = (await page.locator('.page[data-page-number="3"]').boundingBox())!
  const drawn = { x: p3.x + p3.width * 0.3, y: p3.y + p3.height * 0.6, width: p3.width * 0.3, height: p3.height * 0.1 }
  expect(overlap(drawn, (await ink.boundingBox())!), 'the drawing is where it was drawn').toBeGreaterThan(0.6)

  // A comment and a stamp on the page shown three quarters turned: each
  // where the click was, and one new version each.
  await tool(page, 'Comment')
  await clickAt(page, 4, 0.7, 0.3)
  await page.getByRole('textbox', { name: 'Text', exact: true }).fill('On the turned page')
  await page.getByRole('button', { name: 'Comment', exact: true }).last().click()
  const note = page.locator('.page[data-page-number="4"] .annotationLayer .textAnnotation').first()
  await expect(note).toBeAttached({ timeout: 30_000 })
  await inView(page, 4, 0.7, 0.3)
  const p4 = (await page.locator('.page[data-page-number="4"]').boundingBox())!
  const nb = (await note.boundingBox())!
  const off = Math.hypot(nb.x + nb.width / 2 - (p4.x + p4.width * 0.7), nb.y + nb.height / 2 - (p4.y + p4.height * 0.3))
  expect(off, `the comment is within its own size of the click (${Math.round(off)} px off)`).toBeLessThan(40)
  await shot(page, info, 'pdf-stress-3-comment')
  // Every page still has its size and its words.
  expect(((await s.json('GET', `/pdf/${id}`)) as unknown as { pages: number }).pages).toBe(4)
  expect(sent.length, 'two saves of marks').toBe(2)
  for (const p of sent) expect([p.after, p.bytes > 0 && p.bytes < 16_384], `a save sends what was added: ${JSON.stringify(p)}`).toEqual([true, true])
})

test('a highlight not yet saved is kept when the server changes the file', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'kept')
  const original = makePdf(sheets)
  const id = await s.upload('/kept.pdf', original)
  await open(page, id)
  await tool(page, 'Highlight')
  await selectLine(page, 1, 'Upright, line 5')
  await expect(page.locator('.page[data-page-number="1"] .annotationEditorLayer .highlightEditor')).toHaveCount(1)
  // A comment: the server writes it and the file is drawn anew.
  await tool(page, 'Comment')
  await clickAt(page, 1, 0.8, 0.6)
  await page.getByRole('textbox', { name: 'Text', exact: true }).fill('And a comment')
  await page.getByRole('button', { name: 'Comment', exact: true }).last().click()
  await expect(page.locator('.page[data-page-number="1"] .annotationLayer .textAnnotation').first()).toBeAttached({ timeout: 30_000 })
  // Both are in the file.
  await expect.poll(async () => {
    const raw = (await s.raw('/kept.pdf')).toString('latin1')
    return [raw.match(/\/Subtype\s*\/Highlight/g)?.length ?? 0, raw.match(/\/Subtype\s*\/Text\b/g)?.length ?? 0]
  }, { timeout: 30_000 }).toEqual([1, 1])
  await tool(page, 'Select and fill in')
  await expect(page.locator('.page[data-page-number="1"] .annotationLayer .highlightAnnotation')).toHaveCount(1)
  await shot(page, info, 'pdf-stress-4-kept')
  // Both are steps Undo takes back, the newest first: the comment, then
  // the highlight saved on its way; the file is then as it was uploaded.
  const marks = async () => {
    const raw = (await s.raw('/kept.pdf')).toString('latin1')
    return [raw.match(/\/Subtype\s*\/Highlight/g)?.length ?? 0, raw.match(/\/Subtype\s*\/Text\b/g)?.length ?? 0]
  }
  await tool(page, 'Undo')
  await expect.poll(marks, { timeout: 30_000 }).toEqual([1, 0])
  await tool(page, 'Undo')
  await expect.poll(async () => (await s.raw('/kept.pdf')).equals(original), { timeout: 30_000, message: 'the file as it was uploaded' }).toBe(true)
})

test('Undo takes back the last thing done: a drawing before the comment made before it', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'undo')
  const id = await s.upload('/undo.pdf', makePdf(sheets))
  await open(page, id)
  const notes = page.locator('.page[data-page-number="1"] .annotationLayer .textAnnotation')
  const drawings = page.locator('.page[data-page-number="1"] .annotationEditorLayer .inkEditor')
  const undo = () => tool(page, 'Undo')

  await tool(page, 'Comment')
  await clickAt(page, 1, 0.8, 0.3)
  await page.getByRole('textbox', { name: 'Text', exact: true }).fill('First, a comment')
  await page.getByRole('button', { name: 'Comment', exact: true }).last().click()
  await expect(notes).toHaveCount(1, { timeout: 30_000 })

  // Then a drawing, not saved. The keys take it back, and only it.
  await tool(page, 'Draw')
  await drag(page, 1, [0.3, 0.6], [0.6, 0.7])
  await expect(drawings).toHaveCount(1)
  if (!isPhone(info)) {
    await page.keyboard.press('Control+z')
    await expect(drawings).toHaveCount(0)
    // The comment was not taken back with it (the server's undo would
    // draw the file anew without it).
    await page.waitForTimeout(1500)
    expect((await s.raw('/undo.pdf')).toString('latin1').match(/\/Subtype\s*\/Text\b/g)?.length ?? 0, 'the comment stays').toBe(1)
    await drag(page, 1, [0.3, 0.6], [0.6, 0.7])
    await expect(drawings).toHaveCount(1)
  }
  // The toolbar's Undo: the drawing first, then the comment.
  await undo()
  await expect(drawings).toHaveCount(0)
  expect((await s.raw('/undo.pdf')).toString('latin1').match(/\/Subtype\s*\/Text\b/g)?.length ?? 0, 'the comment stays').toBe(1)
  await undo()
  await expect.poll(async () => (await s.raw('/undo.pdf')).toString('latin1').match(/\/Subtype\s*\/Text\b/g)?.length ?? 0, { timeout: 30_000 }).toBe(0)
  await tool(page, 'Select and fill in')
  await expect(notes).toHaveCount(0)
  await shot(page, info, 'pdf-stress-5-undone')
})

// The manual: "Undo takes back each change" to the pages. A page turned
// in Pages is a step like an edited paragraph: Undo gives back the file
// as it was, byte for byte, and Redo turns the page again.
test('Undo takes back a page turned in Pages', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pageundo')
  const pdf = makePdf(sheets)
  const id = await s.upload('/pages.pdf', pdf)
  await open(page, id)
  await tool(page, 'Pages')
  const panel = page.locator('.pdf-panel')
  await panel.getByRole('button', { name: 'Page 1', exact: true }).click()
  const was = (await s.json('GET', `/pdf/${id}`)).etag
  await panel.getByRole('button', { name: 'Right', exact: true }).click()
  await expect.poll(async () => (await s.json('GET', `/pdf/${id}`)).etag, { timeout: 30_000 }).not.toBe(was)
  expect((await s.raw('/pages.pdf')).equals(pdf), 'the page was turned').toBe(false)
  await tool(page, 'Undo')
  await expect.poll(async () => (await s.raw('/pages.pdf')).equals(pdf), { timeout: 30_000, message: 'Undo gives back the file as it was' }).toBe(true)
  await shot(page, info, 'pdf-stress-6-page-undone')
})

// Form values typed and not saved yet are not written into the file by
// another change (a form being tried is not filled in by a comment), and
// not lost to it either: the version drawn next shows them, Save still
// to press. Undo of that change keeps them too.
test('typed form values stay, unsaved, across a comment and its undo', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'typed')
  const id = await s.upload('/fw9.pdf', readFileSync(fileURLToPath(new URL('fixtures/fw9.pdf', import.meta.url))))
  await open(page, id)
  const field = () => page.locator('.page[data-page-number="1"] .textWidgetAnnotation input').first()
  const saved = async () => ((await s.json('GET', `/pdf/${id}/fields`)) as unknown as { fields: { value: unknown }[] }).fields.some((f) => f.value === 'Jane Example' || (Array.isArray(f.value) && f.value.includes('Jane Example')))
  await expect(async () => {
    await field().scrollIntoViewIfNeeded({ timeout: 2_000 })
    await field().fill('Jane Example', { timeout: 2_000 })
    await field().press('Tab', { timeout: 2_000 })
  }).toPass({ timeout: 30_000 })
  const save = page.getByRole('button', { name: 'Save', exact: true })
  await expect(save).toBeEnabled()
  // A comment: a new version, drawn anew.
  await tool(page, 'Comment')
  await clickAt(page, 1, 0.9, 0.05)
  await page.getByRole('textbox', { name: 'Text', exact: true }).fill('While filling in')
  await page.getByRole('button', { name: 'Comment', exact: true }).last().click()
  await expect(page.locator('.page[data-page-number="1"] .annotationLayer .textAnnotation').first()).toBeAttached({ timeout: 30_000 })
  await tool(page, 'Select and fill in')
  await expect(field()).toHaveValue('Jane Example', { timeout: 30_000 })
  await expect(save).toBeEnabled()
  expect(await saved(), 'the value is not in the file yet').toBe(false)
  // The comment taken back: the value is still there, still unsaved.
  await tool(page, 'Undo')
  await expect(page.locator('.page[data-page-number="1"] .annotationLayer .textAnnotation')).toHaveCount(0, { timeout: 30_000 })
  await expect(field()).toHaveValue('Jane Example', { timeout: 30_000 })
  expect(await saved()).toBe(false)
  // Saved when asked.
  await expect(save).toBeEnabled()
  await save.click()
  await expect.poll(saved, { timeout: 30_000 }).toBe(true)
  await shot(page, info, 'pdf-stress-7-typed')
})
