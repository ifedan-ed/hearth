// Spaces' wiki (docs/plans/spaces-collectives.md):
// the wiki's tree in one's own order (dragged, or moved with Move),
// templates, emoji, the trash, and publishing a page to the web, read by
// someone with no account (with and without a password) and taken down.
// Desktop, phone and iPhone (WebKit).
import { expect, test, type Browser, type Page } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

// stranger opens a page in a browser with no account.
async function stranger(browser: Browser, page: Page) {
  const ctx = await browser.newContext({ viewport: page.viewportSize()!, isMobile: (page.viewportSize()?.width ?? 1440) < 720, hasTouch: (page.viewportSize()?.width ?? 1440) < 720 })
  return { ctx, page: await ctx.newPage() }
}

// noSideways: the page never scrolls sideways (the phone rule).
async function noSideways(page: Page) {
  const [scroll, width] = await page.evaluate(() => [document.scrollingElement!.scrollWidth, window.innerWidth])
  expect(scroll).toBeLessThanOrEqual(width)
}

const wiki = (text: string) => ({ blocks: [{ id: 'wiki', kind: 'text', span: 3, text }] })

test('wiki tree, templates, trash and publishing to the web', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(240_000)
  const owner = unique(info, 'wko')
  const me = await makeUser(baseURL!, owner, { displayName: 'Olive Owner' })
  const o = await api(baseURL!, owner, password)
  const team = (await o.call('POST', '/teams', { name: `Docs ${owner}` })).team
  const space = await o.call('GET', `/space-of-team/${team.id}`)
  const sp = `/spaces/${space.id}`
  const mk = async (title: string, parentId: number, text: string) =>
    (await o.call('POST', `${sp}/pages`, { kind: 'wiki', title, parentId, content: wiki(text) })) as { id: number; slug: string }
  const handbook = await mk('Handbook', 0, '# Welcome\nRead [[Onboarding]] first.\n\n| Day | Task |\n| --- | --- |\n| 1 | Laptop |')
  await mk('Onboarding', handbook.id, 'Steps for new people. Back to [[Handbook]].')
  const secret = await mk('Salaries', handbook.id, 'Not for the web.')
  await mk('Glossary', 0, 'Words we use.')
  const tmpl = await mk('Release checklist', 0, '- [ ] Notes\n- [ ] Tag')
  const gone = await mk('Old plan', 0, 'Out of date.')
  // Salaries has permissions of its own: its maker alone.
  await o.call('PUT', `${sp}/permissions`, { object: { kind: 'page', id: secret.id }, grants: [{ kind: 'user', id: me.id, level: 'full' }] })
  await o.call('PUT', `${sp}/pages/${tmpl.id}/look`, { icon: '', isTemplate: true })
  await o.call('PUT', `${sp}/pages/${handbook.id}/look`, { icon: '📘', isTemplate: false })
  await o.call('DELETE', `${sp}/pages/${gone.id}`)
  const base = `/spaces/${space.slug}`
  const policy = watchPolicy(page)

  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto(`${base}/wiki/${handbook.id}`)
  const tree = page.getByRole('navigation', { name: 'Wiki pages' })
  await expect(page.locator('.wiki-head h3')).toHaveText('📘Handbook')
  await expect(tree.getByRole('link', { name: 'Onboarding' })).toBeVisible()
  await expect(tree.getByRole('heading', { name: 'Templates' })).toBeVisible()
  await expect(page.getByRole('complementary', { name: 'Subpages' }).getByRole('link', { name: 'Onboarding' })).toBeVisible()
  await shot(page, info, 'spaces-wiki-01-tree')

  // Reordering: Glossary before Handbook, by drag on a computer and by
  // Move elsewhere; the order is the server's.
  const glossaryRow = tree.locator('.wiki-row', { hasText: 'Glossary' })
  const handbookRow = tree.locator('.wiki-row', { hasText: 'Handbook' })
  if (info.project.name === 'desktop') {
    const box = (await handbookRow.boundingBox())!
    await glossaryRow.dragTo(handbookRow, { targetPosition: { x: box.width / 2, y: 2 } })
  } else {
    await page.goto(`${base}/wiki/${(await o.call('GET', `${sp}/page-at/glossary`)).id}`)
    await page.getByRole('button', { name: 'More' }).click()
    await page.getByRole('menuitem', { name: 'Move' }).click()
    const dlg = page.getByRole('dialog', { name: 'Move Glossary' })
    await dlg.getByLabel('Place').selectOption({ label: 'First' })
    await shot(page, info, 'spaces-wiki-02-move')
    await dlg.getByRole('button', { name: 'Move' }).click()
    await expect(dlg).toBeHidden()
  }
  await expect.poll(async () => {
    const ps = (await o.call('GET', `${sp}/pages?kind=wiki`)).pages as { title: string; order: number; parentId?: number }[]
    return ps.filter((p) => !p.parentId && p.title !== 'Release checklist').sort((a, b) => a.order - b.order).map((p) => p.title).join(',')
  }).toBe('Glossary,Handbook')
  await expect(tree.locator(':scope > ul > li').first()).toContainText('Glossary')

  // A page from a template.
  await page.getByRole('button', { name: 'New wiki page' }).click()
  const made = page.getByRole('dialog', { name: 'New wiki page' })
  await made.getByLabel('Title').fill('Monday sync')
  await made.getByLabel('Template').selectOption({ label: 'Meeting notes' })
  await made.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByLabel('Text', { exact: true })).toHaveValue(/## Agenda/)
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('heading', { name: 'Agenda' })).toBeVisible()

  // The trash: a deleted page comes back.
  await tree.getByRole('button', { name: 'Trash' }).click()
  const trash = page.getByRole('dialog', { name: 'Trash' })
  await expect(trash.getByText('Old plan')).toBeVisible()
  await shot(page, info, 'spaces-wiki-03-trash')
  await trash.getByRole('button', { name: 'Restore' }).click()
  await expect(trash.getByText('The trash is empty')).toBeVisible()
  await trash.getByRole('button', { name: 'Close' }).click()
  await expect(tree.getByRole('link', { name: 'Old plan' })).toBeVisible()

  // Publishing Handbook (and the pages under it) to the web.
  await page.goto(`${base}/wiki/${handbook.id}`)
  await page.getByRole('button', { name: 'More' }).click()
  await page.getByRole('menuitem', { name: 'Publish to web' }).click()
  const pub = page.getByRole('dialog', { name: 'Publish Handbook' })
  await pub.getByRole('button', { name: 'Create link' }).click()
  const link = pub.getByLabel('Link', { exact: true })
  await expect(link).toHaveText(/\/p\/s\//)
  await shot(page, info, 'spaces-wiki-04-publish')
  const url = (await link.textContent())!

  const v = await stranger(browser, page)
  const vpolicy = watchPolicy(v.page)
  await v.page.goto(url)
  await expect(v.page.getByRole('heading', { name: 'Handbook', level: 1 })).toBeVisible()
  await expect(v.page.getByRole('table')).toBeVisible()
  // The link's pages are the wiki's tree, beside the page as in the
  // space (above it on a phone).
  const vnav = v.page.getByRole('navigation', { name: 'Wiki pages' })
  await expect(vnav.getByRole('link', { name: 'Onboarding' })).toBeVisible()
  await expect(v.page.getByText('Salaries')).toHaveCount(0)
  await expect(v.page.getByText('Glossary')).toHaveCount(0)
  await noSideways(v.page)
  await shot(v.page, info, 'spaces-wiki-05-public')
  await vnav.getByRole('link', { name: 'Onboarding' }).click()
  await expect(v.page.getByRole('heading', { name: 'Onboarding', level: 3 })).toBeVisible()
  await expect(v.page.getByRole('complementary', { name: 'Linked from' }).getByRole('link', { name: /Handbook/ })).toBeVisible()
  // Search: the header's field on a computer, its magnifier on a phone.
  if (isPhone(info)) await v.page.getByRole('link', { name: 'Search this space' }).click()
  else await v.page.getByRole('textbox', { name: 'Search Handbook' }).press('Enter')
  const find = v.page.getByRole('searchbox', { name: 'Search for' })
  await find.fill('laptop')
  await find.press('Enter')
  await expect(v.page.getByRole('heading', { name: 'Results for “laptop”', level: 2 })).toBeVisible()
  await expect(v.page.getByRole('main').getByRole('link', { name: /Handbook/ }).last()).toBeVisible()
  await noSideways(v.page)
  await shot(v.page, info, 'spaces-wiki-06-public-search')
  // Fields are 16 px or more on a phone (iOS zooms into smaller ones).
  if (isPhone(info)) expect(await find.evaluate((e) => parseFloat(getComputedStyle(e).fontSize))).toBeGreaterThanOrEqual(16)

  // A second link with a password.
  await pub.getByLabel(/^Password/).fill('tide and timber')
  await pub.getByRole('button', { name: 'Create link' }).click()
  await expect(pub.locator('.pub-link')).toHaveCount(2)
  const locked = (await pub.locator('.pub-link', { hasText: 'Password' }).getByLabel('Link', { exact: true }).textContent())!
  const w = await stranger(browser, page)
  await w.page.goto(locked)
  await expect(w.page.getByLabel('Password')).toBeVisible()
  await expect(w.page.getByText('Welcome')).toHaveCount(0)
  await shot(w.page, info, 'spaces-wiki-07-password')
  await w.page.getByLabel('Password').fill('wrong one')
  await w.page.getByRole('button', { name: 'Open' }).click()
  await expect(w.page.getByRole('alert')).toBeVisible()
  await w.page.getByLabel('Password').fill('tide and timber')
  await w.page.getByRole('button', { name: 'Open' }).click()
  await expect(w.page.getByRole('heading', { name: 'Handbook', level: 1 })).toBeVisible()
  await pub.getByRole('button', { name: 'Close' }).click()

  // Taken down from Settings: the link stops at once.
  await page.goto(`${base}/settings`)
  const links = page.getByRole('list', { name: 'Public links' })
  await expect(links.locator('.pub-link')).toHaveCount(2)
  await shot(page, info, 'spaces-wiki-08-settings')
  await links.locator('.pub-link').filter({ hasNotText: 'Password' }).getByRole('button', { name: 'Take down' }).click()
  await page.getByRole('dialog', { name: 'Take down' }).getByRole('button', { name: 'Take down' }).click()
  await expect(links.locator('.pub-link')).toHaveCount(1)
  await v.page.goto(url)
  await expect(v.page.getByRole('heading', { name: 'This link does not work' })).toBeVisible()

  expect(policy).toEqual([])
  expect(vpolicy).toEqual([])
  await v.ctx.close()
  await w.ctx.close()
  await o.dispose()
})

// A space made for a use is ready at once: a club's home shows what is
// new, coming up and to do, with its lists and wiki in the navigation.
test('a ready club space', async ({ page, baseURL }, info) => {
  const who = unique(info, 'wkc')
  await makeUser(baseURL!, who, { displayName: 'Cora Club' })
  // In a team, so Spaces is in the launcher.
  const a = await api(baseURL!, who, password)
  await a.call('POST', '/teams', { name: `Board ${who}` })
  await a.dispose()
  const policy = watchPolicy(page)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/spaces')
  await page.getByRole('button', { name: 'New space' }).click()
  const d = page.getByRole('dialog', { name: 'New space' })
  await d.getByLabel('Name').fill(`Chess club ${who}`)
  await d.getByLabel('Club').check()
  await shot(page, info, 'spaces-club-01-new')
  await d.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { name: 'Coming up' })).toBeVisible()
  await expect(page.getByRole('heading', { name: 'To do' })).toBeVisible()
  await shot(page, info, 'spaces-club-02-home')
  expect(policy).toEqual([])
})
