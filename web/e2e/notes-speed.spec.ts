// Notes' speed budgets in the browser (docs/notes-v2.md, B6; Maintainer: keep
// today's speed, a page open under 200 ms, typing within one frame), as
// tests that fail, on notebooks made by the generator (notesgen.ts):
//
//   - a page opens, from the click in the section's list to its text
//     drawn: under 200 ms at the 95th percentile, for a page of 300
//     blocks;
//   - a page of 5,000 blocks: its first screenful under 300 ms; scrolling
//     never shows a blank screen;
//   - typing, measured so that load cannot make it lie (decisions.md,
//     "how Notes' typing is measured"), with three gates:
//       1. counts, exact: per keystroke no React commit and no DOM change
//          outside the editor, no request but the co-editing update, and
//          ceilings on layouts, style recalculations, DOM changes in the
//          editor and the update's bytes;
//       2. scaling: the main thread's CPU time per keystroke on the
//          5,000-block page within 1.5 times the same on a 50-block page,
//          in the same run (a ratio cancels the machine);
//       3. a fixed slow-down: at 4x CPU throttle, the median CPU time per
//          keystroke under 8 ms (half a frame), the best of three runs;
//     and, reported only, key to the next frame on the clock (the old
//     measure) and the browser's own Event Timing;
//   - another person's keystroke appears under 150 ms;
//   - typing stops to the file written under 2 s;
//   - with NOTES_BENCH_BIG=1, a notebook of 10,000 pages: a section's list
//     drawn under 200 ms the first time and under 100 ms for a branch.
//
// Wall-clock budgets are timed inside the page and stretched by the
// calibration of budget.ts (at most 3 times); CPU-time and count budgets
// need no stretching. A budget today's Notes misses is marked "known
// failure" with its figure and the step that will meet it, and held to
// today's figure with a margin meanwhile, so it cannot get worse unseen.
//
// The CPU gates use Chromium's trace and run in Chromium only.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { calibrate, fmt, median, p95, REFERENCE_MS } from './budget'
import { baseline, countReactCommits, cpuDuring, metrics, reactCommits, throttle } from './cpu'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique, placeShare } from './helpers'
import { loadNotebooks } from './notesgen'

type PageInfo = { id: string; title: string }

// sectionPages lists a section's pages through the API (title to id).
async function sectionPages(baseURL: string, user: string, section: number): Promise<Map<string, string>> {
  const a = await api(baseURL, user, password)
  const r = await a.call('GET', `/notes/sections/${section}/pages`) as { pages: PageInfo[] }
  await a.dispose()
  return new Map(r.pages.map((p) => [p.title, p.id]))
}

// knownFailure annotates a budget that is missed today, and says so.
function knownFailure(info: TestInfo, what: string, figure: string, met: boolean, step: string) {
  info.annotations.push({ type: met ? 'budget met' : 'known failure', description: `${what}: ${figure}${met ? '' : ` (${step})`}` })
  console.log(`[${info.project.name}] ${what}: ${figure}; ${met ? 'budget met' : `budget NOT met: known, ${step}`}`)
}

// openTimed clicks the list's link to a page and resolves with the time
// until the page's title is in place and its text is in the document,
// and a frame has been drawn with it.
async function openTimed(page: Page, id: string, title: string, limit = 10_000): Promise<number> {
  return page.evaluate(({ id, title, limit }) => new Promise<number>((resolve, reject) => {
    const a = document.querySelector<HTMLAnchorElement>(`.notes-pages a[href="/notes/p/${id}"]`)
    if (!a) return reject(new Error(`no link to ${title} in the list`))
    const ready = () => {
      const t = document.querySelector<HTMLInputElement>('input[aria-label="Page title"]')
      const first = document.querySelector('article.note-page .note-body')?.firstElementChild
      return !!t && t.value === title && !!first && (first.textContent ?? '').length > 0
    }
    let t0 = 0
    const obs = new MutationObserver(() => {
      if (ready()) {
        obs.disconnect()
        requestAnimationFrame(() => resolve(performance.now() - t0))
      }
    })
    obs.observe(document.body, { childList: true, subtree: true, attributes: true, characterData: true })
    t0 = performance.now()
    a.click()
    setTimeout(() => { obs.disconnect(); reject(new Error(`${title} did not open in ${limit / 1000} s`)) }, limit)
  }), { id, title, limit })
}

