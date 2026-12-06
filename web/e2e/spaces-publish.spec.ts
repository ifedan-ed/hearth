// A whole space published to the web (internal/spaces/site): the public
// pages are the space as its members see it, drawn by the server in the
// app's own frame (the navigation with what the link includes, the
// header with the search) and the app's own styles, with every address
// the link's own, so a visitor with no account never meets a sign-in or
// a control they cannot use. The owner chooses what is included in the
// Publish dialog and changes it in Settings. Pictures of each public
// screen beside the signed-in one at each width (space-pair-*).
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
// for the visitor: no 401, 403 or 404. The one way out is Sign in
// (signInLeads checks where it goes).
async function checkAddresses(page: Page, ctx: BrowserContext, base: string) {
  const urls = await page.locator('a[href]:not([rel="nofollow"]), img[src], form[action]').evaluateAll((els) => els.map((e) =>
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

// signInLeads: Sign in, the one link out of the public pages, is a quiet
// text button beside the search on a computer and a row at the drawer's
// foot on a phone, and leads to the same place in the space itself.
async function signInLeads(page: Page, to: string) {
  const links = page.getByRole('link', { name: 'Sign in', exact: true })
  const out = page.locator('a[rel="nofollow"]')
  await expect(out).toHaveCount(2)
  for (const a of await out.all()) {
    await expect(a).toHaveText('Sign in')
    await expect(a).toHaveAttribute('href', to)
  }
  if (page.viewportSize()!.width > 720) {
    await expect(links).toHaveCount(1)
    await expect(page.locator('.space-head-row').getByRole('link', { name: 'Sign in' })).toBeVisible()
  } else {
    // The header's one row keeps its room for the name.
    await expect(page.locator('.space-head-row').getByText('Sign in')).toBeHidden()
  }
}

// phone: the width at which the navigation is a drawer (ui/layout.tsx).
const phone = (page: Page) => page.viewportSize()!.width < 1024

// navShown: the space's navigation stands beside the page on a computer,
// and waits behind its toggle on a phone.
async function navShown(page: Page) {
  const nav = page.getByRole('navigation', { name: 'Space' })
  if (phone(page)) await expect(nav).toBeHidden()
  else await expect(nav).toBeVisible()
}

// openNav brings the navigation up on a phone (the drawer).
async function openNav(page: Page) {
  if (!phone(page)) return
  await page.locator('.nav-toggle').click()
  await expect(page.getByRole('navigation', { name: 'Space' })).toBeVisible()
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
  await navShown(pub)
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
  await navShown(pub)
  await checkAddresses(pub, ctx, link.path)
  await shot(pub, info, 'space-publish-05-public-home')
  const file = await main.getByRole('link', { name: /minutes-march\.txt/ }).getAttribute('href')
  // The shared folder from the navigation (folded on a phone).
  await openNav(pub)
  await pub.getByRole('navigation', { name: 'Space' }).getByRole('link', { name: 'Public', exact: true }).click()
  await expect(pub.getByRole('heading', { name: 'Public', level: 2 })).toBeVisible()
  await expect(pub.getByRole('table', { name: 'Files' }).getByRole('link', { name: 'minutes-march.txt' })).toHaveAttribute('href', file!)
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

// The styles a person would see as "the same design": type, spacing,
// colours and sizes of the parts both screens have.
const looks: [string, string[]][] = [
  ['.app-navigation', ['width', 'background-color', 'border-right-color']],
  ['.space-nav-title', ['font-size', 'font-weight', 'padding-left', 'gap', 'color']],
  ['.space-nav-title .space-logo', ['width', 'height', 'background-color', 'color', 'border-radius']],
  ['.nav-caption', ['font-size', 'font-weight', 'margin-top', 'padding-left', 'color', 'min-height']],
  ['.nav-item:not(.active)', ['font-size', 'font-weight', 'height', 'padding-left', 'gap', 'color', 'border-radius']],
  ['.nav-item.active', ['font-weight', 'background-color', 'color']],
  ['.nav-item .icon', ['width', 'height']],
  ['.space-head-row', ['height', 'padding-left', 'gap']],
  ['.space-logo.big', ['width', 'height', 'background-color', 'font-size', 'border-radius']],
  ['.space-title', ['font-size', 'font-weight', 'line-height', 'color']],
  ['.space-header', ['border-bottom-color', 'border-bottom-width']],
  ['.space-page', ['padding-left', 'padding-top', 'max-width']],
  ['.app-content', ['background-color', 'color', 'font-size', 'font-family']],
]

async function look(page: Page) {
  return page.evaluate((list) => Object.fromEntries(list.map(([sel, props]) => {
    const el = document.querySelector(sel)
    const cs = el ? getComputedStyle(el) : null
    return [sel, cs ? Object.fromEntries(props.map((p) => [p, cs.getPropertyValue(p)])) : null]
  })), looks)
}

// pair saves the signed-in screen and the public one side by side, as
// they stand in the window (left: signed in; right: public).
async function pair(browser: Browser, info: TestInfo, name: string, real: Page, pub: Page) {
  for (const p of [real, pub]) await p.waitForLoadState('networkidle', { timeout: 5_000 }).catch(() => {})
  const [a, b] = [await real.screenshot(), await pub.screenshot()]
  const { width, height } = real.viewportSize()!
  const ctx = await browser.newContext({ viewport: { width: width * 2 + 24, height }, deviceScaleFactor: 1 })
  const sheet = await ctx.newPage()
  await sheet.setContent(`<body style="margin:0;display:flex;gap:24px;background:#777"><img style="width:${width}px" src="data:image/png;base64,${a.toString('base64')}"><img style="width:${width}px" src="data:image/png;base64,${b.toString('base64')}"></body>`)
  await sheet.screenshot({ path: `screenshots/${info.project.name}/${name}.png` })
  await ctx.close()
}

test('a published space looks like the space: the same frame, navigation and screens', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(300_000)
  const c = await club(baseURL!, info)
  // A news post laid out as text beside its picture, a page, and a wiki
  // with a page under a page.
  const news = await c.o.call('POST', `${c.sp}/pages`, { kind: 'news', title: 'Pruning morning on the 12th', content: { blocks: [
    { id: 't', kind: 'text', span: 2, text: 'Thanks to everyone who came on Saturday: two of the four new beds along the south fence are built and filled. More pictures in **Photos**.' },
    { id: 'pic', kind: 'image', span: 1, libraryId: c.lib, path: '/beds.jpg', alt: 'The new beds', caption: 'Build day' },
  ] } })
  await c.o.call('POST', `${c.sp}/pages/${news.id}/publish`, {})
  const plain = await c.o.call('POST', `${c.sp}/pages`, { kind: 'page', title: 'Opening hours', content: { blocks: [{ id: 't', kind: 'text', span: 3, text: 'Open every day from nine.' }] } })
  await c.o.call('POST', `${c.sp}/pages/${plain.id}/publish`, {})
  const wikiText = (text: string) => ({ blocks: [{ id: 'wiki', kind: 'text', span: 3, text }] })
  const works = await c.o.call('POST', `${c.sp}/pages`, { kind: 'wiki', title: 'How the garden works', content: wikiText('## Plots\n\nEach member has one plot. See [[Watering rota]].\n\n- Water in the morning\n- Compost goes in the green bin') })
  await c.o.call('PUT', `${c.sp}/pages/${works.id}/look`, { icon: '🌱', isTemplate: false })
  const members = await c.o.call('POST', `${c.sp}/pages`, { kind: 'wiki', title: 'Watering rota', parentId: works.id, content: wikiText('Welcome. Start with [[How the garden works]].') })
  const link = await c.o.call('POST', `${c.sp}/public-links`, { kind: 'space', include: {
    news: true, files: { libraryId: c.lib, path: '/Public' }, lists: [c.lists['Events'], c.lists['To do']] } })
  const base = link.path as string

  await signIn(page, c.owner, password)
  await signedIn(page)
  const ctx = await visitor(browser, info, baseURL!)
  const pub = await ctx.newPage()
  const real = `/spaces/${c.space.slug}`
  const realNav = page.getByRole('navigation', { name: 'Space' })
  const pubNav = pub.getByRole('navigation', { name: 'Space' })

  // Home. The public navigation is the space's, less what a visitor
  // cannot use: the same rows in the same order, each with its icon.
  await page.goto(real)
  await expect(page.locator('.news-card img').first()).toBeVisible()
  await pub.goto(base)
  await expect(pub.locator('.news-card img').first()).toBeVisible()
  await navShown(pub)
  const rows = (p: Page) => p.locator('.app-navigation-list').locator('.nav-caption, .nav-item').evaluateAll((els) => els.map((e) => (e.matches('.nav-caption') ? '# ' : '') + e.textContent!.trim()))
  const want = ['Home', '# Files', 'Public', '# Pages', 'Pages', 'News', 'Wiki', '# Tables', 'Events', 'To do']
  expect(await rows(pub)).toEqual(want)
  // The space's own rows hold the public ones in the same order (the
  // library is Documents there, and it has more below).
  const there = (await rows(page)).map((r) => (r === 'Documents' ? 'Public' : r))
  expect(there.filter((r) => want.includes(r) && r !== 'Members')).toEqual(want)
  for (const name of ['Forms', 'Members', 'Links', 'Contents', 'Settings', 'All spaces']) await expect(pub.locator('.app-navigation').getByText(name, { exact: true })).toHaveCount(0)
  await expect(pub.locator('.app-navigation-list .nav-item svg.icon')).toHaveCount(7)
  await expect(pub.locator('.app-navigation .nav-item.active')).toHaveText('Home')
  // Nothing a visitor cannot use: no button at all, no Hearth bar, no
  // comments, no sign-in.
  await expect(pub.locator('button')).toHaveCount(0)
  await expect(pub.locator('script')).toHaveCount(0)
  for (const text of ['Hearth', 'Edit', 'Comments']) await expect(pub.getByText(text, { exact: true })).toHaveCount(0)
  await signInLeads(pub, real)
  await expect(pub.locator('.space-sub')).toHaveText(await page.locator('.space-sub').textContent() as string)
  // The same design: the computed styles of the frame's parts are the
  // app's, light and dark (the visitor's system decides).
  expect(await look(pub)).toEqual(await look(page))
  await pair(browser, info, 'space-pair-01-home', page, pub)
  await page.emulateMedia({ colorScheme: 'dark' })
  await pub.emulateMedia({ colorScheme: 'dark' })
  const dark = await look(pub)
  expect(dark).toEqual(await look(page))
  expect(dark['.app-content']!['background-color']).not.toBe('rgb(255, 255, 255)')
  await pair(browser, info, 'space-pair-06-home-dark', page, pub)
  await page.emulateMedia({ colorScheme: 'light' })
  await pub.emulateMedia({ colorScheme: 'light' })
  await checkAddresses(pub, ctx, base)

  // The navigation's toggle: it folds the navigation away on a computer,
  // and is the drawer over the page on a phone (the scrim closes it).
  if (phone(pub)) {
    await openNav(pub)
    // Slid in from the left edge.
    await expect.poll(async () => (await pubNav.boundingBox())!.x).toBe(0)
    const box = (await pubNav.boundingBox())!
    expect(box.width).toBeLessThan(pub.viewportSize()!.width)
    await page.getByRole('button', { name: 'Open navigation' }).click()
    await expect(realNav).toBeVisible()
    await expect.poll(async () => (await realNav.boundingBox())!.x).toBe(0)
    expect((await realNav.boundingBox())!.width).toBe(box.width)
    // Sign in is the drawer's last row on a phone.
    await expect(pubNav.locator('.app-navigation-footer').getByRole('link', { name: 'Sign in' })).toBeVisible()
    await pair(browser, info, 'space-pair-07-drawer', page, pub)
    await pub.locator('.app-navigation-scrim').click({ position: { x: pub.viewportSize()!.width - 10, y: 300 } })
    await expect(pubNav).toBeHidden()
    await openNav(pub)
  } else {
    await pub.locator('.nav-toggle').click()
    await expect(pubNav).toBeHidden()
    await pub.locator('.nav-toggle').click()
    await expect(pubNav).toBeVisible()
  }

  // A news post: News lit in the navigation, the title, the date line
  // (no author, no version), the words beside the picture.
  await pubNav.getByRole('link', { name: 'News', exact: true }).click()
  await expect(pub).toHaveURL(new RegExp(`${base}/-/news$`))
  await expect(pub.getByRole('heading', { name: 'News', level: 2 })).toBeVisible()
  await expect(pub.locator('.news-card')).toHaveCount(2)
  await page.goto(`${real}/news`)
  await expect(page.locator('.news-card')).toHaveCount(2)
  expect(await look(pub)).toEqual(await look(page))
  await pair(browser, info, 'space-pair-03-news-list', page, pub)
  await checkAddresses(pub, ctx, base)
  await pub.getByRole('link', { name: /Pruning morning on the 12th/ }).click()
  await expect(pub.getByRole('heading', { name: 'Pruning morning on the 12th', level: 2 })).toBeVisible()
  await expect(pub.locator('.nav-item.active')).toHaveText('News')
  await expect(pub.locator('.pg-state')).toHaveText(/^News\d{1,2} \w+ \d{4}$/)
  await expect(pub.locator('.pg-blk.span-2 .md')).toContainText('two of the four new beds')
  await expect(pub.locator('.pg-blk.span-1 figure.blk-image img')).toBeVisible()
  await signInLeads(pub, `${real}/pages/${news.id}`)
  await page.goto(`${real}/pages/${news.id}`)
  await expect(page.locator('.pg-blk.span-1 figure.blk-image img')).toBeVisible()
  if (!phone(pub)) {
    // Beside each other, as in the space: the picture to the right of
    // the words, at the same place and size.
    const at = async (p: Page, sel: string) => { const b = (await p.locator(sel).boundingBox())!; return [Math.round(b.x), Math.round(b.width)] }
    expect(await at(pub, '.pg-blk.span-1')).toEqual(await at(page, '.pg-blk.span-1'))
    expect(await at(pub, '.pg-blk.span-2')).toEqual(await at(page, '.pg-blk.span-2'))
  }
  expect(await look(pub)).toEqual(await look(page))
  await pair(browser, info, 'space-pair-02-news-post', page, pub)
  await checkAddresses(pub, ctx, base)

  // The list of pages, then a page from it.
  await pub.goto(`${base}/-/pages`)
  const table = pub.getByRole('table', { name: 'Pages' })
  await expect(table.getByRole('link', { name: 'Opening hours' })).toBeVisible()
  await expect(table.getByRole('row').filter({ hasText: 'Home' }).first()).toBeVisible()
  await expect(pub.locator('.nav-item.active')).toHaveText('Pages')
  await page.goto(`${real}/pages`)
  await expect(page.getByRole('table', { name: 'Pages' })).toBeVisible()
  await pair(browser, info, 'space-pair-08-pages-list', page, pub)
  await checkAddresses(pub, ctx, base)

  // A wiki page: the tree beside the page (above it on a phone), the
  // open page lit, its subpages below; [[links]] stay on the link.
  // Wiki opens the wiki at its first page; then the page made here.
  const tree = pub.getByRole('navigation', { name: 'Wiki pages' })
  await pub.goto(`${base}/-/wiki`)
  await expect(tree.locator('.wiki-row.active')).toHaveCount(1)
  await tree.getByRole('link', { name: 'How the garden works' }).click()
  await expect(pub).toHaveURL(`${base}/${works.slug}`)
  await expect(tree.locator('.wiki-row.active')).toHaveText(/How the garden works/)
  await expect(tree.locator('ul ul').getByRole('link', { name: 'Watering rota' })).toBeVisible()
  await expect(pub.locator('.wiki-head h3')).toHaveText(/How the garden works/)
  await expect(pub.getByRole('complementary', { name: 'Subpages' }).getByRole('link', { name: 'Watering rota' })).toBeVisible()
  await expect(pub.locator('.md').getByRole('link', { name: 'Watering rota' })).toHaveAttribute('href', `${base}/${members.slug}`)
  await expect(pub.locator('.nav-item.active')).toHaveText('Wiki')
  await expect(pub.getByPlaceholder('Find a page')).toHaveCount(0)
  await signInLeads(pub, `${real}/wiki/${works.id}`)
  await page.goto(`${real}/wiki/${works.id}`)
  await expect(page.locator('.wiki-head h3')).toHaveText(/How the garden works/)
  const wikiLooks = async (p: Page) => p.evaluate(() => ['.wiki-tree', '.wiki-row.active', '.wiki-row.active a', '.wiki-head h3', '.wiki-page', '.wiki-layout'].map((sel) => {
    const cs = getComputedStyle(document.querySelector(sel)!)
    return [sel, cs.fontSize, cs.fontWeight, cs.backgroundColor, cs.color, cs.maxWidth, cs.gridTemplateColumns, cs.borderRightWidth].join(' | ')
  }))
  expect(await wikiLooks(pub)).toEqual(await wikiLooks(page))
  await pair(browser, info, 'space-pair-04-wiki-page', page, pub)
  await checkAddresses(pub, ctx, base)

  // A table: its rows with the columns a stranger may read, the table
  // lit under Tables.
  await openNav(pub)
  await pubNav.getByRole('link', { name: 'To do', exact: true }).click()
  await expect(pub).toHaveURL(new RegExp(`${base}/-/tables/${c.lists['To do']}$`))
  await expect(pub.getByRole('heading', { name: 'To do', level: 2 })).toBeVisible()
  const todo = pub.getByRole('table', { name: 'To do' })
  await expect(todo.getByRole('cell', { name: 'Buy compost' })).toBeVisible()
  await expect(todo.getByRole('cell', { name: '1 Mar 2030' })).toBeVisible()
  await expect(todo.getByRole('columnheader', { name: 'Assigned to' })).toHaveCount(0)
  await expect(pub.locator('.nav-item.active')).toHaveText('To do')
  await page.goto(`${real}/lists/${c.lists['To do']}`)
  await expect(page.getByText('Buy compost').first()).toBeVisible()
  expect(await look(pub)).toEqual(await look(page))
  await pair(browser, info, 'space-pair-05-table', page, pub)
  await checkAddresses(pub, ctx, base)
  // A list block's row on the home opens the table.
  await pub.goto(base)
  await pub.getByRole('main').getByRole('link', { name: 'Buy compost' }).click()
  await expect(pub).toHaveURL(new RegExp(`${base}/-/tables/${c.lists['To do']}$`))

  // Search stays: from the header on a computer, the magnifier on a
  // phone; the results as the space's.
  if (phone(pub)) await pub.getByRole('link', { name: 'Search this space' }).click()
  else {
    await pub.getByRole('textbox', { name: /^Search Garden club/ }).fill('compost')
    await pub.getByRole('textbox', { name: /^Search Garden club/ }).press('Enter')
  }
  await pub.getByRole('searchbox', { name: 'Search for' }).fill('plot')
  await pub.getByRole('searchbox', { name: 'Search for' }).press('Enter')
  await expect(pub.getByRole('heading', { name: 'Results for “plot”' })).toBeVisible()
  await expect(pub.locator('.space-hit').filter({ hasText: 'How the garden works' }).locator('.hit-where')).toHaveText('Wiki')
  await shot(pub, info, 'space-publish-07-public-search')
  await checkAddresses(pub, ctx, base)

  // Sign in from a table: the app asks who one is at the table's own
  // address in the space, and stays there once signed in.
  await pub.goto(`${base}/-/tables/${c.lists['To do']}`)
  await signInLeads(pub, `${real}/lists/${c.lists['To do']}`)
  await shot(pub, info, 'space-publish-08-public-sign-in')
  await openNav(pub)
  await pub.getByRole('link', { name: 'Sign in', exact: true }).click()
  await expect(pub).toHaveURL(`${real}/lists/${c.lists['To do']}`)
  await pub.getByLabel('Username or email').fill(c.owner)
  await pub.getByLabel('Password', { exact: true }).fill(password)
  await pub.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(pub.getByRole('heading', { name: 'To do', level: 2 })).toBeVisible()
  await expect(pub).toHaveURL(`${real}/lists/${c.lists['To do']}`)
  await expect(pub.getByRole('button', { name: 'List settings' })).toBeVisible()

  // Not included means not there: a table the home does not show, and
  // every address the navigation does not offer.
  for (const p of [`/-/tables/${c.lists['Members']}`, '/-/members', '/-/settings', '/-/forms']) expect((await ctx.request.get(base + p)).status(), p).toBe(404)
  await ctx.close()
  await c.o.dispose()
})
