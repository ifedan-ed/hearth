// A folder seen before is drawn from memory while the server is asked
// again (screens/files/listings.ts). Each way such a list could mislead:
// what changed elsewhere meanwhile, an action begun on it, access taken
// away, another person in the same tab, answers out of order, no network,
// and the place in the list. The answers are held back here, so what shows
// before them is really the memory.
import { expect, test, type Page } from '@playwright/test'
import { dropTree } from './drop'
import { api, isPhone, makeUser, password, placeShare, signedIn, signIn, unique, watchPolicy } from './helpers'

type Api = Awaited<ReturnType<typeof api>>
const enc = encodeURIComponent
const put = (a: Api, path: string, text = 'x') => a.raw('PUT', `/files/content?path=${enc(path)}`, Buffer.from(text), 'text/plain')
const row = (page: Page, name: string) => page.locator('.files-main [data-sel-index]').filter({ has: page.getByRole('link', { name, exact: true }) })
const names = async (a: Api, path: string) => ((await a.call('GET', `/files/list?path=${enc(path)}`)).children as { name: string }[]).map((c) => c.name).sort()

// held keeps back the listings of a folder until let go.
async function held(page: Page, path: string) {
  let go = () => {}
  const wait = new Promise<void>((done) => { go = done })
  const at = `**/api/v1/files/list?path=${enc(path)}`
  let asked = 0
  await page.route(at, async (r) => { asked++; await wait; await r.continue().catch(() => {}) })
  return { asked: () => asked, go: async () => { go(); await page.unroute(at) } }
}

async function setUp(page: Page, baseURL: string, who: string, n = 12) {
  await makeUser(baseURL, who)
  const a = await api(baseURL, who, password)
  for (const d of ['/A', '/B']) await a.call('POST', '/files/folder', { path: d })
  await Promise.all(Array.from({ length: n }, (_, i) => put(a, `/A/file ${String(i).padStart(3, '0')}.txt`)))
  await put(a, '/B/of b.txt')
  await signIn(page, who, password)
  await signedIn(page)
  return a
}

// seeA opens /A, so that it is remembered, and goes back to the top.
async function seeA(page: Page) {
  await page.goto('/files')
  await row(page, 'A').getByRole('link').click()
  await expect(row(page, 'file 000.txt')).toBeVisible()
  await page.goBack()
  await expect(row(page, 'B')).toBeVisible()
}

async function rowMenu(page: Page, name: string, item: string) {
  await page.getByRole('button', { name: `Actions for ${name}`, exact: true }).click()
  await page.getByRole('menuitem', { name: item, exact: true }).click()
}

test('what changed elsewhere shows with the answer, and an action begun before it is on the file chosen', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const a = await setUp(page, baseURL!, unique(info, 'rem'))
  await seeA(page)
  await a.call('POST', '/files/move', { from: '/A/file 001.txt', to: '/A/a new name.txt' })
  await a.call('POST', '/files/move', { from: '/A/file 002.txt', to: '/B/file 002.txt' })
  await a.call('DELETE', `/files?path=${enc('/A/file 003.txt')}`)
  await put(a, '/A/added.txt')

  let list = await held(page, '/A')
  await row(page, 'A').getByRole('link').click()
  // From memory, at once: the old rows.
  await expect(row(page, 'file 003.txt')).toBeVisible()
  await expect(row(page, 'added.txt')).toHaveCount(0)
  // Deleting the file that was renamed meanwhile: that file, by its new name.
  await rowMenu(page, 'file 001.txt', 'Delete')
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await page.waitForTimeout(300)
  expect(await names(a, '/A')).toContain('a new name.txt')
  await list.go()
  await expect(row(page, 'added.txt')).toBeVisible()
  await expect(row(page, 'file 003.txt')).toHaveCount(0)
  await expect(row(page, 'a new name.txt')).toHaveCount(0)
  await expect.poll(() => names(a, '/A')).not.toContain('a new name.txt')

  // One's own change is remembered with the rest: no flash of the old.
  await page.goBack()
  await expect(row(page, 'B')).toBeVisible()
  list = await held(page, '/A')
  await row(page, 'A').getByRole('link').click()
  await expect(row(page, 'added.txt')).toBeVisible()
  await expect(row(page, 'a new name.txt')).toHaveCount(0)
  await list.go()

  // Deleted elsewhere, and another file of its name put there: the one
  // chosen is gone, and the other is left alone.
  await page.goBack()
  await expect(row(page, 'B')).toBeVisible()
  await a.call('DELETE', `/files?path=${enc('/A/file 005.txt')}`)
  await put(a, '/A/file 005.txt', 'another')
  list = await held(page, '/A')
  await row(page, 'A').getByRole('link').click()
  await rowMenu(page, 'file 005.txt', 'Delete')
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await list.go()
  await expect(page.getByText('It is no longer here')).toBeVisible()
  expect(await names(a, '/A')).toContain('file 005.txt')

  // Compress begun on a row that is gone meanwhile makes nothing.
  await page.goBack()
  await expect(row(page, 'B')).toBeVisible()
  await a.call('DELETE', `/files?path=${enc('/A/file 006.txt')}`)
  list = await held(page, '/A')
  await row(page, 'A').getByRole('link').click()
  await rowMenu(page, 'file 006.txt', 'Compress')
  await list.go()
  await expect(row(page, 'file 006.txt')).toHaveCount(0)
  await expect(page.getByRole('dialog', { name: 'Compress' })).toHaveCount(0)
  await a.dispose()
  expect(policy, 'policy violations').toEqual([])
})

