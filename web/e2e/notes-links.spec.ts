// Notebooks by link and the Notes navigation (Maintainer, 2026-12-12):
// a link to a notebook or a section is view only (the sharing panel
// offers nothing else, the server refuses more) and its page reads as
// notes, its sections and pages beside the open page; a signed-in
// person the notebook is shared with directly is taken from the link
// into their own Notes, with that share's rights; and the navigation's
// notebooks fold, remembered per person, the open one never folded
// away. Desktop, phone and iPhone (WebKit). Screenshots nl0-nl8.
import { expect, test, type Page } from '@playwright/test'
import { api, makeUser, nav, password, placeShare, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

type Book = { id: number; path: string; sections: { id: number; name: string }[] }

// doc is a small page: a heading, a paragraph and a list.
const doc = (text: string, items: string[]) => ({
  type: 'doc',
  content: [
    { type: 'heading', attrs: { level: 2 }, content: [{ type: 'text', text: 'Plan' }] },
    { type: 'paragraph', content: [{ type: 'text', text }] },
    { type: 'bulletList', content: items.map((x) => ({ type: 'listItem', content: [{ type: 'paragraph', content: [{ type: 'text', text: x }] }] })) },
  ],
})

// trip makes the owner's notebook Trip: General (two pages, one with a
// subpage-free list) and Day plans (one page). Answers it and its link.
async function trip(baseURL: string, owner: string) {
  const o = await api(baseURL, owner, password)
  const nb = (await o.call('POST', '/notes/notebooks', { name: 'Trip' })) as Book
  const general = nb.sections[0].id
  await o.call('POST', `/notes/sections/${general}/pages`, { title: 'Packing list', doc: doc('What goes in the bag, checked the night before.', ['Passport', 'Tickets', 'Charger']) })
  await o.call('POST', `/notes/sections/${general}/pages`, { title: 'Hotels', doc: doc('Where we sleep each night.', ['Lisbon', 'Porto']) })
  const days = (await o.call('POST', `/notes/notebooks/${nb.id}/sections`, { name: 'Day plans' })) as { id: number }
  await o.call('POST', `/notes/sections/${days.id}/pages`, { title: 'Day one', doc: doc('Arrive, walk the old town, dinner by the river.', ['Tram 28', 'Castle']) })
  return { o, nb, general, days: days.id }
}

const isPhone = (page: Page) => (page.viewportSize()?.width ?? 1440) < 720

// Hold the real POST before making the folder. Holding only the reply
// would let a files event announce the folder early.
for (const action of ['open the notebook menu', 'pick a section', 'make a page'] as const) {
  test(`notes: ${action} before the default folder is ready`, async ({ page, baseURL }, info) => {
    const policy = watchPolicy(page)
    const owner = unique(info, 'nld')
    await makeUser(baseURL!, owner)
    const { o, days } = await trip(baseURL!, owner)
    await o.dispose()
    await signIn(page, owner, password)
    await signedIn(page)
    const home = page.url()
    const endpoint = '**/api/v1/notes/default'
    let release!: () => void
    const gate = new Promise<void>((ready) => { release = ready })
    let lookups = 0
    await page.route(endpoint, async (route) => {
      lookups++
      await gate
      await route.continue()
    })
    try {
      const request = page.waitForRequest(endpoint)
      await page.goto('/notes')
      expect((await request).method()).toBe('POST')
      const notes = await nav(page, 'Notebooks')
      const actions = notes.getByRole('button', { name: 'Actions for Trip', exact: true })
      const drawer = (page.viewportSize()?.width ?? 1440) < 1024
      const chosen = new RegExp(`/notes/s/${days}$`)
      const heading = page.locator('.notes-list-head h1')
      if (action === 'pick a section') {
        await notes.getByRole('link', { name: 'Day plans' }).click()
        await expect(page).toHaveURL(chosen)
        await expect(heading).toHaveText('Day plans')
      } else if (action === 'make a page') {
        await notes.getByRole('button', { name: 'New page' }).click()
      } else if (!drawer) {
        await actions.click()
      }

      const response = page.waitForResponse(endpoint)
      release()
      const folder = await (await response).json() as { sectionId: number }
      // Observe the completed notebook refresh even when the drawer is
      // closed, before checking that the reply did not move the person.
      await expect(page.locator('.note-book [role=group][aria-label=Notes]')).toHaveCount(1)
      if (action === 'pick a section') {
        await expect(page).toHaveURL(chosen)
        await expect(heading).toHaveText('Day plans')
        await expect(page.getByRole('link', { name: /Day one/ })).toBeVisible()
      } else if (action === 'make a page') {
        await expect(page.getByLabel('Page title')).toHaveValue('Untitled page')
        await expect(page).toHaveURL(/\/notes\/p\/[^/]+$/)
      } else {
        if (drawer) {
          await expect(page.getByRole('button', { name: 'Close navigation' })).toHaveAttribute('aria-expanded', 'true')
          await actions.click()
        }
        await expect(page.getByRole('menuitem', { name: 'Share' })).toBeVisible()
        await expect(page).toHaveURL(/\/notes$/)
        if (drawer) await page.goBack()
        else await page.keyboard.press('Escape')
        await expect(page.getByRole('menu')).toHaveCount(0)
        await expect(page).toHaveURL(new RegExp(`/notes/s/${folder.sectionId}$`))
        await page.goBack()
        await expect(page).toHaveURL(home)
      }
      expect(lookups).toBe(1)
      expect(policy).toEqual([])
    } finally {
      release()
    }
  })
}

test('notes: a notebook link is view only and reads as notes', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const owner = unique(info, 'nlo')
  await makeUser(baseURL!, owner, { displayName: 'Olu Owner' })
  const { o, nb } = await trip(baseURL!, owner)

  // The server: no edit and no upload on a notebook's or a section's
  // link, made or changed; a person keeps edit.
  for (const p of [nb.path, `${nb.path}/Day plans`]) {
    for (const permissions of [15, 4, 5]) {
      await expect(o.call('POST', '/shares', { path: p, type: 'link', permissions })).rejects.toThrow(/422.*notebook_link_view_only/)
    }
  }

  // The sharing panel, from the notebook's menu: a link offers Can view
  // and nothing else.
  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto('/notes')
  const n = await nav(page, 'Notebooks')
  await n.locator('.nav-row').filter({ hasText: 'Trip' }).first().getByRole('button', { name: 'Actions for Trip' }).click()
  await page.getByRole('menuitem', { name: 'Share' }).click()
  const sharing = page.getByRole('complementary', { name: 'Details' }).getByRole('region', { name: 'Sharing' })
  await sharing.getByRole('button', { name: 'Create link', exact: true }).click()
  const card = sharing.getByRole('article', { name: 'Link' })
  await expect(card.getByLabel('Link address')).toContainText('/s/')
  await expect(card.getByText('Can view', { exact: true })).toBeVisible()
  await expect(card.getByLabel('Link access')).toHaveCount(0)
  await shot(page, info, 'nl0-share-view-only')
  const url = await card.getByLabel('Link address').innerText()
  const token = /\/s\/([A-Za-z0-9]+)/.exec(url)![1]
  const link = ((await o.call('GET', `/shares?path=${encodeURIComponent(nb.path)}`)).shares as { id: number; type: string }[]).find((s) => s.type === 'link')!
  await expect(o.call('PATCH', `/shares/${link.id}`, { permissions: 15 })).rejects.toThrow(/422.*notebook_link_view_only/)
  await o.dispose()

  // A visitor: the notebook's sections and pages, the open page drawn,
  // nothing to upload.
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const v = await ctx.newPage()
  const vPolicy = watchPolicy(v)
  await v.goto(`/s/${token}`)
  await expect(v.getByRole('heading', { level: 1, name: 'Trip' })).toBeVisible()
  const pages = v.getByRole('navigation', { name: 'Sections and pages' })
  await expect(v.getByRole('button', { name: 'Upload' })).toHaveCount(0)
  if (isPhone(v)) {
    // A phone: the list first, then a page with the way back.
    await expect(pages.getByRole('heading', { name: 'Day plans' })).toBeVisible()
    await expect(pages.getByRole('heading', { name: 'General' })).toBeVisible()
    await shot(v, info, 'nl1-link-list')
    await pages.getByRole('button', { name: 'Packing list' }).click()
    const article = v.getByRole('article', { name: 'Packing list' })
    await expect(article.getByText('What goes in the bag, checked the night before.')).toBeVisible()
    await expect(article.getByRole('listitem').filter({ hasText: 'Passport' })).toBeVisible()
    await expect(pages).toHaveCount(0)
    await shot(v, info, 'nl2-link-page')
    await v.getByRole('button', { name: 'Back to the pages' }).click()
    await expect(pages.getByRole('button', { name: 'Day one' })).toBeVisible()
  } else {
    // A computer: the list beside the first page, open at once.
    await expect(pages.getByRole('button', { name: 'Day one' })).toHaveAttribute('aria-current', 'page')
    await expect(v.getByRole('article', { name: 'Day one' }).getByText('Arrive, walk the old town, dinner by the river.')).toBeVisible()
    await shot(v, info, 'nl1-link-list')
    await pages.getByRole('button', { name: 'Packing list' }).click()
    const article = v.getByRole('article', { name: 'Packing list' })
    await expect(article.getByRole('heading', { name: 'Plan' })).toBeVisible()
    await expect(article.getByRole('listitem').filter({ hasText: 'Charger' })).toBeVisible()
    await expect(pages.getByRole('button', { name: 'Packing list' })).toHaveAttribute('aria-current', 'page')
    await shot(v, info, 'nl2-link-page')
    // The page has its own address: opened again, it is the one shown.
    await v.reload()
    await expect(v.getByRole('article', { name: 'Packing list' })).toBeVisible()
  }
  // No sideways scroll on the visitor's page.
  expect(await v.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true)
  await ctx.close()
  expect(policy).toEqual([])
  expect(vPolicy).toEqual([])
})