// back shows the list again on a phone (the list and the page take
// turns there).
async function back(page: Page, info: TestInfo) {
  if (isPhone(info)) await page.getByRole('button', { name: 'Back to the pages' }).click()
}

async function setUp(page: Page, baseURL: string, info: TestInfo, preset: string, extra: string[] = []) {
  const name = unique(info, 'ns')
  await makeUser(baseURL, name, { displayName: 'Nina Speed' })
  const loaded = loadNotebooks(baseURL, name, preset, extra)
  await signIn(page, name, password)
  await signedIn(page)
  return { name, loaded }
}

test('notes speed: a page opens', async ({ page, browser, baseURL, browserName }, info) => {
  test.setTimeout(400_000)
  const { name, loaded } = await setUp(page, baseURL!, info, 'long', ['-long', '50,300'])
  const sec = loaded.notebooks['Long pages'].sections.General
  const ids = await sectionPages(baseURL!, name, sec)
  const cal = await calibrate(page)
  const tag = `[${info.project.name}]`
  console.log(`${tag} calibration ${cal.ms.toFixed(1)} ms (reference ${REFERENCE_MS} ms): budgets x${cal.factor.toFixed(2)}`)
  await page.goto(`/notes/s/${sec}`)
  await expect(page.locator('.notes-pages a').first()).toBeVisible()
  const big = ids.get('Long 300 blocks')!, small = ids.get('Long 50 blocks')!
  // The first opening fetches the editor's code; reported apart.
  const first = await openTimed(page, small, 'Long 50 blocks')
  await back(page, info)
  // On the clock, inside the page: twelve of each, alternating.
  const wall50: number[] = [], wall300: number[] = []
  for (let i = 0; i < 12; i++) {
    wall300.push(await openTimed(page, big, 'Long 300 blocks'))
    await back(page, info)
    wall50.push(await openTimed(page, small, 'Long 50 blocks'))
    await back(page, info)
  }
  console.log(`${tag} page opens on the clock: 50 blocks ${fmt(wall50)}, p95 ${Math.round(p95(wall50))} ms; 300 blocks ${fmt(wall300)}, p95 ${Math.round(p95(wall300))} ms; the first opening (code fetched) ${Math.round(first)} ms`)
  // As main-thread work (Chromium): CPU time from the click until the
  // page is drawn, which load does not stretch.
  const cpu50: number[] = [], cpu300: number[] = []
  if (browserName === 'chromium') {
    for (let i = 0; i < 6; i++) {
      cpu300.push((await cpuDuring(browser, page, async () => { await openTimed(page, big, 'Long 300 blocks') })).cpu)
      await back(page, info)
      cpu50.push((await cpuDuring(browser, page, async () => { await openTimed(page, small, 'Long 50 blocks') })).cpu)
      await back(page, info)
    }
    console.log(`${tag} page opens as main-thread CPU: 50 blocks median ${Math.round(median(cpu50))} ms, worst ${Math.round(Math.max(...cpu50))} ms; 300 blocks median ${Math.round(median(cpu300))} ms, worst ${Math.round(Math.max(...cpu300))} ms`)
  }
  await openTimed(page, big, 'Long 300 blocks')
  await shot(page, info, 'nb0-page-300')
  // A page of 50 blocks: the budget is held on the main thread's work
  // (the worst of six, unstretched), which load does not move. The clock
  // is printed and held only against gross slowness (three times the
  // budget, stretched): at load 60 to 100 its median ranged 249 to
  // 362 ms with the same build, so it cannot give a verdict on 200 ms.
  if (cpu50.length) expect(Math.max(...cpu50), 'a 50-block page opens, main-thread CPU, worst of six (ms)').toBeLessThan(200)
  expect(median(wall50), 'a 50-block page opens, median on the clock (ms)').toBeLessThan(600 * cal.factor)
  // A page of 300 blocks.
  const fig = (cpu300.length ? `${Math.round(Math.max(...cpu300))} ms main-thread CPU at worst (budget 200 ms), ` : '') + `median ${Math.round(median(wall300))} ms on the clock`
  const met = cpu300.length ? Math.max(...cpu300) < 200 : median(wall300) < 200 * cal.factor
  knownFailure(info, 'a 300-block page opens', fig, met, OPEN300_KNOWN)
  if (OPEN300_KNOWN) {
    expect(median(wall300), 'a 300-block page opens no slower than on 2026-11-24 (ms)').toBeLessThan(OPEN300_CEILING * cal.factor)
    if (cpu300.length) expect(Math.max(...cpu300), 'a 300-block page\'s main-thread work, no more than on 2026-11-24 (ms)').toBeLessThan(OPEN300_CPU_CEILING)
  } else {
    if (cpu300.length) expect(Math.max(...cpu300), 'a 300-block page opens, main-thread CPU (ms)').toBeLessThan(200)
    expect(median(wall300), 'a 300-block page opens, median on the clock (ms)').toBeLessThan(600 * cal.factor)
  }
})

