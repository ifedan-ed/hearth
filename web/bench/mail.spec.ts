// Three mail apps: the reference server's Tidings and Mail, and Hearth's
// mail on the same mailbox (scripts/bench/README.md, "Mail"). For each:
// time to a usable inbox (the first list row visible), cold (a new browser
// profile) and warm (median of RUNS page loads, as Tidings' own
// e2e/perf.spec.ts), the requests and bytes a load takes, and the time
// from clicking a row until the message's text shows in the reader, for
// the newest message and one five days old.
//
// Env: REF_URL, REF_USER, REF_PASS (Tidings and the Mail app), HEARTH_URL,
// HEARTH_USER, HEARTH_PASS (Hearth; skipped when unset), BENCH_OUT (a
// JSON-lines file the results are appended to), BENCH_RUNS (default 7).
import { appendFileSync } from 'node:fs'
import { test, type Browser, type Page } from '@playwright/test'

const RUNS = Number(process.env.BENCH_RUNS ?? 7)
// After the screen is usable, what still loads in this window counts too
// (pictures, the rest of the app); long-lived streams never end, so
// "network idle" cannot be the end.
const SETTLE_MS = 2000

type App = {
  who: string
  path: string
  // A list row; the first visible one makes the inbox usable.
  row: string
  // In the page: does the reader show this text?
  readerHas: (t: string) => boolean
}

const tidings: App = {
  who: 'tidings', path: '/apps/tidings/', row: '.tg-row',
  readerHas: (t) => [...document.querySelectorAll<HTMLIFrameElement>('.tg-frame__iframe')].some((f) => (f.contentDocument?.body?.innerText ?? '').includes(t)),
}
const refMail: App = {
  who: 'reference-mail', path: '/apps/mail/', row: '.list-item--multiline',
  readerHas: (t) => {
    const box = document.querySelector<HTMLElement>('#message-container')
    if (!box) return false
    if (box.innerText.includes(t)) return true
    return [...box.querySelectorAll('iframe')].some((f) => (f.contentDocument?.body?.innerText ?? '').includes(t))
  },
}
// Hearth: a list row (web/src/screens/mail/MessageList.tsx), and the
// reading frame (the body is written into an iframe of /mail-frame).
const HEARTH_ROW = '.mail-row'
const hearth: App = {
  who: 'hearth', path: '/mail', row: HEARTH_ROW,
  readerHas: (t) => [...document.querySelectorAll<HTMLIFrameElement>('iframe[src^="/mail-frame"]')].some((f) => (f.contentDocument?.body?.innerText ?? '').includes(t)),
}

type Load = { usableMs: number; requests: number; bytes: number; jsBytes: number }

const median = (xs: number[]) => [...xs].sort((a, b) => a - b)[Math.floor(xs.length / 2)]

function record(who: string, project: string, kind: string, r: Record<string, number>) {
  const line = JSON.stringify({ who, project, what: 'mail', kind, ...r })
  console.log(line)
  if (process.env.BENCH_OUT) appendFileSync(process.env.BENCH_OUT, line + '\n')
}

// load opens the app in page and times it to the first visible row,
// counting what came over the wire (compressed) until SETTLE_MS later.
async function load(page: Page, url: string, row: string): Promise<Load> {
  let requests = 0
  let bytes = 0
  let jsBytes = 0
  const done = async (req: import('@playwright/test').Request) => {
    const sizes = await req.sizes().catch(() => null)
    if (!sizes) return
    requests++
    const body = Math.max(0, sizes.responseBodySize)
    bytes += body + Math.max(0, sizes.responseHeadersSize)
    if (req.resourceType() === 'script') jsBytes += body
  }
  page.on('requestfinished', done)
  await page.goto(url, { waitUntil: 'commit' })
  const usableMs = await page.waitForFunction((sel: string) => {
    // Some lists keep hidden rows (the reference Mail app's priority sections):
    // the first visible one counts.
    const el = [...document.querySelectorAll<HTMLElement>(sel)].find((e) => e.offsetParent !== null)
    return el ? performance.now() : false
  }, row, { timeout: 60_000, polling: 16 }).then((h) => h.jsonValue() as Promise<number>)
  await page.waitForTimeout(SETTLE_MS)
  page.off('requestfinished', done)
  return { usableMs: Math.round(usableMs), requests, bytes, jsBytes }
}

