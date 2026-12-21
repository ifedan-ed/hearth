// The Citations panel on touch screens, on a running Hearth (the go-live
// check's References walk, its second half; web/golive.config.ts, the
// first temporary account):
//
// - iPad (desktop project, an iPad's screen and touch in Chromium): the
//   desktop editor's Citations tab; the panel's text fields at 16px (no
//   zoom in iOS), its buttons at least 40px tall, the search menu, and a
//   work's details card inside the panel.
// - iPhone (iphone project, WebKit): the phone editor has no tabbed
//   toolbar; Citations is in its menu, its buttons in a sheet, and the
//   panel opens over the document; the same checks at 390px.
//
// Every step leaves a screenshot golive-refs-touch-*.png to be looked at.
import { expect, request, test, devices, type Frame, type Page, type TestInfo } from '@playwright/test'
import { shot as save, signIn, signedIn } from '../e2e/helpers'
import { dismiss, editor, loaded } from '../e2e/office-helpers'

const A = process.env.GOLIVE_A!
const PW = process.env.GOLIVE_PASSWORD!
const shot = (page: Page, info: TestInfo, name: string) => save(page, info, `golive-refs-touch-${name}`)
const run = Date.now().toString(36).slice(-5)

// session is an API session of the account, with its CSRF token.
async function session() {
  const base = process.env.E2E_BASE_URL!
  const ctx = await request.newContext({ baseURL: base, extraHTTPHeaders: { Origin: base } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: A, password: PW } })).json()).csrf as string
  const call = async (method: string, path: string, data?: unknown) => {
    const r = await ctx.fetch('/api/v1' + path, { method, data, headers: { 'X-CSRF-Token': csrf } })
    expect(r.status(), `${method} ${path}: ${await r.text()}`).toBeLessThan(300)
    return r.status() === 204 ? null : r.json()
  }
  return { ctx, call }
}

// world makes a collection of two works and a document to cite them in.
async function world(s: Awaited<ReturnType<typeof session>>, tag: string) {
  const lib = ((await s.call('GET', '/references/libraries')).libraries as { id: number; team?: number }[]).find((l) => !l.team)!.id
  const collName = `Touch ${tag} ${run}`
  const coll = (await s.call('POST', `/references/libraries/${lib}/collections`, { name: collName })).id as number
  for (const [family, year] of [['Alpha', 2019], ['Bravo', 2021]] as const) {
    await s.call('POST', `/references/libraries/${lib}/items`, { collection: coll, csl: { type: 'article-journal',
      title: `Handheld echocardiography in schools ${run} by ${family}`, author: [{ family: `${family}${run}`, given: 'A' }, { family: 'Okello', given: 'E' }],
      issued: { 'date-parts': [[year]] }, 'container-title': 'J Touch', abstract: 'Screening by nurses with a handheld device found early disease.' } })
  }
  const doc = await s.call('POST', '/office/new', { folder: '/', kind: 'document', name: `Touch ${tag} ${run}` })
  return { collName, doc }
}

async function panel(page: Page): Promise<Frame> {
  let f: Frame | undefined
  await expect.poll(() => (f = page.frames().find((x) => x.url().includes('/hearth-references/panel.html'))) !== undefined, { timeout: 30_000 }).toBe(true)
  return f!
}

// touchReady checks what a finger needs in the panel: text fields at 16px
// (iOS zooms the page for smaller ones), buttons 40px tall or more.
async function touchReady(p: Frame) {
  expect(await p.locator('#search').evaluate((n) => getComputedStyle(n).fontSize)).toBe('16px')
  const small = await p.locator('button:visible').evaluateAll((bs) => bs.filter((b) => b.getBoundingClientRect().height < 39.5).map((b) => b.textContent || b.getAttribute('aria-label')))
  expect(small, 'buttons under 40px').toEqual([])
}

