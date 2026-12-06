// Mail with three mailboxes, measured (docs/performance.md, "Mail:
// mailboxes"): opening Mail on the combined inbox, switching from All
// mailboxes to one mailbox and back, and scrolling the combined list,
// in the browser's own clock. The same file ran on the sidebar before
// the Mailboxes list (one block of folders per mailbox) for the figures
// it is compared with, so it finds the buttons of either layout.
// Desktop only; Dovecot (MAIL_TEST_DOVECOT=1).
import { expect, test, type Page } from '@playwright/test'
import { isPhone, makeUser, password, signIn, signedIn, unique } from './helpers'
import { connectDovecot, message, openMail, row, smtpDeliver } from './mail'

const PER_BOX = 60
const ROUNDS = 7

const median = (xs: number[]) => [...xs].sort((x, y) => x - y)[Math.floor(xs.length / 2)]

/**
 * Click a sidebar entry and time, in the page, until the list holds every
 * subject in `want` and none in `gone` (the frame after it does).
 * `target`: 'all' for the combined inbox, else a mailbox's address.
 */
function timedSwitch(page: Page, target: string, want: string[], gone: string[]) {
  return page.evaluate(({ target, want, gone }) => new Promise<number>((resolve, reject) => {
    const q = (s: string) => document.querySelector<HTMLElement>(s)
    const buttons = [...document.querySelectorAll<HTMLElement>('nav[aria-label="Folders"] button.nav-item')]
    const el = target === 'all'
      ? buttons.find((b) => /^(All mailboxes|All inboxes)/.test(b.textContent?.trim() ?? ''))
      // The old sidebar: the mailbox's block, its Inbox; the new: the mailbox's row.
      : q(`[data-account="${target}"] .mail-folders .nav-item`) ?? q(`[data-account="${target}"] .nav-item`)
    if (!el) return reject(new Error(`no button for ${target}`))
    const has = (t: string) => [...document.querySelectorAll('[role="option"]')].some((o) => o.textContent?.includes(t))
    const t0 = performance.now()
    el.click()
    const check = () => {
      if (want.every(has) && !gone.some(has)) requestAnimationFrame(() => resolve(performance.now() - t0))
      else if (performance.now() - t0 > 20_000) reject(new Error('timed out'))
      else requestAnimationFrame(check)
    }
    requestAnimationFrame(check)
  }), { target, want, gone })
}

/** Scroll the conversation list by 60 px a frame for 150 frames; the frames' lengths. */
function scrollFrames(page: Page) {
  return page.evaluate(() => new Promise<number[]>((resolve) => {
    const el = document.querySelector<HTMLElement>('.mail-list-scroll')!
    el.scrollTop = 0
    const frames: number[] = []
    let last = performance.now()
    const step = (now: number) => {
      frames.push(now - last)
      last = now
      el.scrollTop += 60
      if (frames.length < 150) requestAnimationFrame(step)
      else resolve(frames.slice(1))
    }
    requestAnimationFrame((now) => { last = now; requestAnimationFrame(step) })
  }))
}

