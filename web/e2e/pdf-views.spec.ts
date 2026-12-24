// One PDF, every way Hearth shows it: the PDF view (/pdf/<id>), Read
// (/reader/<id>) and a public link. They must agree on what the file is:
// its page count, its Contents, where a link inside it goes, that a word
// is found, and that a highlight saved into the file is seen. Where they
// differ by design (the zoom they open at, how search counts, the
// reader's own highlights kept beside the file) the test prints what
// each does, for docs/pdf-views.md, and holds only what must agree.
//
// The phone's row and its menus are held too: every tool the manual
// names for a phone is there (docs/manual/user/pdf.md, "The workspace").
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { isPhone, shot, watchPolicy } from './helpers'
import { makePdf, makeTickForm, type Bookmark, type LinkSpec, type PageSpec } from './pdfgen'
import { editTextBox } from './pdf-input'
import { inView, open, pageBox, person, tool, toolButton } from './pdfpage'

test.setTimeout(240_000)

const N = 12
const H = 842
// The rectangle around line k (0-based) of a page, as pdfgen draws lines.
const lineRect = (k: number): [number, number, number, number] => [45, H - 60 - k * 14 - 3, 380, H - 60 - k * 14 + 11]
const pages: PageSpec[] = Array.from({ length: N }, (_, i): PageSpec => {
  const n = i + 1
  const lines = [`Page ${n} of the views book.`, ...Array.from({ length: 8 }, (_, j) => `Line ${j + 1}: scheduling shared laboratory instruments by hand.`)]
  if (n === 1) lines.splice(1, 0, 'Go to chapter two')
  if (n === 2) lines.push('A narwhal swims past here, and a second narwhal after it.')
  if (n === 9) lines.push('One more narwhal, in a café.')
  // Page 3 is a landscape sheet, page 4 a small one shown turned.
  return n === 3 ? { w: H, h: 595, lines } : n === 4 ? { w: 420, h: 595, rotate: 90, lines } : { w: 595, h: H, lines }
})
const outline: Bookmark[] = [
  { title: 'Chapter one', page: 1, children: [{ title: 'Section 1.1', page: 2 }] },
  { title: 'Chapter two', page: 5, children: [{ title: 'Section 2.1', page: 6 }, { title: 'Section 2.2', page: 9 }] },
  { title: 'Chapter three', page: 10 },
]
const links: LinkSpec[] = [{ page: 1, rect: lineRect(1), to: { page: 5 } }]
const pdf = () => makePdf(pages, outline, { links })

const touch = (info: TestInfo) => !!info.project.use.hasTouch

