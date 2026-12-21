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

  // Its section, opened by address: /notes alone would open (and make)
  // the person's own default folder.
  const pre = await api(baseURL!, name, password)
  const sharedSec = ((await pre.call('GET', '/notes/notebooks')).notebooks as { sections: { id: number }[] }[])[0].sections[0].id
  await pre.dispose()

  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/notes/s/${sharedSec}`)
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

// Opening Notes with no section remembered lands in one's own default
// folder, made when missing, never in a notebook shared with one that
// sorts first (Aardvark before Notes); one's own notebooks are listed
// before shared ones; New page goes there; the clipper picks it too. A
// shared notebook picked takes New page as before. Screenshots nd7-nd8.
test('notes: opening Notes lands in the own default folder, not a shared notebook', async ({ page, baseURL }, info) => {
  test.setTimeout(90_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'nof')
  const owner = unique(info, 'noo')
  const me = await makeUser(baseURL!, name, { displayName: 'Nia Own' })
  await makeUser(baseURL!, owner, { displayName: 'Abe Sharer' })
  // Someone else's notebook, editable by the person, whose name sorts
  // before Notes.
  const o = await api(baseURL!, owner, password)
  await o.call('POST', '/notes/notebooks', { name: 'Aardvark' })
  const sh = await o.call('POST', '/shares', { path: '/Notebooks/Aardvark', type: 'user', withId: me.id, permissions: 31 })
  await o.dispose()
  await placeShare(baseURL!, name, sh.id)

  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/notes')
  await expect(page).toHaveURL(/\/notes\/s\/\d+$/)
  const a = await api(baseURL!, name, password)
  type Book = { id: number; name: string; shared: boolean; default?: boolean; sections: { id: number; default?: boolean }[] }
  const books = async () => (await a.call('GET', '/notes/notebooks')).notebooks as Book[]
  let list = await books()
  expect(list.map((b) => [b.name, b.shared])).toEqual([['Notes', false], ['Aardvark', true]])
  const own = list[0].sections.find((s) => s.default)!.id
  const theirs = list[1].sections[0].id
  await expect(page).toHaveURL(new RegExp(`/notes/s/${own}$`))
  // In the sidebar too: one's own first, the shared one after.
  const n = await nav(page, 'Notebooks')
  await expect(n.locator('.note-book-row')).toHaveText([/^Notes/, /^Aardvark/])
  await shot(page, info, 'nd7-own-first')

  const pages = async (sec: number) => ((await a.call('GET', `/notes/sections/${sec}/pages`)).pages as unknown[]).length
  await n.getByRole('button', { name: 'New page' }).click()
  await expect(page.getByLabel('Page title')).toHaveValue('Untitled page')
  await expect.poll(() => pages(own)).toBe(1)
  expect(await pages(theirs)).toBe(0)

  // The shared notebook picked: New page goes there, as before.
  await page.goto(`/notes/s/${theirs}`)
  await nav(page, 'Notebooks').then((x) => x.getByRole('button', { name: 'New page' }).click())
  await expect(page).toHaveURL(/\/notes\/p\//)
  await expect.poll(() => pages(theirs)).toBe(1)
  expect(await pages(own)).toBe(1)

  // The clipper with nothing remembered: one's own default folder.
  await page.evaluate(() => localStorage.removeItem('hearth.notes.section'))
  const clip = encodeURIComponent(JSON.stringify({ u: 'https://example.org/a', t: 'A page', h: '<p>Hello there</p>', s: false }))
  await page.goto('/notes/clip#' + clip)
  await expect(page.getByLabel('Section')).toHaveValue(String(own))
  await shot(page, info, 'nd8-clip-own')
  list = await books()
  expect(list.filter((b) => !b.shared)).toHaveLength(1)
  await a.dispose()
  expect(policy).toEqual([])
})

// Files keeps the default folder too (decisions.md, 2026-12-09, "Notes'
// default folder is kept in Files too"): Delete and Rename on
// Notebooks/Notes, and on the Notes section in it, are refused with
// Hearth's words and the folder stays; another notebook is renamed as
// ever. Desktop, phone and iPhone (WebKit). Screenshots nd4-nd6.
test('files: the default folder of Notes cannot be deleted or renamed from Files', async ({ page, baseURL }, info) => {
  test.setTimeout(90_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'ndk')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  await a.call('POST', '/notes/default')
  await a.call('POST', '/notes/notebooks', { name: 'Work' })
  const exists = async (p: string) => (await a.call('GET', '/files/stat?path=' + encodeURIComponent(p))).name as string
  await signIn(page, name, password)
  await signedIn(page)

  // rowOf is a folder's row in the list; act opens its menu and picks an
  // item.
  const rowOf = (folder: string) => page.getByRole('row').filter({ has: page.getByRole('link', { name: folder, exact: true }) })
  const act = async (folder: string, item: string) => {
    await page.getByRole('button', { name: `Actions for ${folder}` }).click()
    await page.getByRole('menuitem', { name: item }).click()
  }

  await page.goto('/files/all/Notebooks')
  await expect(rowOf('Notes')).toBeVisible()
  // Delete the notebook holding the default: asked, refused in Hearth's
  // words, and the row is back.
  await act('Notes', 'Delete')
  await page.getByRole('dialog', { name: 'Delete' }).getByRole('button', { name: 'Delete' }).click()
  await expect(page.getByText("This notebook holds Notes' default folder: it cannot be deleted, moved or renamed")).toBeVisible()
  await expect(rowOf('Notes')).toBeVisible()
  await shot(page, info, 'nd4-files-delete-refused')

  // Rename it: the dialog says why and stays open; nothing renamed.
  await act('Notes', 'Rename')
  const rn = page.getByRole('dialog', { name: 'Rename' })
  await rn.getByLabel('Name').fill('Mine')
  await rn.getByRole('button', { name: 'Rename' }).click()
  await expect(rn.getByRole('alert')).toContainText("This notebook holds Notes' default folder")
  await shot(page, info, 'nd5-files-rename-refused')
  await rn.getByRole('button', { name: 'Close' }).click()
  await expect(rowOf('Notes')).toBeVisible()
  await expect(rowOf('Mine')).toHaveCount(0)

  // The default folder itself, inside it.
  await page.goto('/files/all/Notebooks/Notes')
  await expect(rowOf('Notes')).toBeVisible()
  await act('Notes', 'Delete')
  await page.getByRole('dialog', { name: 'Delete' }).getByRole('button', { name: 'Delete' }).click()
  await expect(page.getByText("This is Notes' default folder: it cannot be deleted, moved or renamed")).toBeVisible()
  await expect(rowOf('Notes')).toBeVisible()
  await act('Notes', 'Rename')
  await rn.getByLabel('Name').fill('Inbox')
  await rn.getByRole('button', { name: 'Rename' }).click()
  await expect(rn.getByRole('alert')).toContainText("This is Notes' default folder")
  await shot(page, info, 'nd6-files-section-refused')
  await rn.getByRole('button', { name: 'Close' }).click()
  expect(await exists('/Notebooks/Notes/Notes')).toBe('Notes')

  // Another notebook: renamed as ever.
  await page.goto('/files/all/Notebooks')
  await act('Work', 'Rename')
  await rn.getByLabel('Name').fill('Job')
  // Files changes the row optimistically. Check the real move and the
  // dialog's success path before looking up the new path independently.
  const moved = page.waitForResponse('**/api/v1/files/move')
  await rn.getByRole('button', { name: 'Rename' }).click()
  expect((await moved).ok()).toBe(true)
  await expect(rn).toBeHidden()
  await expect(rowOf('Work')).toHaveCount(0)
  await expect(rowOf('Job')).toBeVisible()
  expect(await exists('/Notebooks/Job')).toBe('Job')
  await a.dispose()
  expect(policy).toEqual([])
})
