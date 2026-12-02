// A file's details pane (screens/files/Details.tsx): the summary on top,
// the sections as headers that open in place (Sharing open first), the
// keyboard and the roles, Versions (compare, name, restore), Activity
// newest first, the phone's full-height sheet that Back closes, and how
// long the pane and each section take to open. Desktop, phone and the
// iPhone (WebKit).
import { expect, request, test, type Page, type TestInfo } from '@playwright/test'
import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { isPhone, makeUser, openDetails, password, section, shot, signIn, signedIn, unique } from './helpers'

// Where the before/after pictures for the record go, when asked for.
const SHOTS = process.env.DETAILS_SHOTS

// seed makes a text file with two kept versions, a comment, a person and
// a link it is shared with, and a picture with a preview.
async function seed(baseURL: string, info: TestInfo) {
  const who = unique(info, 'dp')
  const friend = unique(info, 'dpf')
  await makeUser(baseURL, who, { displayName: 'Dana Details' })
  const f = await makeUser(baseURL, friend, { displayName: 'Felix Friend' })
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: who, password } })).json()).csrf as string
  const h = { 'X-CSRF-Token': csrf }
  // Versions saved seconds apart are thinned to one: each is named as
  // soon as it is kept, before the next write.
  const drafts = ['first draft\nline two\nline three\n', 'second draft\nline two\nline three\n', 'second draft\nline two\nline three\nline four\n']
  for (const [i, body] of drafts.entries()) {
    await ctx.put('/api/v1/files/content?path=%2Freport.txt', { data: body, headers: h })
    if (i === 0) continue
    const vs = (await (await ctx.get('/api/v1/files/versions?path=%2Freport.txt')).json()).versions as { id: number }[]
    await ctx.patch(`/api/v1/files/versions/${vs[0].id}`, { data: { path: '/report.txt', label: `Draft ${i}` }, headers: h })
  }
  await ctx.post('/api/v1/files/comments', { data: { path: '/report.txt', body: 'Ready for review' }, headers: h })
  await ctx.post('/api/v1/shares', { data: { path: '/report.txt', type: 'user', withId: f.id, permissions: 1 }, headers: h })
  await ctx.post('/api/v1/shares', { data: { path: '/report.txt', type: 'link', permissions: 1 }, headers: h })
  await ctx.dispose()
  return who
}

// timed clicks what matches click (by its text or name) inside the page
// and counts, in the page's own clock, until ready is in the pane with
// nothing still loading in it.
async function timed(page: Page, click: string, text: string, ready: string): Promise<number> {
  return page.evaluate(([click, text, ready]) => new Promise<number>((res) => {
    const el = [...document.querySelectorAll<HTMLElement>(click)].find((b) => b.textContent?.trim() === text || b.getAttribute('aria-label') === text || b.querySelector('.dp-label')?.textContent === text)!
    const t0 = performance.now()
    el.click()
    const tick = () => {
      const side = document.querySelector('aside.app-sidebar')
      if (side && !side.querySelector('.loading, [aria-busy=true]') && side.querySelector(ready)) res(performance.now() - t0)
      else requestAnimationFrame(tick)
    }
    tick()
  }), [click, text, ready] as const)
}

