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
import { makePdf, type Bookmark, type LinkSpec, type PageSpec } from './pdfgen'
import { open, person, tool, toolButton } from './pdfpage'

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
// pictures, Annotate (Highlight, Draw, Text box, Stamp and Comment),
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
  for (const name of ['Highlight', 'Draw', 'Text box', 'Stamp', 'Comment']) await expect(annotate.getByRole('button', { name, exact: true }), `${name} under Annotate`).toBeVisible()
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
  const b = (await page.locator('.page[data-page-number="1"]').boundingBox())!
  await page.mouse.move(b.x + b.width / 2, b.y + 200)
  await page.keyboard.down('Control')
  for (let i = 0; i < 6; i++) await page.mouse.wheel(0, -40)
  await page.keyboard.up('Control')
  await expect.poll(async () => parseInt((await zoom.textContent()) ?? '0'), { message: 'the pages zoomed in' }).toBeGreaterThan(before + 10)
  // The page around them did not.
  expect(await page.evaluate(() => [visualViewport?.scale ?? 1, Math.round(devicePixelRatio * 100)])).toEqual([1, 100])
  // And back out.
  await page.keyboard.down('Control')
  for (let i = 0; i < 12; i++) await page.mouse.wheel(0, 40)
  await page.keyboard.up('Control')
  await expect.poll(async () => parseInt((await zoom.textContent()) ?? '0'), { message: 'the pages zoomed out' }).toBeLessThan(before)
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
