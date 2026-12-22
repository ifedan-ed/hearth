// What Files makes of pictures (screens/files/pictureActions.ts) and the
// pictures it makes of a PDF, each gone through as a person would on a
// computer, a phone and an iPhone, and the file it saves read back.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { isPhone, shot, shotThemes, watchPolicy } from './helpers'
import { photo, plain, setup } from './picture-files'

test.setTimeout(180_000)

const boot = async (page: Page) => (await page.request.get('/api/v1/auth/me')).json()

// choose selects the pictures in the open folder and presses an action of
// the selection bar, or of its More on a phone.
async function choose(page: Page, info: TestInfo, names: string[], action: string) {
  for (const n of names) await page.getByRole('row').filter({ has: page.getByRole('link', { name: n, exact: true }) }).getByRole('checkbox').dispatchEvent('click')
  const bar = page.getByRole('toolbar', { name: 'Selection' })
  const direct = bar.getByRole('button', { name: action, exact: true })
  if (await direct.count()) return direct.click()
  expect(isPhone(info), 'a computer shows every action').toBe(true)
  await bar.getByRole('button', { name: 'More actions' }).click()
  await page.getByRole('menuitem', { name: action, exact: true }).click()
}

test('a PDF from pictures, and pictures from its pages', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await page.goto('/')
  await setup(page, baseURL!, info, { 'a-wide.jpg': await photo(page, 1200, 800, 1), 'b-tall.jpg': await photo(page, 700, 1200, 2), 'c-square.jpg': await photo(page, 900, 900, 3) })
  test.skip(!(await boot(page)).pdf, 'no PDF engine on this test server')
  await choose(page, info, ['a-wide.jpg', 'b-tall.jpg', 'c-square.jpg'], 'Make PDF')
  const dlg = page.getByRole('dialog', { name: 'Make PDF' })
  const rows = dlg.getByRole('listitem')
  await expect(rows).toHaveCount(3)
  // The tall one first: its handle dragged above the row before it.
  const from = (await dlg.getByRole('button', { name: 'Move b-tall.jpg' }).boundingBox())!
  const to = (await dlg.getByRole('button', { name: 'Move a-wide.jpg' }).boundingBox())!
  await page.mouse.move(from.x + 20, from.y + 30)
  await page.mouse.down()
  await page.mouse.move(to.x + 20, to.y + 20, { steps: 6 })
  await page.mouse.up()
  await expect(rows.first()).toContainText('b-tall.jpg')
  // The square one away, and the keys move a row too.
  await dlg.getByRole('button', { name: 'Leave out c-square.jpg' }).click()
  await dlg.getByRole('button', { name: 'Move b-tall.jpg' }).focus()
  await page.keyboard.press('ArrowDown')
  await expect(rows.first()).toContainText('a-wide.jpg')
  await page.keyboard.press('ArrowDown')
  await dlg.getByLabel('Margins').selectOption('Wide')
  await dlg.getByLabel('Name').fill('Holiday')
  await shotThemes(page, info, 'picture-tools-01-make-pdf')
  await dlg.getByRole('button', { name: 'Make PDF', exact: true }).click()
  await expect(dlg).toHaveCount(0, { timeout: 60_000 })
  await expect(page.getByRole('link', { name: 'Holiday.pdf', exact: true })).toBeVisible()

  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Done' }).click()

  // Its own menu makes pictures of its pages: the workspace opens with the
  // tool ready.
  await page.getByRole('link', { name: 'Holiday.pdf', exact: true }).click({ button: 'right' })
  await page.getByRole('menuitem', { name: 'Make pictures' }).click()
  const make = page.getByRole('button', { name: 'Make pictures' })
  await expect(make).toBeVisible({ timeout: 60_000 })
  await expect(make).toBeInViewport()
  const form = page.locator('form').filter({ has: make })
  await form.getByLabel('Format').selectOption('JPEG')
  await form.getByLabel('Pages', { exact: true }).selectOption('Some pages')
  await form.getByLabel('Page numbers').fill('1')
  await shot(page, info, 'picture-tools-02-pages-to-pictures')
  await make.click()
  await expect(form.getByText('Made Holiday (page 1).jpg next to this file')).toBeVisible({ timeout: 60_000 })
  // Page 1 lies as its picture does, on A4 at 150 dpi.
  const jpeg = await page.evaluate(async () => {
    const b = await createImageBitmap(await (await fetch('/api/v1/files/content?path=' + encodeURIComponent('/Holiday (page 1).jpg'))).blob())
    return [b.width, b.height]
  })
  expect(Math.abs(jpeg[0] - 1754), `${jpeg}`).toBeLessThan(4)
  expect(Math.abs(jpeg[1] - 1240), `${jpeg}`).toBeLessThan(4)
  expect(policy).toEqual([])
})

