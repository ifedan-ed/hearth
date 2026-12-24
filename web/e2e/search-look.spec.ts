// Pictures of the search, drawn by the real screens from made-up answers
// (searchmock.ts): the header's box and the search page, one kind alone,
// a source that does not answer and nothing found, light and dark. Run
// by name for a review: SEARCH_SHOTS is the folder the pictures go to
// (screenshots/ by default).
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, password, signIn, signedIn, unique } from './helpers'
import { mockSearch, usual } from './searchmock'

async function picture(page: Page, info: TestInfo, name: string) {
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await page.waitForTimeout(150)
    await page.screenshot({ path: `${process.env.SEARCH_SHOTS ?? 'screenshots/search-look'}/${info.project.name}-${name}-${scheme}.png` })
  }
  await page.emulateMedia({ colorScheme: 'light' })
}

// person has every app the search lists, a space of theirs among them.
async function person(page: Page, baseURL: string, info: TestInfo) {
  const who = unique(info, 'look')
  await makeUser(baseURL, who, { displayName: 'Alex Morgan' })
  const c = await api(baseURL, who, password)
  await c.call('POST', '/spaces', { title: unique(info, 'Workshop'), template: 'blank' })
  await c.dispose()
  await signIn(page, who, password)
  await signedIn(page)
}

async function type(page: Page, info: TestInfo, term: string) {
  await page.goto('/files')
  if (isPhone(info)) await page.getByRole('button', { name: 'Search', exact: true }).click()
  await page.getByRole('combobox', { name: 'Search' }).pressSequentially(term, { delay: 60 })
}

test('how the search looks', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  await person(page, baseURL!, info)
  await mockSearch(page)
  await type(page, info, 'budget')
  const box = page.getByRole('listbox', { name: 'Search results' })
  await expect(box.getByRole('option', { name: /Budget for the workshop/ })).toBeVisible()
  await picture(page, info, '1-box')

  await page.goto('/search?q=budget')
  await expect(page.getByRole('link', { name: /Budget for the workshop/ })).toBeVisible()
  await picture(page, info, '2-page')
  await page.goto('/search?q=budget&group=files')
  await expect(page.getByRole('link', { name: /Budget 2026 final/ })).toBeVisible()
  await picture(page, info, '3-files')
  await page.goto('/search?q=workshoop%20rota')
  await page.waitForTimeout(1200)
  await picture(page, info, '4-nothing')
})

test('how the search looks when mail does not answer', async ({ page, baseURL }, info) => {
  await person(page, baseURL!, info)
  await mockSearch(page, usual, { fails: 'mail', state: 'indexing' })
  await page.goto('/search?q=budget')
  await page.waitForTimeout(1500)
  await picture(page, info, '5-one-missing')
  // The searches made last, before one types.
  for (const term of ['budget', 'roof quotes']) {
    await type(page, info, term)
    await page.getByRole('combobox', { name: 'Search' }).press('Enter')
    await expect(page).toHaveURL(/\/search\?q=/)
  }
  await type(page, info, '')
  await page.getByRole('combobox', { name: 'Search' }).click()
  await page.waitForTimeout(500)
  await picture(page, info, '6-recent')
})
