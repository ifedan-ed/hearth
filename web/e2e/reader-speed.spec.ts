// The reader's speed on a long book (docs/performance.md, "The readers"):
// a 1,000-page PDF with 500 highlights, made in the test (pdfgen.ts).
// Measured at desktop size in Chromium: the first page drawn, scrolling
// frame by frame (the frames' intervals while the page is scrolled 40 px
// a frame), a fling to the far end (no page flown past is drawn), the
// zoom (the press's own work, and the pixels drawn after), and the most
// pixels on canvases at any time.
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique, uploadFile } from './helpers'
import { bookPages, makePdf } from './pdfgen'

// canvases are the drawn pages' canvases: how many and their pixels.
const canvases = (page: Page) => page.evaluate(() => {
  const cs = [...document.querySelectorAll<HTMLCanvasElement>('.rpdf-page canvas')]
  return { count: cs.length, pixels: cs.reduce((a, c) => a + c.width * c.height, 0), largest: Math.max(0, ...cs.map((c) => c.width * c.height)) }
})

// frames scrolls the reader by step px per frame for n frames and returns
// the intervals between frames (ms).
const frames = (page: Page, n: number, step: number) => page.evaluate(([n, step]) => new Promise<number[]>((done) => {
  const sc = document.querySelector('.reader-scroll') as HTMLElement
  const out: number[] = []
  let last = performance.now()
  let i = 0
  const tick = (t: number) => {
    out.push(t - last)
    last = t
    sc.scrollTop += step
    if (++i < n) requestAnimationFrame(tick)
    else done(out.slice(1))
  }
  requestAnimationFrame(tick)
}), [n, step] as const)

const pct = (xs: number[], p: number) => [...xs].sort((a, b) => a - b)[Math.min(xs.length - 1, Math.floor(xs.length * p))]