test('selecting, renaming and moving begun before the answer', async ({ page, baseURL }, info) => {
  const a = await setUp(page, baseURL!, unique(info, 'rsl'))
  await seeA(page)
  await put(a, '/A/a first.txt')
  await a.call('POST', '/files/move', { from: '/A/file 004.txt', to: '/A/zz last.txt' })
  let list = await held(page, '/A')
  await row(page, 'A').getByRole('link').click()
  await rowMenu(page, 'file 004.txt', 'Rename')
  const dialog = page.getByRole('dialog', { name: 'Rename' })
  await dialog.getByLabel('Name').fill('chosen.txt')
  await dialog.getByRole('button', { name: 'Rename' }).click()
  await list.go()
  await expect(row(page, 'chosen.txt')).toBeVisible()
  await expect.poll(() => names(a, '/A')).toContain('chosen.txt')
  expect(await names(a, '/A')).not.toContain('zz last.txt')

  await page.goBack()
  await expect(row(page, 'B')).toBeVisible()
  await put(a, '/A/a before.txt')
  list = await held(page, '/A')
  await row(page, 'A').getByRole('link').click()
  await expect(row(page, 'file 006.txt')).toBeVisible()
  if (isPhone(info)) {
    await page.getByRole('button', { name: /Folder actions|^Select$/ }).filter({ visible: true }).first().click()
    const select = page.getByRole('menuitem', { name: 'Select', exact: true })
    if (await select.isVisible()) await select.click()
    await row(page, 'file 006.txt').click()
    await row(page, 'file 007.txt').click()
  } else {
    await row(page, 'file 006.txt').click({ modifiers: ['ControlOrMeta'] })
    await row(page, 'file 007.txt').click({ modifiers: ['ControlOrMeta'] })
  }
  await list.go()
  // A row came in above: the same two files are chosen.
  await expect(row(page, 'a before.txt')).toBeVisible()
  await expect(page.locator('.files-main [aria-selected=true]')).toHaveCount(2)
  await expect(row(page, 'file 006.txt')).toHaveAttribute('aria-selected', 'true')
  await expect(row(page, 'file 007.txt')).toHaveAttribute('aria-selected', 'true')
  await a.dispose()
})

test('a folder dropped on a remembered list is asked about by what is there now', async ({ page, baseURL }, info) => {
  const a = await setUp(page, baseURL!, unique(info, 'rdr'))
  await seeA(page)
  await a.call('POST', '/files/folder', { path: '/A/Trip' })
  await put(a, '/A/Trip/theirs.txt')
  const list = await held(page, '/A')
  await row(page, 'A').getByRole('link').click()
  await expect(row(page, 'file 000.txt')).toBeVisible()
  await expect(row(page, 'Trip')).toHaveCount(0)
  await expect.poll(list.asked).toBe(1)
  await dropTree(page, '.files-main', [{ name: 'Trip', files: ['mine.txt'], dirs: [] }])
  // The upload asks for the folder itself, not trusting what shows.
  await expect.poll(list.asked).toBe(2)
  await list.go()
  const question = page.getByRole('dialog', { name: 'Trip already exists' })
  await expect(question.getByRole('button', { name: 'Merge' })).toBeVisible()
  expect(await names(a, '/A/Trip')).toEqual(['theirs.txt'])
  await question.getByRole('button', { name: 'Skip' }).click()
  await page.waitForTimeout(500)
  expect(await names(a, '/A/Trip')).toEqual(['theirs.txt'])

  // A copy into the same folder begun before the answer: beside the copy
  // someone made meanwhile.
  await page.goBack()
  await expect(row(page, 'B')).toBeVisible()
  await a.call('POST', '/files/copy', { from: '/A/file 001.txt', to: '/A/file 001 (2).txt' })
  const again = await held(page, '/A')
  await row(page, 'A').getByRole('link').click()
  await rowMenu(page, 'file 001.txt', 'Copy')
  await again.go()
  await page.getByRole('dialog').getByRole('button', { name: /^Copy/ }).last().click()
  await expect.poll(() => names(a, '/A')).toContain('file 001 (3).txt')
  await a.dispose()
})

