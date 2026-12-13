// Notes' Show in Files opens the place in Files, not Files' top (the
// notebook menu sent /files/Notebooks/<name>, which Files read as an
// unknown view and showed the root): a notebook and a section open their
// folders; a page opens its section's folder with the page's file
// selected, from the list and from the open page; a notebook shared by
// someone else opens where its share is placed in one's files.
// Screenshots nsf1-nsf5.
import { expect, test, type Locator, type Page } from '@playwright/test'
import { api, makeUser, nav, password, placeShare, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

// row is a navigation row (.nav-row) holding the item with class cls.
const row = (scope: Locator, cls: string, text: string) =>
  scope.locator('.nav-row').filter({ has: scope.page().locator(cls) }).filter({ hasText: text })

// showFrom opens a navigation row's menu (its More button) and picks
// Show in Files. On a phone the navigation is opened first.
async function showFrom(page: Page, target: (n: Locator) => Locator) {
  const n = await nav(page, 'Notebooks')
  await target(n).getByRole('button', { name: /^Actions for / }).click()
  await page.getByRole('menu').getByRole('menuitem', { name: 'Show in Files' }).click()
}

// route is Files' address of a folder (web/src/screens/files/paths.ts).
const route = (p: string) => '/files/all' + p.split('/').map(encodeURIComponent).join('/')
const esc = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

// fileRow is a row of the folder on screen.
const fileRow = (page: Page, name: string) => page.locator('[data-sel-index]', { hasText: name })

type Book = { id: number; name: string; path: string; shared: boolean; sections: { id: number; name: string }[] }

test('notes: Show in Files opens the notebook, section and page in Files', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'nsf')
  const owner = unique(info, 'nso')
  const me = await makeUser(baseURL!, name)
  await makeUser(baseURL!, owner)

  // Maintainer's case: a notebook Shared with a section jhjhj, and a page.
  const a = await api(baseURL!, name, password)
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Shared' })
  const sec = await a.call('POST', `/notes/notebooks/${nb.id}/sections`, { name: 'jhjhj' })
  const pg = await a.call('POST', `/notes/sections/${sec.id}/pages`, { title: 'Plan for spring' })
  // Someone else's notebook, shared with the person and placed in their files.
  const o = await api(baseURL!, owner, password)
  await o.call('POST', '/notes/notebooks', { name: 'Garden club' })
  const sh = await o.call('POST', '/shares', { path: '/Notebooks/Garden club', type: 'user', withId: me.id, permissions: 31 })
  await o.dispose()
  await placeShare(baseURL!, name, sh.id)
  const books = (await a.call('GET', '/notes/notebooks')).notebooks as Book[]
  const theirs = books.find((b) => b.shared)!
  expect(theirs.path).not.toMatch(/^\/Notebooks\//)
  await a.dispose()

  await signIn(page, name, password)
  await signedIn(page)

  // The notebook: its folder, Notebooks/Shared, with the section in it.
  await page.goto(`/notes/s/${sec.id}`)
  await showFrom(page, (n) => row(n, '.note-book-row', 'Shared'))
  await expect(page).toHaveURL(new RegExp(esc(route('/Notebooks/Shared')) + '$'))
  await expect(fileRow(page, 'jhjhj')).toBeVisible()
  await shot(page, info, 'nsf1-notebook')

  // The section: its folder, with the page's file in it.
  await page.goto(`/notes/s/${sec.id}`)
  await showFrom(page, (n) => row(n, '.note-section-row', 'jhjhj'))
  await expect(page).toHaveURL(new RegExp(esc(route('/Notebooks/Shared/jhjhj')) + '$'))
  await expect(fileRow(page, 'Plan for spring')).toBeVisible()
  await shot(page, info, 'nsf2-section')

  // A page from the section's list: its folder, the file selected.
  await page.goto(`/notes/s/${sec.id}`)
  await page.getByRole('button', { name: 'Actions for Plan for spring' }).click()
  await page.getByRole('menu').getByRole('menuitem', { name: 'Show in Files' }).click()
  await expect(page).toHaveURL(new RegExp(esc(route('/Notebooks/Shared/jhjhj')) + `\\?select=${pg.fileId}$`))
  await expect(fileRow(page, 'Plan for spring')).toHaveAttribute('aria-selected', 'true')
  await shot(page, info, 'nsf3-page-from-list')

  // The open page's own menu: the same.
  await page.goto(`/notes/p/${pg.id}`)
  await page.getByRole('button', { name: 'Page actions' }).click()
  await page.getByRole('menu').getByRole('menuitem', { name: 'Show in Files' }).click()
  await expect(page).toHaveURL(new RegExp(esc(route('/Notebooks/Shared/jhjhj')) + `\\?select=${pg.fileId}$`))
  await expect(fileRow(page, 'Plan for spring')).toHaveAttribute('aria-selected', 'true')
  await shot(page, info, 'nsf4-open-page')

  // The shared notebook: where its share is placed, with its section.
  await page.goto(`/notes/s/${theirs.sections[0].id}`)
  await showFrom(page, (n) => row(n, '.note-book-row', 'Garden club'))
  await expect(page).toHaveURL(new RegExp(esc(route(theirs.path)) + '$'))
  await expect(fileRow(page, theirs.sections[0].name)).toBeVisible()
  await shot(page, info, 'nsf5-shared-notebook')
  expect(policy).toEqual([])
})