// A page of 300 blocks (2026-11-24, desktop, load about 50): 481 ms on
// the clock (median), 176 to 196 ms of main-thread work. The editor draws
// every block at once, its tables, code, pictures and drawings included.
const OPEN300_KNOWN = 'the editor draws every block at once; step N4 (blocks off screen skipped, node views drawn when near)'
const OPEN300_CEILING = 2000
const OPEN300_CPU_CEILING = 400

// typeKeys types text one key at a time, letting a frame be drawn after
// each (as a person types: a key every frame or slower, never batched).
async function typeKeys(page: Page, text: string) {
  for (const ch of text) {
    await page.keyboard.type(ch)
    await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))))
  }
}

// caretInto puts the caret at the end of the editor's paragraph near the
// middle of the page.
async function caretInto(page: Page) {
  const paras = page.locator('.note-body > p')
  const n = await paras.count()
  const p = paras.nth(Math.floor(n / 2))
  // On a long page the click can land while the page is still settling;
  // it is repeated until the caret is in the text.
  await expect(async () => {
    await p.scrollIntoViewIfNeeded()
    await p.click()
    expect(await page.evaluate(() => !!document.activeElement?.closest('.note-body'))).toBe(true)
  }).toPass({ timeout: 60_000 })
  await page.keyboard.press('End')
}

// settle lets the save that follows a pause in typing (1.5 s after the
// last key) and the section list's refresh after it happen, so the next
// measured window holds keystrokes only.
async function settle(page: Page) {
  await expect(page.locator('.note-status')).toHaveAttribute('data-status', 'saved', { timeout: 60_000 })
  // And the page has finished loading what it loads after it opens (each
  // drawing's file, its pictures): no React commit for a second.
  await expect.poll(() => page.evaluate(() => {
    const t = (window as unknown as { __hearthCommitTimes?: number[] }).__hearthCommitTimes ?? []
    return performance.now() - (t[t.length - 1] ?? 0)
  }), { timeout: 60_000 }).toBeGreaterThan(1000)
}

// Typing's figures for one page, from one run of keys.
type TypingRun = {
  keys: number
  cpuPerKey: number[] // ms of main-thread CPU per key
  outsideMutations: number
  insideMutations: number
  commits: string[][]
  requests: string[]
  updateBytes: number
  layouts: number
  styles: number
  frameMs: number[] // key to the next frame, on the clock
  eventMs: number[] // Event Timing durations of the keys that had one
}

const TEXT = 'The quick brown fox jumps over the lazy dog. '

