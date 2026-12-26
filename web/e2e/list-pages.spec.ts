// Lists by pages and their search (ui/pager; docs/design.md, "Lists: pages
// and search"): a page of fifty with its range, the page in the address and
// found again by Back, the page of the item open, and a search over the
// whole list; none of it on a short list. Contacts and Files with a list of
// their own, Administration's users and log with answers made up here
// (their queries: internal/httpapi/list_pages_test.go).
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'
import { manyFiles } from './selection-setup'

const COUNT = 120
const next = (page: Page) => page.getByRole('button', { name: 'Next', exact: true })
const previous = (page: Page) => page.getByRole('button', { name: 'Previous', exact: true })
const n3 = (n: number) => String(n).padStart(3, '0')

async function noSideways(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
}

test('contacts by pages', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const who = unique(info, 'lp')
  await makeUser(baseURL!, who)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/contacts')
  await expect(page.getByText('No contacts yet')).toBeVisible()
  await expect(page.getByRole('navigation', { name: 'Pages' })).toHaveCount(0)
  await page.getByRole('button', { name: 'Import a vCard file' }).click()
  const cards = Array.from({ length: COUNT }, (_, i) => `BEGIN:VCARD\r\nVERSION:3.0\r\nUID:p${i}-${who}\r\nFN:Person ${n3(i + 1)}\r\nEMAIL:p${i + 1}@example.org\r\nEND:VCARD\r\n`).join('')
  await page.getByLabel('A vCard file (.vcf)').setInputFiles({ name: 'people.vcf', mimeType: 'text/vcard', buffer: Buffer.from(cards) })
  await page.getByRole('button', { name: 'Import', exact: true }).last().click()
  await expect(page.getByText(`${COUNT} added`)).toBeVisible({ timeout: 60_000 })
  await page.getByRole('button', { name: 'Done' }).click()

  await expect(page.getByText('1-50 of 120')).toBeVisible()
  await expect(previous(page)).toBeDisabled()
  await next(page).click()
  await expect(page.getByText('51-100 of 120')).toBeVisible()
  await expect(page).toHaveURL(/\?page=2$/)
  // One opened from the second page: its page stays, and Back comes to it.
  const row = page.getByRole('listitem').filter({ hasText: 'Person 073' })
  await row.scrollIntoViewIfNeeded()
  // Scrolled first, pressed after, as a person does: the place kept is the last one told of.
  await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => setTimeout(r))))
  await row.click()
  await expect(page.getByRole('heading', { name: 'Person 073' })).toBeVisible()
  if (!isPhone(info)) await expect(page.getByText('51-100 of 120')).toBeVisible()
  await page.goBack()
  await expect(page.getByText('51-100 of 120')).toBeVisible()
  await expect(row).toBeInViewport()
  await noSideways(page)
  await shotThemes(page, info, 'list-pages-contacts')
  await next(page).click()
  await expect(page.getByText('101-120 of 120')).toBeVisible()
  await expect(next(page)).toBeDisabled()
  await page.goBack()
  await expect(page.getByText('51-100 of 120')).toBeVisible()
  // The search is over all of them, from its first page.
  await page.getByRole('searchbox', { name: 'Search contacts' }).fill('person 073')
  await expect(page.getByRole('list', { name: 'Contacts' }).getByRole('listitem')).toHaveCount(1)
  await expect(page.getByRole('navigation', { name: 'Pages' })).toHaveCount(0)
  // A page past the end is the last.
  await page.goto('/contacts?page=9')
  await expect(page.getByText('101-120 of 120')).toBeVisible()
  expect(policy).toEqual([])
})

test('a folder by pages', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const who = await manyFiles(baseURL!, info, COUNT)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files/all/Many')
  await expect(page.getByText('1-50 of 120')).toBeVisible()
  await next(page).click()
  await expect(page.getByText('file-00050.txt')).toBeVisible()
  await next(page).scrollIntoViewIfNeeded()
  await noSideways(page)
  await shotThemes(page, info, 'list-pages-files')
  if (isPhone(info)) {
    await page.setViewportSize({ width: 320, height: 640 })
    await noSideways(page)
    await next(page).scrollIntoViewIfNeeded()
    await expect(next(page)).toBeInViewport()
    await page.screenshot({ path: `screenshots/${info.project.name}/list-pages-files-320.png` })
  } else {
    // Select all takes the folder, not the page; a file of another page
    // named in the address is turned to.
    await page.locator('.files-main').focus()
    await page.keyboard.press('Control+a')
    await expect(page.getByText(`${COUNT} selected`).first()).toBeAttached()
    await page.keyboard.press('Escape')
  }
  await page.getByRole('searchbox', { name: 'Search this folder' }).fill('00119')
  await expect(page.locator('.files-main .frow[data-place]')).toHaveCount(1)
  await expect(page.getByText('file-00119.txt')).toBeVisible()
  expect(policy).toEqual([])
})

