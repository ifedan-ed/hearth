// How fast Photos opens, scrolls and shows a picture with 120 ms of delay
// on the network (every request through Chromium's emulation): its Immich
// side over the stand-in's hundred thousand pictures, and Hearth's own
// side for someone without an Immich, which must cost what it did.
//
// The times are printed; what is held is what does not depend on the
// machine: how many requests stand before the first screen, how much a
// jump fetches, and how many photos are in the page.
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test, type CDPSession, type Page } from '@playwright/test'
import { api, makeUser, password, signIn, signedIn, unique } from './helpers'
import { client } from './selection-setup'

test.skip(({ browserName }) => browserName !== 'chromium', "Chromium's network emulation")

const DELAY = 120
const slow = (cdp: CDPSession) => cdp.send('Network.emulateNetworkConditions', { offline: false, latency: DELAY, downloadThroughput: 50e6 / 8, uploadThroughput: 20e6 / 8 })
const median = (v: number[]) => [...v].sort((a, b) => a - b)[Math.floor(v.length / 2)]

// firstScreen loads the address and gives the time until the photos on
// screen are drawn, and what was fetched for it.
async function firstScreen(page: Page, url: string) {
  const got: { url: string; kb: number }[] = []
  const on = async (r: import('@playwright/test').Response) => { const s = await r.request().sizes().catch(() => null); got.push({ url: new URL(r.url()).pathname, kb: (s?.responseBodySize ?? 0) / 1024 }) }
  page.on('response', on)
  await page.goto(url)
  await page.waitForFunction(() => {
    const seen = [...document.querySelectorAll('.ph-tile')].filter((t) => { const b = t.getBoundingClientRect(); return b.top < innerHeight && b.bottom > 0 })
    return seen.length > 3 && seen.every((t) => t.querySelector('img.in'))
  }, undefined, { polling: 'raf' })
  const ms = await page.evaluate(() => performance.now())
  page.off('response', on)
  return { ms, got }
}