// A real form save followed by a failed mark save. The signer may
// open only after the remaining mark has actually been written.
test('PDF navigation keeps the draft on Cancel and a partial save before Sign', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'navsign')
  const id = await s.upload('/Dates.pdf', makeTickForm())
  await open(page, id)
  const lease = page.locator('.annotationLayer input[name="Lease expires"]')
  const marks = page.locator('.pdf-overlay .pdf-shape.placed')
  const sign = async () => {
    if (touch(info)) await tool(page, 'Sign')
    else await page.getByRole('link', { name: 'Sign', exact: true }).click()
  }
  const writes: string[] = []
  page.on('request', (req) => {
    const path = new URL(req.url()).pathname
    if (path === `/api/v1/pdf/${id}/content` && req.method() === 'PUT') writes.push('field')
    if (path === `/api/v1/pdf/${id}/edit` && req.method() === 'POST') writes.push('mark')
  })
  await expect(page.getByRole('button', { name: 'Fill & Sign', exact: true })).toBeVisible({ timeout: 30_000 })
  await lease.fill('June 2027')
  await tool(page, 'Tick or cross')
  await page.getByRole('button', { name: 'Add a tick' }).click()
  await expect(marks).toHaveCount(1)
  await sign()
  const prompt = page.getByRole('dialog', { name: 'Save and continue' })
  await expect(prompt).toBeVisible()
  await prompt.getByRole('button', { name: 'Cancel' }).click()
  await expect(lease).toHaveValue('June 2027')
  await expect(marks).toHaveCount(1)
  expect(writes).toEqual([])

  await page.route(`**/api/v1/pdf/${id}/edit`, (r) =>
    r.fulfill({ status: 503, json: { message: 'Mark could not be saved' } }), { times: 1 })
  const save = prompt.getByRole('button', { name: 'Save and continue' })
  await sign()
  await save.click()
  await expect(page.getByRole('alert').filter({ hasText: 'Mark could not be saved' })).toBeVisible()
  await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`))
  await expect(lease).toHaveValue('June 2027')
  await expect(marks).toHaveCount(1)
  expect(writes).toEqual(['field', 'mark'])

  await sign()
  await save.click()
  await expect(page).toHaveURL(new RegExp(`/pdf/signing/sign\\?file=${id}$`), { timeout: 30_000 })
  await expect(page.getByTestId('page-1')).toBeVisible()
  expect(writes).toEqual(['field', 'mark', 'mark'])
  expect((await s.json('GET', `/pdf/${id}/images?page=1`)).images).toHaveLength(1)
  await page.goBack()
  await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`))
  await expect(lease).toHaveValue('June 2027')
  await expect(marks).toHaveCount(0)
  await page.goForward()
  await expect(page).toHaveURL(new RegExp(`/pdf/signing/sign\\?file=${id}$`))
  await expect(page.getByTestId('page-1')).toBeVisible()
  expect(writes).toEqual(['field', 'mark', 'mark'])
})

