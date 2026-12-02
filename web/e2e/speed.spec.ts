// Speed: time to a usable screen (the app's own "hearth-usable" mark,
// from navigation start) and the bytes it took, for the sign-in screen and
// for Home when signed in. Printed, and held under limits that catch a
// regression.
import { expect, test, type Page } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'

async function measure(page: Page, path: string) {
  await page.goto(path, { waitUntil: 'load' })
  await page.waitForFunction(() => performance.getEntriesByName('hearth-usable').length > 0)
  return page.evaluate(() => {
    const usable = performance.getEntriesByName('hearth-usable')[0].startTime
    const res = performance.getEntriesByType('resource') as PerformanceResourceTiming[]
    const nav = performance.getEntriesByType('navigation')[0] as PerformanceNavigationTiming
    const js = res.filter((r) => r.name.endsWith('.js'))
    // What the screen needed is what was asked for by the time it was
    // usable; what comes after (the header's menus, fetched when the page
    // is idle: performance.md, "The header and the launcher") is counted
    // apart. Counted together, the test passed or failed by when it read
    // the list, a few milliseconds either side of the idle fetch.
    const needed = res.filter((r) => r.startTime <= usable)
    return {
      usableMs: Math.round(usable),
      requests: needed.length + 1,
      // By name, so a request over the budget says which it is.
      asked: needed.map((r) => new URL(r.name).pathname),
      later: res.filter((r) => r.startTime > usable).map((r) => new URL(r.name).pathname),
      jsBytes: js.reduce((n, r) => n + r.encodedBodySize, 0),
      pageBytes: nav.encodedBodySize,
    }
  })
}

test('time to a usable screen', async ({ page, baseURL }, info) => {
  const cold = await measure(page, '/')
  const warm = await measure(page, '/')
  const name = unique(info, 'sp')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  const home = await measure(page, '/')
  console.log(`[${info.project.name}] sign-in cold ${JSON.stringify(cold)}; sign-in warm ${JSON.stringify(warm)}; home signed in ${JSON.stringify(home)}`)
  expect(home.usableMs).toBeLessThan(1500)
  expect(cold.usableMs).toBeLessThan(1500)
  // Signed in, Home needs the page (its data comes in the page), its
  // script (with the bundler's runtime) and style, and the layout's own
  // chunk and styles: 8 on Files first, 9 on Overview (docs/performance.md,
  // "Home's three layouts").
  expect(home.requests).toBeLessThanOrEqual(9)
  // After it: the header's menus, fetched at idle, and nothing else: their
  // script and style, and the small helpers chunk ("common") they share
  // with most screens when the screen did not load it already (Files
  // first does not; Overview does). Before and after together, Home asks
  // for no more than it did when its widgets needed that chunk: 9 and 2.
  expect(home.later.filter((p) => !/^\/assets\/(menus|common)-[\w-]+\.(js|css)$/.test(p))).toEqual([])
  expect(home.requests + home.later.length).toBeLessThanOrEqual(11)
})
