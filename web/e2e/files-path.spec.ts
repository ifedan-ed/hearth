// Files' path as text (screens/files/PathField.tsx): on a computer a
// press on the breadcrumb's free space or on the open folder's name, or
// Ctrl+L, turns the crumbs into the whole path, selected; Enter goes
// there, folders are offered as a part is typed (any case) and Tab
// completes one, a path not there keeps its text and says so, Escape and
// a press elsewhere bring the crumbs back, and a crumb still goes up. A
// folder shared with one and not yet added (/:shared/<id>/...) reads and
// types the same. The field's code loads only when it is first opened,
// nothing is read for it until one types, and a burst of letters reads
// the typed folder once. On a phone the crumbs stay as they were.
// Desktop, phone and the iPhone (WebKit).
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

let violations: string[] = []
test.beforeEach(({ page }) => { violations = watchPolicy(page) })
test.afterEach(() => expect(violations, 'policy violations').toEqual([]))

const TOP = 'Systematic reviews - RHD etc'
const DEEP = ['Handheld echo SR', 'Manuscript', 'Submission', 'Lancet Global Health submission']
const DEEP_PATH = '/' + [TOP, ...DEEP].join('/')
const route = (p: string) => '/files/all' + p.split('/').filter(Boolean).map((s) => '/' + encodeURIComponent(s)).join('')

// seed makes the folders: the deep path, and Methods beside Manuscript
// so a letter offers two.
async function seed(baseURL: string, name: string) {
  await makeUser(baseURL, name)
  const a = await api(baseURL, name, password)
  let at = ''
  for (const part of [TOP, ...DEEP]) {
    at += '/' + part
    await a.call('POST', '/files/folder', { path: at })
  }
  await a.call('POST', '/files/folder', { path: `/${TOP}/${DEEP[0]}/Methods` })
  await a.dispose()
}

const field = (page: Page) => page.getByRole('combobox', { name: 'Path' })
const crumbBar = (page: Page) => page.getByRole('navigation', { name: 'Folder' })

// clickAway presses the folder's free space under its list.
async function clickAway(page: Page) {
  const box = (await page.locator('.files-main').boundingBox())!
  await page.mouse.click(box.x + box.width / 2, Math.min(box.y + box.height, await page.evaluate(() => innerHeight)) - 20)
}

// shown waits for the folder at p to be listed.
async function shown(page: Page, p: string) {
  await expect(page).toHaveURL(new RegExp(route(p).replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '$'))
  await expect(page.locator('.crumbs [aria-current="page"]')).toHaveText(p.split('/').filter(Boolean).pop() ?? 'Files')
}

