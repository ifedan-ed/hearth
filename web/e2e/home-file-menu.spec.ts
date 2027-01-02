// Files' row menu on every file listed outside its folder (Maintainer,
// 2026-12-25: "cant right click on files here", of Home's Recent list):
// Home's three layouts, Files' Recent, Favourites and Tags, Shared and the
// search page. A right click, the menu key and the … button on a computer,
// a press and hold on phones; the same entries as the row in its folder;
// tags added and taken off, shown on Home's rows; a file renamed, starred,
// moved and deleted with its row right at once; the menu's code fetched
// only when it is first asked for.
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import * as a11y from './a11y'
import { api, isPhone, makeUser, password, section, shot, shotThemes, signIn, unique } from './helpers'
import { putFile } from './mail'
import * as phone from './phone-audit'
import { manyFiles } from './selection-setup'
import { hold } from './talkpair'

const region = (page: Page, name: string) => page.getByRole('region', { name, exact: true })
const rowIn = (list: Locator, name: string) => list.getByRole('listitem').filter({ hasText: name })
const menuOf = (page: Page) => page.getByRole('menu')

// ask opens a row's menu as the screen's people do.
async function ask(page: Page, info: TestInfo, row: Locator) {
  const link = row.getByRole('link').first()
  if (isPhone(info)) await hold(page, link)
  else await link.click({ button: 'right' })
  await expect(menuOf(page)).toBeVisible()
  return menuOf(page)
}
async function choose(page: Page, info: TestInfo, row: Locator, item: string) {
  await (await ask(page, info, row)).getByRole('menuitem', { name: item, exact: true }).click()
}
const answer = (page: Page) => page.getByRole('dialog').getByRole('button', { name: /^(Delete|Leave share)$/ }).click()
const noSideways = async (page: Page) => expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)

// person has files in folders, a favourite, a tag, and a file and a folder
// somebody else shares with them to look at only.
async function person(baseURL: string, info: TestInfo, layout: string, base = 'hm') {
  const name = unique(info, base), other = name + 'o'
  const u = await makeUser(baseURL, name, { displayName: 'Dana Board' })
  await makeUser(baseURL, other, { displayName: 'Tomas Rey' })
  const a = await api(baseURL, name, password)
  await a.call('POST', '/files/folder', { path: '/Trips' })
  await a.call('POST', '/files/folder', { path: '/Done' })
  for (const f of ['Budget.csv', 'Packing list.txt', 'Route.md', 'Tickets.txt']) await putFile(baseURL, name, password, '/Trips/' + f, 'some words')
  await a.call('PUT', '/files/favourite', { path: '/Trips/Route.md', on: true })
  await a.call('PUT', '/files/tags', { path: '/Trips/Tickets.txt', tag: 'summer', on: true })
  await a.call('PUT', '/me/theming', { ...(await a.call('GET', '/me/theming')), homeLayout: layout })
  await putFile(baseURL, other, password, '/Minutes.txt', 'minutes')
  const o = await api(baseURL, other, password)
  await o.call('POST', '/shares', { path: '/Minutes.txt', type: 'user', withId: u.id, permissions: 1 })
  const them = (await o.call('GET', '/auth/me')).user.id as number
  await a.call('POST', '/shares', { path: '/Trips/Budget.csv', type: 'user', withId: them, permissions: 1 })
  await o.dispose()
  return { name, a }
}

async function open(page: Page, name: string, to = '/') {
  await signIn(page, name, password)
  await expect(page.getByRole('button', { name: 'Account menu' })).toBeVisible()
  await page.goto(to)
}

