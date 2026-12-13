// Help (/help, screens/help): the manual inside Hearth. From the account
// menu; the user guide for everyone and the administration guide for
// admins only; links between pages and to headings; search; nothing of
// it on the first page; the page's policy holds. Desktop and phone.
import { expect, test } from '@playwright/test'
import { adminPassword, isPhone, makeUser, openUserMenu, password, signIn, signedIn, unique, watchPolicy } from './helpers'

// openNav opens the navigation on a phone, where it is folded away.
async function openNav(page: import('@playwright/test').Page, phone: boolean) {
  if (phone) await page.getByRole('button', { name: 'Open navigation' }).click()
}

test('Help: from the account menu, the user guide, links, search; no admin guide', async ({ page, baseURL }, info) => {
  const name = unique(info, 'help')
  await makeUser(baseURL!, name)
  const policy = watchPolicy(page)
  // Nothing of Help is fetched before it is opened.
  const helpChunks: string[] = []
  page.on('request', (r) => {
    if (/\/assets\/(Help|help)[-.]/.test(r.url())) helpChunks.push(r.url())
  })
  await signIn(page, name, password)
  await signedIn(page)
  expect(helpChunks).toEqual([])

  const card = await openUserMenu(page)
  await card.getByRole('link', { name: 'Help' }).click()
  await expect(page).toHaveURL(/\/help$/)
  await expect(page.getByRole('heading', { level: 1, name: 'User manual' })).toBeVisible()
  const phone = isPhone(info)
  await openNav(page, phone)
  const nav = page.getByRole('navigation', { name: 'Help' })
  await expect(nav.getByRole('group', { name: 'User manual' })).toBeVisible()
  await expect(nav.getByRole('group', { name: 'Administration manual' })).toHaveCount(0)
  // The guide's first page is its introduction: the pages are listed in
  // the navigation only, never a second time in the page.
  await expect(nav.getByRole('link', { name: 'Introduction' })).toBeVisible()
  await expect(page.locator('.help-doc a[href*="/help/user/"]')).toHaveCount(0)
  await page.screenshot({ path: `screenshots/${info.project.name}/help-introduction.png` })

  // A page from the navigation, then a link inside it to another page.
  await nav.getByRole('link', { name: 'Getting started' }).click()
  await expect(page).toHaveURL(/\/help\/user\/getting-started$/)
  await expect(page.getByRole('heading', { level: 1, name: 'Getting started' })).toBeVisible()
  await expect(page.getByRole('heading', { level: 2, name: 'Signing in' })).toBeVisible()
  await page.locator('.help-doc').getByRole('link', { name: 'Files', exact: true }).first().click()
  await expect(page).toHaveURL(/\/help\/user\/files$/)
  await expect(page.getByRole('heading', { level: 1, name: 'Files' })).toBeVisible()

  // A link to a heading lands on it.
  await page.goto('/help/user/getting-started#using-passkeys')
  await expect(page.locator('#user-content-using-passkeys')).toBeInViewport()

  // The admin guide is not there for someone who is not an admin.
  await page.goto('/help/admin/install')
  await expect(page.getByRole('heading', { level: 1, name: 'User manual' })).toBeVisible()

  // Search finds a section and opens it.
  await page.getByRole('searchbox', { name: 'Search help' }).fill('backup codes')
  const results = page.getByRole('list', { name: 'Results' })
  await expect(results.getByRole('link').first()).toBeVisible()
  await expect(results).not.toContainText('Administration manual')
  await results.getByRole('link').first().click()
  await expect(page).toHaveURL(/\/help\/user\/[a-z-]+(#.+)?$/)
  await expect(page.getByRole('heading', { level: 1 })).not.toHaveText('Search help')
  expect(policy).toEqual([])
})

test('Help: admins see the administration guide too', async ({ page }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/help/admin/configuration#trash_days')
  await expect(page.getByRole('heading', { level: 1, name: 'Configuration reference' })).toBeVisible()
  await expect(page.locator('#user-content-trash_days')).toBeInViewport()
  await openNav(page, isPhone(info))
  await expect(page.getByRole('navigation', { name: 'Help' }).getByRole('group', { name: 'Administration manual' })).toBeVisible()
  if (isPhone(info)) await page.keyboard.press('Escape')
  await page.getByRole('searchbox', { name: 'Search help' }).fill('TRUSTED_PROXIES')
  await expect(page.getByRole('list', { name: 'Results' })).toContainText('Administration manual')
})
