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

// Going from page to page in a wiki of 40 pages moves nothing but the
// page: the tree keeps its place, its rows and its own scroll in every
// frame while the next page loads (held back here, so the wait is seen),
// the clicked row is lit at once, the page shown stays until the next
// has come, and no layout shift falls outside the page.
test('the wiki tree stays still from page to page', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const owner = unique(info, 'wks')
  await makeUser(baseURL!, owner, { displayName: 'Steady Owner' })
  const o = await api(baseURL!, owner, password)
  const team = (await o.call('POST', '/teams', { name: `Ops ${owner}` })).team
  const space = await o.call('GET', `/space-of-team/${team.id}`)
  const sp = `/spaces/${space.id}`
  // Long and short pages in turn, so a page's height changes with each
  // click: 32 at the top, 8 under the third.
  const long = Array.from({ length: 60 }, (_, i) => `Paragraph ${i + 1} of the steps, long enough to fill a line or two of the page.`).join('\n\n')
  const ids: number[] = []
  for (let i = 1; i <= 40; i++) {
    const title = `Runbook ${String(i).padStart(2, '0')}`
    const parentId = i > 32 ? ids[2] : 0
    ids.push((await o.call('POST', `${sp}/pages`, { kind: 'wiki', title, parentId, content: wiki(i % 2 ? long : 'Short.') })).id)
  }
  const policy = watchPolicy(page)
  // Each page's answer is held back a little, so the frames while it
  // loads are measured too.
  await page.route(/\/api\/v1\/spaces\/\d+\/pages\/\d+$/, async (route) => {
    if (route.request().method() === 'GET') await new Promise((r) => setTimeout(r, 400))
    await route.continue()
  })
  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto(`/spaces/${space.slug}/wiki/${ids[0]}`)
  await expect(page.locator('.wiki-head h3')).toHaveText('Runbook 01')
  const tree = page.getByRole('navigation', { name: 'Wiki pages' })
  await expect(tree.locator('.wiki-row')).toHaveCount(40)

  // Scrolled as a reader would be: the window down the long page (on a
  // computer far enough for the tree to stick), the tree down its list.
  await page.evaluate((phone) => window.scrollBy(0, phone ? 40 : 400), isPhone(info))
  await tree.evaluate((el) => { el.scrollTop = 120 })
  await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))))

  // Every frame from here on: the tree's box, its scroll and each row's
  // box; and every layout shift, with where it fell.
  await page.evaluate(() => {
    const w = window as unknown as { steady: { samples: string[]; inTree: number; outside: number; supported: boolean; stop: boolean } }
    const treeEl = document.querySelector('.wiki-tree')!
    const paneEl = document.querySelector('.wiki-pane')!
    const box = (r: DOMRect) => [r.x, r.y, r.width, r.height].join(',')
    const measure = () => [box(treeEl.getBoundingClientRect()), treeEl.scrollTop,
      ...[...treeEl.querySelectorAll('.wiki-row')].map((r) => box(r.getBoundingClientRect()))].join('|')
    w.steady = { samples: [measure()], inTree: 0, outside: 0, supported: PerformanceObserver.supportedEntryTypes.includes('layout-shift'), stop: false }
    const frame = () => {
      if (w.steady.stop) return
      w.steady.samples.push(measure())
      requestAnimationFrame(frame)
    }
    requestAnimationFrame(frame)
    if (w.steady.supported) {
      new PerformanceObserver((list) => {
        for (const e of list.getEntries() as unknown as { sources: { node?: Node }[] }[]) {
          for (const s of e.sources ?? []) {
            if (!s.node) continue
            if (treeEl.contains(s.node)) w.steady.inTree++
            else if (!paneEl.contains(s.node)) w.steady.outside++
          }
        }
      }).observe({ type: 'layout-shift' })
    }
  })
  const before = await page.evaluate(() => (window as unknown as { steady: { samples: string[] } }).steady.samples[0])

  // Ten clicks on rows in plain sight in the tree (none under its find
  // field), each to a page other than the one open.
  const visible = await tree.evaluate((el) => {
    const t = el.getBoundingClientRect()
    const find = el.querySelector('.wiki-find')!.getBoundingClientRect()
    return [...el.querySelectorAll('.wiki-row a')].filter((a) => {
      const r = a.getBoundingClientRect()
      return r.top >= Math.max(t.top, find.bottom) && r.bottom <= Math.min(t.bottom, innerHeight) && a.getAttribute('aria-current') !== 'page'
    }).map((a) => a.querySelector('.wiki-title')!.textContent!)
  })
  expect(visible.length).toBeGreaterThanOrEqual(5)
  for (let i = 0; i < 10; i++) {
    const title = visible[i % visible.length]
    const link = tree.getByRole('link', { name: title, exact: true })
    await link.click()
    // Lit at once, while the page shown before stays (busy) till the next
    // one has come.
    await expect(link).toHaveAttribute('aria-current', 'page', { timeout: 300 })
    if (i === 0) await expect(page.locator('.wiki-page[aria-busy="true"]')).toBeVisible({ timeout: 300 })
    await expect(page.locator('.wiki-head h3')).toHaveText(title)
    await expect(page.locator('.wiki-page[aria-busy="true"]')).toHaveCount(0)
  }
  await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))))
  const steady = await page.evaluate(() => {
    const w = window as unknown as { steady: { samples: string[]; inTree: number; outside: number; supported: boolean; stop: boolean } }
    w.steady.stop = true
    return w.steady
  })
  expect(steady.samples.length).toBeGreaterThan(30)
  // Not a pixel in any frame: the tree, its scroll and every row as before.
  expect(steady.samples.filter((s) => s !== before)).toEqual([])
  if (steady.supported) {
    expect(steady.inTree).toBe(0)
    expect(steady.outside).toBe(0)
  }
  await shot(page, info, 'spaces-wiki-03-steady')
  expect(policy).toEqual([])
})

