// A whole space published to the web (internal/spaces/site): the public
// page is the space's Home as its members see it (news as cards with
// their pictures, then what the link includes: the home's tables, the
// shared folder's latest files), with every address the link's own, so a
// visitor with no account never meets a sign-in. The owner chooses what
// is included in the Publish dialog and changes it in Settings. Pictures
// of the public page next to the real Home at each width.
import { readFileSync } from 'node:fs'
import { expect, test, type Browser, type BrowserContext, type Page, type TestInfo } from '@playwright/test'
import { api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

const photo = readFileSync(new URL('./fixtures/bg-light.jpg', import.meta.url))

// club makes a club space with a news post (a picture and words), a
// folder "Public" with minutes and a file outside it, an event, two
// tasks, and answers what the specs need.
async function club(baseURL: string, info: TestInfo) {
  const owner = unique(info, 'pub')
  await makeUser(baseURL, owner, { displayName: 'Olive Owner' })
  const o = await api(baseURL, owner, password)
  const space = await o.call('POST', '/spaces', { title: `Garden club ${owner.slice(-6)}`, template: 'club' })
  const sp = `/spaces/${space.id}`
  const contents = await o.call('GET', `${sp}/contents`)
  const lists: Record<string, number> = Object.fromEntries(contents.lists.map((l: { title: string; id: number }) => [l.title, l.id]))
  const lib = contents.libraries[0].id as number
  await o.raw('PUT', `${sp}/libraries/${lib}/content?path=/beds.jpg`, photo, 'image/jpeg')
  await o.call('POST', `${sp}/libraries/${lib}/folders`, { path: '/Public' })
  await o.raw('PUT', `${sp}/libraries/${lib}/content?path=/Public/minutes-march.txt`, Buffer.from('minutes'), 'text/plain')
  await o.raw('PUT', `${sp}/libraries/${lib}/content?path=/budget-draft.txt`, Buffer.from('draft'), 'text/plain')
  const post = await o.call('POST', `${sp}/pages`, { kind: 'news', title: 'Two new raised beds are in', content: { blocks: [
    { id: 'pic', kind: 'image', span: 3, libraryId: lib, path: '/beds.jpg', alt: 'The new beds' },
    { id: 't', kind: 'text', span: 3, text: 'The beds by the shed are built and filled; planting starts next week.' },
  ] } })
  await o.call('POST', `${sp}/pages/${post.id}/publish`, {})
  await o.call('POST', `${sp}/lists/${lists['Events']}/items`, { data: { title: 'Pruning morning', start: '2030-03-12T09:00:00Z' } })
  await o.call('POST', `${sp}/lists/${lists['To do']}/items`, { data: { title: 'Buy compost', due_date: '2030-03-01' } })
  await o.call('POST', `${sp}/lists/${lists['To do']}/items`, { data: { title: 'Fix the shed door', due_date: '2030-03-05' } })
  return { owner, o, space, sp, lists, lib }
}

// visitor is a browser with no account, at the project's size.
async function visitor(browser: Browser, info: TestInfo, baseURL: string) {
  return browser.newContext({ ...info.project.use, baseURL, storageState: { cookies: [], origins: [] } })
}

// checkAddresses: every link and picture on the public page is the
// link's own (or the web's, or mail), and each of the link's own opens
// for the visitor: no 401, 403 or 404, no way to a sign-in.
async function checkAddresses(page: Page, ctx: BrowserContext, base: string) {
  const urls = await page.locator('a[href], img[src], form[action]').evaluateAll((els) => els.map((e) =>
    e.getAttribute('href') ?? e.getAttribute('src') ?? e.getAttribute('action') ?? ''))
  expect(urls.length).toBeGreaterThan(3)
  for (const u of urls) {
    if (/^(https?:|mailto:|#)/.test(u)) continue
    expect(u === base || u.startsWith(base + '/') || u.startsWith(base + '?'), `address ${u}`).toBe(true)
    const r = await ctx.request.get(u, { maxRedirects: 0 })
    expect(r.status(), u).toBe(200)
  }
  for (const img of await page.locator('main img').all()) {
    await img.scrollIntoViewIfNeeded()
    await expect.poll(() => img.evaluate((e) => (e as HTMLImageElement).complete && (e as HTMLImageElement).naturalWidth > 0)).toBe(true)
  }
}

// oneNav: the page list shows once at this width (the side list on a
// computer, the folded one on a phone), never both.
async function oneNav(page: Page) {
  const shown = await page.locator('.nav-side, .nav-phone').evaluateAll((els) => els.filter((e) => getComputedStyle(e).display !== 'none').length)
  expect(shown).toBe(1)
}

test('a published space shows its home as the space does', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const c = await club(baseURL!, info)
  const link = await c.o.call('POST', `${c.sp}/public-links`, { kind: 'space' })
  const ctx = await visitor(browser, info, baseURL!)
  const pub = await ctx.newPage()
  await pub.goto(link.path)
  const main = pub.getByRole('main')
  // The news as cards with their pictures; the home's welcome and quick
  // links at the link's own addresses; no "Home" title over it.
  await expect(main.getByRole('link', { name: /Two new raised beds are in/ })).toBeVisible()
  await expect(main.locator('.news-card img')).toHaveCount(1)
  await expect(main.getByRole('heading', { name: "What's new" })).toBeVisible()
  await expect(main.getByRole('heading', { name: 'Home', exact: true })).toHaveCount(0)
  // Not included: no tables, no files, and no heading standing over
  // nothing.
  for (const name of ['Coming up', 'To do', 'Latest files']) await expect(main.getByRole('heading', { name })).toHaveCount(0)
  await expect(main.getByRole('link', { name: 'Files', exact: true })).toHaveCount(0)
  await expect(main.getByRole('link', { name: 'Wiki', exact: true })).toHaveAttribute('href', new RegExp(`^${link.path}/`))
  await oneNav(pub)
  await checkAddresses(pub, ctx, link.path)
  await ctx.close()
  await c.o.dispose()
  void page
})

test('the owner chooses what a published space includes', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(240_000)
  const c = await club(baseURL!, info)
  await signIn(page, c.owner, password)
  await signedIn(page)
  // The real Home, for the pictures next to the public page.
  await page.goto(`/spaces/${c.space.slug}`)
  await expect(page.getByRole('heading', { name: 'Coming up' })).toBeVisible()
  await expect(page.locator('.news-card img')).toHaveCount(1)
  await expect(page.getByText('Buy compost')).toBeVisible()
  await shot(page, info, 'space-publish-01-real-home')

  // Publish space: pages and wiki always, news on, files and each table
  // of the home off.
  await page.goto(`/spaces/${c.space.slug}/settings`)
  await page.getByRole('button', { name: 'Publish space' }).click()
  const dialog = page.getByRole('dialog', { name: /^Publish / })
  const sw = (name: string) => dialog.getByRole('switch', { name, exact: true })
  await expect(sw('Pages and wiki')).toBeChecked()
  await expect(sw('Pages and wiki')).toBeDisabled()
  await expect(sw('News')).toBeChecked()
  for (const name of ['Files', 'Events', 'To do']) await expect(sw(name)).not.toBeChecked()
  await expect(dialog.getByRole('switch', { name: 'Members' })).toHaveCount(0)
  await shot(page, info, 'space-publish-02-dialog-default')
  // Files on, the folder Public picked; Events and To do on.
  await sw('Files').click()
  await dialog.getByRole('list', { name: 'Folders' }).getByRole('button', { name: 'Public' }).click()
  await expect(dialog.getByRole('navigation', { name: 'Shared folder' }).getByRole('button', { name: 'Public' })).toHaveAttribute('aria-current', 'location')
  await sw('Events').click()
  await sw('To do').click()
  await shot(page, info, 'space-publish-03-dialog-chosen')
  await dialog.getByRole('button', { name: 'Create link' }).click()
  await expect(dialog.getByRole('list', { name: 'Public links' }).getByRole('listitem')).toHaveCount(1)
  await dialog.getByRole('button', { name: 'Close' }).first().click()
  const links = (await c.o.call('GET', `${c.sp}/public-links`)).links
  const link = links.find((l: { kind: string }) => l.kind === 'space')
  expect(link.include).toEqual({ news: true, files: { libraryId: c.lib, path: '/Public' }, lists: [c.lists['Events'], c.lists['To do']] })
  // Settings lists the link with the same switches.
  const row = page.getByRole('list', { name: 'Public links' }).getByRole('listitem').filter({ hasText: 'Whole space' })
  await expect(row.getByRole('switch', { name: 'To do', exact: true })).toBeChecked()
  await shot(page, info, 'space-publish-04-settings')

  // The public page, signed out: laid out as the Home, with what was
  // included.
  const ctx = await visitor(browser, info, baseURL!)
  const pub = await ctx.newPage()
  await pub.goto(link.path)
  const main = pub.getByRole('main')
  for (const name of ["What's new", 'Coming up', 'To do', 'Latest files']) await expect(main.getByRole('heading', { name })).toBeVisible()
  await expect(main.getByText('Pruning morning')).toBeVisible()
  await expect(main.getByText('Buy compost')).toBeVisible()
  await expect(main.getByRole('link', { name: /minutes-march\.txt/ })).toBeVisible()
  await expect(main.getByText('budget-draft')).toHaveCount(0)
  await oneNav(pub)
  await checkAddresses(pub, ctx, link.path)
  await shot(pub, info, 'space-publish-05-public-home')
  const file = await main.getByRole('link', { name: /minutes-march\.txt/ }).getAttribute('href')
  // The shared folder from the navigation (folded on a phone).
  if (pub.viewportSize()!.width <= 900) await pub.locator('.nav-phone summary').click()
  await pub.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name: 'Public', exact: true }).click()
  await expect(pub.getByRole('heading', { name: 'Public', level: 1 })).toBeVisible()
  await shot(pub, info, 'space-publish-06-public-folder')

  // Settings: To do and Files off; the public page drops them whole, and
  // their addresses answer 404.
  await row.getByRole('switch', { name: 'To do', exact: true }).click()
  await expect(row.getByRole('switch', { name: 'To do', exact: true })).not.toBeChecked()
  await row.getByRole('switch', { name: 'Files', exact: true }).click()
  await expect(row.getByRole('switch', { name: 'Files', exact: true })).not.toBeChecked()
  await expect.poll(async () => (await c.o.call('GET', `${c.sp}/public-links`)).links.find((l: { kind: string }) => l.kind === 'space').include)
    .toEqual({ news: true, lists: [c.lists['Events']] })
  await pub.goto(link.path)
  await expect(main.getByRole('heading', { name: 'Coming up' })).toBeVisible()
  for (const name of ['To do', 'Latest files']) await expect(main.getByRole('heading', { name })).toHaveCount(0)
  await expect(main.getByText('Buy compost')).toHaveCount(0)
  expect((await ctx.request.get(file!)).status()).toBe(404)
  await ctx.close()
  await c.o.dispose()
})