test('notes: a notebook link opens in Notes for someone it is shared with', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(120_000)
  const owner = unique(info, 'nlo')
  const friend = unique(info, 'nlf')
  const stranger = unique(info, 'nls')
  await makeUser(baseURL!, owner, { displayName: 'Olu Owner' })
  const f = await makeUser(baseURL!, friend, { displayName: 'Fola Friend' })
  await makeUser(baseURL!, stranger, { displayName: 'Sam Stranger' })
  const { o, nb, days } = await trip(baseURL!, owner)
  const token = ((await o.call('POST', '/shares', { path: nb.path, type: 'link' })) as { token: string }).token
  const secToken = ((await o.call('POST', '/shares', { path: `${nb.path}/Day plans`, type: 'link' })) as { token: string }).token

  // Signed in, with the link only: the link's page, read-only.
  const sctx = await browser.newContext({ ...info.project.use, baseURL })
  const s = await sctx.newPage()
  await signIn(s, stranger, password)
  await signedIn(s)
  await s.goto(`/s/${token}`)
  await expect(s.getByRole('heading', { level: 1, name: 'Trip' })).toBeVisible()
  await expect(s).toHaveURL(new RegExp(`/s/${token}`))
  await shot(s, info, 'nl3-signed-in-link-only')
  await sctx.close()

  // Shared with them directly, with edit: the link opens the notebook in
  // their Notes, where they may edit.
  const sh = (await o.call('POST', '/shares', { path: nb.path, type: 'user', withId: f.id, permissions: 15 })) as { id: number }
  await placeShare(baseURL!, friend, sh.id)
  await signIn(page, friend, password)
  await signedIn(page)
  await page.goto(`/s/${token}`)
  await expect(page).toHaveURL(/\/notes\/s\/\d+$/)
  const head = page.locator('.notes-list-head')
  await expect(head.getByRole('heading', { level: 1 })).toHaveText('Day plans')
  await expect(head.getByRole('button', { name: 'New page' })).toBeVisible()
  await shot(page, info, 'nl4-direct-share-in-notes')
  // A section's link: that section.
  await page.goto(`/s/${secToken}`)
  await expect(page).toHaveURL(new RegExp(`/notes/s/${days}$`))
  await expect(head.getByRole('heading', { level: 1 })).toHaveText('Day plans')

  // Not added to their files yet: Notes asks, then opens it.
  const sh2 = await o.call('POST', '/notes/notebooks', { name: 'Recipes' }) as Book
  const t2 = ((await o.call('POST', '/shares', { path: sh2.path, type: 'link' })) as { token: string }).token
  const me = await api(baseURL!, friend, password)
  await me.call('PUT', '/me/share-settings', { addManually: true })
  await o.call('POST', '/shares', { path: sh2.path, type: 'user', withId: f.id, permissions: 15 })
  await page.goto(`/s/${t2}`)
  await page.getByRole('button', { name: 'Add to my notes' }).click()
  await expect(page).toHaveURL(new RegExp(`/notes/s/${sh2.sections[0].id}$`))
  await expect(head.getByRole('button', { name: 'New page' })).toBeVisible()
  await me.dispose()
  await o.dispose()
})