test('the administration’s users and log by pages', async ({ page }, info) => {
  const policy = watchPolicy(page)
  const names = ['Alex Morgan', 'Sam Rivers', 'Robin Hale', 'Jo Winter', 'Kit Marlow', 'Noor Aziz', 'Lee Park']
  const some = <T,>(all: T[], u: URL, text: (x: T) => string) => {
    const q = (u.searchParams.get('q') ?? '').toLowerCase(), at = Number(u.searchParams.get('offset') ?? 0)
    const found = all.filter((x) => text(x).toLowerCase().includes(q))
    return { rows: found.slice(at, at + Number(u.searchParams.get('limit') ?? 50)), total: found.length }
  }
  const entries = Array.from({ length: 1240 }, (_, i) => ({
    id: 1240 - i, at: new Date(Date.now() - i * 1_700_000).toISOString(), actorName: names[i % 7].split(' ')[0].toLowerCase(), action: ['signin.ok', 'admin.user_update', 'share.create'][i % 3],
    targetType: 'user', targetName: names[(i + 3) % 7], ip: '192.0.2.10', userAgent: 'Firefox', details: {},
  }))
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  // A real account's shape, a hundred and thirty times.
  let real: { users: object[] } | null = null
  await page.route((u) => u.pathname === '/api/v1/admin/users', async (r) => {
    if (r.request().method() !== 'GET') return r.continue()
    real ??= await (await r.fetch({ url: new URL('/api/v1/admin/users?limit=1', r.request().url()).href })).json()
    const users = Array.from({ length: 130 }, (_, i) => ({ ...real!.users[0], id: 9000 + i, username: `person${n3(i + 1)}`, displayName: `${names[i % 7]} ${n3(i + 1)}`, email: `person${n3(i + 1)}@example.org`, isAdmin: false }))
    const { rows, total } = some(users, new URL(r.request().url()), (x) => `${x.username} ${x.displayName}`)
    return r.fulfill({ json: { ...real, users: rows, total } })
  })
  await page.route((u) => u.pathname === '/api/v1/admin/audit', (r) => {
    const { rows, total } = some(entries, new URL(r.request().url()), (x) => `${x.actorName} ${x.action} ${x.targetName}`)
    return r.fulfill({ json: { entries: rows, total } })
  })
  await page.goto('/admin/users')
  await expect(page.getByText('1-50 of 130')).toBeVisible()
  await next(page).click()
  await expect(page.getByText('51-100 of 130')).toBeVisible()
  await expect(page.getByText('Sam Rivers 051')).toBeVisible()
  await next(page).scrollIntoViewIfNeeded()
  await noSideways(page)
  await shotThemes(page, info, 'list-pages-admin-users')
  // Words typed on the second page: found over all, from the first.
  await page.getByRole('searchbox', { name: 'Search users' }).fill('person130')
  await expect(page.getByText(/person130/)).toBeVisible()
  await expect(page).toHaveURL(/\/admin\/users$/)

  await page.goto('/admin/audit?page=2')
  await expect(page.getByText('51-100 of 1,240')).toBeVisible()
  await page.reload()
  await expect(page.getByText('51-100 of 1,240')).toBeVisible()
  await next(page).scrollIntoViewIfNeeded()
  await noSideways(page)
  await shotThemes(page, info, 'list-pages-admin-audit')
  expect(policy).toEqual([])
})

// The field above a list keeps its height and stands clear of the edges,
// wherever a list has one.
test('the search field above the lists', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const who = await manyFiles(baseURL!, info, 12)
  const a = await api(baseURL!, who, password)
  const post = (path: string, data: object) => a.call('POST', path, data)
  const book = await post('/notes/notebooks', { name: 'Garden' })
  const lists = (await a.call('GET', '/pim/collections?kind=calendar')).collections as { id: number; components: string[] }[]
  const list = lists.find((c) => c.components.includes('VTODO'))!.id
  for (let i = 0; i < 12; i++) {
    await post(`/notes/sections/${book.sections[0].id}/pages`, { title: `Bed ${i}` })
    await post('/tasks', { list, task: { summary: `Water bed ${i}` } })
    await post('/forms', { title: `Form ${i}` })
    await post('/tables', { title: `Table ${i}` })
  }
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  for (const [at, name] of [['/files/recent', 'Recent'], [`/notes/s/${book.sections[0].id}`, 'Search pages'], ['/tasks', 'Search tasks'], ['/forms', 'Search forms'], ['/tables', 'Search tables']]) {
    await page.goto(at)
    const field = page.locator('main .search-field, .notes-list .search-field, .app-content .search-field').filter({ has: page.getByRole('searchbox', { name }) }).first()
    await expect(field, at).toBeVisible()
    const box = (await field.boundingBox())!
    expect(box.height, at).toBeLessThanOrEqual(46)
    expect(box.x, at).toBeGreaterThanOrEqual(6)
    expect(box.x + box.width, at).toBeLessThanOrEqual(page.viewportSize()!.width - 6)
    await noSideways(page)
    await shotThemes(page, info, `list-pages-find-${at.split('/')[1]}`)
  }
  expect(policy).toEqual([])
})
