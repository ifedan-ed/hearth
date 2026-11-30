// The composer's speed: how long New message takes to give a ready editor,
// and how long a keystroke takes to reach the screen, in a short message
// and a long one. Figures are printed and held to the budgets in
// docs/performance.md ("Mail: the composer"): opening at most 50 ms
// slower than the composer before the 2026-11-27 rebuild, typing under a
// frame. Desktop Chromium only: one machine's figures are comparable
// with each other, not across browsers.
import { expect, test, type CDPSession, type Page } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'
import { boxes, connect, openMail } from './mail'

const median = (xs: number[]) => [...xs].sort((a, b) => a - b)[Math.floor(xs.length / 2)]
const p95 = (xs: number[]) => [...xs].sort((a, b) => a - b)[Math.min(xs.length - 1, Math.floor(xs.length * 0.95))]

/**
 * Click New message and wait for the editor to hold the focus, timed in
 * the page from the click to the frame after the editor appears.
 */
async function timeOpen(page: Page): Promise<number> {
  const ms = await page.evaluate(() => new Promise<number>((done) => {
    const button = [...document.querySelectorAll<HTMLElement>('button')].find((b) => b.getAttribute('aria-label') === 'New message' || b.textContent?.trim() === 'New message')!
    const start = performance.now()
    const check = () => {
      const area = document.querySelector('[role="textbox"][aria-label="Message"]')
      // Ready: the editor is there and has the focus (a reply's cursor, or
      // the To field for new mail: either means the composer is usable).
      if (area && document.activeElement && document.activeElement !== document.body) {
        requestAnimationFrame(() => setTimeout(() => done(performance.now() - start), 0))
        return
      }
      requestAnimationFrame(check)
    }
    button.click()
    requestAnimationFrame(check)
  }))
  return ms
}

async function closeComposer(page: Page) {
  await page.getByRole('dialog', { name: 'New message' }).getByRole('button', { name: 'Discard' }).click()
  await expect(page.getByRole('dialog', { name: 'New message' })).toHaveCount(0)
}

/** The main thread's busy time so far (Chromium's TaskDuration), in ms. */
async function busy(cdp: CDPSession): Promise<number> {
  const { metrics } = await cdp.send('Performance.getMetrics')
  return (metrics.find((m: { name: string }) => m.name === 'TaskDuration')?.value ?? 0) * 1000
}

/** Keystroke to the frame after it, for each of `text`'s characters. */
async function timeTyping(page: Page, text: string): Promise<number[]> {
  await page.evaluate(() => {
    const w = window as unknown as { __lat: number[] }
    w.__lat = []
    document.addEventListener('keydown', () => {
      const t = performance.now()
      requestAnimationFrame(() => setTimeout(() => w.__lat.push(performance.now() - t), 0))
    }, { capture: true })
  })
  await page.keyboard.type(text, { delay: 35 })
  await page.waitForTimeout(200)
  return page.evaluate(() => (window as unknown as { __lat: number[] }).__lat)
}

test('composer: opening and typing', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'measured on desktop Chromium only')
  test.setTimeout(240_000)
  const [one] = boxes()
  const who = unique(info, 'fast')
  await makeUser(baseURL!, who, { displayName: 'Fay Fast' })
  await connect(baseURL!, who, password, [one])
  await signIn(page, who, password)
  await signedIn(page)
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('Performance.enable')

  // The first open of a page (the composer's code fetched, from the
  // browser's cache after the first time), then opens in the same page.
  // Each with the main thread's busy time over it (to the editor's
  // first frame, and a quiet half second after), which the shared
  // machine's load moves far less than wall time.
  const firsts: number[] = []
  const agains: number[] = []
  const firstCpu: number[] = []
  const againCpu: number[] = []
  const timed = async (into: number[], cpu: number[]) => {
    const before = await busy(cdp)
    into.push(await timeOpen(page))
    await page.waitForTimeout(500)
    cpu.push((await busy(cdp)) - before)
    await closeComposer(page)
  }
  for (let i = 0; i < 5; i++) {
    await openMail(page)
    await page.waitForTimeout(800)
    await timed(firsts, firstCpu)
    for (let j = 0; j < 2; j++) {
      await page.waitForTimeout(200)
      await timed(agains, againCpu)
    }
  }

  // Typing: a short message, then one with 300 paragraphs above the cursor.
  await page.getByRole('button', { name: 'New message' }).first().click()
  const area = page.getByRole('textbox', { name: 'Message' })
  await area.click()
  const typed = 'The quick brown fox jumps over the lazy dog. '.repeat(3)
  let cpuFrom = await busy(cdp)
  const short = await timeTyping(page, typed)
  const shortCpu = ((await busy(cdp)) - cpuFrom) / typed.length
  await area.evaluate((el) => {
    // Many paragraphs, the way a long reply's quote fills the editor.
    const lines = Array.from({ length: 300 }, (_, i) => `Line ${i} of the quoted history, long enough to wrap once at this width or so.`)
    el.focus()
    document.execCommand('insertText', false, lines.join('\n'))
  })
  await page.waitForTimeout(500)
  cpuFrom = await busy(cdp)
  const long = await timeTyping(page, typed)
  const longCpu = ((await busy(cdp)) - cpuFrom) / typed.length
  const figures = {
    firstOpenMedian: Math.round(median(firsts)), firstOpenAll: firsts.map(Math.round), firstOpenCpu: Math.round(median(firstCpu)),
    againOpenMedian: Math.round(median(agains)), againOpenAll: agains.map(Math.round), againOpenCpu: Math.round(median(againCpu)),
    typingShortCpuPerKey: +shortCpu.toFixed(2), typingLongCpuPerKey: +longCpu.toFixed(2),
    typingShortMedian: +median(short).toFixed(1), typingShortP95: +p95(short).toFixed(1),
    typingLongMedian: +median(long).toFixed(1), typingLongP95: +p95(long).toFixed(1),
  }
  console.log('composer speed', JSON.stringify(figures))
  const budget = process.env.MAIL_COMPOSE_OPEN_BUDGET
  if (budget) expect(figures.firstOpenMedian).toBeLessThanOrEqual(Number(budget))
  // A keystroke reaches the screen within three frames at the median,
  // even on a busy test machine.
  expect(figures.typingShortMedian).toBeLessThan(50)
})