test('no longer allowed, gone, or another person: nothing of the old list', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'row'), who = unique(info, 'rwh')
  await makeUser(baseURL!, owner)
  const me = await makeUser(baseURL!, who)
  const o = await api(baseURL!, owner, password), a = await api(baseURL!, who, password)
  await o.call('POST', '/files/folder', { path: '/Lent' })
  await put(o, '/Lent/secret plan.txt')
  const share = await o.call('POST', '/shares', { path: '/Lent', type: 'user', withId: me.id, permissions: 1 })
  await placeShare(baseURL!, who, share.id)
  await a.call('POST', '/files/folder', { path: '/Mine' })
  await put(a, '/Mine/mine.txt')
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files')
  for (const [d, f] of [['Lent', 'secret plan.txt'], ['Mine', 'mine.txt']]) {
    await row(page, d).getByRole('link').click()
    await expect(row(page, f)).toBeVisible()
    await page.goBack()
    await expect(row(page, d)).toBeVisible()
  }
  // The listing on screen would follow the changes; the rows are kept to
  // click on, as when the news has not come yet.
  const top = await held(page, '/')
  await o.call('DELETE', `/shares/${share.id}`)
  await row(page, 'Lent').getByRole('link').click()
  await expect(page.getByRole('heading', { name: /doesn't exist, or isn't shared/ })).toBeVisible()
  await expect(row(page, 'secret plan.txt')).toHaveCount(0)
  await top.go()
  await page.goBack()
  await expect(row(page, 'Mine')).toBeVisible()
  await expect(row(page, 'Lent')).toHaveCount(0)

  // Signed out, and the owner signs in in the same tab: their own empty
  // folder of the same name shows nothing of the other's.
  await o.call('POST', '/files/folder', { path: '/Mine' })
  await page.getByRole('button', { name: 'Account menu' }).click()
  await page.getByRole('button', { name: 'Sign out' }).click()
  await expect(page.getByLabel('Username or email')).toBeVisible()
  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto('/files')
  const list = await held(page, '/Mine')
  await row(page, 'Mine').getByRole('link').click()
  await expect.poll(list.asked).toBeGreaterThan(0)
  await expect(row(page, 'mine.txt')).toHaveCount(0)
  await list.go()
  await expect(page.getByText('Empty folder')).toBeVisible()
  await o.dispose()
  await a.dispose()
})

test('quick clicks, answers out of order, no network, a kept sort and a live change', async ({ page, baseURL, context }, info) => {
  const a = await setUp(page, baseURL!, unique(info, 'roo'))
  await page.goto('/files')
  // A's first answer comes after B's.
  const slow = await held(page, '/A')
  await row(page, 'A').getByRole('link').click()
  await expect.poll(slow.asked).toBe(1)
  await page.goBack()
  await row(page, 'B').getByRole('link').click()
  await expect(row(page, 'of b.txt')).toBeVisible()
  await slow.go()
  await page.waitForTimeout(500)
  await expect(row(page, 'of b.txt')).toBeVisible()
  await expect(row(page, 'file 000.txt')).toHaveCount(0)

  // In the folder, a file comes; left and reached again, it is there from
  // memory, before any answer.
  await seeA(page)
  await row(page, 'A').getByRole('link').click()
  await expect(row(page, 'file 000.txt')).toBeVisible()
  await put(a, '/A/live.txt', 'live')
  await expect(row(page, 'live.txt')).toBeVisible()
  await page.goBack()
  await expect(row(page, 'B')).toBeVisible()
  let list = await held(page, '/A')
  await page.goForward()
  await expect(row(page, 'live.txt')).toBeVisible()
  await list.go()

  // The order chosen is the order shown.
  if (!isPhone(info)) {
    await page.getByRole('button', { name: 'Sort by name' }).click()
    await expect(page.locator('.files-main [data-sel-index="0"]')).toContainText('live.txt')
    await page.goBack()
    await expect(row(page, 'B')).toBeVisible()
    list = await held(page, '/A')
    await page.goForward()
    await expect(page.locator('.files-main [data-sel-index="0"]')).toContainText('live.txt')
    await list.go()
  }

  // Without a network the folder seen before still shows, and says so.
  await page.goBack()
  await expect(row(page, 'B')).toBeVisible()
  await context.setOffline(true)
  await page.goForward()
  await expect(row(page, 'live.txt')).toBeVisible()
  await expect(page.getByRole('alert')).toBeVisible()
  await context.setOffline(false)
  await a.dispose()
})