test('Home, Files first: a recent file has the menu it has in Files', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const { name, a } = await person(baseURL!, info, 'files')
  const asked: string[] = []
  page.on('request', (r) => { if (/\/assets\/ItemMenu-/.test(r.url())) asked.push(r.url()) })
  // An iPhone's notch and home indicator, which the menu keeps clear of.
  if (isPhone(info)) await phone.simulateInsets(page)
  await open(page, name)
  const recent = region(page, 'Recent')
  const file = rowIn(recent, 'Tickets.txt')
  await expect(file).toContainText('summer')
  await noSideways(page)
  expect(asked, 'the menu is not fetched with Home').toEqual([])

  const menu = await ask(page, info, file)
  const here = await menu.getByRole('menuitem').allInnerTexts()
  await expect(page).toHaveURL(/\/$/)
  await shotThemes(page, info, 'home-file-menu')
  expect((await a11y.audit(page, info, 'home file menu', [], '.rowmenu')).fresh).toEqual([])
  if (isPhone(info)) expect(await phone.audit(page, info, 'home-file-menu', { focus: false })).toEqual([])
  await page.keyboard.press('Escape')
  await expect(menu).toHaveCount(0)
  await expect(file.getByRole('link')).toBeFocused()

  // Its … button, and the menu key.
  const more = file.getByRole('button', { name: 'Actions for Tickets.txt' })
  if (!isPhone(info)) {
    await page.mouse.move(0, 0)
    await rowIn(recent, 'Budget.csv').hover()
    await expect(rowIn(recent, 'Budget.csv').getByRole('button')).toHaveCSS('opacity', '1')
    await expect(rowIn(recent, 'Packing list.txt').getByRole('button')).toHaveCSS('opacity', '0')
    await shot(page, info, 'home-file-hover')
    await file.getByRole('link').focus()
    await page.keyboard.press('Shift+F10')
    await expect(menuOf(page)).toBeVisible()
    await page.keyboard.press('Escape')
  } else await expect(more).toHaveCSS('opacity', '1')
  await more.click()
  await expect(menuOf(page)).toBeVisible()
  await page.keyboard.press('Escape')

  // A right click by the row's words, over its date and its size too, not
  // only on the name.
  if (!isPhone(info)) {
    await file.locator('.hma-size').click({ button: 'right' })
    await expect(menuOf(page)).toBeVisible()
    await page.keyboard.press('Escape')
  }

  // The same file in its folder: the same entries, in the same order, but
  // the way to the folder.
  await page.goto('/files/all/Trips')
  await page.getByRole('button', { name: 'Actions for Tickets.txt' }).click()
  expect(await menuOf(page).getByRole('menuitem').allInnerTexts()).toEqual(here.filter((x) => x !== 'Open in folder'))
  expect(here).toEqual(expect.arrayContaining(['Open', 'Open in new tab', 'Open in folder', 'Download', 'Share', 'Add to favourites', 'Tags', 'Details', 'Rename', 'Move', 'Copy', 'Compress', 'Delete']))
  await a.dispose()
})