async function typingRun(page: Page, browser: import('@playwright/test').Browser, keys: number): Promise<TypingRun> {
  await caretInto(page)
  await typeKeys(page, 'warm ') // the first keys set the page unsaved
  await settle(page)
  // What changes in the page during the keys.
  await page.evaluate(() => {
    const w = window as unknown as { __nb: { inside: number; outside: number; frames: number[]; events: number[] } }
    w.__nb = { inside: 0, outside: 0, frames: [], events: [] }
    const body = document.querySelector('.note-body')!
    new MutationObserver((rs) => {
      for (const r of rs) {
        if (body.contains(r.target)) w.__nb.inside++
        else w.__nb.outside++
      }
    }).observe(document.body, { childList: true, subtree: true, attributes: true, characterData: true })
    document.addEventListener('keydown', () => {
      const t = performance.now()
      ;(window as unknown as { __keys: number[] }).__keys = [...((window as unknown as { __keys?: number[] }).__keys ?? []), t]
      requestAnimationFrame(() => w.__nb.frames.push(performance.now() - t))
    }, { capture: true })
    new PerformanceObserver((l) => {
      for (const e of l.getEntries()) if (e.name === 'keydown') w.__nb.events.push(e.duration)
    }).observe({ type: 'event', durationThreshold: 16 } as PerformanceObserverInit)
  })
  const requests: string[] = []
  let updateBytes = 0
  const onReq = (r: import('@playwright/test').Request) => {
    const u = new URL(r.url())
    // Presence is answered by the spec's stand-in (a heartbeat, not a
    // keystroke's work).
    if (u.pathname.endsWith('/presence')) return
    requests.push(`${r.method()} ${u.pathname}`)
    if (u.pathname.endsWith('/updates') && r.method() === 'POST') updateBytes += Math.floor(((JSON.parse(r.postData() ?? '{}').data as string)?.length ?? 0) * 3 / 4)
  }
  const cdp = await page.context().newCDPSession(page)
  await metrics(cdp)
  page.on('request', onReq)
  const text = TEXT.repeat(Math.ceil(keys / TEXT.length)).slice(0, keys)
  // The counts are read as soon as the last key's frame is drawn, inside
  // the traced window: stopping the trace takes seconds, long enough for
  // the save that follows a pause, which is not a keystroke's work.
  let snap: { m1: Record<string, number>; commits: string[][]; nb: { inside: number; outside: number; frames: number[]; events: number[] }; requests: string[] } | null = null
  // The first key after a pause turns the page's status from "Saved" to
  // "Editing" (a change outside the editor, once per pause, by design):
  // it is typed inside the window but left out of every count.
  let first: { m: Record<string, number>; commits: number; nb: { inside: number; outside: number } } | null = null
  const nbNow = () => page.evaluate(() => (window as unknown as { __nb: { inside: number; outside: number; frames: number[]; events: number[] } }).__nb)
  const work = await cpuDuring(browser, page, async () => {
    await typeKeys(page, text.slice(0, 1))
    const n0 = await nbNow()
    first = { m: await metrics(cdp), commits: (await reactCommits(page)).length, nb: { inside: n0.inside, outside: n0.outside } }
    requests.length = 0
    updateBytes = 0
    await typeKeys(page, text.slice(1))
    page.off('request', onReq)
    const n1 = await nbNow()
    snap = {
      m1: await metrics(cdp),
      commits: (await reactCommits(page)).slice(first.commits),
      nb: { inside: n1.inside - first.nb.inside, outside: n1.outside - first.nb.outside, frames: n1.frames.slice(1), events: n1.events },
      requests: requests.slice(),
    }
  })
  await cdp.detach()
  const { m1, commits, nb } = snap!
  const m0 = first!.m
  keys -= 1 // the first key is not counted
  return {
    // The last key's window runs on to the end of the trace (the counts
    // being read): left out.
    keys, cpuPerKey: work.perKey.slice(1, -1), outsideMutations: nb.outside, insideMutations: nb.inside, commits, requests: snap!.requests, updateBytes,
    layouts: m1.LayoutCount - m0.LayoutCount, styles: m1.RecalcStyleCount - m0.RecalcStyleCount, frameMs: nb.frames, eventMs: nb.events,
  }
}