test('a meme: words at the top and the bottom, moved and sized, saved as they are shown', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await page.goto('/')
  await setup(page, baseURL!, info, { 'cat.jpg': await photo(page, 1600, 1200, 4) })
  test.skip(!(await boot(page)).pictures, 'no picture engine on this test server')
  await choose(page, info, ['cat.jpg'], 'Make a meme')
  const ed = page.getByRole('dialog', { name: 'Edit cat.jpg' })
  const words = ed.getByRole('textbox', { name: 'Text', exact: true })
  await words.fill('When the build is green')
  await ed.getByRole('radio', { name: 'Bottom' }).click()
  await words.fill('and nobody touched it 😀')
  await expect(ed.getByText('Left out, no letters for them: 😀')).toBeVisible()
  const drawn = ed.getByTestId('markup').locator('text')
  await expect(drawn.first()).toHaveAttribute('font-family', /^Anton/)
  await page.waitForFunction(() => document.fonts.check('100px Anton'))
  await shotThemes(page, info, 'picture-tools-03-meme')

  // A third text, dragged to the middle left and made larger by its corner.
  await ed.getByRole('button', { name: 'Add text' }).click()
  await words.fill('Me')
  await ed.getByRole('radio', { name: '#e53935' }).click()
  const box = ed.getByRole('button', { name: 'Move “Me”' })
  const stage = (await ed.getByTestId('markup').boundingBox())!
  const b = (await box.boundingBox())!
  await page.mouse.move(b.x + b.width / 2, b.y + b.height / 2)
  await page.mouse.down()
  await page.mouse.move(stage.x + stage.width * 0.25, stage.y + stage.height * 0.5, { steps: 6 })
  await page.mouse.up()
  const corner = (await ed.getByTestId('text-corner').boundingBox())!
  const size = Number(await ed.getByRole('slider', { name: 'Size' }).inputValue())
  await page.mouse.move(corner.x + 22, corner.y + 22)
  await page.mouse.down()
  await page.mouse.move(corner.x + 42, corner.y + 30, { steps: 4 })
  await page.mouse.up()
  await expect.poll(async () => Number(await ed.getByRole('slider', { name: 'Size' }).inputValue())).toBeGreaterThan(size)
  // One undo takes the sizing back, another the drag.
  await ed.getByRole('button', { name: 'Undo' }).click()
  await expect(ed.getByRole('slider', { name: 'Size' })).toHaveValue(String(size))
  await ed.getByRole('button', { name: 'Redo' }).click()
  await shot(page, info, 'picture-tools-04-meme-moved')
  // Where the red letters are on the screen, as shares of the picture.
  const shown = await ed.getByTestId('markup').evaluate((svg: SVGSVGElement) => {
    const g = [...svg.querySelectorAll('text')].find((t) => t.textContent === 'Me')!.getBBox()
    const v = svg.viewBox.baseVal
    return { left: g.x / v.width, right: (g.x + g.width) / v.width }
  })

  await ed.getByRole('button', { name: 'Save', exact: true }).click()
  // A meme highlights the copy; the editor opened with Edit, Replace
  // (pictures.spec.ts, "resizes with a preview and asks before saving").
  const asks = page.getByRole('dialog', { name: 'Save', exact: true })
  await expect(asks.getByRole('button', { name: 'Save as copy' })).toHaveClass(/btn-primary/)
  await expect(asks.getByRole('button', { name: 'Replace' })).not.toHaveClass(/btn-primary/)
  await shot(page, info, 'picture-tools-08-meme-save')
  await asks.getByRole('button', { name: 'Save as copy' }).click()
  await page.getByRole('dialog', { name: 'Save as copy' }).getByRole('button', { name: 'Save' }).click()
  await expect(ed).toHaveCount(0, { timeout: 30_000 })
  await expect(page.getByRole('link', { name: 'cat (edited).jpg', exact: true })).toBeVisible()
  // Read back: the red letters are where they were shown (the same font on
  // both sides), and white letters lie across the top and the bottom.
  const saved = await page.evaluate(async () => {
    const m = await createImageBitmap(await (await fetch('/api/v1/files/content?path=' + encodeURIComponent('/cat (edited).jpg'))).blob())
    const c = new OffscreenCanvas(m.width, m.height)
    const g = c.getContext('2d')!
    g.drawImage(m, 0, 0)
    const { data, width, height } = g.getImageData(0, 0, m.width, m.height)
    let [left, right, top, bottom] = [width, 0, 0, 0]
    for (let y = 0; y < height; y++) {
      for (let x = 0; x < width; x++) {
        const i = (y * width + x) * 4
        const [r, gr, bl] = [data[i], data[i + 1], data[i + 2]]
        if (r > 200 && gr < 90 && bl < 90) { left = Math.min(left, x); right = Math.max(right, x) }
        if (r > 250 && gr > 250 && bl > 250) { if (y < height * 0.25) top++; else if (y > height * 0.75) bottom++ }
      }
    }
    return { left: left / width, right: right / width, top, bottom }
  })
  expect(Math.abs(saved.left - shown.left), JSON.stringify({ saved, shown })).toBeLessThan(0.02)
  expect(Math.abs(saved.right - shown.right), JSON.stringify({ saved, shown })).toBeLessThan(0.02)
  expect(saved.top).toBeGreaterThan(5000)
  expect(saved.bottom).toBeGreaterThan(5000)
  expect(policy).toEqual([])
})