test('the path as text on a computer: open, copy, type, complete, go', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'a computer\'s ways in; the phone has its own test')
  const name = unique(info, 'fp')
  await seed(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(route(DEEP_PATH))
  await shown(page, DEEP_PATH)

  await test.step('a press on the bar\'s free space: the whole path, selected', async () => {
    const box = (await crumbBar(page).boundingBox())!
    await page.mouse.click(box.x + box.width - 6, box.y + box.height / 2)
    await expect(field(page)).toBeFocused()
    await expect(field(page)).toHaveValue(DEEP_PATH)
    expect(await field(page).evaluate((i: HTMLInputElement) => [i.selectionStart, i.selectionEnd])).toEqual([0, DEEP_PATH.length])
    await shot(page, info, 'path-01-open')
  })

  await test.step('Escape: the crumbs again, the folder unchanged', async () => {
    await page.keyboard.press('Escape')
    await expect(field(page)).toHaveCount(0)
    await expect(crumbBar(page)).toBeVisible()
    await expect(page.locator('.files-main')).toBeFocused()
  })

  await test.step('the open folder\'s name opens it too; a crumb still goes up', async () => {
    await page.locator('.crumbs [aria-current="page"]').click()
    await expect(field(page)).toHaveValue(DEEP_PATH)
    await clickAway(page)
    await expect(field(page)).toHaveCount(0)
    await crumbBar(page).getByRole('link', { name: 'Handheld echo SR' }).click()
    await shown(page, `/${TOP}/${DEEP[0]}`)
    await expect(field(page)).toHaveCount(0)
  })

  await test.step('Ctrl+L, typing in any case, offers, Tab, arrows and Enter', async () => {
    await page.locator('.files-main').focus()
    await page.keyboard.press('Control+l')
    await expect(field(page)).toBeFocused()
    await field(page).fill('/systematic reviews - rhd etc/hand')
    const offers = page.getByRole('listbox', { name: 'Folders' })
    await expect(offers.getByRole('option')).toHaveText(['Handheld echo SR'])
    await page.keyboard.press('Tab')
    // Completing writes the folders as they are named.
    await expect(field(page)).toHaveValue(`/${TOP}/Handheld echo SR/`)
    await expect(field(page)).toBeFocused()
    await page.keyboard.type('m')
    await expect(offers.getByRole('option')).toHaveText(['Manuscript', 'Methods'])
    await shot(page, info, 'path-02-offers')
    await page.keyboard.press('ArrowDown')
    await page.keyboard.press('ArrowDown')
    await expect(offers.getByRole('option', { name: 'Methods' })).toHaveAttribute('aria-selected', 'true')
    await page.keyboard.press('ArrowUp')
    await page.keyboard.press('Enter')
    await shown(page, `/${TOP}/${DEEP[0]}/Manuscript`)
    await expect(field(page)).toHaveCount(0)
  })

  await test.step('a path not there: said under the field, the text kept', async () => {
    await page.keyboard.press('Control+l')
    await field(page).fill('/Nowhere/at all')
    await page.keyboard.press('Enter')
    await expect(page.getByRole('alert').filter({ hasText: 'Not found' })).toBeVisible()
    await expect(field(page)).toHaveValue('/Nowhere/at all')
    await expect(field(page)).toBeFocused()
    await shot(page, info, 'path-03-not-found')
    // Typing again takes the message away; a press elsewhere closes.
    await page.keyboard.type('x')
    await expect(page.getByRole('alert').filter({ hasText: 'Not found' })).toHaveCount(0)
    await clickAway(page)
    await expect(field(page)).toHaveCount(0)
    await shown(page, `/${TOP}/${DEEP[0]}/Manuscript`)
  })

  await test.step('a whole path pasted in another case, and a Files address', async () => {
    await page.keyboard.press('Control+l')
    await field(page).fill(DEEP_PATH.toUpperCase() + '/')
    await page.keyboard.press('Enter')
    await shown(page, DEEP_PATH)
    await page.keyboard.press('Control+l')
    await field(page).fill(`${baseURL}${route(`/${TOP}/${DEEP[0]}/Methods`)}`)
    await page.keyboard.press('Enter')
    await shown(page, `/${TOP}/${DEEP[0]}/Methods`)
    // "/" is the top of one's files.
    await page.keyboard.press('Control+l')
    await field(page).fill('/')
    await page.keyboard.press('Enter')
    await expect(page).toHaveURL(/\/files\/all$/)
  })
})