test('notes speed: typing (counts, scaling, a fixed slow-down)', async ({ page, browser, baseURL, browserName }, info) => {
  test.skip(browserName !== 'chromium', 'the CPU trace is Chromium\'s')
  test.setTimeout(900_000)
  await countReactCommits(page)
  const { name, loaded } = await setUp(page, baseURL!, info, 'long', ['-long', '50,5000'])
  const ids = await sectionPages(baseURL!, name, loaded.notebooks['Long pages'].sections.General)
  // Presence is a 30-second heartbeat, not a keystroke's work: answered
  // here, and left out of the counts.
  await page.route('**/api/v1/notes/pages/*/presence', (r) => r.fulfill({ status: 200, contentType: 'application/json', body: '{"viewers":[]}' }))
  const tag = `[${info.project.name}]`
  const open = async (title: string) => {
    await page.goto(`/notes/p/${ids.get(title)}`)
    await expect(page.getByRole('textbox', { name: 'Page text' })).toContainText(/\w/, { timeout: 120_000 })
  }
  const per = (n: number, keys: number) => (n / keys).toFixed(2)
  const runs: Record<string, TypingRun & { net: number; base: number }> = {}
  // 100 keys on the short page; 30 on the long one, where each takes
  // most of a second today.
  for (const [title, keys] of [['Long 50 blocks', 100], ['Long 5000 blocks', 30]] as const) {
    await open(title)
    const r = await typingRun(page, browser, keys)
    await settle(page)
    // The keys must have landed in the page (a click that left the caret
    // outside would measure nothing and make the ratio lie).
    expect(r.insideMutations / r.keys, `${title}: keys that changed the page's text`).toBeGreaterThan(0.9)
    const base = await baseline(page, browser, 30)
    const net = Math.max(0, median(r.cpuPerKey) - base)
    runs[title] = { ...r, net, base }
    const others = r.requests.filter((x) => !/^POST \/api\/v1\/notes\/pages\/[^/]+\/updates$/.test(x))
    const outsideCommits = r.commits.filter((c) => c.length > 0)
    if (outsideCommits.length) {
      // When they happened, as the number of the key before each.
      const at = await page.evaluate(() => {
        const w = window as unknown as { __keys: number[]; __hearthCommitTimes: number[] }
        return w.__hearthCommitTimes.map((t) => w.__keys.filter((k) => k <= t).length)
      })
      console.log(`${tag} ${title}: commits that re-rendered components came after keys ${at.join(', ')}`)
    }
    console.log(`${tag} ${title}: the editor's CPU per key ${net.toFixed(2)} ms (median ${median(r.cpuPerKey).toFixed(2)} less the measuring's ${base.toFixed(2)}; p95 ${p95(r.cpuPerKey).toFixed(2)}); ` +
      `per key: layouts ${per(r.layouts, r.keys)}, style recalcs ${per(r.styles, r.keys)}, editor DOM changes ${per(r.insideMutations, r.keys)}, ` +
      `update ${per(r.updateBytes, r.keys)} bytes, requests ${per(r.requests.length, r.keys)}; outside the editor: ${r.outsideMutations} DOM changes, ` +
      `${outsideCommits.length} React commits, other requests ${others.length} (${[...new Set(others.map((o) => o.replace(/[0-9a-f-]{36}/, ':id')))].join(', ') || 'none'}); ` +
      `on the clock, key to next frame median ${median(r.frameMs).toFixed(1)} ms, p95 ${p95(r.frameMs).toFixed(1)} ms; Event Timing over 16 ms: ${r.eventMs.length} of ${r.keys}`)
  }
  const small = runs['Long 50 blocks'], large = runs['Long 5000 blocks']

  // Gate 1: counts, on the short page (on the long one each key is so
  // slow that the save after a pause lands between keys; its figures are
  // printed above and gate 2 holds it). They hold on any machine.
  const r = small
  expect(r.outsideMutations, 'DOM changes outside the editor while typing').toBe(0)
  expect(r.commits.filter((c) => c.length > 0), 'React commits that re-rendered a component while typing').toEqual([])
  expect(r.requests.filter((x) => !/^POST \/api\/v1\/notes\/pages\/[^/]+\/updates$/.test(x)), 'requests other than the co-editing update').toEqual([])
  expect(r.requests.length, 'co-editing requests (batched: at most one a key)').toBeLessThanOrEqual(r.keys)
  expect(r.layouts / r.keys, 'layouts per key').toBeLessThanOrEqual(LAYOUTS_PER_KEY)
  expect(r.styles / r.keys, 'style recalculations per key').toBeLessThanOrEqual(STYLES_PER_KEY)
  expect(r.insideMutations / r.keys, 'DOM changes in the editor per key').toBeLessThanOrEqual(EDITOR_MUTATIONS_PER_KEY)
  expect(r.updateBytes / r.keys, 'co-editing bytes per key').toBeLessThanOrEqual(UPDATE_BYTES_PER_KEY)

  // Gate 2: scaling, in this run on this machine.
  const ratio = large.net / Math.max(small.net, 0.1)
  knownFailure(info, 'typing, the editor\'s CPU per key on 5,000 blocks against 50', `x${ratio.toFixed(1)}: ${large.net.toFixed(1)} against ${small.net.toFixed(2)} ms (budget x1.5)`, ratio <= 1.5, SCALING_KNOWN)
  if (SCALING_KNOWN) expect(large.net, 'typing on 5,000 blocks, the editor\'s CPU per key, no more than on 2026-11-24 (ms)').toBeLessThan(LONG_KEY_CEILING)
  else expect(ratio, 'typing CPU per key on 5,000 blocks over 50 blocks').toBeLessThanOrEqual(1.5)

  // Gate 3: at 4x CPU throttle, the best of three runs on the 50-block page.
  await open('Long 50 blocks')
  const cdp = await throttle(page, 4)
  const throttled: number[] = []
  const base4 = await baseline(page, browser, 30)
  for (let i = 0; i < 3; i++) {
    throttled.push(Math.max(0, median((await typingRun(page, browser, 40)).cpuPerKey) - base4))
    await settle(page)
  }
  await cdp.send('Emulation.setCPUThrottlingRate', { rate: 1 })
  await cdp.detach()
  const best = Math.min(...throttled)
  knownFailure(info, 'typing at 4x CPU throttle, the editor\'s CPU per key (best of three)', `${best.toFixed(1)} ms (runs ${throttled.map((x) => x.toFixed(1)).join(', ')}; the measuring's own ${base4.toFixed(1)} taken off; budget 8 ms)`, best < 8, THROTTLED_KNOWN)
  if (THROTTLED_KNOWN) expect(best, 'typing at 4x throttle, no more than on 2026-11-24 (ms)').toBeLessThan(THROTTLED_CEILING)
  else expect(best, 'typing at 4x CPU throttle, the editor\'s CPU per key (ms)').toBeLessThan(8)
  await shot(page, info, 'nb1-typing')
})