test('a collage: arranged, swapped by dragging and pressing, a picture moved in its cell, saved', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await page.goto('/')
  await setup(page, baseURL!, info, { 'a.jpg': await photo(page, 1600, 1000, 5), 'b.jpg': await photo(page, 1000, 1500, 6), 'c.jpg': await photo(page, 1200, 1200, 7),
    'green.png': await plain(page, 600, 400, '#00a000'), 'red.png': await plain(page, 400, 600, '#c00000'), 'blue.png': await plain(page, 500, 500, '#0000c0') })
  test.skip(!(await boot(page)).pictures, 'no picture engine on this test server')
  await choose(page, info, ['a.jpg', 'b.jpg', 'c.jpg'], 'Make a collage')
  let ed = page.getByRole('dialog', { name: 'Make a collage' })
  const cell = (name: string) => ed.getByRole('button', { name, exact: true })
  const middle = async (name: string) => {
    const b = (await cell(name).boundingBox())!
    return [b.x + b.width / 2, b.y + b.height / 2] as const
  }
  const drag = async (from: readonly [number, number], to: readonly [number, number]) => {
    await page.mouse.move(...from)
    await page.mouse.down()
    await page.mouse.move(...to, { steps: 6 })
    await page.mouse.up()
  }
  await expect(cell('c.jpg').locator('img')).toBeVisible()
  await ed.getByRole('slider', { name: 'Round corners' }).fill('4')
  await shotThemes(page, info, 'picture-tools-05-collage')
  await cell('a.jpg').click()
  await ed.getByRole('slider', { name: 'Zoom' }).fill('200')
  // The chosen picture goes with the pointer inside its cell.
  const img = cell('a.jpg').locator('img')
  const at = async () => Number.parseFloat(await img.evaluate((el) => (el as HTMLElement).style.left))
  const was = await at()
  const [mx, my] = await middle('a.jpg')
  await drag([mx, my], [mx + 30, my])
  expect(await at()).toBeCloseTo(was + 30, 0)
  await shot(page, info, 'picture-tools-06-collage-chosen')
  // Changes are not lost to Close without a question.
  await ed.getByRole('button', { name: 'Close' }).click()
  await page.getByRole('button', { name: 'Discard collage' }).click()
  await expect(ed).toHaveCount(0)
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Done' }).click()

  // Files lists blue, green, red: blue has the large cell on the left.
  await choose(page, info, ['blue.png', 'green.png', 'red.png'], 'Make a collage')
  ed = page.getByRole('dialog', { name: 'Make a collage' })
  await expect(cell('red.png').locator('img')).toBeVisible()
  await drag(await middle('red.png'), await middle('blue.png')) // red, green, blue
  await cell('green.png').click()
  await ed.getByRole('button', { name: 'Swap' }).click()
  await cell('blue.png').click() // red, blue, green
  await ed.getByRole('radio', { name: '#000000' }).click()
  await ed.getByRole('tab', { name: 'Landscape' }).click()
  await ed.getByRole('button', { name: 'Save', exact: true }).click()
  const save = page.getByRole('dialog', { name: 'Save collage' })
  await expect(save.getByRole('status')).toHaveText('JPEG, 3000 × 2250 px, in Files')
  await save.getByLabel('Name').fill('Colours')
  await shot(page, info, 'picture-tools-07-collage-save')
  const began = Date.now()
  await save.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(ed).toHaveCount(0, { timeout: 60_000 })
  info.annotations.push({ type: 'time', description: `collage of 3 drawn and saved in ${Date.now() - began} ms` })
  await expect(page.getByRole('link', { name: 'Colours.jpg', exact: true })).toBeVisible()
  const got = await page.evaluate(async () => {
    const m = await createImageBitmap(await (await fetch('/api/v1/files/content?path=/Colours.jpg')).blob())
    const g = new OffscreenCanvas(m.width, m.height).getContext('2d')!
    g.drawImage(m, 0, 0)
    const name = (x: number, y: number) => {
      const [r, gr, b] = g.getImageData(x * m.width, y * m.height, 1, 1).data
      return r > 120 ? 'red' : gr > 100 ? 'green' : b > 120 ? 'blue' : 'black'
    }
    return [m.width, m.height, name(0.3, 0.5), name(0.85, 0.25), name(0.85, 0.75), name(0.005, 0.005)]
  })
  expect(got).toEqual([3000, 2250, 'red', 'blue', 'green', 'black'])
  expect(policy).toEqual([])
})

