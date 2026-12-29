// The rows of the header's search box are links (the owner, 2026-12-29:
// "No right click on search results where they appear ... Not even open in
// new tab possible"): the browser's own menu and a new tab on every kind,
// Files' menu on a file, with the box still there after its work.
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'
import { putFile } from './mail'
import { mockSearch } from './searchmock'
import { hold } from './talkpair'

const field = (page: Page) => page.getByRole('combobox', { name: 'Search' })
const box = (page: Page) => page.locator('.search-results')
const option = (page: Page, name: string | RegExp) => page.getByRole('listbox', { name: 'Search results' }).getByRole('option').filter({ hasText: name }).first()
const menu = (page: Page) => page.getByRole('menu')
const item = (page: Page, name: string) => menu(page).getByRole('menuitem', { name, exact: true })

async function person(page: Page, baseURL: string, info: TestInfo, files: string[] = []) {
  const who = unique(info, 'smn')
  await makeUser(baseURL, who)
  for (const f of files) await putFile(baseURL, who, password, f, 'some words')
  await signIn(page, who, password)
  await signedIn(page)
  return who
}

async function search(page: Page, info: TestInfo, term: string) {
  await page.goto('/files')
  if (isPhone(info)) await page.getByRole('button', { name: 'Search', exact: true }).click()
  await field(page).fill(term)
}

async function ask(page: Page, info: TestInfo, row: Locator) {
  await expect(row).toBeVisible()
  if (isPhone(info)) await hold(page, row)
  else await row.click({ button: 'right' })
  await expect(menu(page)).toBeVisible()
}

test('a file in the box has Files\' menu, and the box stays until its work is done', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const who = await person(page, baseURL!, info, ['/marlinspike.txt', '/fids and marlinspike.txt'])
  const asked: string[] = []
  page.on('request', (r) => { if (/\/assets\/ItemMenu-/.test(r.url())) asked.push(r.url()) })
  await search(page, info, 'marlinspike')
  const row = option(page, /^marlinspike\.txt/)
  await expect(row).toHaveAttribute('href', '/files/all/marlinspike.txt')
  expect(asked, 'the menu is not fetched with the box').toEqual([])
  await ask(page, info, row)
  await expect(page).toHaveURL(/\/files$/)
  for (const name of ['Open in new tab', 'Open in folder', 'Share', 'Rename', 'Move', 'Delete']) await expect(item(page, name)).toBeVisible()
  // Longer than the field waits before it closes the box.
  await page.waitForTimeout(400)
  await expect(box(page)).toBeVisible()
  await shotThemes(page, info, 'search-box-menu')
  await page.keyboard.press('Escape')
  await expect(menu(page)).toHaveCount(0)
  await expect(field(page)).toBeFocused()
  await expect(box(page)).toBeVisible()

  await ask(page, info, row)
  await item(page, 'Rename').click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Name').fill('needle.txt')
  await page.waitForTimeout(400)
  await expect(box(page)).toBeVisible()
  await dialog.getByRole('button', { name: 'Rename' }).click()
  const renamed = option(page, /^needle\.txt/)
  await expect(renamed).toHaveAttribute('href', '/files/all/needle.txt')
  await expect(row).toHaveCount(0)
  await expect(field(page)).toBeFocused()

  // The details, over the box, and closed by their own button. Compress'
  // dialog goes without giving the focus back: the box does.
  await ask(page, info, renamed)
  await item(page, 'Share').click()
  const details = page.getByRole('complementary', { name: 'Details' })
  await expect(details).toBeVisible()
  await page.waitForTimeout(400)
  await shotThemes(page, info, 'search-box-details')
  await details.getByRole('button', { name: 'Close details' }).click()
  await expect(details).toHaveCount(0)
  await expect(field(page)).toBeFocused()
  await ask(page, info, renamed)
  await item(page, 'Compress').click()
  await expect(dialog).toBeVisible()
  await page.waitForTimeout(400)
  await dialog.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(field(page)).toBeFocused()
  await expect(box(page)).toBeVisible()

  await ask(page, info, renamed)
  await item(page, 'Delete').click()
  await dialog.getByRole('button', { name: 'Delete', exact: true }).click()
  await expect(renamed).toHaveCount(0)
  await expect(field(page)).toBeFocused()
  const a = await api(baseURL!, who, password)
  await expect.poll(async () => (await a.call('GET', '/trash')).items.map((t: { name: string }) => t.name)).toEqual(['needle.txt'])
  await a.dispose()

  // What opens a page closes the box.
  await ask(page, info, option(page, /^fids and/))
  await item(page, 'Open in folder').click()
  await expect(page).toHaveURL(/\/files.*select=\d+/)
  await expect(box(page)).toHaveCount(0)
  expect(policy).toEqual([])
})

test('the box closes as before: Escape, and the focus elsewhere', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the phone\'s box covers the page')
  await person(page, baseURL!, info, ['/marlinspike.txt'])
  await search(page, info, 'marlinspike')
  const row = option(page, /^marlinspike\.txt/)
  // The menu key, on the row the arrows chose.
  await expect(row).toBeVisible()
  await field(page).press('ArrowDown')
  await expect(row).toHaveAttribute('aria-selected', 'true')
  await field(page).press('Shift+F10')
  await expect(item(page, 'Rename')).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(field(page)).toBeFocused()
  await field(page).press('Escape')
  await expect(box(page)).toHaveCount(0)

  // (Escape empties a search field: the browser's own way.)
  await field(page).fill('marlinspike')
  await ask(page, info, row)
  await page.keyboard.press('Escape')
  // The empty ground under the files.
  await page.mouse.click(900, 650)
  await expect(box(page)).toHaveCount(0)

  // Enter opens the chosen row, as ever.
  await field(page).click()
  await expect(row).toBeVisible()
  await field(page).press('ArrowDown')
  await field(page).press('Enter')
  await expect(page).toHaveURL(/\/files\/all\/marlinspike\.txt/)
  await expect(box(page)).toHaveCount(0)
})

test('every kind is a link: the browser\'s menu, and a new tab', async ({ page, context, baseURL }, info) => {
  await person(page, baseURL!, info)
  await mockSearch(page, {})
  await search(page, info, 'budget')
  const mail = option(page, 'Re: Budget for the workshop'), all = option(page, 'All results')
  await expect(mail).toHaveAttribute('href', /^\/mail/)
  await expect(all).toHaveAttribute('href', '/search?q=budget')
  await expect(page.getByRole('option', { name: 'Files 8, show all' })).toHaveAttribute('href', '/search?q=budget&group=files')
  // Whether the page kept the browser's own menu from opening.
  const kept = (row: Locator) => row.evaluate((el) => !el.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true })))
  expect(await kept(mail)).toBe(false)
  expect(await kept(all)).toBe(false)
  if (!isPhone(info)) {
    for (const how of [{ modifiers: ['ControlOrMeta' as const] }, { button: 'middle' as const }]) {
      const opened = context.waitForEvent('page')
      await all.click(how)
      const tab = await opened
      await expect(tab).toHaveURL(/\/search\?q=budget$/)
      await tab.close()
    }
    await expect(page).toHaveURL(/\/files$/)
    await field(page).press('ArrowDown')
    await expect(page.getByRole('option').first()).toHaveAttribute('aria-selected', 'true')
  }
  await all.click()
  await expect(page).toHaveURL(/\/search\?q=budget$/)
  await expect(box(page)).toHaveCount(0)
})