test('three mailboxes: combined inbox open, switching, scrolling', async ({ page, baseURL, browserName }, info) => {
  test.skip(isPhone(info), 'measured at desktop size')
  test.setTimeout(240_000)
  const who = unique(info, 'spd')
  await makeUser(baseURL!, who, { displayName: 'Speed Boxes' })
  const addresses = ['a', 'b', 'c'].map((x) => `${who}-${x}@dovecot.test`)
  await connectDovecot(baseURL!, who, password, addresses)
  const mark = unique(info, 's')
  // The mailboxes' mail interleaved, then, a second later (arrival times
  // are to the second), one newest message each, at the top of every list.
  const mail = (to: string, subject: string) => ({ to, from: 'sender@example.org', raw: message({ from: 'sender@example.org', to, subject, text: subject }) })
  await smtpDeliver(Array.from({ length: PER_BOX }, (_, n) => addresses.map((to, i) => mail(to, `Speed ${'ABC'[i]} ${n} ${mark}`))).flat())
  await page.waitForTimeout(1100)
  await smtpDeliver(addresses.map((to, i) => mail(to, `Top ${'ABC'[i]} ${mark}`)))
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  const newest = (x: string) => `Top ${x} ${mark}`
  await expect(row(page, newest('C'))).toBeVisible({ timeout: 60_000 })

  // Opening Mail on the combined inbox (the page brings it): until usable.
  // The server's part (the page with the three inboxes in it, read from
  // the mail servers) and the browser's (from the page's last byte to
  // usable) apart: the first swings with the machine's load.
  const opens: number[] = []
  const server: number[] = []
  const browser: number[] = []
  for (let i = 0; i < 5; i++) {
    await page.reload()
    await expect(row(page, newest('A'))).toBeVisible({ timeout: 30_000 })
    const t = await page.evaluate(() => {
      const nav = performance.getEntriesByType('navigation')[0] as PerformanceNavigationTiming
      return { usable: performance.getEntriesByName('hearth-usable')[0]?.startTime ?? -1, first: nav.responseStart - nav.requestStart, end: nav.responseEnd }
    })
    opens.push(t.usable)
    server.push(t.first)
    browser.push(t.usable - t.end)
  }

  // Switching: All -> one mailbox (B) -> All, each to its first frame
  // with the right rows. Wall time swings with the machine's load, so the
  // page's main-thread CPU time for each switch (Chromium's ThreadTime)
  // is taken too, and the sidebar's size in elements. The CPU time comes
  // through a DevTools session, which only Chromium has: other engines
  // report the switches on the clock alone.
  const cdp = browserName === 'chromium' ? await page.context().newCDPSession(page) : null
  await cdp?.send('Performance.enable')
  const cpu = async () => cdp ? ((await cdp.send('Performance.getMetrics')).metrics.find((m) => m.name === 'ThreadTime')?.value ?? 0) * 1000 : NaN
  const toOne: number[] = []
  const toAll: number[] = []
  const cpuOne: number[] = []
  const cpuAll: number[] = []
  for (let i = 0; i < ROUNDS; i++) {
    let c = await cpu()
    toOne.push(await timedSwitch(page, addresses[1], [newest('B')], [newest('A'), newest('C')]))
    cpuOne.push(await cpu() - c)
    c = await cpu()
    toAll.push(await timedSwitch(page, 'all', [newest('A'), newest('B'), newest('C')], []))
    cpuAll.push(await cpu() - c)
  }
  const navElements = await page.locator('nav[aria-label="Folders"] *').count()

  // Scrolling the combined list (the next pages load as it goes).
  const runs: { mean: number, p95: number, long: number }[] = []
  for (let i = 0; i < 3; i++) {
    const f = await scrollFrames(page)
    const sorted = [...f].sort((x, y) => x - y)
    runs.push({ mean: f.reduce((s, x) => s + x, 0) / f.length, p95: sorted[Math.floor(f.length * 0.95)], long: f.filter((x) => x > 50).length })
  }
  const r = (x: number) => Math.round(x * 10) / 10
  console.log(`mail-mailboxes-speed (${info.project.name}): open combined inbox usable median ${r(median(opens))} ms [${opens.map(r).join(', ')}] ` +
    `(server to first byte median ${r(median(server))} ms, browser from last byte median ${r(median(browser))} ms [${browser.map(r).join(', ')}]); ` +
    `switch to one mailbox median ${r(median(toOne))} ms [${toOne.map(r).join(', ')}]${cdp ? `, CPU ${r(median(cpuOne))} ms` : ''}; back to All median ${r(median(toAll))} ms [${toAll.map(r).join(', ')}]${cdp ? `, CPU ${r(median(cpuAll))} ms` : ''}; ` +
    `sidebar ${navElements} elements; ` +
    `scroll frames mean ${runs.map((x) => r(x.mean)).join('/')} ms, p95 ${runs.map((x) => r(x.p95)).join('/')} ms, frames over 50 ms ${runs.map((x) => x.long).join('/')}`)
})
