// The search's groups (docs/decisions.md, 2026-12-02, "Search: one
// group, page by page"): the header's box shows a few of each kind and
// Show all; a group's page lists a page of it with Next, which
// brings the next page (keyboard focus on its first result); the tabs
// switch between All and the groups; the address keeps the term and the
// group, so back, forward and a reload come back to them. At desktop,
// phone and on the iPhone (WebKit), with no sideways scroll at phone
// width and every target 44 px tall on touch.
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

// Where the pictures for the report go, besides shot()'s own.
const SHOTS = process.env.SEARCH_SHOTS

async function picture(page: Page, project: string, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${project}-${name}.png` })
}

test('a group of results, page by page', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const who = unique(info, 'peo')
  await makeUser(baseURL!, who)
  const c = await api(baseURL!, who, password)
  await c.call('POST', '/files/folder', { path: '/Garden' })
  // 27 files by name: one header page of 8, a group's pages of 20 and 7.
  for (let i = 0; i < 27; i++) await c.call('PUT', `/files/content?path=${encodeURIComponent(`/Garden/peony bed ${String(i).padStart(2, '0')}.txt`)}`, `Row ${i}`)
  await c.dispose()

  await signIn(page, who, password)
  await signedIn(page)
  if (isPhone(info)) await page.getByRole('button', { name: 'Search', exact: true }).click()
  await page.getByRole('combobox', { name: 'Search' }).fill('peony')
  const box = page.getByRole('listbox', { name: 'Search results' })
  // Three among the best, three under Files.
  await expect(box.getByRole('option', { name: /peony bed/ })).toHaveCount(6)
  await expect(box.getByRole('option', { name: 'All results' })).toBeVisible()
  await picture(page, info.project.name, '1-header')
  // 8 by name, more once the index has read some of them.
  await box.getByRole('option', { name: /^Files \d+\+, show all$/ }).click()

  // The group's page: Files chosen, the first 20, then Next.
  await expect(page).toHaveURL(/\/search\?q=peony&group=files$/)
  await expect(page.getByRole('heading', { name: 'Search', level: 1 })).toBeVisible()
  const tabs = page.getByRole('navigation', { name: 'Search groups' })
  await expect(tabs.getByRole('link', { name: 'Files', exact: true })).toHaveAttribute('aria-current', 'page')
  const rows = page.locator('.search-list > li')
  await expect(rows).toHaveCount(20)
  await expect(page.getByRole('searchbox', { name: 'Search' })).toHaveValue('peony')
  await noSideways(page)
  await picture(page, info.project.name, '2-group')
  await shot(page, info, 'search-groups-01-group')
  const more = page.getByRole('button', { name: 'Next', exact: true })
  const names = await rows.locator('.found-name').allTextContents()
  await more.click()
  await expect(rows).toHaveCount(7)
  await expect(more).toBeDisabled()
  // The first result has the focus; every name is there once.
  await expect(rows.first().getByRole('link')).toBeFocused()
  names.push(...await rows.locator('.found-name').allTextContents())
  expect(new Set(names).size).toBe(27)
  await picture(page, info.project.name, '3-page-two')

  // Everything: the best, then each kind's few, with Show all on Files.
  await tabs.getByRole('link', { name: 'Everything', exact: true }).click()
  await expect(page).toHaveURL(/\/search\?q=peony$/)
  const group = page.getByRole('region', { name: 'Files' })
  await expect(group.locator('.search-list > li')).toHaveCount(5)
  await expect(group.getByRole('link', { name: 'Show all Files' })).toBeVisible()
  await noSideways(page)
  await picture(page, info.project.name, '4-all')
  await shot(page, info, 'search-groups-02-all')

  // Back to the group, forward to All, and a reload keeps the group.
  await page.goBack()
  await expect(page).toHaveURL(/group=files&page=2$/)
  // On the page it was left at.
  await expect(rows).toHaveCount(7)
  await page.goForward()
  await expect(page).toHaveURL(/\/search\?q=peony$/)
  await group.getByRole('link', { name: 'Show all Files' }).click()
  await expect(page).toHaveURL(/group=files$/)
  await page.reload()
  await expect(tabs.getByRole('link', { name: 'Files', exact: true })).toHaveAttribute('aria-current', 'page')
  await expect(rows).toHaveCount(20)

  // A new term typed on the page keeps the group.
  await page.getByRole('searchbox', { name: 'Search' }).fill('peony bed 2')
  await expect(page).toHaveURL(/q=peony%20bed%202&group=files$/)
  await expect(rows.nth(6)).toContainText('peony bed 2')
  // With a time, the whole search has brought more than a page of the kind
  // already: its pages turn all the same.
  await page.goto('/search?q=peony&when=year')
  await expect(page.getByRole('status').filter({ hasText: /^\d+ results$/ })).toBeVisible()
  await tabs.getByRole('link', { name: /^Files/ }).click()
  await expect(rows).toHaveCount(20)
  await more.click()
  await expect(rows).toHaveCount(7)
  // The phone's dark look.
  await page.emulateMedia({ colorScheme: 'dark' })
  await picture(page, info.project.name, '5-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  expect(policy).toEqual([])
})

// noSideways fails when the page scrolls sideways (the tabs scroll inside
// their own row), a tab runs into the next, or, on touch, a tab or result
// is under 44 px tall.
async function noSideways(page: Page) {
  const faults = await page.evaluate(() => {
    const out: string[] = []
    const doc = document.documentElement
    if (doc.scrollWidth > doc.clientWidth + 1) out.push(`page ${doc.scrollWidth} wide in ${doc.clientWidth}`)
    // No kind's name over the next one's in the phone's row.
    const tabs = [...document.querySelectorAll<HTMLElement>('.search-kinds a')]
    for (let i = 1; i < tabs.length; i++) {
      const a = tabs[i - 1].getBoundingClientRect(), b = tabs[i].getBoundingClientRect()
      if ((b.top < a.bottom - 1 && b.left < a.right - 1) || tabs[i - 1].scrollWidth > tabs[i - 1].clientWidth + 1) out.push(`${tabs[i - 1].textContent} runs into ${tabs[i].textContent}`)
    }
    if (matchMedia('(pointer: coarse)').matches) {
      for (const el of document.querySelectorAll<HTMLElement>('.search-kinds a, .search-list a, .search-more button, .search-head a')) {
        const r = el.getBoundingClientRect()
        if (r.height && r.height < 44) out.push(`${el.textContent?.trim().slice(0, 20)} is ${Math.round(r.height)} px tall`)
      }
    }
    return out
  })
  expect(faults).toEqual([])
}

// Words inside documents can take seconds to look through on a full
// index. The box said "No results" until they had, over files whose names
// matched; and a slow answer for an older term could replace the newer's.
test('names show while the contents are still searched, and an old answer is dropped', async ({ page, baseURL }, info) => {
  const who = unique(info, 'peow')
  await makeUser(baseURL!, who)
  const c = await api(baseURL!, who, password)
  for (const name of ['peony list', 'tulip list']) await c.call('PUT', `/files/content?path=${encodeURIComponent(`/${name}.txt`)}`, 'Row')
  await c.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  const held: (() => void)[] = []
  await page.route('**/api/v1/index/search?*', async (r) => { await new Promise<void>((go) => held.push(go)); await r.continue().catch(() => {}) })
  if (isPhone(info)) await page.getByRole('button', { name: 'Search', exact: true }).click()
  const field = page.getByRole('combobox', { name: 'Search' }), box = page.getByRole('listbox', { name: 'Search results' })
  await field.fill('nothingofthename')
  await expect.poll(() => held.length).toBeGreaterThan(0)
  await expect(page.locator('.search-results')).toHaveText('Searching…')
  await field.fill('peony')
  await expect(box.getByRole('option', { name: /peony list/ })).toBeVisible()
  const first = held.length
  await field.fill('tulip')
  await expect(box.getByRole('option', { name: /tulip list/ })).toBeVisible()
  for (const go of held.splice(0, first)) go()
  await page.waitForTimeout(500)
  await expect(box.getByRole('option', { name: /tulip list/ })).toBeVisible()
  await expect(box.getByRole('option', { name: /peony list/ })).toHaveCount(0)
  await field.fill('nothingofthename')
  await page.unroute('**/api/v1/index/search?*')
  for (const go of held.splice(0)) go()
  await field.fill('nothingofthenameeither')
  await expect(page.locator('.search-results')).toContainText('Nothing found')
})