test('a picture turned into an SVG: a photo and a logo, its size said, saved beside it', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await page.goto('/')
  // A logo of three flat shapes on white, as a JPEG has it.
  const logo = await page.evaluate(() => {
    const c = document.createElement('canvas')
    c.width = 900
    c.height = 600
    const g = c.getContext('2d')!
    g.fillStyle = '#fff'
    g.fillRect(0, 0, 900, 600)
    g.fillStyle = '#1e88e5'
    g.beginPath()
    g.arc(300, 300, 200, 0, Math.PI * 2)
    g.fill()
    g.fillStyle = '#fdd835'
    g.fillRect(560, 120, 220, 360)
    const url = c.toDataURL('image/jpeg', 0.8)
    return url.slice(url.indexOf(',') + 1)
  })
  await setup(page, baseURL!, info, { 'kite.jpg': Buffer.from(logo, 'base64'), 'view.jpg': await photo(page, 2400, 1600, 3) })
  test.skip(!(await boot(page)).pictures, 'no picture engine on this test server')
  await choose(page, info, ['view.jpg'], 'Turn into SVG')
  const ed = page.getByRole('dialog', { name: 'Turn into SVG' })
  const said = ed.locator('.tr-result')
  await ed.getByRole('radio', { name: 'Photo' }).click()
  await expect(ed.locator('.ed-stage')).toHaveAttribute('aria-busy', 'false', { timeout: 60_000 })
  await expect(said).toContainText(/SVG, .+ shapes/)
  // The size is in view without scrolling the panel, on a phone too.
  await expect(said).toBeInViewport({ ratio: 0.9 })
  await shotThemes(page, info, 'picture-tools-09-svg-photo')
  await ed.getByRole('tab', { name: 'Picture' }).click()
  await expect(ed.getByAltText('The picture')).toBeVisible()
  await ed.getByRole('button', { name: 'Close' }).click()
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Done' }).click()

  await choose(page, info, ['kite.jpg'], 'Turn into SVG')
  await expect(ed.locator('.ed-stage')).toHaveAttribute('aria-busy', 'false', { timeout: 60_000 })
  await expect(ed.getByTestId('traced')).toBeVisible()
  await ed.getByRole('slider', { name: 'Colours' }).fill('4')
  await expect(ed.getByText('Tracing…')).toBeVisible()
  await expect(ed.locator('.ed-stage')).toHaveAttribute('aria-busy', 'false', { timeout: 60_000 })
  await shot(page, info, 'picture-tools-10-svg-logo')
  await ed.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(ed).toHaveCount(0, { timeout: 30_000 })
  await expect(page.getByRole('link', { name: 'kite.svg', exact: true })).toBeVisible()
  // Read back: a few shapes in a few kilobytes, the colours where they were.
  const got = await page.evaluate(async () => {
    const blob = await (await fetch('/api/v1/files/content?path=/kite.svg')).blob()
    const im = new Image()
    im.src = URL.createObjectURL(new Blob([blob], { type: 'image/svg+xml' }))
    await im.decode()
    const c = document.createElement('canvas')
    c.width = 90
    c.height = 60
    const g = c.getContext('2d')!
    g.drawImage(im, 0, 0, 90, 60)
    const near = (x: number, y: number, want: number[]) => [...g.getImageData(x, y, 1, 1).data].slice(0, 3).every((v, i) => Math.abs(v - want[i]) < 24)
    return { small: blob.size < 20_000, blue: near(30, 30, [30, 136, 229]), yellow: near(67, 30, [253, 216, 53]), white: near(3, 3, [255, 255, 255]) }
  })
  expect(got).toEqual({ small: true, blue: true, yellow: true, white: true })
  expect(policy).toEqual([])
})