test('a folder shared with one, not yet added: its path reads and types the same', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'typed on a computer')
  const owner = unique(info, 'fpo')
  const name = unique(info, 'fps')
  await makeUser(baseURL!, owner)
  const me = await makeUser(baseURL!, name)
  // Shares added by hand: this one stays under /:shared until added.
  const a = await api(baseURL!, name, password)
  await a.call('PUT', '/me/share-settings', { addManually: true })
  const o = await api(baseURL!, owner, password)
  await o.call('POST', '/files/folder', { path: '/Lab' })
  await o.call('POST', '/files/folder', { path: '/Lab/Samples' })
  await o.call('POST', '/shares', { path: '/Lab', type: 'user', withId: me.id, permissions: 1 })
  await o.dispose()
  const pending = (await a.call('GET', `/files/list?path=${encodeURIComponent('/:shared')}`)) as { children: { name: string; path: string }[] }
  await a.dispose()
  const lab = pending.children.find((c) => c.name === 'Lab')!.path
  expect(lab).toMatch(/^\/:shared\/\d+\/Lab$/)

  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(route(lab))
  await shown(page, lab)
  await page.locator('.files-main').focus()
  await page.keyboard.press('Control+l')
  await expect(field(page)).toHaveValue(lab)
  await field(page).fill(lab.replace(/Lab$/, 'lab/sa'))
  await expect(page.getByRole('listbox', { name: 'Folders' }).getByRole('option')).toHaveText(['Samples'])
  await page.keyboard.press('Tab')
  await page.keyboard.press('Enter')
  await shown(page, lab + '/Samples')
})

test('on a phone: the crumbs as they were, no path field', async ({ page, baseURL }, info) => {
  test.skip(!isPhone(info), 'the phone\'s crumbs')
  const name = unique(info, 'fpp')
  await seed(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(route(DEEP_PATH))
  await shown(page, DEEP_PATH)

  // A tap on the open folder's name or beside it does what it did:
  // nothing opens, and the folder's menu has no new item.
  await page.locator('.crumbs [aria-current="page"]').click()
  await expect(field(page)).toHaveCount(0)
  await page.getByRole('button', { name: 'Folder actions' }).click()
  await expect(page.getByRole('menuitem', { name: 'Go to path' })).toHaveCount(0)
  await page.keyboard.press('Escape')
  await shot(page, info, 'path-p1-crumbs')
  // The up button still goes up.
  await crumbBar(page).getByRole('link', { name: 'Submission' }).click()
  await shown(page, `/${TOP}/${DEEP[0]}/Manuscript/Submission`)
})

test('nothing extra on load; one read per pause in typing', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'a computer\'s field')
  const name = unique(info, 'fpl')
  await seed(baseURL!, name)
  const scripts: string[] = []
  const lists: string[] = []
  page.on('request', (r) => {
    if (r.resourceType() === 'script') scripts.push(r.url())
    if (r.url().includes('/api/v1/files/list')) lists.push(decodeURIComponent(new URL(r.url()).searchParams.get('path') ?? ''))
  })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(route(`/${TOP}/${DEEP[0]}`))
  await shown(page, `/${TOP}/${DEEP[0]}`)
  await page.waitForLoadState('networkidle')
  // The field's chunk is not fetched with Files, and only the folder on
  // screen is listed.
  expect(scripts.filter((u) => /\/PathField-/.test(u))).toEqual([])
  expect([...new Set(lists)]).toEqual([`/${TOP}/${DEEP[0]}`])

  lists.length = 0
  await page.locator('.files-main').focus()
  await page.keyboard.press('Control+l')
  await expect(field(page)).toBeFocused()
  expect(scripts.filter((u) => /\/PathField-/.test(u))).toHaveLength(1)
  // Opening reads nothing; a burst of letters in one folder reads it once.
  await page.waitForTimeout(400)
  expect(lists).toEqual([])
  await page.keyboard.press('End')
  await page.keyboard.type('/Manus', { delay: 20 })
  await expect(page.getByRole('listbox', { name: 'Folders' }).getByRole('option')).toHaveText(['Manuscript'])
  expect(lists).toEqual([`/${TOP}/${DEEP[0]}`])
  await page.keyboard.press('Escape')
})

test('Ctrl+A right after a folder opens selects its files', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'keys are a computer\'s')
  const name = unique(info, 'fa')
  await seed(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(route(`/${TOP}/${DEEP[0]}`))
  const rows = page.locator('.files-main [data-sel-index]')
  await expect(rows).toHaveCount(2)
  await page.keyboard.press('Control+a')
  await expect(page.locator('.files-main [data-sel-index][aria-selected="true"]')).toHaveCount(2)
})