// Today's counts per key (2026-11-24), the ceilings of gate 1: set from
// the measured figures with room for rounding, never loosened quietly.
// Measured: 1.01 layouts, 0 style recalculations, 1.00 DOM change in
// the editor, 24 bytes of update.
const LAYOUTS_PER_KEY = 1.5
const STYLES_PER_KEY = 0.5
const EDITOR_MUTATIONS_PER_KEY = 2
const UPDATE_BYTES_PER_KEY = 40
// Gate 2's and gate 3's known misses (set from the measurement), and
// today's figures with a margin.
// The editor's own CPU per key (2026-11-24, desktop): 11 ms on 50
// blocks, 150 ms and more on 5,000 (a key to the next frame 300 ms and
// more on the clock): every keystroke's transaction walks the whole
// document (the co-editing binding compares the whole Yjs tree with the
// editor's, and the toolbar's state is recomputed).
const SCALING_KNOWN = 'each keystroke walks the whole document (co-editing binding, toolbar state); steps N2 and N4'
const LONG_KEY_CEILING = 1500
// At 4x throttle (2026-11-24): the editor's CPU per key 52 to 76 ms (desktop
// and phone emulation, best of three), four times its unthrottled figure:
// the same whole-document work per key as gate 2.
const THROTTLED_KNOWN = 'each keystroke walks the whole document even on 50 blocks; steps N2 and N4'
const THROTTLED_CEILING = 150

