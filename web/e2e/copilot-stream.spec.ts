// An answer as it is written (docs/copilot-v2.md, "Answers as they are
// written"): with the stand-in model streaming a long answer of every
// kind (a table of several rows, nested lists, a fenced block with its
// language, maths inline and as a block, emphasis over several words,
// links, a footnote), every frame drawn while it streams is read from
// the page, in the full screen and in the panel:
//
//   - no raw syntax is ever on screen: no "**", no pipes of a table
//     still being written, no open fence, no "$$", no "](" or "[^";
//   - a table is never drawn without a body row, and gains whole rows;
//   - the drawn text only grows;
//   - each new block and table row fades in (animation cp-in), and none
//     does when the person asks for less motion;
//   - the finished answer is whole: every row, the code, the formulas.
//
// Mid-stream frames are saved as screenshots, and on desktop Chromium the
// main thread's CPU and the layouts per drawn frame are measured over a
// long answer (cpu.ts), held to a frame's share.
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { cpuDuring, metrics } from './cpu'
import { makeUser, password, sendChat, shot, signIn, signedIn, unique } from './helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stream runs with the stand-in model (E2E_COPILOT_STANDIN=1)')

// What a frame recorder in the page found: frames seen, the faults (with
// the frame's text), the drawn text's length per frame, the animation
// each new block or row had, and the most rows a table showed.
type Record = { frames: number; faults: string[]; lengths: number[]; fades: string[]; rows: number }