test('Home, Files first: tags, rename, favourite, move and delete, the row right at once', async ({ page, baseURL }, info) => {
  test.setTimeout(150_000)
  const { name, a } = await person(baseURL!, info, 'files', 'hw')
  await open(page, name)
  const recent = region(page, 'Recent')

  // Tags: one added and one taken off.
  await choose(page, info, rowIn(recent, 'Tickets.txt'), 'Tags')
  const details = page.getByRole('complementary', { name: 'Details' })
  const tags = await section(details, 'Tags')
  await expect(tags.getByText('summer')).toBeVisible()
  await tags.getByRole('textbox', { name: 'Add a tag' }).or(tags.getByRole('combobox', { name: 'Add a tag' })).fill('urgent')
  await tags.getByRole('button', { name: 'Add tag' }).click()
  await expect(rowIn(recent, 'Tickets.txt')).toContainText('summer, urgent')
  await shotThemes(page, info, 'home-file-tags')
  await tags.getByRole('button', { name: 'Remove tag summer' }).click()
  await details.getByRole('button', { name: 'Close details' }).click()
  await expect(rowIn(recent, 'Tickets.txt')).toContainText('urgent')
  await expect(rowIn(recent, 'Tickets.txt')).not.toContainText('summer')
  expect((await a.call('GET', '/files/stat?path=/Trips/Tickets.txt')).tags.map((t: { name: string }) => t.name)).toEqual(['urgent'])

  // Among one kind only, whose list is another answer of the server's.
  await recent.getByRole('button', { name: 'Documents' }).click()
  await choose(page, info, rowIn(recent, 'Tickets.txt'), 'Rename')
  await page.getByRole('dialog').getByLabel('Name').fill('Boarding passes.txt')
  await page.getByRole('dialog').getByRole('button', { name: 'Rename' }).click()
  await expect(rowIn(recent, 'Boarding passes.txt')).toBeVisible()
  await expect(rowIn(recent, 'Tickets.txt')).toHaveCount(0)
  await recent.getByRole('button', { name: 'All', exact: true }).click()
  await expect(rowIn(recent, 'Boarding passes.txt')).toBeVisible()

  // A star: in Favourites at once, and out of them again from there.
  await choose(page, info, rowIn(recent, 'Boarding passes.txt'), 'Add to favourites')
  const favourites = region(page, 'Favourites')
  await expect(rowIn(favourites, 'Boarding passes.txt')).toBeVisible()
  await choose(page, info, rowIn(favourites, 'Boarding passes.txt'), 'Remove from favourites')
  await expect(rowIn(favourites, 'Boarding passes.txt')).toHaveCount(0)

  // Moved: the picker starts at the file's own folder.
  await choose(page, info, rowIn(recent, 'Boarding passes.txt'), 'Move')
  const picker = page.getByRole('dialog', { name: 'Move to' })
  await expect(picker.getByRole('button', { name: 'Trips' })).toBeVisible()
  await picker.getByRole('navigation', { name: 'Folder' }).getByRole('button').first().click()
  await picker.getByRole('listitem', { name: 'Done' }).or(picker.getByRole('list').getByText('Done')).first().click()
  await picker.getByRole('button', { name: 'Move here' }).click()
  await expect(page.getByText('Boarding passes.txt moved')).toBeVisible()
  if (!isPhone(info)) await expect(rowIn(recent, 'Boarding passes.txt')).toContainText('Done')
  await expect(rowIn(recent, 'Boarding passes.txt').getByRole('link')).toHaveAttribute('href', '/files/all/Done/Boarding%20passes.txt')

  // Deleted, after Files' own question.
  await choose(page, info, rowIn(recent, 'Boarding passes.txt'), 'Delete')
  await answer(page)
  await expect(rowIn(recent, 'Boarding passes.txt')).toHaveCount(0)
  await expect(page.getByText('Boarding passes.txt moved to the trash')).toBeVisible()
  expect((await a.call('GET', '/trash')).items.map((t: { name: string }) => t.name)).toEqual(['Boarding passes.txt'])

  // Shared to look at only: the rights are the file's, and leaving is what
  // there is in place of Delete.
  const shared = region(page, 'Shared with you')
  const theirs = await ask(page, info, rowIn(shared, 'Minutes.txt'))
  await expect(theirs.getByRole('menuitem', { name: 'Leave share' })).toBeVisible()
  await expect(theirs.getByRole('menuitem', { name: 'Rename' })).toHaveCount(0)
  await expect(theirs.getByRole('menuitem', { name: 'Move' })).toHaveCount(0)
  await theirs.getByRole('menuitem', { name: 'Leave share' }).click()
  await answer(page)
  await expect(rowIn(recent, 'Minutes.txt')).toHaveCount(0)
  // Still shared with them: the tile leads to Shared, to add it again.
  await expect(rowIn(shared, 'Minutes.txt').getByRole('link')).toHaveAttribute('href', '/files/shared')

  // Deleted elsewhere meanwhile: said, and nothing done.
  await a.call('DELETE', '/files?path=/Trips/Budget.csv')
  await choose(page, info, rowIn(recent, 'Budget.csv'), 'Details')
  await expect(page.getByText('It is no longer here')).toBeVisible()
  await a.dispose()
})

