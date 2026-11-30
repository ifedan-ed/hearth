// Photos' scroll benchmark (docs/photos.md 10.5): a made-up library of
// E2E_PHOTOS_COUNT photos (100,000 for the figures; scripts/e2e-server.sh
// makes it, scripts/photogen), signed in as "photobench". Measured and
// held to budgets:
//
//   - the timeline usable (placeholders and layout drawn): under 500 ms
//     on desktop, 600 ms on a phone, in at most 6 requests;
//   - a scripted fling through the library and a scrubber jump from end
//     to end: no frame over the floor below, and never more than 350
//     tiles in the page.
//
// A heavy run, not part of every suite run: it skips unless
// E2E_PHOTOS_COUNT is set, and runs before each Photos merge
// (README, "Tests"). Headless frame times swing with the machine's load;
// the frame floor catches drawing too much (a long task per frame), not
// jitter, as the Files list's test does.
import { expect, test } from '@playwright/test'
import { adminPassword, signIn, signedIn } from './helpers'

const count = Number(process.env.E2E_PHOTOS_COUNT ?? 0)
const FRAME_FLOOR = 100 // ms

test.skip(!count, 'E2E_PHOTOS_COUNT makes the library this needs')

test('Photos: a large library opens and scrolls smoothly', async ({ page }, info) => {
  test.setTimeout(180_000)
  const phone = info.project.name !== 'desktop'
  await signIn(page, 'photobench', adminPassword())
  await signedIn(page)
  // A fresh page load of /photos, as opening it from a bookmark. A
  // shared machine's load can slow one load: over budget, it is measured
  // once more and the better kept (a slower screen is slow both times).
  const budget = phone ? 600 : 500
  const measure = async () => {
    await page.goto('/photos')
    await page.waitForFunction(() => performance.getEntriesByName('hearth-usable').length > 0)
    return page.evaluate(() => {
      const mark = performance.getEntriesByName('hearth-usable')[0].startTime
      const res = (performance.getEntriesByType('resource') as PerformanceResourceTiming[]).filter((r) => r.startTime < mark && !r.name.includes('/tier/'))
      return {
        usableMs: Math.round(mark),
        // The page and what began before the mark, not the tiles' pictures
        // (they fill in after it, over their placeholders).
        requests: res.length + 1,
        api: res.filter((r) => r.name.includes('/api/')).length,
        tiles: document.querySelectorAll('.ph-tile').length,
      }
    })
  }
  let first = await measure()
  if (first.usableMs >= budget) {
    const again = await measure()
    if (again.usableMs < first.usableMs) first = again
  }
  console.log(`[${info.project.name}] ${count} photos: usable in ${first.usableMs} ms, ${first.requests} requests (${first.api} to the API), ${first.tiles} tiles`)
  expect.soft(first.usableMs).toBeLessThan(budget)
  // The timeline's data comes with the page: no API request before it is
  // usable. The rest are files: the app's own (5, as every screen), and
  // Photos' screen, its styles, the screens' icons and the three helpers
  // it shares with Files (12 with the page, measured 2026-11-24). Making the
  // settings and the trash lazy was tried: the bundler then split the
  // router and the controls out of the first page for every screen, so
  // they stay in the Photos chunk.
  expect.soft(first.api).toBe(0)
  expect.soft(first.requests).toBeLessThanOrEqual(12)

  // A fling: the scroll box moved a screen a frame (sixty screens a
  // second, faster than a thumb), 120 frames, with the tile count read
  // every frame.
  const fling = await page.evaluate(async () => {
    const el = document.querySelector('[data-testid=photos-scroll]') as HTMLElement
    const frames: number[] = []
    let most = 0
    let last = performance.now()
    for (let i = 0; i < 120; i++) {
      el.scrollTop += el.clientHeight
      await new Promise((r) => requestAnimationFrame(r))
      const now = performance.now()
      frames.push(now - last)
      last = now
      most = Math.max(most, document.querySelectorAll('.ph-tile').length)
    }
    // Then settle: pictures for where it stopped.
    await new Promise((r) => setTimeout(r, 800))
    most = Math.max(most, document.querySelectorAll('.ph-tile').length)
    frames.sort((a, b) => a - b)
    return { worst: frames[frames.length - 1], p95: frames[Math.floor(frames.length * 0.95)], median: frames[60], most }
  })
  console.log(`[${info.project.name}] fling: median ${fling.median.toFixed(1)} ms, p95 ${fling.p95.toFixed(1)} ms, worst ${fling.worst.toFixed(1)} ms, at most ${fling.most} tiles`)
  expect.soft(fling.most).toBeLessThanOrEqual(350)
  expect.soft(fling.worst).toBeLessThan(FRAME_FLOOR)

  // The scrubber: from the top to the very end in one drag.
  await page.evaluate(() => { (document.querySelector('[data-testid=photos-scroll]') as HTMLElement).scrollTop = 0 })
  const scrub = page.getByRole('scrollbar', { name: 'Scrub through the timeline' })
  const box = (await scrub.boundingBox())!
  const jump = page.evaluate(async () => {
    const frames: number[] = []
    let last = performance.now()
    let most = 0
    for (let i = 0; i < 60; i++) {
      await new Promise((r) => requestAnimationFrame(r))
      const now = performance.now()
      frames.push(now - last)
      last = now
      most = Math.max(most, document.querySelectorAll('.ph-tile').length)
    }
    return { worst: Math.max(...frames), most }
  })
  await page.mouse.move(box.x + box.width / 2, box.y + 2)
  await page.mouse.down()
  await page.mouse.move(box.x + box.width / 2, box.y + box.height - 1, { steps: 20 })
  await page.mouse.up()
  const j = await jump
  const end = await page.evaluate(() => {
    const el = document.querySelector('[data-testid=photos-scroll]') as HTMLElement
    return el.scrollTop + el.clientHeight >= el.scrollHeight - 2
  })
  console.log(`[${info.project.name}] scrubber end to end: worst frame ${j.worst.toFixed(1)} ms, at most ${j.most} tiles, at the end: ${end}`)
  expect(end).toBe(true)
  expect.soft(j.most).toBeLessThanOrEqual(350)
  expect.soft(j.worst).toBeLessThan(FRAME_FLOOR)
  // The oldest photos' pictures arrive after the jump.
  await expect.poll(() => page.locator('.ph-tile img.in').count(), { timeout: 20_000 }).toBeGreaterThan(5)
  await page.screenshot({ path: `screenshots/${info.project.name}/photos-bench-end.png` })
})
