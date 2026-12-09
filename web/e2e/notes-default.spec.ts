// Notes' default folder (decisions.md, 2026-12-09, "Notes' default
// folder"): a new page made outside a section goes into Notes in the
// notebook Notes, made when missing; neither offers Rename or Delete,
// while other notebooks and sections still do. Desktop, phone and
// iPhone (WebKit). Screenshots nd0-nd3.
import { expect, test, type Locator, type Page } from '@playwright/test'
import { api, makeUser, nav, password, placeShare, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

// row is a navigation row (.nav-row) holding the item with class cls and
// its More button, which sits beside the item.
const row = (scope: Locator, cls: string, text?: string) =>
  scope.locator('.nav-row').filter({ has: scope.page().locator(cls) }).filter(text ? { hasText: text } : {})

// menuOf opens a navigation row's menu (its More button) and answers the
// menu's item names; the menu is closed again with Escape. On a phone the
// navigation closes as a row's menu opens, so it is opened again first.
async function menuOf(page: Page, target: Locator) {
  await nav(page, 'Notebooks')
  await target.getByRole('button', { name: /^Actions for / }).click()
  const menu = page.getByRole('menu')
  await expect(menu).toBeVisible()
  const items = await menu.getByRole('menuitem').allInnerTexts()
  return { menu, items: items.map((s) => s.trim()) }
}

test('notes: the default folder is made for new pages and cannot be deleted or renamed', async ({ page, baseURL }, info) => {
  test.setTimeout(90_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'ndf')
  const owner = unique(info, 'ndo')
  const me = await makeUser(baseURL!, name, { displayName: 'Dee Default' })
  await makeUser(baseURL!, owner, { displayName: 'Ola Owner' })
  // Someone else's notebook named Notes, shared read-only: not the
  // person's default, and not where their new pages go.
  const o = await api(baseURL!, owner, password)
  await o.call('POST', '/notes/default')
  const sh = await o.call('POST', '/shares', { path: '/Notebooks/Notes', type: 'user', withId: me.id, permissions: 1 })
  await o.dispose()
  await placeShare(baseURL!, name, sh.id)

  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/notes')
  let n = await nav(page, 'Notebooks')
  // The shared one is the only notebook: its menu is the shared one's
  // (Leave), not the default's.
  // A shared notebook's row names its owner (a .muted part).
  const shared = n.locator('.note-book').filter({ has: page.locator('.note-book-row .muted') })
  await expect(shared).toHaveCount(1)
  await shot(page, info, 'nd0-shared-only')

  // New page with only a read-only section open: made in the person's
  // own default folder, which Hearth makes.
  await n.getByRole('button', { name: 'New page' }).click()
  await expect(page.getByLabel('Page title')).toHaveValue('Untitled page')
  await expect(page).toHaveURL(/\/notes\/p\//)
  const a = await api(baseURL!, name, password)
  const books = (await a.call('GET', '/notes/notebooks')).notebooks as { id: number; name: string; shared: boolean; default?: boolean; sections: { id: number; name: string; default?: boolean }[] }[]
  const own = books.find((b) => !b.shared)!
  expect(own.name).toBe('Notes')
  expect(own.default).toBe(true)
  expect(own.sections.map((s) => [s.name, s.default])).toEqual([['Notes', true]])
  expect(books.find((b) => b.shared)!.default).toBeFalsy()
  const pages = async (sec: number) => ((await a.call('GET', `/notes/sections/${sec}/pages`)).pages as unknown[]).length
  expect(await pages(own.sections[0].id)).toBe(1)

  // /notes/new: another page in the same folder, not a second folder.
  await page.goto('/notes/new')
  // Beside the first, the new page's file takes the next free name.
  await expect(page.getByLabel('Page title')).toHaveValue('Untitled page (2)')
  await expect.poll(() => pages(own.sections[0].id)).toBe(2)
  expect(((await a.call('GET', '/notes/notebooks')).notebooks as unknown[]).length).toBe(2)

  // Its menus: no Rename, no Delete; Colour stays.
  await page.goto(`/notes/s/${own.sections[0].id}`)
  n = await nav(page, 'Notebooks')
  const mine = n.locator('.note-book').filter({ hasNot: page.locator('.note-book-row .muted') }).filter({ hasText: 'Notes' })
  let m = await menuOf(page, row(mine, '.note-book-row'))
  expect(m.items).toContain('Colour')
  expect(m.items).not.toContain('Rename')
  expect(m.items).not.toContain('Delete')
  // With Delete hidden, its separator goes too.
  await expect(m.menu.locator('hr:last-child')).toHaveCount(0)
  await shot(page, info, 'nd1-default-notebook-menu')
  await page.keyboard.press('Escape')
  await expect(m.menu).toHaveCount(0)
  m = await menuOf(page, row(mine, '.note-section-row'))
  expect(m.items).toContain('New page')
  expect(m.items).not.toContain('Rename')
  expect(m.items).not.toContain('Delete')
  await expect(m.menu.locator('hr:last-child')).toHaveCount(0)
  await shot(page, info, 'nd2-default-section-menu')
  await page.keyboard.press('Escape')

  // Another section beside it, and another notebook: both as before.
  const ideas = await a.call('POST', `/notes/notebooks/${own.id}/sections`, { name: 'Ideas' })
  await a.call('POST', '/notes/notebooks', { name: 'Work' })
  await page.reload()
  n = await nav(page, 'Notebooks')
  m = await menuOf(page, row(n, '.note-section-row', 'Ideas'))
  expect(m.items).toEqual(expect.arrayContaining(['Rename', 'Delete']))
  await page.keyboard.press('Escape')
  m = await menuOf(page, row(n, '.note-book-row', 'Work'))
  expect(m.items).toEqual(expect.arrayContaining(['Rename', 'Delete']))
  await shot(page, info, 'nd3-other-notebook-menu')
  await page.keyboard.press('Escape')

  // A page moves out of the default folder as from any section.
  const first = ((await a.call('GET', `/notes/sections/${own.sections[0].id}/pages`)).pages as { id: string }[])[0]
  await a.call('PATCH', `/notes/pages/${first.id}`, { sectionId: ideas.id })
  expect(await pages(own.sections[0].id)).toBe(1)
  await a.dispose()
  expect(policy).toEqual([])
})