test('speed: a 1,000-page PDF with 500 highlights', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info) || info.project.name !== 'desktop', 'measured at desktop width in Chromium')
  test.setTimeout(300_000)
  const name = unique(info, 'rk')
  await makeUser(baseURL!, name)
  const id = await uploadFile(baseURL!, name, '/long.pdf', makePdf(bookPages(1000)))
  const me = await api(baseURL!, name, password)
  await me.call('POST', `/reader/${id}/open`)
  // 500 highlights, one on every other page, two lines each.
  for (let i = 0; i < 500; i++) {
    await me.call('POST', `/reader/${id}/marks`, { anchor: { page: i * 2 + 1, rects: [[0.08, 0.1, 0.8, 0.115], [0.08, 0.117, 0.6, 0.132]] }, quote: `Page ${i * 2 + 1}`, color: 'yellow' })
  }
  await me.dispose()
  await signIn(page, name, password)
  await signedIn(page)

  const out: Record<string, number | string> = {}
  let t = Date.now()
  await page.goto(`/reader/${id}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached({ timeout: 60_000 })
  out.firstPage = Date.now() - t
  await page.waitForTimeout(2500)

  // Scrolling, 40 px a frame for 300 frames, with the main thread's own
  // work (Chromium's task time) per frame: the frames' intervals alone
  // follow the shared server's load more than the page.
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('Performance.enable')
  const busy = async () => Object.fromEntries((await cdp.send('Performance.getMetrics')).metrics.map((m) => [m.name, m.value])) as Record<string, number>
  const b0 = await busy()
  const fr = await frames(page, 300, 40)
  const b1 = await busy()
  out.taskPerFrame = Math.round(((b1.TaskDuration - b0.TaskDuration) * 1000 / fr.length) * 100) / 100
  out.scriptPerFrame = Math.round(((b1.ScriptDuration - b0.ScriptDuration) * 1000 / fr.length) * 100) / 100
  out.frameMedian = Math.round(pct(fr, 0.5) * 10) / 10
  out.frameP95 = Math.round(pct(fr, 0.95) * 10) / 10
  out.framesOver20 = fr.filter((x) => x > 20).length
  out.frames = fr.length
  out.afterScroll = JSON.stringify(await canvases(page))

  // A fling to page 900: drawn, and few pages on the way.
  t = Date.now()
  await page.evaluate(() => new Promise<void>((done) => {
    const sc = document.querySelector('.reader-scroll') as HTMLElement
    const goal = (document.querySelector('.rpdf-page[data-page="900"]') as HTMLElement).offsetTop
    const from = sc.scrollTop
    let i = 0
    const tick = () => {
      i++
      sc.scrollTop = from + ((goal - from) * i) / 30
      if (i < 30) requestAnimationFrame(tick)
      else done()
    }
    requestAnimationFrame(tick)
  }))
  await expect(page.locator('.rpdf-page[data-page="900"] .textLayer span').first()).toBeAttached({ timeout: 30_000 })
  out.fling = Date.now() - t
  out.afterFling = JSON.stringify(await canvases(page))

  // Zoom: three presses; the press's own work (its handler, rendering and
  // the layout it causes, timed in the page), then the pages drawn again.
  // React renders a press's change in a microtask after the handler, so
  // the time runs to one queued after it.
  // Zoom is in Text and display: opened once, its press measured.
  await page.getByRole('button', { name: 'Text and display' }).click()
  const press = () => page.evaluate(async () => {
    const b = document.querySelector('button[aria-label="Zoom in"]') as HTMLButtonElement
    const t = performance.now()
    b.click()
    await new Promise<void>((r) => queueMicrotask(r))
    await new Promise<void>((r) => queueMicrotask(r))
    void (document.querySelector('.reader-scroll') as HTMLElement).scrollHeight
    return Math.round(performance.now() - t)
  })
  out.zoomPress = [await press(), await press(), await press()].join(',')
  await page.waitForTimeout(3000)
  out.afterZoom = JSON.stringify(await canvases(page))
  await shot(page, info, 'reader-60-long-zoomed')
  console.log('reader long-book speed:', JSON.stringify(out))
  const most = JSON.parse(out.afterZoom as string) as { largest: number }
  expect(most.largest).toBeLessThanOrEqual(2 ** 24)
})

// The canvas cap where it matters: an iPad (WebKit, a 2x screen) at the
// highest zoom. Uncapped, one page was about 37.7 million pixels there and
// Safari left it blank; capped, every canvas holds at most 2^24 and is
// drawn (dark pixels where the text is).
test('the canvas cap: an iPad at the highest zoom', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'ipad-webkit', 'an iPad in WebKit')
  const name = unique(info, 'rc')
  await makeUser(baseURL!, name)
  const id = await uploadFile(baseURL!, name, '/cap.pdf', makePdf(bookPages(3)))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached()
  await page.getByRole('button', { name: 'Text and display' }).click()
  const zoomIn = page.getByRole('button', { name: 'Zoom in' })
  while (await zoomIn.isEnabled()) await zoomIn.click()
  // Settled and drawn again at the new scale.
  await expect.poll(() => page.evaluate(() => {
    const c = document.querySelector<HTMLCanvasElement>('.rpdf-page[data-page="1"] canvas')
    return c ? c.width * c.height : 0
  }), { timeout: 15_000 }).toBeGreaterThan(4_000_000)
  const got = await canvases(page)
  expect(got.largest).toBeLessThanOrEqual(2 ** 24)
  // Drawn, not blank: some dark pixels on the first page.
  const dark = await page.evaluate(() => {
    const c = document.querySelector<HTMLCanvasElement>('.rpdf-page[data-page="1"] canvas')!
    const d = c.getContext('2d')!.getImageData(0, 0, c.width, Math.floor(c.height / 4)).data
    let n = 0
    for (let i = 0; i < d.length; i += 4) if (d[i] < 128) n++
    return n
  })
  expect(dark).toBeGreaterThan(1000)
  await shot(page, info, 'reader-61-ipad-zoomed')
})