// cardInside checks that the details card lies inside the panel's frame.
async function cardInside(p: Frame) {
  const card = p.getByRole('dialog')
  await expect(card).toBeVisible()
  const [b, vw, vh] = await card.evaluate((n) => [n.getBoundingClientRect().toJSON(), innerWidth, innerHeight] as const)
  expect(b.left).toBeGreaterThanOrEqual(0)
  expect(b.top).toBeGreaterThanOrEqual(0)
  expect(b.right).toBeLessThanOrEqual(vw + 0.5)
  expect(b.bottom).toBeLessThanOrEqual(vh + 0.5)
}

// walk is the same steps on both: the collection, the search menu, a
// work's details, Add to citation, then Insert and check the document list.
async function walk(page: Page, info: TestInfo, p: Frame, collName: string, name: string) {
  const places = p.getByRole('navigation', { name: 'Libraries and collections' })
  await places.getByRole('button', { name: new RegExp('^' + collName) }).tap()
  await expect(p.locator('#listing .result')).toHaveCount(2, { timeout: 30_000 })
  await expect(p.locator('#search')).toHaveAttribute('placeholder', `Search ${collName}`)
  await touchReady(p)
  await shot(page, info, `${name}-1-collection`)
  await p.getByRole('button', { name: 'Search options' }).tap()
  await expect(p.getByRole('menu')).toBeVisible()
  await touchReady(p)
  await shot(page, info, `${name}-2-menu`)
  await p.getByRole('menuitemradio', { name: 'Title, Creator, Year' }).tap()
  await p.locator('#search').fill(`Bravo${run}`)
  const libraryResults = p.locator('.group').filter({ has: p.getByRole('heading', { name: 'In your library', exact: true }) })
  const row = libraryResults.locator('.result', { hasText: 'by Bravo' })
  await expect(row).toBeVisible({ timeout: 30_000 })
  await shot(page, info, `${name}-3-search`)
  await row.locator('.title').tap()
  await expect(p.locator('#details-authors')).toContainText('Okello', { timeout: 30_000 })
  await expect(p.locator('#details-abstract')).toContainText('Screening by nurses')
  await cardInside(p)
  await touchReady(p)
  await shot(page, info, `${name}-4-details`)
  const card = p.getByRole('dialog')
  await card.getByRole('button', { name: 'Add to citation', exact: true }).tap()
  await expect(card.getByRole('button', { name: 'Remove from citation', exact: true })).toBeVisible()
  await card.getByRole('button', { name: 'Close', exact: true }).tap()
  await expect(card).toBeHidden()
  await expect(row.getByRole('button', { name: /^Add to the citation/ })).toHaveAttribute('aria-pressed', 'true')
  await expect(p.locator('#cluster .picked')).toHaveCount(1)
  await expect(p.locator('#cluster .picked')).toContainText('by Bravo')
  await touchReady(p)
  await shot(page, info, `${name}-5-gathered`)
  // Gathering a work does not write it. Read the editor's list after the tap.
  await p.locator('#cluster').getByRole('button', { name: 'Insert', exact: true }).tap()
  await expect(p.getByRole('status')).toHaveText('Citation inserted', { timeout: 60_000 })
  await p.getByRole('tab', { name: 'Citations', exact: true }).tap()
  await expect(p.locator('.doc-item .mark')).toHaveText(['(1)'], { timeout: 30_000 })
  await expect(p.locator('.doc-item .sub')).toHaveText([`Bravo${run} 2021`])
  await shot(page, info, `${name}-5-inserted`)
}