test('the details pane: summary, sections, keyboard, versions, activity', async ({ page, baseURL }, info) => {
  const who = await seed(baseURL!, info)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files')
  const details = await openDetails(page, 'report.txt')

  // The summary: name, size, modified, owner, folder.
  await expect(details.getByRole('heading', { level: 2, name: 'report.txt' })).toBeVisible()
  const facts = details.locator('.dp-facts')
  for (const t of ['Size', 'Modified', 'Owner', 'Folder']) await expect(facts.getByText(t, { exact: true })).toBeVisible()
  await expect(facts.getByText('Dana Details')).toBeVisible()

  // The sections, in order, as headers (no tabs); Sharing open, the rest
  // closed and not loaded.
  await expect(details.getByRole('tab')).toHaveCount(0)
  const heads = details.locator('.dp-head button')
  // A text file can be made a PDF where the PDF engine and the office
  // converter run (scripts/e2e-server.sh): the PDF module's section then
  // comes last.
  const convert = !!process.env.E2E_OFFICE_RELAY && !!process.env.E2E_OFFICE_JWT_SECRET && existsSync(join(import.meta.dirname, '../../pdf/bin/hearth-pdf'))
  // Chat is Talk's (a file's own chat; talk.spec covers it).
  await expect(heads.locator('.dp-label')).toHaveText(['Sharing', 'Chat', 'Activity', 'Versions', 'Comments', 'Tags', ...(convert ? ['PDF'] : [])])
  await expect(heads.first()).toHaveAttribute('aria-expanded', 'true')
  for (const i of [1, 2, 3, 4, 5]) await expect(heads.nth(i)).toHaveAttribute('aria-expanded', 'false')
  await expect(details.getByRole('button', { name: 'Comments 1' })).toBeVisible()
  await expect(details.getByRole('region', { name: 'Sharing' }).getByLabel('Role of Felix Friend')).toHaveValue('view')

  // Keyboard: Tab reaches the headers, Enter and Space open and close.
  const activityHead = details.getByRole('button', { name: 'Activity', exact: true })
  await activityHead.focus()
  await page.keyboard.press('Enter')
  await expect(activityHead).toHaveAttribute('aria-expanded', 'true')
  await page.keyboard.press('Space')
  await expect(activityHead).toHaveAttribute('aria-expanded', 'false')
  await page.keyboard.press('Tab')
  await expect(details.getByRole('button', { name: 'Versions', exact: true })).toBeFocused()

  // Activity: newest first, with who did it.
  const activity = await section(details, 'Activity')
  const rows = activity.locator('.feed li')
  await expect(rows.first()).toContainText('Dana Details shared report.txt as a link')
  await expect(rows.last()).toContainText('Dana Details created report.txt')

  // Versions: the current one on top, then the named ones.
  const versions = await section(details, 'Versions')
  const list = versions.getByRole('list', { name: 'Versions' })
  await expect(list.locator('li').first()).toContainText('Current')
  await expect(list.getByText('Draft 2')).toBeVisible()
  await shot(page, info, 'details-pane-versions')

  // Compare the first draft with now: one line changed, one added.
  const first = list.locator('li').filter({ hasText: 'Draft 1' })
  await first.getByRole('button', { name: 'Compare with current' }).click()
  const cmp = page.getByRole('dialog', { name: 'Compare with current' })
  const table = cmp.getByRole('table', { name: 'Changed lines' })
  await expect(table.locator('.dp-diff-line.removed')).toHaveText([/first draft/])
  await expect(table.locator('.dp-diff-line.added')).toHaveText([/second draft/, /line four/])
  await expect(cmp.getByText('+2')).toBeVisible()
  await shot(page, info, 'details-pane-compare')
  await cmp.getByRole('button', { name: 'Close' }).click()

  // Rename a version from its menu.
  await first.getByRole('button', { name: 'More for this version' }).click()
  await page.getByRole('menuitem', { name: 'Rename version' }).click()
  await versions.getByLabel('Version name').fill('Before review')
  await versions.getByRole('button', { name: 'Save' }).click()
  await expect(list.getByText('Before review')).toBeVisible()

  // Restore it: the file has the first draft again.
  await list.locator('li').filter({ hasText: 'Before review' }).getByRole('button', { name: 'Restore version' }).click()
  await page.getByRole('dialog', { name: 'Restore' }).getByRole('button', { name: 'Restore' }).click()
  await expect(page.getByText('Version restored')).toBeVisible()
  expect(await (await page.request.get('/api/v1/files/content?path=/report.txt')).text()).toBe('first draft\nline two\nline three\n')

  // What is open is remembered: a new pane opens Sharing, Activity and
  // Versions again.
  await details.getByRole('button', { name: 'Close details' }).click()
  const again = await openDetails(page, 'report.txt')
  for (const name of ['Sharing', 'Activity', 'Versions']) await expect(again.getByRole('button', { name, exact: true })).toHaveAttribute('aria-expanded', 'true')
})

test('the details pane on a phone: a full-height sheet that Back closes', async ({ page, baseURL }, info) => {
  test.skip(!isPhone(info), 'phone width only')
  const who = await seed(baseURL!, info)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files')
  const details = await openDetails(page, 'report.txt')
  // Over the whole window, the header included.
  const box = (await page.locator('.app-sidebar-slot').boundingBox())!
  const vp = page.viewportSize()!
  expect(box.y).toBe(0)
  expect(Math.round(box.height)).toBe(vp.height)
  expect(Math.round(box.width)).toBe(vp.width)
  // Fields are 16 px or more, controls 44 px or more (touch screens).
  await section(details, 'Tags')
  const small = await details.evaluate((el) => {
    const out: string[] = []
    for (const f of el.querySelectorAll<HTMLElement>('input:not([type=checkbox]), select, textarea')) {
      if (f.getBoundingClientRect().width && parseFloat(getComputedStyle(f).fontSize) < 16) out.push(`font ${f.getAttribute('aria-label')}`)
    }
    if (matchMedia('(pointer: coarse)').matches) {
      for (const b of el.querySelectorAll<HTMLElement>('button, select, input:not([type=checkbox])')) {
        const r = b.getBoundingClientRect()
        if (r.width && r.height < 43.5) out.push(`height ${b.getAttribute('aria-label') ?? b.textContent?.trim()} ${r.height}`)
      }
    }
    return out
  })
  expect(small).toEqual([])
  // Nothing wider than the window.
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await shot(page, info, 'details-pane-phone')
  await page.goBack()
  await expect(details).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Actions for report.txt' })).toBeVisible()
})