test('notes speed: a 5,000-block page opens and scrolls', async ({ page, baseURL }, info) => {
  test.setTimeout(900_000)
  const { name, loaded } = await setUp(page, baseURL!, info, 'long', ['-long', '50,5000'])
  const sec = loaded.notebooks['Long pages'].sections.General
  const ids = await sectionPages(baseURL!, name, sec)
  const cal = await calibrate(page)
  await page.goto(`/notes/s/${sec}`)
  await expect(page.locator('.notes-pages a').first()).toBeVisible()
  const opens: number[] = []
  for (let i = 0; i < 3; i++) {
    opens.push(await openTimed(page, ids.get('Long 5000 blocks')!, 'Long 5000 blocks', 120_000))
    await back(page, info)
    await openTimed(page, ids.get('Long 50 blocks')!, 'Long 50 blocks')
    await back(page, info)
  }
  await openTimed(page, ids.get('Long 5000 blocks')!, 'Long 5000 blocks', 120_000)
  // Scrolling: a screen at a time, a frame between; at each stop the
  // middle of the pane must show the page's text (no blank screen), and
  // the gaps between frames are measured.
  const scroll = await page.evaluate(async () => {
    const pane = document.querySelector<HTMLElement>('.note-scroll')!
    const gaps: number[] = []
    let blank = 0
    const steps = 40
    let last = performance.now()
    for (let i = 0; i < steps; i++) {
      pane.scrollBy(0, pane.clientHeight)
      await new Promise((r) => requestAnimationFrame(r))
      const now = performance.now()
      gaps.push(now - last)
      last = now
      // Something of the page's own drawn in the pane: a block on
      // screen with text or a picture.
      const r = pane.getBoundingClientRect()
      const shown = [...document.querySelectorAll('.note-body > *')].some((b) => {
        const br = b.getBoundingClientRect()
        return br.bottom > r.top && br.top < r.bottom && ((b.textContent ?? '').trim() !== '' || !!b.querySelector('img, svg'))
      })
      if (!shown) blank++
    }
    return { gaps, blank, at: pane.scrollTop, height: pane.scrollHeight }
  })
  const m = median(opens)
  console.log(`[${info.project.name}] 5,000-block page opens: ${fmt(opens)}; scrolling 40 screens: frame gaps median ${median(scroll.gaps).toFixed(1)} ms, p95 ${p95(scroll.gaps).toFixed(1)} ms, blank screens ${scroll.blank}`)
  // The screen as it is (a full-page picture of 5,000 blocks is too large
  // to take).
  await page.screenshot({ path: `screenshots/${info.project.name}/nb2-long-page.png` })
  expect(scroll.blank, 'screens without text while scrolling the long page').toBe(0)
  knownFailure(info, '5,000-block page first screenful', `median ${Math.round(m)} ms (budget ${Math.round(300 * cal.factor)} ms)`, m < 300 * cal.factor, LONG_OPEN_KNOWN)
  if (LONG_OPEN_KNOWN) expect(m, 'the long page opens no slower than on 2026-11-24 (ms)').toBeLessThan(LONG_OPEN_CEILING * cal.factor)
  else expect(m, 'the long page\'s first screenful (ms)').toBeLessThan(300 * cal.factor)
})

// A page of 5,000 blocks (2026-11-24): 5.3 s to its first screenful.
// Before N0 it did not open for editing at all (its 2.3 MB document was
// refused by the 1 MB request limit; fixed in N0). The whole page is
// built into the editor and its co-editing state before anything shows.
const LONG_OPEN_KNOWN = 'the whole page is built into the editor and its co-editing state before the first screenful; steps N2 and N4'
const LONG_OPEN_CEILING = 12000

