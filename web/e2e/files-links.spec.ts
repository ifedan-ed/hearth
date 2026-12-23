// Names in lists are real links (ui/selection NameLink; Maintainer,
// 2026-12-11: "in Nextcloud Ctrl+click opened a file in a new tab"): on a
// computer, Ctrl or Cmd-click and a middle click on a file's or folder's
// name open its own address in a new tab, where the route opens it (a
// folder listed, a file's viewer over its folder, a PDF in the PDF app,
// a note's page), while a plain click still opens it in the page,
// Ctrl-click elsewhere on the row still selects and the keyboard is as
// before. Files' list and grid, Recent, Notes' pages and the PDF app's
// recent PDFs. On a phone a tap on the name opens in the page, as before.
// Runs in Chromium (desktop, phone), Firefox and Safari's engine.
import { expect, test, type BrowserContext, type Locator, type Page, type TestInfo } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { chooseView, isPhone, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { client } from './selection-setup'

const fx = (name: string) => readFileSync(join(import.meta.dirname, 'fixtures', name))
const at = (p: string) => `/api/v1/files/content?path=${encodeURIComponent(p)}`

// A person with /Docs (a sub-folder, a text file, four others and a PDF),
// and a notebook with two pages.
async function person(baseURL: string, info: TestInfo) {
  const name = unique(info, 'lnk')
  await makeUser(baseURL, name)
  const c = await client(baseURL, name)
  await c.call('POST', '/files/folder', { path: '/Docs' })
  await c.call('POST', '/files/folder', { path: '/Docs/Sub' })
  await c.put(at('/Docs/Sub/inner.txt'), 'Inside\n')
  await c.put(at('/Docs/notes.txt'), 'Shopping list\n')
  for (const n of ['a.txt', 'b.txt', 'c.txt', 'd.txt']) await c.put(at(`/Docs/${n}`), `${n}\n`)
  await c.put(at('/Docs/doc.pdf'), fx('doc.pdf'))
  const nb = await c.call('POST', '/notes/notebooks', { name: 'Work' })
  const section = nb.sections[0].id as number
  const first = await c.call('POST', `/notes/sections/${section}/pages`, { title: 'Ward round' })
  await c.call('POST', `/notes/sections/${section}/pages`, { title: 'Clinic' })
  await c.dispose()
  return { name, section, firstPage: first.id as number }
}

// newTab does what opens a new tab and answers the page that opened.
async function newTab(context: BrowserContext, act: () => Promise<unknown>): Promise<Page> {
  const [tab] = await Promise.all([context.waitForEvent('page'), act()])
  await tab.waitForLoadState('domcontentloaded')
  return tab
}

const viewer = (page: Page, name: string) => page.getByRole('dialog', { name })

test('Ctrl or Cmd-click and a middle click on a name open it in a new tab; a plain click, selection and keys as before', async ({ page, context, baseURL }, info) => {
  test.skip(isPhone(info), 'a computer (the phone test is below)')
  test.setTimeout(180_000)
  const p = await person(baseURL!, info)
  await signIn(page, p.name, password)
  await signedIn(page)
  await page.goto('/files/all/Docs')
  const list = page.getByRole('grid', { name: 'Files' })
  const rows = list.locator('[data-sel-index]')
  const row = (n: string) => rows.filter({ has: page.getByRole('link', { name: n, exact: true }) })
  const name = (n: string) => list.getByRole('link', { name: n, exact: true })
  const selected = rows.and(page.locator('[aria-selected=true]'))
  await expect(name('notes.txt')).toHaveAttribute('href', '/files/all/Docs/notes.txt')
  await expect(name('Sub')).toHaveAttribute('href', '/files/all/Docs/Sub')
  // No tab opens unless one is asked for.
  let tabs = 0
  context.on('page', () => tabs++)

  // A plain click opens the file over the folder, in this page.
  await name('notes.txt').click()
  await expect(viewer(page, 'notes.txt').locator('pre')).toContainText('Shopping list')
  await expect(page).toHaveURL(/\/files\/all\/Docs$/)
  await viewer(page, 'notes.txt').getByRole('button', { name: 'Close' }).click()
  expect(tabs).toBe(0)

  // Ctrl or Cmd-click on the name: a new tab at the file's address with
  // the file open; this page stays as it was, nothing selected.
  let tab = await newTab(context, () => name('notes.txt').click({ modifiers: ['ControlOrMeta'] }))
  await expect(tab).toHaveURL(/\/files\/all\/Docs\/notes\.txt$/)
  await expect(viewer(tab, 'notes.txt').locator('pre')).toContainText('Shopping list', { timeout: 30_000 })
  await shot(tab, info, 'files-links-new-tab')
  // Closed there, the address is the folder's (a reload does not open it again).
  await viewer(tab, 'notes.txt').getByRole('button', { name: 'Close' }).click()
  await expect(tab).toHaveURL(/\/files\/all\/Docs$/)
  await expect(tab.getByRole('grid', { name: 'Files' }).getByRole('link', { name: 'notes.txt', exact: true })).toBeVisible()
  await tab.close()
  await expect(page).toHaveURL(/\/files\/all\/Docs$/)
  await expect(viewer(page, 'notes.txt')).toHaveCount(0)
  await expect(selected).toHaveCount(0)

  // A middle click on a folder's name: the folder in a new tab.
  tab = await newTab(context, () => name('Sub').click({ button: 'middle' }))
  await expect(tab).toHaveURL(/\/files\/all\/Docs\/Sub$/)
  await expect(tab.getByRole('link', { name: 'inner.txt', exact: true })).toBeVisible({ timeout: 30_000 })
  await tab.close()
  await expect(page).toHaveURL(/\/files\/all\/Docs$/)

  // Selection is as before: Ctrl or Cmd-click elsewhere on the row toggles,
  // Shift-click extends, Escape clears; no tab opens.
  const before = tabs
  await row('b.txt').locator('.c-size').click({ modifiers: ['ControlOrMeta'] })
  await expect(row('b.txt')).toHaveAttribute('aria-selected', 'true')
  await row('d.txt').locator('.c-date').click({ modifiers: ['Shift'] })
  await expect(selected).toHaveCount(3)
  await row('c.txt').locator('.c-size').click({ modifiers: ['ControlOrMeta'] })
  await expect(selected).toHaveCount(2)
  await page.keyboard.press('Escape')
  await expect(selected).toHaveCount(0)
  expect(tabs).toBe(before)

  // The keyboard: the row takes the focus (the name is not a stop of its
  // own), arrows move, Space selects, Enter opens in this page.
  await row('a.txt').focus()
  await page.keyboard.press('ArrowDown')
  await expect(row('b.txt')).toBeFocused()
  await page.keyboard.press('Space')
  await expect(row('b.txt')).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('Escape')
  await row('notes.txt').focus()
  await page.keyboard.press('Enter')
  await expect(viewer(page, 'notes.txt').locator('pre')).toContainText('Shopping list')
  await viewer(page, 'notes.txt').getByRole('button', { name: 'Close' }).click()
  await expect(viewer(page, 'notes.txt')).toHaveCount(0)
  expect(tabs).toBe(before)

  // The grid: a tile's name is the same link.
  await chooseView(page, 'Grid')
  const tileName = page.getByRole('grid', { name: 'Files' }).locator('.fcard').getByRole('link', { name: 'notes.txt', exact: true })
  tab = await newTab(context, () => tileName.click({ modifiers: ['ControlOrMeta'] }))
  await expect(tab).toHaveURL(/\/files\/all\/Docs\/notes\.txt$/)
  await expect(viewer(tab, 'notes.txt').locator('pre')).toContainText('Shopping list', { timeout: 30_000 })
  await tab.close()
  await chooseView(page, 'List')

  // Recent: the same, its file opening over its folder.
  await page.goto('/files/recent')
  const recent = page.getByRole('grid', { name: 'Recent' }).getByRole('link', { name: 'notes.txt', exact: true })
  tab = await newTab(context, () => recent.click({ modifiers: ['ControlOrMeta'] }))
  await expect(tab).toHaveURL(/\/files\/all\/Docs\/notes\.txt$/)
  await expect(viewer(tab, 'notes.txt').locator('pre')).toContainText('Shopping list', { timeout: 30_000 })
  await tab.close()
  await expect(page).toHaveURL(/\/files\/recent$/)
})

// Give Notes and PDF their own browser context. WebKit could lose the
// fifth popup's frame in Playwright after closing four Files tabs and
// navigating the opener. Keep the actual modified clicks and both tabs.
test('Ctrl or Cmd-click on a title opens Notes and PDF in new tabs', async ({ page, context, baseURL }, info) => {
  test.skip(isPhone(info), 'a computer (the phone test is below)')
  const p = await person(baseURL!, info)
  await signIn(page, p.name, password)
  await signedIn(page)
  // Ctrl or Cmd-click elsewhere on the row still selects.
  await page.goto(`/notes/s/${p.section}`)
  const pages = page.getByRole('grid', { name: 'Pages' }).locator('[data-sel-index]')
  await expect(pages).toHaveCount(2)
  const title = page.locator('.notes-pages [data-name-link]', { hasText: /^Ward round$/ })
  await expect(pages.getByRole('link', { name: /Ward round/ })).toHaveAttribute('href', `/notes/p/${p.firstPage}`)
  let tab = await newTab(context, () => title.click({ modifiers: ['ControlOrMeta'] }))
  await expect(tab).toHaveURL(new RegExp(`/notes/p/${p.firstPage}$`))
  await expect(tab.getByLabel('Page title')).toHaveValue('Ward round', { timeout: 30_000 })
  await tab.close()
  await expect(page).toHaveURL(new RegExp(`/notes/s/${p.section}$`))
  const clinic = pages.filter({ hasText: 'Clinic' })
  await clinic.locator('.np-snippet').click({ modifiers: ['ControlOrMeta'] })
  await expect(clinic).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('Escape')

  // The PDF app's recent PDFs (with the PDF engine on the server).
  const engine = await page.evaluate(() => !!JSON.parse(document.getElementById('boot')!.textContent!).pdf)
  if (!engine) {
    test.info().annotations.push({ type: 'untested', description: 'no PDF engine: the PDF app\'s recent list not checked' })
    return
  }
  await page.goto('/pdf')
  const pdf = page.locator('.pdf-recent').getByRole('link', { name: /doc\.pdf/ })
  tab = await newTab(context, () => pdf.click({ modifiers: ['ControlOrMeta'] }))
  await expect(tab).toHaveURL(/\/pdf\/\d+\?from=\/pdf$/)
  await expect(tab.getByText('Hearth test PDF page 1')).toBeVisible({ timeout: 60_000 })
  await tab.close()
  await expect(page).toHaveURL(/\/pdf$/)
})

test('On a phone a tap on a name opens it in the page', async ({ page, context, baseURL }, info) => {
  test.skip(!isPhone(info), 'a phone')
  test.setTimeout(120_000)
  const p = await person(baseURL!, info)
  await signIn(page, p.name, password)
  await signedIn(page)
  await page.goto('/files/all/Docs')
  let tabs = 0
  context.on('page', () => tabs++)
  const name: Locator = page.getByRole('grid', { name: 'Files' }).getByRole('link', { name: 'notes.txt', exact: true })
  await expect(name).toHaveAttribute('href', '/files/all/Docs/notes.txt')
  await shot(page, info, 'files-links-phone')
  await name.tap()
  await expect(viewer(page, 'notes.txt').locator('pre')).toContainText('Shopping list')
  await expect(page).toHaveURL(/\/files\/all\/Docs$/)
  expect(tabs).toBe(0)
})