// open clicks the row with subject and times until text shows in the
// reader.
async function open(page: Page, app: App, subject: string, text: string): Promise<number> {
  const row = page.locator(`${app.row}:visible`, { hasText: subject }).first()
  // A list may redraw its rows once more after loading (Tidings swaps the
  // page's preloaded rows for fresh ones): find the row again until it
  // holds still, then start the clock.
  for (let i = 0; ; i++) {
    try {
      await row.scrollIntoViewIfNeeded({ timeout: 5_000 })
      await row.click({ trial: true, timeout: 5_000 })
      break
    } catch (e) {
      if (i >= 5) throw e
    }
  }
  const start = await page.evaluate(() => performance.now())
  await row.click()
  // The check is the app's own function, handed over as a function (the
  // pages' CSP forbids evaluating strings); the clock is read in the page
  // right after it holds, a round trip of a millisecond or two, the same
  // for every app.
  await page.waitForFunction(app.readerHas, text, { timeout: 30_000, polling: 16 })
  const end = await page.evaluate(() => performance.now())
  return Math.round(end - start)
}

// The two messages scripts/bench/mailbox.py puts in every run's mailbox.
const TOP = { subject: 'Your booking LOS-LHR is confirmed', text: 'Flight SW 412 departs Lagos' }
const DEEPER = { subject: 'Report cards for Year 4', text: 'Tobi did very well' }

// run measures one app, signed in through signIn.
async function run(browser: Browser, project: string, base: string, app: App, signIn: (p: Page) => Promise<void>, use: object) {
  const first = await browser.newContext(use)
  const p0 = await first.newPage()
  await signIn(p0)
  // One untimed load, so the server side is warm (caches, first sync).
  await load(p0, base + app.path, app.row)
  const state = await first.storageState()
  await first.close()

  const ctx = await browser.newContext({ ...use, storageState: state })
  const cold = await ctx.newPage()
  record(app.who, project, 'cold', { ...(await load(cold, base + app.path, app.row)) })
  await cold.close()
  const warm: Load[] = []
  const top: number[] = []
  const deeper: number[] = []
  for (let i = 0; i < RUNS; i++) {
    // A fresh tab per run, as when someone opens mail.
    const page = await ctx.newPage()
    warm.push(await load(page, base + app.path, app.row))
    if (project === 'desktop') {
      // Phone layouts open the message over the list; desktop alone is
      // compared for opening.
      top.push(await open(page, app, TOP.subject, TOP.text))
      deeper.push(await open(page, app, DEEPER.subject, DEEPER.text))
    }
    await page.close()
  }
  record(app.who, project, 'warm', {
    usableMs: median(warm.map((w) => w.usableMs)), requests: median(warm.map((w) => w.requests)),
    bytes: median(warm.map((w) => w.bytes)), jsBytes: median(warm.map((w) => w.jsBytes)),
    ...(top.length ? { openTopMs: median(top), openDeeperMs: median(deeper) } : {}),
  })
  await ctx.close()
}

async function refSignIn(p: Page) {
  const base = process.env.REF_URL!
  await p.goto(base + '/login')
  await p.locator('#user').fill(process.env.REF_USER!)
  await p.locator('#password').fill(process.env.REF_PASS!)
  await p.locator('button[type=submit]').click()
  await p.waitForURL(/apps\//, { timeout: 60_000 })
}

test.describe.configure({ timeout: 15 * 60_000 })

test('Tidings', async ({ browser }, info) => {
  test.skip(!process.env.REF_URL, 'REF_URL not set')
  await run(browser, info.project.name, process.env.REF_URL!, tidings, refSignIn, info.project.use)
})

test('Reference Mail', async ({ browser }, info) => {
  test.skip(!process.env.REF_URL, 'REF_URL not set')
  await run(browser, info.project.name, process.env.REF_URL!, refMail, refSignIn, info.project.use)
})

test('Hearth Mail', async ({ browser }, info) => {
  test.skip(!process.env.HEARTH_URL || !HEARTH_ROW, 'HEARTH_URL not set, or the row selector not filled in')
  const base = process.env.HEARTH_URL!
  await run(browser, info.project.name, base, hearth, async (p) => {
    await p.goto(base + '/')
    await p.getByLabel('Username or email').fill(process.env.HEARTH_USER!)
    await p.getByLabel('Password', { exact: true }).fill(process.env.HEARTH_PASS!)
    await p.getByRole('button', { name: 'Sign in', exact: true }).click()
    // Hearth signs in on / itself (no /login page), so the address says
    // nothing: the signed-in home screen does.
    await p.getByRole('heading', { name: 'Home' }).waitFor({ timeout: 60_000 })
  }, info.project.use)
})