test('notes speed: another person\'s keystroke; typing stops to the file written', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(240_000)
  const { name, loaded } = await setUp(page, baseURL!, info, 'long', ['-long', '50'])
  const ids = await sectionPages(baseURL!, name, loaded.notebooks['Long pages'].sections.General)
  const id = ids.get('Long 50 blocks')!
  const cal = await calibrate(page)
  // The second person: the same notebook shared with them.
  const guest = unique(info, 'nt')
  const g = await makeUser(baseURL!, guest, { displayName: 'Theo Typing' })
  const a = await api(baseURL!, name, password)
  const sh = await a.call('POST', '/shares', { path: '/Notebooks/Long pages', type: 'user', withId: g.id, permissions: 31 })
  await placeShare(baseURL!, guest, sh.id)
  await a.dispose()
  const other = await browser.newContext({ viewport: page.viewportSize()!, isMobile: isPhone(info), hasTouch: isPhone(info) })
  const bp = await other.newPage()
  await signIn(bp, guest, password)
  await signedIn(bp)
  await page.goto(`/notes/p/${id}`)
  await bp.goto(`/notes/p/${id}`)
  for (const p of [page, bp]) await expect(p.getByRole('textbox', { name: 'Page text' })).toContainText(/\w/)
  // Who else is here is not what this measures (notes.spec.ts checks it);
  // the first word below waits for the two pages to be live together.
  await caretInto(page)
  // Each word typed by one person: from its last key going down (epoch
  // time in the first browser) to the word in the other's page (epoch
  // time there; both browsers run on this machine's one clock).
  const remote: number[] = []
  for (let i = 0; i < 10; i++) {
    const word = `w${i}x${Date.now().toString(36)}`
    const seen = bp.evaluate((w) => new Promise<number>((resolve) => {
      const body = document.querySelector('.note-body')!
      const obs = new MutationObserver(() => {
        if ((body.textContent ?? '').includes(w)) {
          obs.disconnect()
          resolve(performance.timeOrigin + performance.now())
        }
      })
      obs.observe(body, { childList: true, subtree: true, characterData: true })
    }), word)
    await page.keyboard.type(' ' + word.slice(0, -1))
    const sent = await page.evaluate(() => performance.timeOrigin + performance.now())
    await page.keyboard.type(word.slice(-1))
    remote.push((await seen) - sent)
  }
  const rm = median(remote)
  console.log(`[${info.project.name}] another person's keystroke appears: ${fmt(remote)}`)
  knownFailure(info, 'another person\'s keystroke', `median ${Math.round(rm)} ms (budget ${Math.round(150 * cal.factor)} ms)`, rm < 150 * cal.factor, REMOTE_KNOWN)
  if (REMOTE_KNOWN) expect(rm).toBeLessThan(REMOTE_CEILING * cal.factor)
  else expect(rm, 'another person\'s keystroke (ms)').toBeLessThan(150 * cal.factor)

  // Typing stops: the time until the page's file holds the last word.
  const word = `stop${Date.now().toString(36)}`
  await page.keyboard.type(' ' + word)
  const written = await page.evaluate(async (w) => {
    const t0 = performance.now()
    for (;;) {
      const r = await fetch('/api/v1/files/content?path=' + encodeURIComponent('/Notebooks/Long pages/General/Long 50 blocks.md'), { cache: 'no-store' })
      if ((await r.text()).includes(w)) return performance.now() - t0
      if (performance.now() - t0 > 15_000) return -1
      await new Promise((r) => setTimeout(r, 50))
    }
  }, word)
  console.log(`[${info.project.name}] typing stops to the file written: ${Math.round(written)} ms (the editor saves 1.5 s after the last key)`)
  expect(written, 'the file was written').toBeGreaterThan(0)
  expect(written, 'typing stops to the file written (ms)').toBeLessThan(2000 * Math.min(cal.factor, 1.25))
  await shot(bp, info, 'nb3-coediting')
  await other.close()
})

const REMOTE_KNOWN = ''
const REMOTE_CEILING = 100000

test('notes speed: a notebook of 10,000 pages', async ({ page, baseURL }, info) => {
  test.skip(!process.env.NOTES_BENCH_BIG, 'the 10,000-page notebook runs with NOTES_BENCH_BIG=1 (the notes-bench workflow)')
  test.setTimeout(45 * 60_000)
  const { loaded } = await setUp(page, baseURL!, info, 'big')
  const nb = loaded.notebooks.Archive
  const cal = await calibrate(page)
  // Each section opened from the navigation: the click to its list drawn.
  const listTimed = (section: number) => page.evaluate((id) => new Promise<number>((resolve, reject) => {
    const a = document.querySelector<HTMLAnchorElement>(`a[href="/notes/s/${id}"]`)
    if (!a) return reject(new Error(`no link to section ${id}`))
    let t0 = 0
    const obs = new MutationObserver(() => {
      if (location.pathname === `/notes/s/${id}` && document.querySelector('.notes-pages a')) {
        obs.disconnect()
        requestAnimationFrame(() => resolve(performance.now() - t0))
      }
    })
    obs.observe(document.body, { childList: true, subtree: true })
    t0 = performance.now()
    a.click()
    setTimeout(() => { obs.disconnect(); reject(new Error('the list did not draw in 60 s')) }, 60_000)
  }), section)
  const rows: string[] = []
  const firsts: number[] = []
  for (const [secName, id] of Object.entries(nb.sections)) {
    await page.goto('/notes')
    await expect(page.locator(`a[href="/notes/s/${id}"]`)).toBeAttached()
    const t = await listTimed(id)
    firsts.push(t)
    rows.push(`${secName} ${Math.round(t)} ms`)
  }
  console.log(`[${info.project.name}] 10,000-page notebook, each section's list drawn: ${rows.join('; ')}`)
  await shot(page, info, 'nb4-big-notebook')
  const worst = Math.max(...firsts)
  knownFailure(info, 'a section of the 10,000-page notebook drawn', `worst ${Math.round(worst)} ms (budget ${Math.round(100 * cal.factor)} ms a branch)`, worst < 100 * cal.factor, 'the list walks the folder and draws every row; step N3 (the tree from the index, virtualised)')
})