test('the details pane: open times and pictures', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop' && info.project.name !== 'phone', 'measured in Chromium')
  const who = await seed(baseURL!, info)
  await signIn(page, who, password)
  await signedIn(page)
  const times: Record<string, number[]> = {}
  const add = (k: string, ms: number) => (times[k] ??= []).push(Math.round(ms * 10) / 10)
  for (let run = 0; run < 11; run++) {
    await page.evaluate(() => localStorage.removeItem('hearth.details.open'))
    await page.goto('/files')
    await page.getByRole('button', { name: 'Actions for report.txt' }).click()
    // The pane with Sharing ready (what it opens on).
    add('pane', await timed(page, '[role=menuitem]', 'Details', '.share-links'))
    for (const [name, ready] of [['Activity', '.feed li'], ['Versions', '[aria-label="Restore version"]'], ['Comments', '.comment-box'], ['Tags', '[aria-label="Add a tag"]']]) {
      add(name, await timed(page, '.dp-head button', name, ready))
    }
  }
  const med = (xs: number[]) => [...xs].sort((x, y) => x - y)[Math.floor(xs.length / 2)]
  const summary = Object.fromEntries(Object.entries(times).map(([k, xs]) => [k, med(xs)]))
  console.log(`details-pane ${info.project.name} medians (ms)`, JSON.stringify(summary), JSON.stringify(times))
  // A ceiling with room for the busy shared machine (medians of 50-80 ms
  // there at a load of 45; performance.md, "A file's details pane"):
  // it catches a section that starts loading something big or slow.
  for (const [k, v] of Object.entries(summary)) expect(v, k).toBeLessThan(150)

  if (!SHOTS) return
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await page.evaluate(() => localStorage.removeItem('hearth.details.open'))
    await page.goto('/files')
    const details = await openDetails(page, 'report.txt')
    await expect(details.locator('.share-links')).toBeVisible()
    await page.waitForTimeout(400)
    await page.screenshot({ path: `${SHOTS}/${info.project.name}-${scheme}-sharing.png` })
    await details.getByRole('button', { name: 'Sharing', exact: true }).click()
    await section(details, 'Versions')
    await section(details, 'Activity')
    await page.waitForTimeout(400)
    await page.screenshot({ path: `${SHOTS}/${info.project.name}-${scheme}-versions.png` })
    await details.getByRole('button', { name: 'Versions', exact: true }).click()
    await details.getByRole('button', { name: 'Activity', exact: true }).click()
    await page.waitForTimeout(300)
    await page.screenshot({ path: `${SHOTS}/${info.project.name}-${scheme}-closed.png` })
  }
})

// A PDF's version compared with now goes through the PDF engine's own
// comparison (the PDF workspace's Compare view), not a text redline.
test('a PDF version compared with the current file, side by side', async ({ page, baseURL }, info) => {
  test.skip(!existsSync(join(import.meta.dirname, '../../pdf/bin/hearth-pdf')), 'needs the PDF engine (pdf/bin)')
  const who = unique(info, 'dpp')
  await makeUser(baseURL!, who)
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: who, password } })).json()).csrf as string
  const h = { 'X-CSRF-Token': csrf }
  for (const f of ['abstract.pdf', 'doc.pdf']) {
    await ctx.put('/api/v1/files/content?path=%2Fpaper.pdf', { data: readFileSync(join(import.meta.dirname, 'fixtures', f)), headers: h })
  }
  const vs = (await (await ctx.get('/api/v1/files/versions?path=%2Fpaper.pdf')).json()).versions as { id: number }[]
  await ctx.patch(`/api/v1/files/versions/${vs[0].id}`, { data: { path: '/paper.pdf', label: 'Abstract' }, headers: h })
  await ctx.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files')
  const details = await openDetails(page, 'paper.pdf')
  const versions = await section(details, 'Versions')
  await versions.locator('li').filter({ hasText: 'Abstract' }).getByRole('button', { name: 'Compare with current' }).click()
  const dialog = page.getByRole('dialog', { name: /→ paper\.pdf/ })
  await expect(dialog).toBeVisible({ timeout: 60_000 })
  await shot(page, info, 'details-pane-pdf-compare')
})