// A phone's processor, about four times slower than this one's: how long
// each tool takes to be there, and that the page still answers while
// nine 12-megapixel photos are drawn into a collage (the worker's part).
// The times are printed, not held: the machine is shared.
test('the tools on a slow phone', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'phone', 'the processor is slowed through Chromium')
  await page.goto('/')
  const names = Array.from({ length: 9 }, (_, i) => `p${i}.jpg`)
  const files: Record<string, Buffer> = {}
  for (const [i, n] of names.entries()) files[n] = await photo(page, 4000, 3000, i, false)
  await setup(page, baseURL!, info, files)
  test.skip(!(await boot(page)).pictures, 'no picture engine on this test server')
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('Emulation.setCPUThrottlingRate', { rate: 4 })
  const times: Record<string, number> = {}
  const timed = async (what: string, run: () => Promise<unknown>) => {
    const t = Date.now()
    await run()
    times[what] = Date.now() - t
  }
  await timed('make PDF opens', async () => { await choose(page, info, names, 'Make PDF'); await page.getByRole('dialog', { name: 'Make PDF' }).getByLabel('Name').waitFor() })
  await timed('PDF of 9 made', async () => { await page.getByRole('dialog').getByRole('button', { name: 'Make PDF', exact: true }).click(); await expect(page.getByRole('dialog', { name: 'Make PDF' })).toHaveCount(0, { timeout: 120_000 }) })
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Done' }).click()
  await timed('meme opens', async () => { await choose(page, info, ['p0.jpg'], 'Make a meme'); await page.getByRole('textbox', { name: 'Text', exact: true }).waitFor() })
  await page.getByRole('button', { name: 'Close' }).click()
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Done' }).click()
  const ed = page.getByRole('dialog', { name: 'Make a collage' })
  await timed('collage of 9 opens', async () => { await choose(page, info, names, 'Make a collage'); await expect(ed.locator('.co-cell img[style*="width"]')).toHaveCount(9) })
  await ed.getByRole('button', { name: 'Save', exact: true }).click()
  await page.evaluate(() => {
    const w = window as unknown as { gap: number }
    w.gap = 0
    let last = performance.now()
    const tick = () => { const now = performance.now(); w.gap = Math.max(w.gap, now - last); last = now; requestAnimationFrame(tick) }
    requestAnimationFrame(tick)
  })
  await timed('collage of 9 saved', async () => { await page.getByRole('dialog', { name: 'Save collage' }).getByRole('button', { name: 'Save', exact: true }).click(); await expect(ed).toHaveCount(0, { timeout: 120_000 }) })
  times['longest the page stood still'] = Math.round(await page.evaluate(() => (window as unknown as { gap: number }).gap))
  console.log('picture tools, processor 4x slower:', JSON.stringify(times))
  expect(times['longest the page stood still']).toBeLessThan(1000)
})