test('Immich: first screen, a jump, scrolling, a picture', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const name = unique(info, 'imsp')
  await makeUser(baseURL!, name)
  const who = await api(baseURL!, name, password)
  await who.call('PUT', '/immich', { url: (await who.call('GET', '/immich')).defaultUrl, key: 'standin-immich-large' })
  await who.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await page.evaluate(() => localStorage.setItem('photos.immich', '1'))
  const cdp = await page.context().newCDPSession(page)
  await slow(cdp)
  const url = '/files?view=timeline'
  const first: number[] = []
  let api_: string[] = []
  for (let i = 0; i < 6; i++) {
    const { ms, got } = await firstScreen(page, url)
    // The first run fills Hearth's cache of thumbnails and the browser's.
    if (i === 0) console.log(`immich first screen, nothing kept: ${Math.round(ms)} ms`)
    else first.push(ms)
    api_ = got.map((g) => g.url).filter((u) => u.startsWith('/api/v1/immich') && !u.includes('/picture/'))
  }
  console.log(`immich first screen at ${DELAY} ms, median of 5: ${Math.round(median(first))} ms (${first.map(Math.round).join(', ')}); Immich calls: ${api_.join(' ')}`)
  // One answer has the months and the first screen's photos; the other is
  // what the key may do.
  expect(api_.filter((u) => u.endsWith('/timeline')).length).toBe(1)
  expect(await page.locator('.ph-tile').count()).toBeLessThanOrEqual(350)

  // Jumps to places never seen: until every photo on screen is drawn.
  const jumps: { placed: number; drawn: number }[] = []
  for (const at of [0.35, 0.62, 0.81, 0.18, 0.93]) {
    jumps.push(await page.evaluate(async (f) => {
      const el = document.querySelector('.ph-scroll')!
      const t = performance.now()
      el.scrollTop = el.scrollHeight * f
      await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
      let placed = 0
      for (;;) {
        const seen = [...document.querySelectorAll('.ph-tile')].filter((x) => { const b = x.getBoundingClientRect(); return b.top < innerHeight && b.bottom > 0 })
        // Placed: every photo in its shape and blurred colours.
        if (!placed && seen.length > 3 && seen.every((x) => (x.querySelector('.ph-pic') as HTMLElement).style.backgroundImage)) placed = performance.now() - t
        if (seen.length > 3 && seen.every((x) => x.querySelector('img.in'))) return { placed, drawn: performance.now() - t }
        await new Promise((r) => requestAnimationFrame(r))
      }
    }, at))
  }
  const each = (k: 'placed' | 'drawn') => `${Math.round(median(jumps.map((j) => j[k])))} ms (${jumps.map((j) => Math.round(j[k])).join(', ')})`
  console.log(`immich jump to another year, median of 5: blurred ${each('placed')}, every picture ${each('drawn')}`)

  // What the pictures took, each from its asking to its first byte.
  const took = await page.evaluate(() => (performance.getEntriesByType('resource') as PerformanceResourceTiming[]).filter((e) => e.name.includes('/picture/thumbnail'))
    .map((e) => ({ wait: e.requestStart - e.startTime, answer: e.responseStart - e.requestStart })))
  const of = (k: 'wait' | 'answer') => { const v = took.map((t) => t[k]).sort((a, b) => a - b); return `${Math.round(v[v.length >> 1])} ms, 95th ${Math.round(v[Math.floor(v.length * 0.95)])}` }
  console.log(`immich pictures asked for: ${took.length}; waiting for a connection ${of('wait')}; answered in ${of('answer')}`)

  // Scrolling steadily through months: the frames.
  for (const pass of ['months not seen yet', 'the same again']) {
  const frames = await page.evaluate(async () => {
    const el = document.querySelector('.ph-scroll')!
    el.scrollTop = el.scrollHeight * 0.5
    await new Promise((r) => setTimeout(r, 1500))
    const gaps: number[] = []
    let last = performance.now()
    for (let i = 0; i < 300; i++) {
      el.scrollTop += 30
      await new Promise((r) => requestAnimationFrame(r))
      const now = performance.now()
      gaps.push(now - last)
      last = now
    }
    gaps.sort((a, b) => a - b)
    return { median: gaps[150], p95: gaps[285], max: gaps[299] }
  })
  console.log(`immich scrolling 9,000 px, ${pass}: frame median ${frames.median.toFixed(1)} ms, 95th ${frames.p95.toFixed(1)} ms, longest ${frames.max.toFixed(1)} ms`)
  }

  // Opening a picture: the grid's picture at once, then the sharp one.
  const open: { shown: number; sharp: number }[] = []
  await page.waitForTimeout(3000)
  for (let i = 0; i < 5; i++) {
    open.push(await page.evaluate(async (k) => {
      const frame = () => new Promise((r) => requestAnimationFrame(r))
      const tiles = [...document.querySelectorAll('.ph-tile:has(img.in):not(:has(.ph-duration))')].filter((x) => { const b = x.getBoundingClientRect(); return b.top > 60 && b.bottom < innerHeight })
      const t = performance.now()
      ;(tiles[k].querySelector('.ph-open') as HTMLElement).click()
      const low = () => document.querySelector<HTMLImageElement>('.ph-low')
      while (!(low()?.complete && low()!.naturalWidth)) await frame()
      const shown = performance.now() - t
      while (!document.querySelector('.ph-high.in')) await frame()
      return { shown, sharp: performance.now() - t }
    }, i))
    await page.keyboard.press('Escape')
    await expect(page.locator('.ph-viewer')).toHaveCount(0)
  }
  console.log(`immich open a picture, median of 5: on screen ${Math.round(median(open.map((o) => o.shown)))} ms, sharp ${Math.round(median(open.map((o) => o.sharp)))} ms`)
})

test('Hearth, without an Immich: first screen', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const root = join(process.cwd(), '..', '.work', 'e2e')
  mkdirSync(root, { recursive: true })
  const samples = mkdtempSync(join(root, 'immich-speed-'))
  try {
    execFileSync('go', ['run', './scripts/photogen', 'samples', samples, '30'], { cwd: '..', stdio: 'inherit' })
    const name = unique(info, 'imow')
    await makeUser(baseURL!, name)
    const c = await client(baseURL!, name)
    const files = readdirSync(samples)
    for (const f of files) await c.put(`/api/v1/files/content?path=${encodeURIComponent('/' + f)}`, readFileSync(join(samples, f)))
    await expect.poll(async () => (await c.call('GET', '/photos/timeline?folder=/')).count, { timeout: 90_000 }).toBeGreaterThan(20)
    await c.dispose()
    await signIn(page, name, password)
    await signedIn(page)
    await page.goto('/photos')
    // Their small pictures are made in the background.
    await expect.poll(() => page.locator('.ph-tile img.in').count(), { timeout: 60_000 }).toBeGreaterThan(8)
    const cdp = await page.context().newCDPSession(page)
    await slow(cdp)
    const first: number[] = []
    let calls = 0, scripts: string[] = []
    for (let i = 0; i < 8; i++) {
      const { ms, got } = await firstScreen(page, '/files?view=timeline')
      if (i > 0) first.push(ms)
      calls = got.length
      scripts = got.map((g) => g.url).filter((u) => /\.(js|css)$/.test(u))
    }
    console.log(`hearth first screen at ${DELAY} ms, median of 7: ${Math.round(median(first))} ms (${first.map(Math.round).join(', ')}); ${calls} requests, ${scripts.length} scripts and styles`)
    expect(scripts.filter((s) => /Immich/i.test(s))).toEqual([])
  } finally { rmSync(samples, { recursive: true, force: true }) }
})