test('Back to a long folder keeps its place, also when rows came in above', async ({ page, baseURL }, info) => {
  const a = await setUp(page, baseURL!, unique(info, 'rpl'), 120)
  await a.call('POST', '/files/folder', { path: '/A/Within' })
  await page.goto('/files/all/A')
  await expect(row(page, 'file 000.txt')).toBeVisible()
  await page.evaluate(() => scrollTo(0, 2000))
  await page.waitForTimeout(400)
  const first = () => page.evaluate(() => {
    const el = [...document.querySelectorAll<HTMLElement>('.files-main [data-sel-index]')].find((r) => r.getBoundingClientRect().top > 160)
    return el && { name: el.querySelector('a')!.textContent, top: Math.round(el.getBoundingClientRect().top) }
  })
  const before = await first()
  await page.evaluate(() => { history.pushState(null, '', '/files/recent'); dispatchEvent(new PopStateEvent('popstate')) })
  await expect(page.getByRole('grid', { name: 'Recent' })).toBeVisible()
  for (const n of ['0 a', '0 b', '0 c']) await put(a, `/A/${n}.txt`)
  const list = await held(page, '/A')
  await page.goBack()
  await expect.poll(first).toEqual(before)
  await list.go()
  await expect.poll(async () => page.evaluate(() => document.querySelector('[role=grid][aria-rowcount]')?.getAttribute('aria-rowcount'))).toBe('125') // and the head
  await expect.poll(first).toEqual(before)

  // A reload keeps the place too.
  await page.evaluate(() => scrollTo(0, 1500))
  await page.waitForTimeout(400)
  await page.reload()
  await expect.poll(() => page.evaluate(() => scrollY)).toBe(1500)
  await a.dispose()
})

test('keys pressed as the answer comes are about the row with the focus', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'a keyboard')
  const a = await setUp(page, baseURL!, unique(info, 'rky'))
  await seeA(page)
  for (const n of ['0 a', '0 b']) await put(a, `/A/${n}.txt`)
  const list = await held(page, '/A')
  await row(page, 'A').getByRole('link').click()
  await expect(row(page, 'file 003.txt')).toBeVisible()
  await row(page, 'file 003.txt').focus()
  await list.go()
  await expect(row(page, '0 a.txt')).toBeVisible()
  await expect(row(page, 'file 003.txt')).toBeFocused()
  await page.keyboard.press('F2')
  await expect(page.getByRole('dialog', { name: 'Rename' }).getByLabel('Name')).toHaveValue('file 003.txt')
  await a.dispose()
})

test('a folder the pointer rests on is asked for once, and not as opened', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the pointer of a computer')
  const a = await setUp(page, baseURL!, unique(info, 'rst'))
  await page.goto('/files')
  await expect(row(page, 'B')).toBeVisible()
  const asked: string[] = []
  page.on('request', (r) => { if (r.url().includes('/files/list?')) asked.push(new URL(r.url()).searchParams.get('path')!) })
  const before = (await a.call('GET', '/activity?limit=50&before=0')).items.length
  await row(page, 'A').hover()
  await expect.poll(() => asked).toEqual(['/A'])
  await page.waitForTimeout(300)
  await row(page, 'A').getByRole('link').click()
  await expect(row(page, 'file 000.txt')).toBeVisible()
  await page.waitForTimeout(500)
  expect(asked).toEqual(['/A'])
  expect((await a.call('GET', '/activity?limit=50&before=0')).items.length).toBe(before)
  await a.dispose()
})
