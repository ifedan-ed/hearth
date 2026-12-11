// The PDF workspace's speed on long files, measured (docs/performance.md,
// "The PDF workspace on long files"): 50 pages of text, 500 pages with a
// picture each, and 4,500 dense pages with an outline, all made here
// (pdfgen.ts, bigPdf). For each, at desktop size and as a mid-range phone
// (a Pixel 7's screen with the main thread slowed four times):
//
//   first      the address asked for until page 1 is drawn;
//   smooth     until a scroll of 20 frames keeps its frames (nine in ten
//              within 20 ms, none over 50 ms);
//   jump       the last page's number typed until that page is drawn;
//   search     Find pressed for a word on the last page only until it is
//              marked there;
//   pages      Pages pressed until the first thumbnail is drawn;
//   save       Save pressed after a highlight on page 300 until "Saved",
//              and until the saved version is on screen with it;
//   memory     the JavaScript heap, the pixels on canvases and the
//              elements in the page after scrolling through 200 pages.
//
// It measures and prints (the PDFMEASURE lines); the numbers before and
// after each change are in docs/performance.md. Its projects
// (pdf-measure, pdf-measure-phone) exist only when named:
//   the test runner playwright <worktree> pdf-measure.spec.ts --project pdf-measure --project pdf-measure-phone
import { expect, test, type CDPSession, type Page } from '@playwright/test'
import { api, makeUser, password, signIn, signedIn, unique, uploadFile } from './helpers'
import { bigPdf, type BigSpec } from './pdfgen'
import { tool } from './pdfpage'

const word = 'zyzzyva'
const files: { name: string; spec: BigSpec; mark: number }[] = [
  { name: 'text-50', spec: { pages: 50, lastWord: word }, mark: 30 },
  { name: 'pictures-500', spec: { pages: 500, picture: { w: 400, h: 300 }, lastWord: word }, mark: 300 },
  { name: 'dense-4500', spec: { pages: 4500, lines: 84, size: 8, chapters: 50, lastWord: word }, mark: 300 },
]

const drawn = (n: number) => `.page[data-page-number="${n}"][data-loaded="true"] .canvasWrapper canvas`

// probe scrolls the pages 40 px a frame for 20 frames, then back, and
// answers the frames' intervals in ms.
const probe = (page: Page) => page.evaluate(() => new Promise<number[]>((done) => {
  const sc = document.querySelector('.pdf-scroll') as HTMLElement
  const from = sc.scrollTop
  const out: number[] = []
  let last = performance.now()
  let i = 0
  const tick = (t: number) => {
    out.push(t - last)
    last = t
    sc.scrollTop += 40
    if (++i <= 20) requestAnimationFrame(tick)
    else { sc.scrollTop = from; done(out.slice(1)) }
  }
  requestAnimationFrame(tick)
}))
const smoothNow = (fr: number[]) => {
  const s = [...fr].sort((a, b) => a - b)
  return s[Math.floor(s.length * 0.9)] <= 20 && s[s.length - 1] <= 50
}

// typePage types a page number into the Page field (under More on a phone).
async function typePage(page: Page, phone: boolean, n: number) {
  if (phone) await tool(page, 'More')
  await page.getByLabel('Page', { exact: true }).fill(String(n))
  await page.getByLabel('Page', { exact: true }).press('Enter')
  if (phone) await page.keyboard.press('Escape')
}

// memory is what the page holds: heap after a collection, canvases, elements.
async function memory(cdp: CDPSession, page: Page) {
  await cdp.send('HeapProfiler.collectGarbage')
  const m = Object.fromEntries((await cdp.send('Performance.getMetrics')).metrics.map((x) => [x.name, x.value])) as Record<string, number>
  const c = await page.evaluate(() => {
    const cs = [...document.querySelectorAll('canvas')]
    return { canvases: cs.length, pixels: cs.reduce((a, x) => a + x.width * x.height, 0) }
  })
  return { heapMB: Math.round(m.JSHeapUsedSize / 1048576), nodes: m.Nodes, canvases: c.canvases, canvasMB: Math.round((c.pixels * 4) / 1048576) }
}