for (const browser of [false, true]) {
  test(`PDF navigation guards ${browser ? 'browser Back' : 'Back to files'} and keeps a cancelled draft`, async ({ page, baseURL }, info) => {
    const s = await person(page, info, baseURL!, 'navback')
    const id = await s.upload('/Draft.pdf', makeTickForm())
    await page.goto('/pdf')
    await open(page, id)
    const prompts: string[] = []
    page.on('dialog', async (d) => { prompts.push(d.type()); await d.dismiss() })
    const lease = page.locator('.annotationLayer input[name="Lease expires"]')
    await lease.fill('يونيو')
    await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeEnabled()
    const leave = async () => {
      if (browser) await page.goBack({ timeout: 15_000 })
      else await page.getByRole('button', { name: 'Back to files' }).click()
    }
    const prompt = page.getByRole('dialog', { name: 'Discard' })
    await leave()
    await expect(prompt).toBeVisible()
    await prompt.getByRole('button', { name: 'Cancel' }).click()
    await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`))
    await expect(lease).toHaveValue('يونيو')
    await leave()
    await prompt.getByRole('button', { name: 'Discard' }).click()
    await expect(page).toHaveURL(browser ? /\/pdf$/ : /\/files\/all$/)
    expect(await s.versions('/Draft.pdf')).toBe(0)
    expect(prompts).toEqual([])
  })
}

test('Tick or cross marks a printed square on a PDF without fields', async ({ page, baseURL }, info) => {
  const account = await person(page, info, baseURL!, 'pdfplain')
  const id = await account.upload('/flat.pdf', makePdf([{ w: 595, h: 842, lines: ['[  ] By post', '[  ] In person'] }]))
  const pictures = async () => (await account.json('GET', `/pdf/${id}/images?page=1`)).images ?? []
  await open(page, id)
  const button = (name: string) => page.getByRole('button', { name, exact: true })
  await expect(button('Fill & Sign')).toHaveCount(0)
  expect(await pictures()).toEqual([])
  await tool(page, 'Tick or cross')
  const marks = page.locator('.pdf-overlay .pdf-shape.placed')
  const guide = page.getByRole('toolbar', { name: 'Fill & Sign' })
  await expect(guide).toBeVisible()
  await button('Add a cross').click()
  await expect(marks).toHaveCount(1)
  await button('Remove mark').click()
  await expect(marks).toHaveCount(0)
  await button('Add a tick').click()
  await expect(page.getByTitle('Tick', { exact: true })).toBeVisible()
  await shot(page, info, 'pdf-place-tick')
  await button('Leave Fill & Sign').click()
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click()
  await expect(marks).toHaveCount(1)
  expect(await pictures()).toEqual([])
  await button('Done').click()
  await expect(guide).toHaveCount(0)
  await expect.poll(pictures, { timeout: 30_000 }).toHaveLength(1)
  await open(page, id)
  await expect(guide).toHaveCount(0)
  await tool(page, 'Tick or cross')
  await button('Add a dot').click()
  await button('Save').click()
  await expect(guide).toHaveCount(0)
  await expect.poll(pictures, { timeout: 30_000 }).toHaveLength(2)
})

// A phone browser may adjust a tap on a short label to a nearby button.
// Both tools must fit on the page even when the box is near two edges.
for (const rotate of [0, 90] as const) {
  test('PDF text box keeps its touch controls on the page rotated ' + rotate, async ({ page, baseURL }, info) => {
    test.skip(!touch(info), 'finger targets')
    const s = await person(page, info, baseURL!, 'pdfedge')
    const id = await s.upload('/check.pdf', makePdf([{ w: 595, h: 842, rotate, lines: ['Notes'] }]))
    await open(page, id)
    await tool(page, 'Text box')
    const layer = page.locator('.page[data-page-number="1"] .annotationEditorLayer')
    await expect(layer).toHaveClass(/freetextEditing/)
    await inView(page, 1, 0.04, 0.96)
    const b = await pageBox(page, 1)
    await page.touchscreen.tap(b.x + b.width * 0.04, b.y + b.height * 0.96)
    const box = layer.locator('.freeTextEditor')
    await expect(box.locator('[contenteditable=true]')).toBeFocused()
    await page.keyboard.type('March')
    // PDF.js hears a new box's focus only from the next timer on, and
    // shows the bar by it: keys sent faster than any hand overtake that.
    await page.evaluate(() => new Promise((done) => setTimeout(done)))
    await page.keyboard.press('Escape')
    const bar = box.locator('.editToolbar')
    await expect(bar).toBeVisible()
    await box.tap()
    await expect(box).toHaveText('March')
    const remove = bar.getByRole('button', { name: 'Delete text box' })
    for (const control of [remove, bar.locator('input.basicColorPicker')]) {
      await expect(control).toBeInViewport({ ratio: 0.99 })
      const bounds = await control.boundingBox()
      expect(bounds?.width).toBeGreaterThanOrEqual(44)
      expect(bounds?.height).toBeGreaterThanOrEqual(44)
    }
    await expect.poll(() => bar.evaluate((el) => {
      const t = el.getBoundingClientRect()
      const a = el.parentElement!.getBoundingClientRect()
      const p = el.closest('.annotationEditorLayer')!.getBoundingClientRect()
      return t.left >= p.left - 1 && t.right <= p.right + 1 && t.top >= p.top - 1 && t.bottom <= p.bottom + 1 &&
        (a.top - t.bottom >= 20 || t.top - a.bottom >= 20)
    })).toBe(true)
    // Chromium can send both events to Delete, with the original
    // finger coordinates on pointerdown and adjusted ones on click.
    await remove.evaluate((button) => {
      const t = button.getBoundingClientRect()
      const a = button.closest('.freeTextEditor')!.getBoundingClientRect()
      button.dispatchEvent(new PointerEvent('pointerdown', {
        bubbles: true, isPrimary: true, pointerType: 'touch',
        clientX: a.x + a.width / 2, clientY: a.y + a.height / 2,
      }))
      button.dispatchEvent(new MouseEvent('click', {
        bubbles: true, cancelable: true, detail: 1,
        clientX: t.x + t.width / 2, clientY: t.y + t.height / 2,
      }))
    })
    await expect(box).toHaveText('March')
    await remove.tap()
    await expect(box).toHaveCount(0)
  })
}

test('PDF text box edits characters without deleting the annotation', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const s = await person(page, info, baseURL!, 'pdfinput')
  const id = await s.upload('/check.pdf', makePdf([{ w: 595, h: 842, lines: ['Notes'] }]))
  await open(page, id)
  await editTextBox(page, async () => { await shot(page, info, 'pdf-trash-icon') })
  expect(policy).toEqual([])
})

// colourAt is the colour of the light pixels (the paper or a highlight,
// not the letters) in a small box on screen, as [r, g, b].
async function colourAt(page: Page, box: { x: number; y: number; width: number; height: number }) {
  const png = await page.screenshot({ clip: box })
  return page.evaluate(async (b64) => {
    const bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0))
    const bm = await createImageBitmap(new Blob([bytes], { type: 'image/png' }))
    const c = new OffscreenCanvas(bm.width, bm.height)
    const g = c.getContext('2d')!
    g.drawImage(bm, 0, 0)
    const d = g.getImageData(0, 0, bm.width, bm.height).data
    const sum = [0, 0, 0]
    let n = 0
    for (let i = 0; i < d.length; i += 4) {
      if (d[i] + d[i + 1] + d[i + 2] < 420) continue
      sum[0] += d[i]; sum[1] += d[i + 1]; sum[2] += d[i + 2]; n++
    }
    return n ? sum.map((v) => Math.round(v / n)) : [0, 0, 0]
  }, png.toString('base64'))
}
// A highlight is yellow: clearly less blue than red and green.
const yellow = (c: number[]) => c[2] < c[0] - 40 && c[2] < c[1] - 40

test('Read keeps a jump from Contents when the scroll event arrives late', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'tocjump')
  const id = await s.upload('/chapters.pdf', pdf())
  await page.goto(`/reader/${id}`)
  const where = page.locator('.reader-where')
  const scroll = page.locator('.reader-scroll.rpdf')
  const contents = page.getByRole('button', { name: 'Contents', exact: true })
  const panel = page.getByRole('complementary', { name: 'Contents' })
  await expect(where).toContainText(`Page 1 of ${N}`)
  await contents.click()
  await panel.getByRole('treeitem', { name: /Chapter three/ }).click()
  await expect(where).toContainText(`Page 10 of ${N}`)
  if (!await panel.isVisible()) await contents.click()
  const chapter = panel.getByRole('treeitem', { name: /Chapter one/ })
  await expect(chapter).toBeVisible()
  // The first browser scroll notification can follow the next layout.
  // Leave native scrolling and the actual chapter activation in place.
  await scroll.evaluate(el => el.addEventListener('scroll', e => e.stopImmediatePropagation(), { capture: true, once: true }))
  await chapter.click()
  await expect.poll(() => scroll.evaluate(el => el.scrollTop)).toBeLessThan(32)
  await expect(where).toContainText(`Page 1 of ${N}`)
  await expect(scroll.locator('[data-page="1"] .textLayer span').first()).toBeInViewport()
  const back = page.getByRole('button', { name: 'Back to Page 10', exact: true })
  if (await panel.isVisible()) await panel.getByRole('button', { name: 'Close sidebar' }).click()
  await back.click()
  await expect(where).toContainText(`Page 10 of ${N}`)
})

test('the PDF view, Read and a public link agree on what the file is', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const s = await person(page, info, baseURL!, 'views')
  const id = await s.upload('/views.pdf', pdf())
  const facts: Record<string, Record<string, unknown>> = { view: {}, read: {}, link: {} }

  // ---- The PDF view ----
  await open(page, id)
  await expect(page.locator('.pdf-pageno').first()).toContainText(`of ${N}`)
  facts.view.pages = N
  facts.view.opensAt = await page.evaluate(() => {
    const p = document.querySelector('.page[data-page-number="1"]') as HTMLElement
    const v = document.querySelector('.pdf-scroll') as HTMLElement
    return { pageWidth: Math.round(p.getBoundingClientRect().width), room: v.clientWidth }
  })
  // Contents: every entry, expanded.
  await tool(page, 'Contents')
  const vPanel = page.locator('.pdf-panel')
  await vPanel.getByRole('button', { name: 'Expand all' }).click()
  const vTitles = await vPanel.getByRole('treeitem').evaluateAll((els) => els.map((e) => (e.querySelector('.otree-title') ?? e).textContent?.trim()))
  facts.view.contents = vTitles
  await vPanel.getByRole('treeitem', { name: /Section 2\.2/ }).click()
  const vNow = async () => Number(await page.evaluate(() => (document.querySelector('.pdf-pageno input') as HTMLInputElement | null)?.value
    ?? document.querySelector('.pdf-pagechip')?.textContent?.split(' ')[0]))
  await expect.poll(vNow).toBe(9)
  if (await vPanel.isVisible()) await vPanel.getByRole('button', { name: 'Close panel' }).click()
  // Search: a word that is twice on page 2 and once on page 9.
  await tool(page, 'Search')
  const find = async (q: string) => {
    await page.getByLabel('Find in the document').fill(q)
    await page.getByRole('button', { name: 'Find', exact: true }).click()
    const count = page.locator('.pdf-panel p.muted')
    await expect(count).toHaveText(/\d+ of \d+|No matches/, { timeout: 30_000 })
    // The count settles once every page is read.
    await page.waitForTimeout(1500)
    return (await count.textContent()) ?? ''
  }
  facts.view.search = { narwhal: await find('narwhal'), NARWHAL: await find('NARWHAL'), narw: await find('narw'), cafe: await find('cafe'), 'second narwhal': await find('second narwhal') }
  await page.locator('.pdf-panel').getByRole('button', { name: 'Close panel' }).click()
  // The link on page 1 goes to page 5; Back returns.
  await (await toolButton(page, 'Select and fill in')).click()
  if (isPhone(info)) await tool(page, 'More')
  await page.getByLabel('Page', { exact: true }).fill('1')
  await page.getByLabel('Page', { exact: true }).press('Enter')
  if (isPhone(info)) await page.keyboard.press('Escape')
  const vLink = page.locator('.page[data-page-number="1"] .annotationLayer .linkAnnotation a').first()
  await expect(vLink).toBeAttached({ timeout: 30_000 })
  await (touch(info) ? vLink.tap() : vLink.click())
  await expect.poll(vNow).toBe(5)
  facts.view.link = 5
  await page.locator('.pdf-back').click()
  await expect.poll(vNow).toBe(1)
  // A highlight on page 1, saved into the file.
  await tool(page, 'Highlight')
  const vLine = page.locator('.page[data-page-number="1"] .textLayer span', { hasText: 'Line 3:' }).first()
  await vLine.scrollIntoViewIfNeeded()
  const vb = (await vLine.boundingBox())!
  await page.mouse.move(vb.x + 4, vb.y + vb.height / 2)
  await page.mouse.down()
  await page.mouse.move(vb.x + vb.width / 2, vb.y + vb.height / 2, { steps: 6 })
  await page.mouse.move(vb.x + vb.width - 4, vb.y + vb.height / 2, { steps: 6 })
  await page.mouse.up()
  const save = page.getByRole('button', { name: 'Save', exact: true })
  await expect(save).toBeEnabled()
  await save.click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible({ timeout: 30_000 })
  await (await toolButton(page, 'Select and fill in')).click()
  await expect(page.locator('.page[data-page-number="1"] .annotationLayer .highlightAnnotation')).toHaveCount(1, { timeout: 30_000 })
  await expect(page.getByText('Saved', { exact: true })).toBeHidden({ timeout: 10_000 })
  const vLine2 = page.locator('.page[data-page-number="1"] .textLayer span', { hasText: 'Line 3:' }).first()
  await vLine2.scrollIntoViewIfNeeded()
  const vb2 = (await vLine2.boundingBox())!
  facts.view.highlight = await colourAt(page, { x: vb2.x + vb2.width * 0.3, y: vb2.y + 1, width: Math.min(60, vb2.width * 0.3), height: Math.max(4, vb2.height - 2) })
  await shot(page, info, 'pdf-views-1-view')

  // ---- Read ----
  await page.goto(`/reader/${id}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached({ timeout: 30_000 })
  const where = page.locator('.reader-where')
  await expect(where).toContainText(`Page 1 of ${N}`)
  facts.read.pages = N
  facts.read.opensAt = await page.evaluate(() => {
    const p = document.querySelector('.rpdf-page[data-page="1"]') as HTMLElement
    const v = document.querySelector('.reader-scroll') as HTMLElement
    return { pageWidth: Math.round(p.getBoundingClientRect().width), room: v.clientWidth }
  })
  // The highlight saved into the file is on the page here too.
  const rLine = page.locator('.rpdf-page[data-page="1"] .textLayer span', { hasText: 'Line 3:' }).first()
  await rLine.scrollIntoViewIfNeeded()
  await expect.poll(async () => {
    const b = (await rLine.boundingBox())!
    return yellow(await colourAt(page, { x: b.x + b.width * 0.3, y: b.y + 1, width: Math.min(60, b.width * 0.3), height: Math.max(4, b.height - 2) }))
  }, { timeout: 30_000, message: 'the highlight saved in the PDF view shows in Read' }).toBe(true)
  const rb = (await rLine.boundingBox())!
  facts.read.highlight = await colourAt(page, { x: rb.x + rb.width * 0.3, y: rb.y + 1, width: Math.min(60, rb.width * 0.3), height: Math.max(4, rb.height - 2) })
  await shot(page, info, 'pdf-views-2-read')
  // Contents.
  await page.getByRole('button', { name: 'Contents', exact: true }).click()
  const rPanel = page.getByRole('complementary', { name: 'Contents' })
  await rPanel.getByRole('button', { name: 'Expand all' }).click()
  const rTitles = await rPanel.getByRole('treeitem').evaluateAll((els) => els.map((e) => (e.querySelector('.otree-title') ?? e).textContent?.trim()))
  facts.read.contents = rTitles
  await rPanel.getByRole('treeitem', { name: /Section 2\.2/ }).click()
  await expect(where).toContainText(`Page 9 of ${N}`)
  if (await rPanel.isVisible()) await page.getByRole('button', { name: 'Close sidebar' }).click()
  // Find, through the index once it has read the file (else in the browser).
  const deadline = Date.now() + 120_000
  for (;;) {
    const r = await s.json('GET', `/reader/${id}/find?q=narwhal`) as unknown as { state: string }
    if (r.state === 'ready' || Date.now() > deadline) { facts.read.index = r.state; break }
    await new Promise((d) => setTimeout(d, 1000))
  }
  const findButton = page.getByRole('button', { name: 'Find', exact: true })
  if (await findButton.count()) await findButton.click()
  else {
    await page.getByRole('button', { name: 'More', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Find', exact: true }).click()
  }
  const rFind = page.getByRole('complementary', { name: 'Find' })
  const rSearch = async (q: string) => {
    await rFind.getByRole('searchbox').fill('')
    await rFind.getByRole('searchbox').fill(q)
    await expect(rFind.getByRole('status')).toHaveText(/\d+ places?$|Not found/, { timeout: 60_000 })
    return (await rFind.getByRole('status').textContent()) ?? ''
  }
  facts.read.search = { narwhal: await rSearch('narwhal'), NARWHAL: await rSearch('NARWHAL'), narw: await rSearch('narw'), cafe: await rSearch('cafe'), 'second narwhal': await rSearch('second narwhal') }
  if (await rFind.isVisible() && !isPhone(info)) await page.getByRole('button', { name: 'Close sidebar' }).click()
  else if (await rFind.isVisible()) await page.keyboard.press('Escape')
  // The link.
  await page.goto(`/reader/${id}`)
  // (The reader comes back at the page it was left on.)
  await expect(page.locator('.rpdf-page .textLayer span').first()).toBeAttached({ timeout: 30_000 })
  const back = page.locator('.reader-back')
  const rLink = page.locator('.rpdf-page[data-page="1"] .rpdf-links a').first()
  if (!(await where.textContent())?.includes('Page 1 of')) {
    await page.getByRole('button', { name: 'Contents', exact: true }).click()
    await page.getByRole('complementary', { name: 'Contents' }).getByRole('treeitem', { name: /Chapter one/ }).click()
    await expect(where).toContainText(`Page 1 of ${N}`)
    if (await page.getByRole('complementary', { name: 'Contents' }).isVisible()) await page.getByRole('button', { name: 'Close sidebar' }).click()
  }
  await expect(rLink).toBeAttached({ timeout: 30_000 })
  await (touch(info) ? rLink.tap() : rLink.click())
  await expect(where).toContainText(`Page 5 of ${N}`)
  facts.read.link = 5
  await expect(back.first()).toBeVisible()

  // ---- A public link ----
  const { token } = await s.json('POST', '/shares', { path: '/views.pdf', type: 'link', permissions: 1 }) as unknown as { token: string }
  const visitor = await page.context().browser()!.newContext({ ...info.project.use })
  const vp = await visitor.newPage()
  await vp.goto(`/s/${token}`)
  await expect(vp.locator('.pub-stage, .pub-media, canvas').first()).toBeVisible({ timeout: 30_000 })
  facts.link = await vp.evaluate(() => ({
    pagesDrawn: document.querySelectorAll('.viewer-pdf canvas, .pub-stage canvas').length,
    thumbnail: !!document.querySelector('img.pub-thumb'),
    words: /\bof\s+\d+\b/.test(document.body.innerText),
  }))
  await vp.screenshot({ path: `screenshots/${info.project.name}/pdf-views-3-link.png` })
  await visitor.close()

  console.log('PDFVIEWS ' + JSON.stringify({ project: info.project.name, ...facts }))
  // What must agree.
  expect(facts.read.contents, 'Contents is the same list in both').toEqual(facts.view.contents)
  expect(vTitles).toEqual(['Chapter one', 'Section 1.1', 'Chapter two', 'Section 2.1', 'Section 2.2', 'Chapter three'])
  expect(yellow(facts.view.highlight as number[]), `the PDF view draws its saved highlight yellow: ${facts.view.highlight}`).toBe(true)
  expect(policy).toEqual([])
})

// The manual's list for a phone: "Select and fill in, Edit text and
// pictures, Annotate (Highlight, Draw, Text box, Stamp, Comment and Tick or cross),
// Sign, Pages, More and Save. More holds the other panels, Undo and Redo,
// the page number and zoom, Read and Download"; Contents when the PDF
// has one.
test('a phone offers every tool the manual names', async ({ page, baseURL }, info) => {
  test.skip(!isPhone(info), 'the phone row')
  const s = await person(page, info, baseURL!, 'phonetools')
  const id = await s.upload('/views.pdf', pdf())
  await open(page, id)
  const bar = page.getByRole('toolbar', { name: 'PDF tools' })
  // In the row itself.
  for (const name of ['Select and fill in', 'Edit text and pictures', 'Annotate', 'Sign', 'Contents', 'Pages', 'More', 'Save']) {
    await expect(bar.getByRole('button', { name, exact: true }), `${name} in the row`).toBeVisible()
  }
  // Under Annotate.
  await bar.getByRole('button', { name: 'Annotate', exact: true }).click()
  const annotate = page.getByRole('group', { name: 'Annotate' })
  for (const name of ['Highlight', 'Draw', 'Text box', 'Stamp', 'Comment', 'Tick or cross']) await expect(annotate.getByRole('button', { name, exact: true }), `${name} under Annotate`).toBeVisible()
  await page.keyboard.press('Escape')
  // Under More: the other panels, the page number and zoom, Read, Download.
  await bar.getByRole('button', { name: 'More', exact: true }).click()
  const more = page.getByRole('group', { name: 'More' })
  for (const name of ['Search', 'Prepare form', 'Redact', 'Document', 'More tools', 'Read', 'Download', 'Zoom in', 'Zoom out']) await expect(more.getByRole('button', { name, exact: true }), `${name} under More`).toBeVisible()
  await expect(more.getByLabel('Page', { exact: true })).toBeVisible()
  await shot(page, info, 'pdf-views-4-phone-more')
  await page.keyboard.press('Escape')
  // Undo and Redo once there is a change: a comment.
  await tool(page, 'Comment')
  const b = (await page.locator('.page[data-page-number="1"]').boundingBox())!
  await page.mouse.click(b.x + b.width * 0.8, b.y + b.height * 0.3)
  await page.getByRole('textbox', { name: 'Text', exact: true }).fill('A comment')
  await page.getByRole('button', { name: 'Comment', exact: true }).last().click()
  await expect(page.locator('.page[data-page-number="1"] .annotationLayer .textAnnotation').first()).toBeAttached({ timeout: 30_000 })
  await bar.getByRole('button', { name: 'More', exact: true }).click()
  for (const name of ['Undo', 'Redo']) await expect(more.getByRole('button', { name, exact: true }), `${name} under More`).toBeVisible()
})

// The manual, for both views: "Ctrl and the mouse wheel (Cmd on a Mac),
// or a pinch on a trackpad, zoom too". In Read the pages zoom
// (reader-zoom.spec.ts); in the PDF view the same keys must zoom the
// pages, not the whole of Hearth around them (the browser's own zoom).
test('the PDF view and Read agree on what Ctrl with the wheel does: the pages zoom', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info) || touch(info), 'a wheel: computers')
  const s = await person(page, info, baseURL!, 'wheel')
  const id = await s.upload('/views.pdf', pdf())
  await open(page, id)
  const zoom = page.locator('.pdf-zoom')
  const before = parseInt((await zoom.textContent()) ?? '0')
  // High-density displays start at a different pixel ratio. Browser
  // zoom would change the viewport scale or the original ratio.
  const browserScale = () => page.evaluate(() => [visualViewport?.scale ?? 1, devicePixelRatio])
  const initialScale = await browserScale()
  const b = (await page.locator('.page[data-page-number="1"]').boundingBox())!
  await page.mouse.move(b.x + b.width / 2, b.y + 200)
  await page.keyboard.down('Control')
  for (let i = 0; i < 6; i++) await page.mouse.wheel(0, -40)
  await page.keyboard.up('Control')
  await expect.poll(async () => parseInt((await zoom.textContent()) ?? '0'), { message: 'the pages zoomed in' }).toBeGreaterThan(before + 10)
  // The page around them did not.
  expect(await browserScale()).toEqual(initialScale)
  // And back out.
  await page.keyboard.down('Control')
  for (let i = 0; i < 12; i++) await page.mouse.wheel(0, 40)
  await page.keyboard.up('Control')
  await expect.poll(async () => parseInt((await zoom.textContent()) ?? '0'), { message: 'the pages zoomed out' }).toBeLessThan(before)
  expect(await browserScale()).toEqual(initialScale)
})

