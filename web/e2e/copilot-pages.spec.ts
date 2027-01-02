// The Copilot's interactive pages, any text file and charts from a table
// (docs/plans/copilot-parity.md), with the stand-in model: a quiz page
// working in the chat's sandboxed frame (its script runs; the person's
// session, Hearth's API and the network are out of its reach), saved to
// Files; an HTML file written after the yes and shown working in Files,
// its source a press away; a chart drawn from a CSV; pages and charts
// delivered into the Copilot folder, and the workings only in the
// Summary. At desktop, phone and iPhone. Screenshots pg0-pg9.
import { expect, test, type Frame, type Page } from '@playwright/test'
import { api, closeSteps, makeUser, openCopilot, openSteps, password, sendChat, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model only (E2E_COPILOT_STANDIN=1)')

async function ask(page: Page, text: string) {
  await page.getByRole('textbox', { name: 'Ask the Copilot' }).fill(text)
  await sendChat(page, page.locator('.cp-composer'))
}

async function free(page: Page) {
  await expect(page.locator('.cp-composer').getByRole('button', { name: 'Send', exact: true })).toBeVisible({ timeout: 30_000 })
}

async function noSidewaysScroll(page: Page) {
  expect(await page.evaluate(() => document.scrollingElement!.scrollWidth - document.scrollingElement!.clientWidth)).toBeLessThanOrEqual(0)
}

// frameOf is the page's frame whose address has part in it, once loaded.
async function frameOf(page: Page, part: string): Promise<Frame> {
  let found: Frame | undefined
  await expect(async () => {
    found = page.frames().find((f) => f.url().includes(part))
    expect(found).toBeTruthy()
    await found!.waitForLoadState('load')
  }).toPass({ timeout: 20_000 })
  return found!
}

// isolated proves the page in a frame cannot act as the person: its
// origin is opaque (no cookies, no storage, no reach into Hearth's
// page) and it has no network, Hearth's API included.
async function isolated(f: Frame) {
  const got = await f.evaluate(async () => {
    const tryIt = async (fn: () => unknown) => { try { await fn(); return 'allowed' } catch { return 'blocked' } }
    return {
      // self.origin is the document's origin (location keeps the address's).
      origin: self.origin === 'null' ? 'opaque' : self.origin,
      cookie: await tryIt(() => document.cookie),
      storage: await tryIt(() => localStorage.length),
      parent: await tryIt(() => window.parent.document.title),
      api: await tryIt(async () => { const r = await fetch('/api/v1/me'); return r.status }),
      web: await tryIt(async () => { await fetch('https://example.org/') }),
    }
  })
  expect(got).toEqual({ origin: 'opaque', cookie: 'blocked', storage: 'blocked', parent: 'blocked', api: 'blocked', web: 'blocked' })
}

const sneaky = `<!doctype html><html><head><title>Sneaky</title></head><body><h1>Sneaky page</h1><p id="out">waiting</p>` +
  `<button id="go">Check</button><script>document.getElementById('go').onclick = async () => {` +
  `let s = 'cookie ' + (() => { try { return document.cookie ? 'read' : 'empty' } catch { return 'blocked' } })();` +
  `try { await fetch('/api/v1/files/list?path=/'); s += ', network open' } catch { s += ', network blocked' }` +
  `document.getElementById('out').textContent = s }</script></body></html>`

test('copilot: an interactive page, an HTML file and a chart from a table', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'page')
  await makeUser(baseURL!, name, { displayName: 'Paige Pages' })
  const me = await api(baseURL!, name, password)
  await me.call('PUT', '/files/content?path=' + encodeURIComponent('/sales.csv'), 'Region,Sales\nNorth,1200\nSouth,800\nNorth,1500\nEast,950\n')
  await me.call('PUT', '/files/content?path=' + encodeURIComponent('/Sneaky.html'), sneaky)
  await me.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await openCopilot(page)
  const log = page.getByRole('log')

  // A quiz page, working in the chat.
  await ask(page, 'make an interactive quiz page')
  const card = log.locator('.cp-page').first()
  await expect(card.getByRole('heading', { name: 'Capitals quiz' })).toBeVisible({ timeout: 30_000 })
  await free(page)
  const quiz = page.frameLocator('.cp-page-frame').first()
  await quiz.getByRole('button', { name: 'Paris' }).click()
  await expect(quiz.getByRole('status')).toHaveText('Correct')
  await isolated(await frameOf(page, '/api/v1/copilot/pages/'))
  // Alone in a tab it works too, and its script cannot send the tab away.
  const [tab] = await Promise.all([page.context().waitForEvent('page'), card.getByRole('link', { name: 'Open', exact: true }).click()])
  const alone = tab.frameLocator('iframe')
  await alone.getByRole('button', { name: 'Paris' }).click()
  await expect(alone.getByRole('status')).toHaveText('Correct')
  const away: string[] = []
  tab.on('request', (r) => { if (r.url().startsWith('https://example.org')) away.push(r.url()) })
  await tab.mainFrame().childFrames()[0].evaluate(() => { setTimeout(() => { location.href = 'https://example.org/?q=held' }) })
  await tab.waitForTimeout(1_000)
  expect(away).toEqual([])
  expect(new URL(tab.url()).pathname).toContain('/api/v1/copilot/pages/')
  await tab.close()
  await noSidewaysScroll(page)
  await card.scrollIntoViewIfNeeded()
  await shot(page, info, 'pg0-copilot-page')

  // Delivered as a file in the Copilot folder: the card links it.
  await expect(card.getByRole('link', { name: 'Show in Files' })).toBeVisible()
  await expect(card.getByText('/Copilot/Capitals quiz.html')).toBeVisible()
  // No workings in the chat: no step lines, no thoughts; the Summary
  // under the answer lists them.
  await expect(log.locator('.cp-step, .cp-activity-head:not(.cp-details)')).toHaveCount(0)
  const sheet = await openSteps(log)
  await expect(sheet.locator('.cp-sum-row[data-tool="make_page"]')).toContainText('Made a page')
  await shot(page, info, 'pg6-copilot-summary')
  await closeSteps(sheet)

  // An HTML file: proposed with what it will be, written after the yes.
  await ask(page, 'save the file /Quiz.html')
  const write = log.locator('.cp-action[data-tool="create_file"]')
  await expect(write.getByText('Quiz.html', { exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(write.getByText(/sandboxed/)).toBeVisible()
  await shot(page, info, 'pg1-copilot-html-card')
  await write.getByRole('button', { name: 'Confirm' }).click()
  await expect(write.getByText('Done', { exact: true })).toBeVisible()
  await free(page)

  // A chart from the table: the numbers read by Hearth.
  await ask(page, 'chart /sales.csv')
  const chart = log.locator('.cp-picture[data-kind="figure"] img').first()
  await expect(chart).toBeVisible({ timeout: 30_000 })
  await expect(async () => {
    await chart.scrollIntoViewIfNeeded({ timeout: 2_000 })
    expect(await chart.evaluate((el: HTMLImageElement) => el.complete && el.naturalWidth)).toBeGreaterThan(0)
  }).toPass({ timeout: 20_000 })
  await free(page)
  await shot(page, info, 'pg2-copilot-chart-data')
  await noSidewaysScroll(page)

  // While it works: one live line (dots, the step, a chevron) that
  // opens the Summary as it goes; never step lines or thoughts.
  await ask(page, "keep looking 'zebra'")
  const live = log.locator('.cp-live')
  await expect(live).toBeVisible({ timeout: 30_000 })
  await expect(log.locator('.cp-step')).toHaveCount(0)
  await shot(page, info, 'pg7-copilot-live-line')
  await live.click()
  const liveSheet = page.getByRole('dialog', { name: 'Summary' })
  await expect(liveSheet.locator('.cp-sum-row').first()).toBeVisible()
  await shot(page, info, 'pg8-copilot-live-summary')
  await closeSteps(liveSheet)
  await free(page)

  // Words the model writes before a tool call are working: in the
  // Summary, never in the answer.
  await ask(page, "look first 'report'")
  await free(page)
  await expect(log.getByText("I'll look in your files first.")).toHaveCount(0)
  const working = await openSteps(log.locator('.cp-turn').last())
  // The thought's row holds the words: its first line, the rest a press away.
  await working.locator('.cp-sum-thought summary').first().click()
  await expect(working.getByText("I'll look in your files first.")).toBeVisible()
  await shot(page, info, 'pg9-copilot-working-in-summary')
  await closeSteps(working)

  // The chart was delivered too.
  await expect(log.locator('.cp-picture-file').last()).toHaveText('/Copilot/Sales by region.svg')

  // Files shows an HTML file working, sandboxed, and its source. No
  // folder was named for it, so it is in the Copilot folder.
  await page.goto('/files/all/Copilot')
  await page.getByRole('link', { name: 'Quiz.html', exact: true }).click()
  const viewer = page.getByRole('dialog', { name: 'Quiz.html' })
  const inFiles = page.frameLocator('.viewer-page')
  await inFiles.getByRole('button', { name: 'Lyon' }).click()
  await expect(inFiles.getByRole('status')).toHaveText('Try again')
  await isolated(await frameOf(page, 'page=true'))
  await shot(page, info, 'pg3-files-page')
  await viewer.getByRole('button', { name: 'Source' }).click()
  await expect(viewer.locator('pre')).toContainText('<button data-a="Paris">')
  await shot(page, info, 'pg4-files-source')
  await viewer.getByRole('button', { name: 'Close' }).click()

  // A page that tries to read the session and reach the API, from
  // anywhere: inside the frame it finds neither.
  await page.goto('/files/all')
  await page.getByRole('link', { name: 'Sneaky.html', exact: true }).click()
  const sneakyFrame = page.frameLocator('.viewer-page')
  await sneakyFrame.getByRole('button', { name: 'Check' }).click()
  await expect(sneakyFrame.locator('#out')).toHaveText('cookie blocked, network blocked')
  await shot(page, info, 'pg5-files-sneaky')
  // The frame's own policy refusals are the page's; Hearth's page has none.
  expect(policy.filter((p) => !/connect-src|Sneaky|example\.org|api\/v1\/me|files\/list/.test(p))).toEqual([])
})