// shown checks that Files is at the folder with the file on screen, selected.
async function shown(page: Page, address: RegExp, file: string) {
  await expect(page).toHaveURL(address)
  const row = page.locator('.files-main [data-sel-index]').filter({ hasText: file })
  await expect(row).toBeInViewport()
  await expect(row).toHaveAttribute('aria-selected', 'true')
}

test('Open in folder: the folder, on the page the file is on, with it selected', async ({ page, baseURL }, info) => {
  test.setTimeout(150_000)
  const name = await manyFiles(baseURL!, info, 120)
  await putFile(baseURL!, name, password, '/Many/last one.txt', 'some words')
  const theirs = name + 'o'
  await makeUser(baseURL!, theirs, { displayName: 'Tomas Rey' })
  await putFile(baseURL!, theirs, password, '/Minutes.txt', 'minutes')
  const a = await api(baseURL!, name, password), o = await api(baseURL!, theirs, password)
  // Shares are added by hand: this one is in Shared, not in one's files.
  await a.call('PUT', '/me/share-settings', { addManually: true })
  await a.call('PUT', '/me/theming', { ...(await a.call('GET', '/me/theming')), homeLayout: 'files' })
  await o.call('POST', '/shares', { path: '/Minutes.txt', type: 'user', withId: (await a.call('GET', '/auth/me')).user.id, permissions: 1 })
  await o.dispose()

  await open(page, name)
  const there = /\/files\/all\/Many\?select=\d+/
  await choose(page, info, rowIn(region(page, 'Recent'), 'last one.txt'), 'Open in folder')
  await shown(page, there, 'last one.txt')
  await expect(page.getByText('101-121 of 121')).toBeAttached()
  await shot(page, info, 'home-open-in-folder')
  await page.goBack()
  await expect(region(page, 'Recent')).toBeVisible()

  // A folder is shown in the folder it is in.
  await a.call('POST', '/files/folder', { path: '/Many/Inner' })
  await a.call('PUT', '/files/favourite', { path: '/Many/Inner', on: true })
  await page.goto('/files/favourites')
  await page.getByRole('button', { name: 'Actions for Inner' }).click()
  await menuOf(page).getByRole('menuitem', { name: 'Open in folder' }).click()
  await shown(page, there, 'Inner')

  await page.goto('/search?q=last')
  await choose(page, info, page.locator('.search-list').getByRole('listitem').filter({ hasText: 'last one' }).first(), 'Open in folder')
  await shown(page, there, 'last one.txt')

  await page.goto('/files/shared')
  await page.getByRole('button', { name: 'Actions for Minutes.txt' }).click()
  await menuOf(page).getByRole('menuitem', { name: 'Open in folder' }).click()
  await shown(page, /select=\d+/, 'Minutes.txt')
  await expect(page.getByRole('navigation', { name: 'Folder' })).toContainText('Shared with you')
  await a.dispose()
})

test('Home, Today and Overview: their files have the menu', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const { name, a } = await person(baseURL!, info, 'today', 'ht')
  await open(page, name)
  const files = region(page, 'Pick up where you left off')
  await expect(files.getByRole('listitem').first()).toBeVisible()
  const first = files.getByRole('listitem').first()
  const which = (await first.locator('.hm-name').innerText()).trim()
  await ask(page, info, first)
  await shotThemes(page, info, 'home-today-file-menu')
  await menuOf(page).getByRole('menuitem', { name: 'Delete' }).or(menuOf(page).getByRole('menuitem', { name: 'Leave share' })).click()
  await answer(page)
  await expect(files.getByText(which, { exact: true })).toHaveCount(0)

  await a.call('PUT', '/me/theming', { ...(await a.call('GET', '/me/theming')), homeLayout: 'overview' })
  await page.goto('/')
  const shared = region(page, 'Shared by you').getByRole('cell').filter({ hasText: 'Budget.csv' })
  await ask(page, info, shared)
  await shotThemes(page, info, 'home-overview-file-menu')
  await menuOf(page).getByRole('menuitem', { name: 'Rename' }).click()
  await page.getByRole('dialog').getByLabel('Name').fill('Costs.csv')
  await page.getByRole('dialog').getByRole('button', { name: 'Rename' }).click()
  await expect(region(page, 'Shared by you').getByRole('link', { name: 'Costs.csv' })).toBeVisible()
  await noSideways(page)
  await a.dispose()
})