test('notes: notebooks fold in the navigation', async ({ page, baseURL }, info) => {
  test.setTimeout(90_000)
  const policy = watchPolicy(page)
  const who = unique(info, 'nlc')
  await makeUser(baseURL!, who, { displayName: 'Cleo Collapse' })
  const a = await api(baseURL!, who, password)
  const work = (await a.call('POST', '/notes/notebooks', { name: 'Work' })) as Book
  await a.call('POST', `/notes/notebooks/${work.id}/sections`, { name: 'Meetings' })
  const home = (await a.call('POST', '/notes/notebooks', { name: 'Home' })) as Book
  await a.call('POST', `/notes/notebooks/${home.id}/sections`, { name: 'Garden' })
  await a.dispose()

  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/notes/s/${work.sections[0].id}`)
  let n = await nav(page, 'Notebooks')
  const chevron = (name: string) => n.getByRole('button', { name: new RegExp(`^(Open|Close) ${name}$`) })
  const sections = (id: number) => n.locator(`#note-book-${id}`)
  await expect(chevron('Home')).toHaveAttribute('aria-expanded', 'true')
  await expect(chevron('Home')).toHaveAttribute('aria-controls', `note-book-${home.id}`)
  await expect(sections(home.id).getByRole('link', { name: 'Garden' })).toBeVisible()

  // Fold Home: its sections go.
  await chevron('Home').click()
  await expect(chevron('Home')).toHaveAttribute('aria-expanded', 'false')
  await expect(sections(home.id).getByRole('link')).toHaveCount(0)
  // Fold the open notebook: its other sections go, the open one stays.
  await chevron('Work').click()
  await expect(chevron('Work')).toHaveAttribute('aria-expanded', 'false')
  await expect(sections(work.id).getByRole('link', { name: 'General' })).toBeVisible()
  await expect(sections(work.id).getByRole('link', { name: 'Meetings' })).toHaveCount(0)
  await shot(page, info, 'nl5-folded')

  // The keyboard: Enter and Space on the chevron.
  await chevron('Work').focus()
  await page.keyboard.press('Enter')
  await expect(chevron('Work')).toHaveAttribute('aria-expanded', 'true')
  await expect(sections(work.id).getByRole('link', { name: 'Meetings' })).toBeVisible()
  await page.keyboard.press(' ')
  await expect(chevron('Work')).toHaveAttribute('aria-expanded', 'false')
  await page.keyboard.press(' ')

  // Remembered: Home is still folded after a reload.
  await page.reload()
  n = await nav(page, 'Notebooks')
  await expect(chevron('Home')).toHaveAttribute('aria-expanded', 'false')
  await expect(chevron('Work')).toHaveAttribute('aria-expanded', 'true')
  await shot(page, info, 'nl6-remembered')

  // Opening a section of a folded notebook unfolds it.
  await page.goto(`/notes/s/${home.sections[0].id}`)
  n = await nav(page, 'Notebooks')
  await expect(chevron('Home')).toHaveAttribute('aria-expanded', 'true')
  await expect(sections(home.id).getByRole('link', { name: 'Garden' })).toBeVisible()
  await shot(page, info, 'nl7-opened-unfolds')
  expect(policy).toEqual([])
})