test('iPad: the Citations panel by touch', async ({ browser }, info) => {
  test.skip(info.project.name !== 'desktop', 'the iPad is drawn in the desktop project')
  test.setTimeout(600_000)
  const s = await session()
  const { collName, doc } = await world(s, 'iPad')
  const { defaultBrowserType: _, ...ipad } = devices['iPad Pro 11']
  void _
  const ctx = await browser.newContext({ ...ipad, baseURL: process.env.E2E_BASE_URL })
  const page = await ctx.newPage()
  page.on('pageerror', (e) => console.log(`pageerror: ${e.message}`))
  await signIn(page, A, PW)
  await signedIn(page)
  await page.goto('/office/' + doc.id)
  await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  const tab = ed.locator('.ribtab', { hasText: /^\s*Citations\s*$/ })
  await expect(tab).toBeVisible({ timeout: 30_000 })
  await tab.tap()
  await ed.locator('.btn-slot:visible').filter({ hasText: /^\s*Insert\s*citation\s*$/ }).first().tap()
  const p = await panel(page)
  await expect(p.getByRole('navigation', { name: 'Libraries and collections' })).toBeVisible({ timeout: 30_000 })
  await walk(page, info, p, collName, 'ipad')
  await ctx.close()
  await s.ctx.dispose()
})

test('iPhone: Citations from the phone editor\'s menu, the panel over the document', async ({ page }, info) => {
  test.skip(info.project.name !== 'iphone', 'the phone editor')
  test.setTimeout(600_000)
  page.on('pageerror', (e) => console.log(`pageerror: ${e.message}`))
  const s = await session()
  const { collName, doc } = await world(s, 'iPhone')
  await signIn(page, A, PW)
  await signedIn(page)
  await page.goto('/office/' + doc.id)
  await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  // The phone editor's menu (its settings button), then Citations and
  // Insert citation in the sheet of the tab's buttons. Taps where they
  // are drawn: WebKit's hit test names an icon's <use> as covering it.
  const tapOn = async (loc: ReturnType<Frame['locator']>) => {
    await expect(loc).toBeVisible({ timeout: 30_000 })
    // A sheet that is still sliding in drops a tap.
    await page.waitForTimeout(700)
    const b = (await loc.boundingBox())!
    await page.touchscreen.tap(b.x + b.width / 2, b.y + b.height / 2)
  }
  // The document editor opens in its reader; its pencil starts editing
  // (Citations, like Document Settings, is an editing tool).
  const pencil = ed.locator('.fab')
  if (await pencil.isVisible()) {
    await pencil.tap()
    await expect(pencil).toBeHidden()
  }
  await tapOn(ed.locator('#btn-settings').first())
  await tapOn(ed.locator('.list li', { hasText: /^\s*Citations\s*$/ }).first())
  await expect(ed.locator('.actions-modal.modal-in')).toBeVisible({ timeout: 10_000 })
  await shot(page, info, 'iphone-0-menu')
  await tapOn(ed.locator('.actions-modal.modal-in .actions-button', { hasText: 'Insert citation' }))
  const p = await panel(page)
  await expect(p.getByRole('navigation', { name: 'Libraries and collections' })).toBeVisible({ timeout: 30_000 })
  // The panel fills the phone's width.
  const w = await p.evaluate(() => innerWidth)
  expect(w).toBeGreaterThan(370)
  await walk(page, info, p, collName, 'iphone')
  // Close takes the panel away; the document is there again.
  await tapOn(ed.locator('.plugin-window-popup .plugin-window-close'))
  await expect(ed.locator('.plugin-window-popup')).toHaveCount(0, { timeout: 10_000 })
  await shot(page, info, 'iphone-6-closed')
  // The menu lists the add-ins' own tabs only (Citations, AI Tools), never
  // a second Review or Home for buttons that live on the editor's tabs.
  await tapOn(ed.locator('#btn-settings').first())
  // (the phone editor keeps the menu it opened first in the page beside
  // the new one: one menu's list is counted)
  const menu = ed.locator('.modal-in .list').last()
  await expect(menu.locator('li', { hasText: /^\s*Citations\s*$/ })).toHaveCount(1)
  await expect(menu.locator('li', { hasText: /^\s*(Review|Home)\s*$/ })).toHaveCount(0)
  await shot(page, info, 'iphone-7-menu-again')
  await s.ctx.dispose()
})