test('Recent, Favourites, Tags, Shared and the search page: the same menu', async ({ page, baseURL }, info) => {
  test.setTimeout(150_000)
  const { name, a } = await person(baseURL!, info, 'files', 'hl')
  const more = (file: string) => page.getByRole('button', { name: `Actions for ${file}` }).first()
  const item = (label: string) => menuOf(page).getByRole('menuitem', { name: label, exact: true })

  await open(page, name, '/files/recent')
  const list = page.getByRole('grid', { name: 'Recent' })
  if (!isPhone(info)) await list.getByRole('row').filter({ hasText: 'Tickets.txt' }).click({ button: 'right' })
  else await more('Tickets.txt').click()
  await shotThemes(page, info, 'files-recent-menu')
  await item('Rename').click()
  await page.getByRole('dialog').getByLabel('Name').fill('Passes.txt')
  await page.getByRole('dialog').getByRole('button', { name: 'Rename' }).click()
  await expect(list.getByText('Passes.txt')).toBeVisible()
  await expect(list.getByText('Tickets.txt')).toHaveCount(0)
  // On phones a hold still selects here, as in a folder.
  if (isPhone(info)) {
    await hold(page, list.getByRole('row').filter({ hasText: 'Passes.txt' }))
    await expect(list.getByRole('row').filter({ hasText: 'Passes.txt' })).toHaveAttribute('aria-selected', 'true')
    await expect(menuOf(page)).toHaveCount(0)
  }

  await page.goto('/files/favourites')
  await more('Route.md').click()
  await item('Remove from favourites').click()
  await expect(page.getByText('No favourites')).toBeVisible()

  const tag = (await a.call('GET', '/tags')).tags[0].id as number
  await page.goto(`/files/tags/${tag}`)
  await more('Passes.txt').click()
  await item('Delete').click()
  await answer(page)
  await expect(page.getByText('No files with this tag')).toBeVisible()

  await page.goto('/files/shared')
  await more('Minutes.txt').click()
  await expect(item('Leave share')).toBeVisible()
  await shot(page, info, 'files-shared-menu')
  await page.keyboard.press('Escape')
  await page.goto('/files/shared/by-you')
  await more('Budget.csv').click()
  await item('Details').click()
  await expect(page.getByRole('complementary', { name: 'Details' })).toBeVisible()
  await page.getByRole('button', { name: 'Close details' }).click()

  await a.call('POST', '/files/copy', { from: '/Trips/Budget.csv', to: '/Trips/Costs.pdf' })
  await page.goto('/pdf')
  await ask(page, info, page.locator('.pdf-recent').getByRole('listitem').filter({ hasText: 'Costs.pdf' }))
  await item('Delete').click()
  await answer(page)
  await expect(page.getByText('No PDFs yet')).toBeVisible()

  await page.goto('/search?q=Packing')
  await expect(more('Packing list.txt')).toBeAttached()
  await ask(page, info, page.locator('.search-list').getByRole('listitem').filter({ hasText: 'Packing list' }).first())
  await shotThemes(page, info, 'search-file-menu')
  await item('Rename').click()
  await page.getByRole('dialog').getByLabel('Name').fill('Packing done.txt')
  await page.getByRole('dialog').getByRole('button', { name: 'Rename' }).click()
  await expect(page.locator('.search-list').getByText('Packing done.txt').first()).toBeVisible()
  await noSideways(page)
  await a.dispose()
})