// What is written in a wiki page is not lost by a link of the tree, and
// not put over what someone else saved meanwhile without a word.
test('a wiki page being written is kept', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'wkk')
  await makeUser(baseURL!, owner, { displayName: 'Wanda Writer' })
  const o = await api(baseURL!, owner, password)
  const team = (await o.call('POST', '/teams', { name: `Notes ${owner}` })).team
  const space = await o.call('GET', `/space-of-team/${team.id}`)
  const make = (title: string) => o.call('POST', `/spaces/${space.id}/pages`, { kind: 'wiki', title, parentId: 0, content: wiki('First words.') }) as Promise<{ id: number }>
  const plan = await make('Plan')
  await make('Other')
  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto(`/spaces/${space.slug}/wiki/${plan.id}`)
  await page.getByRole('button', { name: 'Edit', exact: true }).click()
  const text = page.getByRole('textbox', { name: 'Text' })
  await text.fill('My new words.')
  const other = page.getByRole('navigation', { name: 'Wiki pages' }).getByRole('link', { name: 'Other' })
  const question = page.getByRole('dialog', { name: 'Discard' })
  await other.click()
  await question.getByRole('button', { name: 'Cancel' }).click()
  await expect(text).toHaveValue('My new words.')
  await page.evaluate(() => history.back())
  await question.getByRole('button', { name: 'Cancel' }).click()
  await expect(text).toHaveValue('My new words.')

  // Someone else saves it meanwhile.
  await o.call('PUT', `/spaces/${space.id}/pages/${plan.id}`, { title: 'Plan', content: wiki('Words of another.') })
  const words = async () => JSON.stringify((await o.call('GET', `/spaces/${space.id}/pages/${plan.id}`)).content)
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  const changed = page.getByRole('alert').filter({ hasText: 'The page changed meanwhile' })
  await expect(changed).toBeVisible()
  await expect(text).toHaveValue('My new words.')
  expect(await words()).toContain('Words of another.')
  await changed.getByRole('button', { name: 'Replace' }).click()
  await expect(page.locator('.wiki-page')).toContainText('My new words.')
  expect(await words()).toContain('My new words.')

  // Saved, the computer's Back does not open the editor again.
  for (const from of ['Other', '']) {
    if (from) {
      await other.click()
      await expect(page.locator('.wiki-head h3')).toHaveText('Other')
      await page.getByRole('navigation', { name: 'Wiki pages' }).getByRole('link', { name: 'Plan' }).click()
    } else {
      await page.goto('/spaces')
      await page.goto(`/spaces/${space.slug}/wiki/${plan.id}`)
    }
    await expect(page.locator('.wiki-head h3')).toHaveText('Plan')
    await page.getByRole('button', { name: 'Edit', exact: true }).click()
    await text.fill(`My new words. ${from}`)
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.locator('.wiki-head h3')).toHaveText('Plan')
    await page.evaluate(() => history.back())
    await expect.poll(() => new URL(page.url()).pathname).not.toContain(`/wiki/${plan.id}`)
    await expect(text).toHaveCount(0)
    if (from) await page.goForward()
    else await page.goto(`/spaces/${space.slug}/wiki/${plan.id}`)
  }

  // Discarded: the page whose link was pressed.
  await page.getByRole('button', { name: 'Edit', exact: true }).click()
  await text.fill('Not kept.')
  await other.click()
  await question.getByRole('button', { name: 'Discard' }).click()
  await expect(page.locator('.wiki-head h3')).toHaveText('Other')
  expect(await words()).toContain('My new words.')
  await o.dispose()
})