// The manual: "type a page number into the box and press Enter". A click
// into the box and the number typed go to that page (the number is not
// added to the one shown), and the box can be emptied to type another.
// (So that the view and the manual agree on what the box does.)
test('the page box: a click, a number typed and Enter go to that page (agree on what the manual says)', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the box is in the toolbar on a computer')
  const s = await person(page, info, baseURL!, 'pagebox')
  const id = await s.upload('/views.pdf', pdf())
  await open(page, id)
  const box = page.getByLabel('Page', { exact: true })
  const top = async (n: number) => {
    await expect.poll(() => page.evaluate((n) => {
      const el = document.querySelector(`.page[data-page-number="${n}"]`)!
      const v = document.querySelector('.pdf-scroll')!
      return Math.abs(el.getBoundingClientRect().top - v.getBoundingClientRect().top) < 120
    }, n), { message: `page ${n} is at the top` }).toBe(true)
  }
  await box.click()
  await page.keyboard.type('7')
  await page.keyboard.press('Enter')
  await top(7)
  await expect(box).toHaveValue('7')
  // Emptied with Backspace, then another number.
  await box.click()
  await page.keyboard.press('End')
  await page.keyboard.press('Backspace')
  await expect(box).toHaveValue('')
  await page.keyboard.type('11')
  await page.keyboard.press('Enter')
  await top(11)
  await expect(box).toHaveValue('11')
})
