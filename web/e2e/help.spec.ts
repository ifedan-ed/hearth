// Help (/help, screens/help): the manual inside Hearth. From the account
// menu; the user guide for everyone and the administration guide for
// admins only; links between pages and to headings; search; nothing of
// it on the first page; the page's policy holds. Desktop and phone.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, isPhone, makeUser, openUserMenu, password, signIn, signedIn, unique, watchPolicy } from './helpers'

// openNav opens the navigation on a phone, where it is folded away.
async function openNav(page: Page, phone: boolean) {
  if (phone) await page.getByRole('button', { name: 'Open navigation' }).click()
}

// A heading under the sticky app header is in the viewport but unreadable.
async function atHeading(page: Page, anchor: string) {
  const heading = page.locator('#user-content-' + anchor)
  await expect(heading).toBeInViewport()
  const header = await page.locator('.topbar').boundingBox()
  expect((await heading.boundingBox())!.y).toBeGreaterThanOrEqual(header!.y + header!.height)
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
  // The drawer can be visible while the left edge is still off screen.
  if (phone) await expect.poll(() => nav.evaluate((el) => el.getBoundingClientRect().left)).toBeGreaterThanOrEqual(0)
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
  await atHeading(page, 'using-passkeys')

  // The admin guide is not there for someone who is not an admin.
  await page.goto('/help/admin/install')
  await expect(page.getByRole('heading', { level: 1, name: 'User manual' })).toBeVisible()

  // A pick in the contents leaves search even when the page is already
  // open. On the phone this also closes the navigation drawer.
  const search = page.getByRole('searchbox', { name: 'Search help' })
  const results = page.getByRole('list', { name: 'Results' })
  for (const current of [false, true]) {
    await search.fill('passkey')
    await expect(results).toBeVisible()
    await openNav(page, phone)
    const files = nav.getByRole('link', { name: 'Files', exact: true })
    if (current) await expect(files).toHaveAttribute('aria-current', 'page')
    await files.click()
    await expect(page).toHaveURL(/\/help\/user\/files$/)
    await expect(search).toHaveValue('')
    await expect(results).toHaveCount(0)
    await expect(page.getByRole('heading', { level: 1, name: 'Files' })).toBeVisible()
    if (phone) await expect(nav).toBeHidden()
  }

  // A hit on this very page must wait until the article is back before
  // it can scroll to the heading.
  await search.fill('editing text files')
  await results.locator('a[href="/help/user/files#editing-text-files"]').press('Enter')
  await expect(page).toHaveURL(/\/help\/user\/files#editing-text-files$/)
  await atHeading(page, 'editing-text-files')

  // Search finds a section on another page and opens it.
  await search.fill('backup codes')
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
  await atHeading(page, 'trash_days')
  await openNav(page, isPhone(info))
  await expect(page.getByRole('navigation', { name: 'Help' }).getByRole('group', { name: 'Administration manual' })).toBeVisible()
  if (isPhone(info)) await page.keyboard.press('Escape')
  await page.getByRole('searchbox', { name: 'Search help' }).fill('TRUSTED_PROXIES')
  await expect(page.getByRole('list', { name: 'Results' })).toContainText('Administration manual')
})