// record starts reading every frame of the answer being written inside
// scope (a CSS selector), until stopped by stopRecord.
async function record(page: Page, scope: string) {
  await page.evaluate((scope) => {
    const w = window as unknown as { cpRec: Record & { stop?: boolean } }
    const rec: Record & { stop?: boolean } = { frames: 0, faults: [], lengths: [], fades: [], rows: 0 }
    w.cpRec = rec
    // Visible words: text outside code, formulas and their raw stand-ins.
    const words = (el: Element) => {
      const out: string[] = []
      const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
      for (let n = walk.nextNode(); n; n = walk.nextNode()) {
        if (n.parentElement?.closest('code, pre, math, .cp-math')) continue
        out.push(n.nodeValue ?? '')
      }
      return out
    }
    const raw = [/\*\*/, /__/, /^\s*\|/, /\|\s*-{2,}/, /```/, /~~~/, /\$\$/, /\]\(/, /\[\^/]
    const obs = new MutationObserver((ms) => {
      for (const m of ms) for (const n of m.addedNodes) {
        if (!(n instanceof HTMLElement) || !n.closest('.cp-md-live')) continue
        const items = [n, ...n.querySelectorAll('tr, li')].filter((e) => e.matches('.cp-md-live > *, .cp-md-live tr, .cp-md-live li'))
        for (const e of items) rec.fades.push(getComputedStyle(e).animationName)
      }
    })
    obs.observe(document.body, { childList: true, subtree: true })
    const tick = () => {
      if (rec.stop) { obs.disconnect(); return }
      const live = document.querySelector(`${scope} .cp-md-live`)
      if (live) {
        rec.frames++
        const text = words(live)
        for (const t of text) for (const r of raw) if (r.test(t)) rec.faults.push(`${r} in ${JSON.stringify(t)}`)
        for (const table of live.querySelectorAll('table')) {
          const body = table.querySelectorAll('tbody tr').length
          if (body === 0) rec.faults.push('a table without a body row')
          rec.rows = Math.max(rec.rows, body)
        }
        rec.lengths.push((live.textContent ?? '').length)
      }
      requestAnimationFrame(tick)
    }
    requestAnimationFrame(tick)
  }, scope)
}

async function stopRecord(page: Page): Promise<Record> {
  return page.evaluate(() => {
    const w = window as unknown as { cpRec: Record & { stop?: boolean } }
    w.cpRec.stop = true
    return w.cpRec
  })
}

// stream asks for the streamed answer in a composer and reads it frame by
// frame, saving screenshots mid-stream; it resolves once the answer is
// done.
async function stream(page: Page, info: TestInfo, where: Locator, scope: string, name: string): Promise<Record> {
  await where.getByRole('textbox', { name: 'Ask the Copilot' }).fill('Give me a streamed markdown answer')
  await record(page, scope)
  await sendChat(page, where.locator('.cp-composer'))
  // Mid-stream frames, as they are (no waiting for the page to settle,
  // which outlasts the answer): when the table has a row, then the code,
  // then a formula, each taken only if the answer is still being written
  // (a busy machine may deliver the rest in one go).
  const done = where.locator('.cp-answer-tools')
  for (const [n, sel] of [['1-table-row', 'tbody tr'], ['2-code', '.cp-code'], ['3-maths', '.cp-math-block, .cp-math']]) {
    const live = page.locator(`${scope} .cp-md-live`).locator(sel).first()
    await expect(live.or(done.first())).toBeVisible({ timeout: 30_000 })
    if (await live.isVisible()) await page.screenshot({ path: `screenshots/${info.project.name}/${name}-${n}.png` })
  }
  await expect(done.last()).toBeVisible({ timeout: 30_000 })
  const rec = await stopRecord(page)
  await shot(page, info, `${name}-4-done`)
  return rec
}

// checked holds a recording to the rules above.
function checked(rec: Record, tag: string, motion: boolean) {
  console.log(`${tag} ${rec.frames} frames read; table rows seen ${rec.rows}; fades ${new Set(rec.fades).size ? [...new Set(rec.fades)].join(',') : 'none'} on ${rec.fades.length} new blocks`)
  expect(rec.faults.slice(0, 5), 'raw syntax or a half table on screen').toEqual([])
  expect(rec.frames, 'frames read while the answer was written').toBeGreaterThan(20)
  const shrank = rec.lengths.findIndex((n, i) => i > 0 && n < rec.lengths[i - 1])
  expect(shrank, 'the drawn text shrank').toBe(-1)
  expect(rec.rows, 'the table grew to its four rows').toBe(4)
  expect(rec.fades.length, 'new blocks were seen').toBeGreaterThan(5)
  for (const f of rec.fades) expect(f).toBe(motion ? 'cp-in' : 'none')
}

// finished checks the settled answer is whole.
async function finished(answer: Locator) {
  await expect(answer.locator('.cp-md tbody tr')).toHaveCount(4)
  await expect(answer.locator('.cp-code figcaption')).toContainText('go')
  await expect(answer.locator('.cp-md > ul li')).toHaveCount(6)
  await expect(answer.locator('.cp-md a[href="https://example.org/formulary"]')).toBeVisible()
  await expect(answer.locator('.cp-md .cp-md-live')).toHaveCount(0)
  // No stars left in the text (the code block shows its own on purpose).
  await expect(answer.locator('.cp-md p, .cp-md li, .cp-md h2, .cp-md td').filter({ hasText: '**' })).toHaveCount(0)
}

test('copilot stream: no raw syntax while written, rows one by one, fades, full screen and panel', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const tag = `[${info.project.name}]`
  const name = unique(info, 'cs')
  await makeUser(baseURL!, name, { displayName: 'Wren Stream' })
  await signIn(page, name, password)
  await signedIn(page)

  // The full screen.
  await page.goto('/copilot')
  const main = page.locator('.cp-main')
  await expect(main.getByRole('textbox', { name: 'Ask the Copilot' })).toBeVisible()
  const screen = await stream(page, info, main, '.cp-main', 'cs-screen')
  checked(screen, `${tag} full screen:`, true)
  await finished(main.locator('.cp-turn').last())

  // The panel, beside Files.
  await page.goto('/files/all')
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  const panel = page.getByRole('complementary', { name: 'Copilot' })
  await expect(panel.getByRole('textbox', { name: 'Ask the Copilot' })).toBeVisible()
  const side = await stream(page, info, panel, 'aside[aria-label="Copilot"]', 'cs-panel')
  checked(side, `${tag} panel:`, true)
  await finished(panel.locator('.cp-turn').last())

  // Less motion asked for: the same answer, no fade.
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.goto('/copilot')
  await expect(main.getByRole('textbox', { name: 'Ask the Copilot' })).toBeVisible()
  await main.getByRole('textbox', { name: 'Ask the Copilot' }).fill('Give me a streamed markdown answer')
  await record(page, '.cp-main')
  await sendChat(page, main.locator('.cp-composer'))
  await expect(main.locator('.cp-answer-tools').last()).toBeVisible({ timeout: 30_000 })
  checked(await stopRecord(page), `${tag} reduced motion:`, false)
  await page.emulateMedia({ reducedMotion: 'no-preference' })
})

// The cost of drawing a long answer as it is written: main-thread CPU and
// layouts per drawn frame, from Chromium's trace and counters (the same
// whatever the load: cpu.ts). The figures are printed for
// docs/performance.md and held to a share of a frame.
test('copilot stream: CPU and layouts per frame on a long answer', async ({ page, baseURL, browser, browserName }, info) => {
  test.skip(browserName !== 'chromium' || info.project.name !== 'desktop', 'measured once, in desktop Chromium')
  test.setTimeout(300_000)
  const name = unique(info, 'cf')
  await makeUser(baseURL!, name, { displayName: 'Wren Frames' })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/copilot')
  const main = page.locator('.cp-main')
  const box = main.getByRole('textbox', { name: 'Ask the Copilot' })
  const cdp = await page.context().newCDPSession(page)
  const results: string[] = []
  // A long answer: 400 words, ten seconds at the stand-in's pace.
  for (const ask of ['Tell me at length']) {
    await expect(box).toBeEnabled()
    await box.fill(ask)
    // Frames in which the answer changed on screen, counted in the page.
    await page.evaluate(() => {
      const w = window as unknown as { cpDrawn: number; cpStop: boolean }
      w.cpDrawn = 0
      w.cpStop = false
      let last = ''
      const tick = () => {
        if (w.cpStop) return
        const el = [...document.querySelectorAll('.cp-main .cp-answer .cp-md')].at(-1)
        const t = el?.textContent ?? ''
        if (t !== last) { w.cpDrawn++; last = t }
        requestAnimationFrame(tick)
      }
      requestAnimationFrame(tick)
    })
    const before = await metrics(cdp)
    const work = await cpuDuring(browser, page, async () => {
      await sendChat(page, main.locator('.cp-composer'))
      await expect(main.locator('.cp-answer-tools').last()).toBeVisible({ timeout: 60_000 })
    })
    const after = await metrics(cdp)
    const drawn = await page.evaluate(() => { const w = window as unknown as { cpDrawn: number; cpStop: boolean }; w.cpStop = true; return w.cpDrawn })
    const perFrame = work.cpu / drawn
    const layouts = (after.LayoutCount - before.LayoutCount) / drawn
    const styles = (after.RecalcStyleCount - before.RecalcStyleCount) / drawn
    results.push(`${ask}: ${drawn} frames drawn, main-thread CPU ${work.cpu.toFixed(0)} ms (${perFrame.toFixed(2)} ms a frame), layouts ${layouts.toFixed(2)} and style recalculations ${styles.toFixed(2)} a frame`)
    console.log(`[desktop] ${results.at(-1)}`)
    // A frame's share: the drawing of a word leaves most of the frame free.
    expect(perFrame, `${ask}: main-thread CPU per drawn frame (ms)`).toBeLessThan(8)
    // No layout thrash: about one layout a frame (the thread follows the
    // answer by reading its height once), never several.
    expect(layouts, `${ask}: layouts per drawn frame`).toBeLessThan(2.5)
  }
})