for (const f of files) {
  test(`measure: ${f.name}`, async ({ page, baseURL }, info) => {
    test.skip(!info.project.name.startsWith('pdf-measure'), 'only in the pdf-measure projects')
    test.setTimeout(900_000)
    const phone = info.project.name.endsWith('phone')
    const name = unique(info, 'pm')
    await makeUser(baseURL!, name)
    const data = bigPdf(f.spec)
    const id = await uploadFile(baseURL!, name, `/${f.name}.pdf`, data)
    // The content index reads the file first (minutes for the long one),
    // as it has for any file a person opens later than they uploaded it:
    // the search is then measured as people meet it.
    const me = await api(baseURL!, name, password)
    let indexed = ''
    for (const until = Date.now() + 420_000; Date.now() < until; await new Promise((d) => setTimeout(d, 2000))) {
      indexed = ((await me.call('GET', `/reader/${id}/find?q=${word}`).catch(() => ({ state: 'off' }))) as { state: string }).state
      if (indexed === 'ready' || indexed === 'off') break
    }
    await me.dispose()
    await signIn(page, name, password)
    await signedIn(page)
    const cdp = await page.context().newCDPSession(page)
    await cdp.send('Performance.enable')
    if (phone) await cdp.send('Emulation.setCPUThrottlingRate', { rate: 4 })
    page.on('pageerror', (e) => console.log('pageerror:', e.message))

    const out: Record<string, unknown> = { file: f.name, profile: phone ? 'phone' : 'desktop', MB: Math.round(data.length / 1048576), indexed }
    const last = f.spec.pages

    // step runs one measurement; one that fails is written down and the
    // next still runs (a panel it left open is closed first).
    const step = async (what: string, fn: () => Promise<void>) => {
      try {
        await fn()
      } catch (e) {
        // With what the screen said, if it said something.
        const said = await page.locator('.error-text').first().textContent({ timeout: 1000 }).catch(() => '')
        out[what] = 'failed: ' + String(e).replace(/\x1b\[[0-9;]*m/g, '').replace(/\s+/g, ' ').slice(0, 160) + (said ? ` (screen: ${said})` : '')
        const close = page.locator('.pdf-panel').getByRole('button', { name: 'Close panel' })
        if (await close.isVisible().catch(() => false)) await close.click().catch(() => {})
        await page.keyboard.press('Escape').catch(() => {})
      }
    }

    // The server's part of the opening: the workspace's description.
    let infoMs = 0
    page.on('requestfinished', (r) => {
      if (new URL(r.url()).pathname === `/api/v1/pdf/${id}` && !infoMs) infoMs = Math.round(r.timing().responseEnd - r.timing().requestStart)
    })
    let t = Date.now()
    await page.goto(`/pdf/${id}`)
    await expect(page.locator(drawn(1))).toBeAttached({ timeout: 120_000 })
    out.first = Date.now() - t

    // Smooth: probed until the frames hold, a minute at most.
    await step('smooth', async () => {
      let fr: number[] = []
      while (Date.now() - t < 60_000) {
        fr = await probe(page)
        if (smoothNow(fr)) break
      }
      out.smooth = smoothNow(fr) ? Date.now() - t : 'not within 60 s'
      out.worstFrame = Math.round(Math.max(...fr))
    })
    await expect(page.locator('.pdf-pageno').first()).toContainText(`of ${last}`, { timeout: 120_000 })
    out.firstInfo = infoMs

    // The last page.
    await step('jump', async () => {
      t = Date.now()
      await typePage(page, phone, last)
      await expect(page.locator(drawn(last))).toBeAttached({ timeout: 120_000 })
      out.jump = Date.now() - t
    })

    // A word on the last page only, looked for from the first.
    await step('search', async () => {
      await typePage(page, phone, 1)
      await expect(page.locator(drawn(1))).toBeAttached({ timeout: 60_000 })
      await tool(page, 'Search')
      await page.getByLabel('Find in the document').fill(word)
      t = Date.now()
      await page.getByRole('button', { name: 'Find', exact: true }).click()
      await expect(page.locator(`.page[data-page-number="${last}"] .textLayer .highlight`).first()).toBeAttached({ timeout: 600_000 })
      out.search = Date.now() - t
      // And until every page has been read (the count is final).
      await expect(page.locator('.pdf-panel p.muted')).toHaveText('1 of 1', { timeout: 600_000 })
      await page.locator('.pdf-panel').getByRole('button', { name: 'Close panel' }).click()
    })

    // Pages: the panel, then its first thumbnail drawn (a drawn one has
    // its page's own height, not the placeholder's 155).
    await step('pages', async () => {
      t = Date.now()
      await tool(page, 'Pages')
      await expect(page.locator('.pdf-thumbs li').first()).toBeAttached({ timeout: 120_000 })
      out.pagesPanel = Date.now() - t
      await expect.poll(() => page.evaluate(() => {
        const c = document.querySelector<HTMLCanvasElement>('.pdf-thumbs li canvas')
        return !!c && c.height !== 155
      }), { timeout: 120_000, intervals: [20] }).toBe(true)
      out.pages = Date.now() - t
      out.withPages = await memory(cdp, page)
      await page.locator('.pdf-panel').getByRole('button', { name: 'Close panel' }).click()
    })

    // Scrolling through 200 pages (all of a shorter file), a page every
    // 50 ms, then at rest.
    await step('memory', async () => {
      await typePage(page, phone, 1)
      const through = Math.min(200, last)
      await page.evaluate((through) => new Promise<void>((done) => {
        const sc = document.querySelector('.pdf-scroll') as HTMLElement
        let i = 1
        const step = () => {
          const el = document.querySelector(`.page[data-page-number="${i}"]`) as HTMLElement
          sc.scrollTop = el.offsetTop
          if (++i <= through) setTimeout(step, 50)
          else done()
        }
        step()
      }), through)
      await page.waitForTimeout(3000)
      out.memory = await memory(cdp, page)
    })

    // A highlight on the page, then Save; then the same on a home line.
    const save = page.getByRole('button', { name: 'Save', exact: true })
    const highlight = async (nth: number) => {
      const span = page.locator(`.page[data-page-number="${f.mark}"] .textLayer span[role="presentation"]`).nth(nth)
      await expect(span).toBeAttached({ timeout: 60_000 })
      await span.scrollIntoViewIfNeeded()
      if (phone) {
        // A phone selects words with a long press, not a mouse drag: the
        // selection is set, which Highlight takes as its own.
        await span.evaluate((el) => {
          const t = el.firstChild!
          document.getSelection()!.setBaseAndExtent(t, 0, t, Math.floor((t.textContent ?? '').length * 0.6))
        })
      } else {
        const b = (await span.boundingBox())!
        await page.mouse.move(b.x + 2, b.y + b.height / 2)
        await page.mouse.down()
        await page.mouse.move(b.x + b.width * 0.3, b.y + b.height / 2, { steps: 5 })
        await page.mouse.move(b.x + b.width * 0.6, b.y + b.height / 2, { steps: 5 })
        await page.mouse.up()
      }
      await expect(save).toBeEnabled({ timeout: 15_000 })
    }
    await step('saved', async () => {
      await typePage(page, phone, f.mark)
      await expect(page.locator(drawn(f.mark))).toBeAttached({ timeout: 60_000 })
      await tool(page, 'Highlight')
      await highlight(3)
      t = Date.now()
      await save.click()
      await expect(page.getByText('Saved', { exact: true })).toBeVisible({ timeout: 600_000 })
      out.saved = Date.now() - t
      await expect(page.locator(`.page[data-page-number="${f.mark}"] .annotationLayer .highlightAnnotation`).first()).toBeAttached({ timeout: 600_000 })
      await expect(page.locator(drawn(f.mark))).toBeAttached({ timeout: 120_000 })
      out.saveShown = Date.now() - t
    })
    // 20 Mbit/s up, 50 down, 20 ms away.
    await step('savedHomeLine', async () => {
      await expect(page.getByText('Saved', { exact: true })).toBeHidden({ timeout: 15_000 })
      // (A new version puts the drawing tool down: chosen again.)
      await tool(page, 'Highlight')
      await highlight(8)
      await cdp.send('Network.enable')
      await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: 20, downloadThroughput: (50 * 1e6) / 8, uploadThroughput: (20 * 1e6) / 8 })
      t = Date.now()
      await save.click()
      await expect(page.getByText('Saved', { exact: true })).toBeVisible({ timeout: 600_000 })
      out.savedHomeLine = Date.now() - t
      await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: 0, downloadThroughput: -1, uploadThroughput: -1 })
    })
    console.log('PDFMEASURE ' + JSON.stringify(out))
  })
}
