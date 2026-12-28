// Home (/): the three layouts a person chooses between in Appearance
// (Files first, Overview, Today), each with a lived-in account and a new
// one; the admins' default; Customize, kept across a reload and shared
// by the layouts; Upload (and no New: things are made inside each app);
// Overview as Settings, "Account"; Appearance without a background of
// one's own; and that the page draws from the data it came with.
// Runs on Chromium at desktop and phone width and on WebKit (Safari at
// desktop width, an iPhone): playwright.config.ts.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, makeUser, password, placeShare, shot, shotThemes, signIn, unique } from './helpers'
import { putFile } from './mail'
import { client } from './selection-setup'

type Layout = 'files' | 'overview' | 'today'

// person makes an account with a little of everything: files (one a
// favourite, one changed by somebody else), an event, tasks (one late),
// a share each way. It opens on the given layout.
async function person(baseURL: string, name: string, layout: Layout) {
  const u = await makeUser(baseURL, name, { displayName: 'Dana Board' })
  const other = await makeUser(baseURL, name + 'o', { displayName: 'Tomas Rey' })
  await putFile(baseURL, name, password, '/Plan.txt', 'the plan')
  await putFile(baseURL, name, password, '/Budget.csv', 'a,b\n1,2')
  const a = await api(baseURL, name, password)
  const cols = await a.call('GET', '/pim/collections')
  const cal = (cols.collections as { id: number; kind: string }[]).find((c) => c.kind === 'calendar')!.id
  const soon = new Date(Date.now() + 26 * 3600_000), end = new Date(soon.getTime() + 3600_000)
  const local = (d: Date) => d.toISOString().slice(0, 16)
  await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Budget review', start: local(soon), end: local(end), timeZone: 'UTC', location: 'Room 2' })
  await a.call('POST', '/tasks', { list: cal, task: { summary: 'Send the invoice', due: soon.toISOString().slice(0, 10) } })
  await a.call('POST', '/tasks', { list: cal, task: { summary: 'Renew the passport', due: new Date(Date.now() - 2 * 86400_000).toISOString().slice(0, 10) } })
  await a.call('PUT', '/files/favourite', { path: '/Plan.txt', on: true })
  await a.call('POST', '/shares', { path: '/Budget.csv', type: 'user', withId: other.id, permissions: 31 })
  await a.call('POST', '/shares', { path: '/Plan.txt', type: 'link', permissions: 1 })
  await a.call('PUT', '/me/theming', { ...(await a.call('GET', '/me/theming')), homeLayout: layout })
  await a.dispose()
  await putFile(baseURL, name + 'o', password, '/Minutes.txt', 'minutes')
  const o = await api(baseURL, name + 'o', password)
  const sh = await o.call('POST', '/shares', { path: '/Minutes.txt', type: 'user', withId: u.id, permissions: 1 })
  await o.dispose()
  // In her files (placed at once; settled here), so among her recent files too.
  await placeShare(baseURL, name, sh.id)
}

async function newcomer(baseURL: string, name: string, layout: Layout) {
  await makeUser(baseURL, name, { displayName: 'Noor Haddad' })
  const a = await api(baseURL, name, password)
  await a.call('PUT', '/me/theming', { ...(await a.call('GET', '/me/theming')), homeLayout: layout })
  await a.dispose()
}

async function open(page: Page, name: string) {
  await signIn(page, name, password)
  await expect(page.getByRole('button', { name: 'Account menu' })).toBeVisible()
  // The page as a person arrives on it: loaded, with its data in it.
  await page.goto('/')
  await expect(page.locator('.hm')).toBeVisible()
}

const region = (page: Page, name: string) => page.getByRole('region', { name, exact: true })
const noSidewaysScroll = async (page: Page) => expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)

// A guest uploads nothing to files of their own and shares nothing, so
// Home does not offer it, also when something is shared with them; into a
// folder shared Can edit they go on uploading.
for (const layout of ['files', 'overview', 'today'] as const) {
  test(`a guest's Home on ${layout} offers only what a guest can do`, async ({ page, baseURL }, info) => {
    const host = unique(info, 'hgo'), name = unique(info, 'hgg')
    await makeUser(baseURL!, host, { displayName: 'Hana Host' })
    const guest = await makeUser(baseURL!, name, { displayName: 'Gil Guest', kind: 'guest' })
    const g = await api(baseURL!, name, password)
    await g.call('PUT', '/me/theming', { ...(await g.call('GET', '/me/theming')), homeLayout: layout })
    await g.dispose()
    const nothing = async () => {
      await expect(page.locator('.hm h1')).toBeVisible()
      await expect(page.getByRole('button', { name: /^(Upload|Drop files here)/ })).toHaveCount(0)
      await expect(page.locator('.hm-steps')).toHaveCount(0)
      await expect(page.locator('.hm')).not.toContainText('Shared by you')
      // Files dragged over Home are not asked for.
      const files = await page.evaluateHandle(() => { const d = new DataTransfer(); d.items.add(new File(['x'], 'x.txt')); return d })
      await page.locator('.hm').dispatchEvent('dragenter', { dataTransfer: files })
      await page.locator('.hm').dispatchEvent('dragover', { dataTransfer: files })
      await page.waitForTimeout(300)
      await expect(page.getByText(/^Upload/)).toHaveCount(0)
    }
    await open(page, name)
    await nothing()
    await page.getByRole('button', { name: 'Customize' }).click()
    const custom = page.getByRole('dialog', { name: 'Customize' })
    await expect(custom.getByRole('button', { name: 'Save' })).toBeVisible()
    await expect(custom).not.toContainText(/Upload folder|Shared by you/)
    await custom.getByRole('button', { name: 'Close' }).click()

    const h = await api(baseURL!, host, password)
    for (const [path, permissions] of [['/Ours', 31], ['/Look', 1]] as const) {
      await h.call('POST', '/files/folder', { path })
      await h.call('POST', '/files/folder', { path: path + '/Inner' })
      await h.call('POST', '/shares', { path, type: 'user', withId: guest.id, permissions })
    }
    await h.dispose()
    await putFile(baseURL!, host, password, '/Ours/Plan.txt', 'the plan')
    await page.goto('/')
    await nothing()
    await shot(page, info, `home-${layout}-guest`)
    if (layout !== 'files') return

    // Files: no Share, and Upload only where they may add.
    await page.goto('/files/all/Look')
    await expect(page.getByRole('row', { name: /Inner/ })).toBeVisible()
    await expect(page.getByRole('button', { name: /^(New|Upload|Share)/ })).toHaveCount(0)
    await page.goto('/files/all/Ours')
    await page.getByRole('button', { name: 'New', exact: true }).click()
    await expect(page.getByRole('menuitem', { name: 'Upload files' })).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(page.getByRole('button', { name: /^Share/ })).toHaveCount(0)
    await page.locator('input[type=file]').first().setInputFiles({ name: 'Mine.txt', mimeType: 'text/plain', buffer: Buffer.from('mine') })
    await expect(page.getByRole('row', { name: /Mine\.txt/ })).toBeVisible()
    await page.getByRole('button', { name: 'Actions for Mine.txt' }).click()
    await expect(page.getByRole('menuitem', { name: 'Details' })).toBeVisible()
    await expect(page.getByRole('menuitem', { name: 'Share' })).toHaveCount(0)
    await shot(page, info, 'files-guest-menu')
  })
}

// Notes keeps its pages as files under /Notebooks, but they are Notes'
// own: Home's Recent (and Files' Recent and the apps', which read the
// same list) leave them out, and Home's Notes section lists them.
test('Recent leaves note pages to Notes', async ({ page, baseURL }, info) => {
  const name = unique(info, 'hn')
  await makeUser(baseURL!, name, { displayName: 'Nell Page' })
  await putFile(baseURL!, name, password, '/Plan.txt', 'the plan')
  const a = await api(baseURL!, name, password)
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Garden' })
  // Written after Plan.txt, so they would be the newest files.
  for (const title of ['Quince jelly', 'Pruning roses']) await a.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title })
  await a.call('PUT', '/me/theming', { ...(await a.call('GET', '/me/theming')), homeLayout: 'files' })
  const listed = await a.call('GET', '/files/recent')
  expect((listed.items as { path: string }[]).map((i) => i.path)).toEqual(['/Plan.txt'])
  await a.dispose()

  await open(page, name)
  const recent = region(page, 'Recent')
  await expect(recent.getByRole('link', { name: /Plan\.txt/ })).toBeVisible()
  await expect(recent.getByText(/Quince jelly|Pruning roses|_notebook/)).toHaveCount(0)
  await expect(region(page, 'Notes').getByRole('link', { name: /Quince jelly/ })).toBeVisible()
  await noSidewaysScroll(page)
  await shot(page, info, 'home-recent-no-notes')

  await page.goto('/files/recent')
  await expect(page.getByText('Plan.txt').first()).toBeVisible()
  await expect(page.getByText(/Quince jelly|Pruning roses|_notebook/)).toHaveCount(0)
  await shot(page, info, 'files-recent-no-notes')
})

// A picture whose thumbnail cannot be made (a .png that does not decode)
// shows its kind's icon in Recent, as in Files, never the browser's
// broken-picture mark (review 2026-12-15, U2); a good picture beside it
// keeps its thumbnail.
test('Recent: a picture whose thumbnail fails shows its kind\'s icon', async ({ page, baseURL }, info) => {
  const name = unique(info, 'hb')
  await makeUser(baseURL!, name, { displayName: 'Bea Broken' })
  const c = await client(baseURL!, name)
  // The PNG signature, then nothing a decoder can read.
  await c.put(`/api/v1/files/content?path=${encodeURIComponent('/Broken.png')}`, Buffer.concat([Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]), Buffer.from('not a picture at all')]))
  await c.call('PUT', '/me/theming', { ...(await c.call('GET', '/me/theming')), homeLayout: 'files' })
  const recent = await c.call('GET', '/files/recent')
  await c.dispose()
  test.skip(!(recent.items as { preview?: boolean }[]).some((i) => i.preview), 'no picture engine here: pictures get no thumbnail to fail (the test runner engines <worktree> image)')
  const failed: string[] = []
  page.on('response', (r) => { if (r.url().includes('/files/preview') && r.status() >= 400) failed.push(r.url()) })
  await open(page, name)
  const row = region(page, 'Recent').getByRole('link', { name: /Broken\.png/ })
  await expect(row).toBeVisible()
  await expect.poll(() => failed.length, { timeout: 15_000 }).toBeGreaterThan(0)
  const mark = row.locator('.hm-mark')
  await expect(mark.locator('img')).toHaveCount(0)
  await expect(mark.locator('svg')).toHaveCount(1)
  await expect(mark).toHaveClass(/hm-k-image/)
  await shotThemes(page, info, 'home-broken-picture')
})

test('Files first: recent files with who did what, the day, storage; no request for its data', async ({ page, baseURL }, info) => {
  const name = unique(info, 'hf')
  await person(baseURL!, name, 'files')
  const asked: string[] = []
  page.on('request', (r) => { const u = new URL(r.url()); if (u.pathname.startsWith('/api/v1/') && r.method() === 'GET') asked.push(u.pathname) })
  await signIn(page, name, password)
  await expect(page.getByRole('button', { name: 'Account menu' })).toBeVisible()
  asked.length = 0
  const res = await page.goto('/')
  // The chosen layout's code is linked in the page itself, the others' is not.
  const html = await res!.text()
  expect(html).toContain('<script id="boot-late"')
  expect(html).toMatch(/<link rel="modulepreload"[^>]*\/assets\/home-files-[^"]+\.js/)
  expect(html).not.toMatch(/home-(overview|today)-/)
  await expect(page.getByRole('heading', { level: 1, name: /^Good (morning|afternoon|evening), Dana$/ })).toBeVisible()
  const recent = region(page, 'Recent')
  await expect(recent.getByRole('link', { name: /Plan\.txt/ })).toContainText(/You (added|edited|shared)/)
  await expect(recent.getByRole('link', { name: /Minutes\.txt/ })).toContainText('Shared by')
  await expect(recent.getByRole('checkbox')).toHaveCount(0)
  await expect(region(page, 'Shared with you').getByRole('link', { name: /Minutes\.txt/ })).toBeVisible()
  await expect(region(page, 'Favourites').getByRole('link', { name: 'Plan.txt' })).toBeVisible()
  await expect(region(page, 'Agenda').getByRole('link', { name: /Budget review/ })).toContainText('Room 2')
  await expect(region(page, 'Tasks').getByRole('link', { name: /Renew the passport/ })).toBeVisible()
  await expect(region(page, 'Storage')).toContainText('used')
  // Its data came with the page: nothing was asked for it, and the old
  // per-widget addresses are gone.
  expect(asked.filter((p) => p === '/api/v1/home' || p === '/api/v1/me/home' || p.startsWith('/api/v1/dashboard'))).toEqual([])
  for (const own of ['/api/v1/files/recent', '/api/v1/pim/events', '/api/v1/tasks']) expect(asked).not.toContain(own)
  await noSidewaysScroll(page)
  await shot(page, info, 'home-files')

  // The chips narrow the list; a row opens its file.
  await recent.getByRole('button', { name: 'Documents' }).click()
  await expect(recent.getByRole('link', { name: /Budget\.csv/ })).toBeVisible()
  await recent.getByRole('button', { name: 'Pictures' }).click()
  await expect(recent).toContainText('Nothing of this kind lately')
  // PDFs come from the server: one long since pushed out of the ten
  // files changed last is still there.
  const c = await api(baseURL!, name, password)
  await c.raw('PUT', '/files/content?path=%2FLease.pdf', Buffer.from('%PDF-1.4'), 'application/pdf')
  for (let i = 0; i < 12; i++) await c.raw('PUT', `/files/content?path=%2FLater%20${i}.txt`, Buffer.from('x'), 'text/plain')
  await c.dispose()
  await recent.getByRole('button', { name: 'PDFs' }).click()
  await expect(recent.getByRole('link', { name: /Lease\.pdf/ })).toBeVisible()
  await recent.getByRole('button', { name: 'All', exact: true }).click()
  // A browser's upload carries its file's time in whole seconds: later
  // than all of those only in the next one.
  await page.waitForTimeout(1100)

  // Upload puts the file in the top folder and the list shows it.
  await page.locator('input[type=file]:not([webkitdirectory])').setInputFiles({ name: 'Walked.txt', mimeType: 'text/plain', buffer: Buffer.from('walked') })
  await expect(recent.getByRole('link', { name: /Walked\.txt/ })).toBeVisible()
  await recent.getByRole('link', { name: /Walked\.txt/ }).click()
  await expect(page).toHaveURL(/\/files\/all\/Walked\.txt/)
})

test('Home makes nothing itself: no New, no Create, on any layout', async ({ page, baseURL }, info) => {
  const name = unique(info, 'hn')
  await person(baseURL!, name, 'files')
  for (const layout of ['files', 'overview', 'today'] as const) {
    const a = await api(baseURL!, name, password)
    await a.call('PUT', '/me/theming', { ...(await a.call('GET', '/me/theming')), homeLayout: layout })
    await a.dispose()
    if (layout === 'files') await open(page, name)
    else await page.goto('/')
    await expect(page.locator('.hm')).toBeVisible()
    await expect(page.getByRole('button', { name: /^(New|Create)\b/ })).toHaveCount(0)
    await expect(page.getByRole('link', { name: /^(New|Create) / })).toHaveCount(0)
    await expect(page.locator('.hm a[href$="/new"]')).toHaveCount(0)
  }
})

test('Overview: figures and panels; the same page is Settings, Account', async ({ page, baseURL }, info) => {
  const name = unique(info, 'ho')
  await person(baseURL!, name, 'overview')
  await open(page, name)
  await expect(page.getByRole('heading', { level: 1, name: 'Overview' })).toBeVisible()
  const stats = page.locator('.hmb-stats')
  await expect(stats).toContainText('Storage used')
  await expect(stats.locator('div', { hasText: 'Shared by you' }).locator('dd')).toHaveText('2')
  await expect(region(page, 'Storage').getByRole('row', { name: /Documents/ })).toBeVisible()
  await expect(region(page, 'Recent activity')).toContainText(/You (added|edited|shared)/)
  await expect(region(page, 'Shared by you').getByRole('row', { name: /Plan\.txt.*Public link/ })).toBeVisible()
  await expect(region(page, 'Devices')).toContainText('This device')
  await expect(region(page, 'Calendar').getByRole('link', { name: 'Budget review' })).toBeVisible()
  await expect(region(page, 'Tasks')).toContainText('1 overdue')
  await noSidewaysScroll(page)
  await shot(page, info, 'home-overview')

  await expect(page.getByRole('button', { name: 'Upload', exact: true })).toBeVisible()
  // Where uploads go, beside Upload (a press changes it).
  await expect(page.getByRole('button', { name: 'Upload folder: Files' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Customize' })).toBeVisible()

  // Settings, Account is the same component with the same sections, but
  // a page about the account: none of Home's controls (Maintainer,
  // 2026-11-27: "What does this do?"), and the browsers signed in are
  // Sessions', linked from the figure rather than listed again.
  await page.goto('/settings/account')
  await expect(page.getByRole('heading', { level: 1, name: 'Account' })).toBeVisible()
  await expect(page.getByRole('heading', { level: 1, name: 'Overview' })).toHaveCount(0)
  await expect(region(page, 'Storage')).toBeVisible()
  await expect(page.getByRole('button', { name: /^Upload/ })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Customize' })).toHaveCount(0)
  await expect(page.getByRole('region', { name: 'Devices' })).toHaveCount(0)
  const figure = page.locator('.hmb-stats > div', { hasText: 'Devices signed in' })
  await expect(figure).toBeVisible()
  await noSidewaysScroll(page)
  await shot(page, info, 'home-account')
  await figure.getByRole('link', { name: 'Manage' }).click()
  await expect(page).toHaveURL(/\/settings\/sessions$/)
  await expect(page.getByRole('heading', { level: 1, name: 'Sessions' })).toBeVisible()
})

test('Today: what is next, to do, the files; the counted line', async ({ page, baseURL }, info) => {
  const name = unique(info, 'ht')
  await person(baseURL!, name, 'today')
  await open(page, name)
  await expect(page.getByRole('heading', { level: 1, name: /^Good (morning|afternoon|evening), Dana$/ })).toBeVisible()
  await expect(page.locator('.hmc-sum')).toContainText(/1 due/)
  const next = region(page, 'Next')
  // The event is 26 hours away: tomorrow, or after 22:00 the day after,
  // named by its weekday (home/parts.tsx, dayName).
  const weekday = new Date(Date.now() + 26 * 3600_000).toLocaleDateString('en-US', { weekday: 'long' })
  await expect(next.getByRole('link', { name: /Budget review/ })).toContainText(new RegExp(`Tomorrow|in \\d+ h|${weekday}`))
  // A late task says when it was due, marked late.
  await expect(region(page, 'To do').getByRole('link', { name: /Renew the passport/ }).locator('.hm-due')).toHaveClass(/late/)
  await expect(region(page, 'Pick up where you left off').getByRole('link', { name: /Plan\.txt/ })).toBeVisible()
  await noSidewaysScroll(page)
  await shot(page, info, 'home-today')
  await next.getByRole('link', { name: /Budget review/ }).click()
  await expect(page).toHaveURL(/\/calendar\/day\//)
})

for (const layout of ['files', 'overview', 'today'] as const) {
  test(`a new account on ${layout}: first steps, not empty boxes`, async ({ page, baseURL }, info) => {
    const name = unique(info, 'hw')
    await newcomer(baseURL!, name, layout)
    await open(page, name)
    const steps = page.locator('.hm-steps')
    await expect(steps).toContainText('0 of 4')
    await expect(steps.getByRole('button', { name: /Upload your first files/ })).toBeVisible()
    // A step leads into its app, where things are made.
    await expect(steps.getByRole('link', { name: /Add an event/ })).toHaveAttribute('href', '/calendar')
    await noSidewaysScroll(page)
    await shot(page, info, `home-${layout}-new`)
    // A first file ticks its step.
    await page.locator('input[type=file]').first().setInputFiles({ name: 'First.txt', mimeType: 'text/plain', buffer: Buffer.from('first') })
    await expect(steps).toContainText('1 of 4')
  })
}

test('the layout: a person\'s choice in Appearance over the admins\' default in Theming', async ({ page, baseURL }, info) => {
  const name = unique(info, 'hs')
  await makeUser(baseURL!, name, { displayName: 'Sam Switch' })
  const admin = await api(baseURL!, 'admin', adminPassword())
  const before = await admin.call('GET', '/theming')
  try {
    await open(page, name)
    // The default: Files first.
    await expect(page.locator('.hma')).toBeVisible()
    // Their own choice, in Appearance: it shows at once on Home.
    await page.goto('/settings/appearance')
    // No background of one's own (Maintainer, 2026-11-25: as Google).
    await expect(page.getByLabel('Background', { exact: true })).toHaveCount(0)
    await expect(page.getByText('Upload a picture')).toHaveCount(0)
    await page.getByLabel('Home layout').selectOption({ label: 'Today' })
    await expect(page.getByLabel('Home layout')).toHaveValue('today')
    await shot(page, info, 'home-setting')
    await page.goto('/')
    await expect(page.locator('.hmc')).toBeVisible()
    // The admins change the default: it does not move someone who chose.
    await admin.call('PUT', '/theming', { ...before, homeLayout: 'overview' })
    await page.reload()
    await expect(page.locator('.hmc')).toBeVisible()
    // Following the instance again, they get the admins' choice.
    await page.goto('/settings/appearance')
    await page.getByLabel('Home layout').selectOption({ label: 'The instance\'s' })
    await expect(page.getByLabel('Home layout')).toHaveValue('instance')
    await page.goto('/')
    await expect(page.getByRole('heading', { level: 1, name: 'Overview' })).toBeVisible()
  } finally {
    await admin.call('PUT', '/theming', before)
    await admin.dispose()
  }
})

test('the admins\' default is set in Theming', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'one instance setting: changed once, at desktop width')
  const admin = await api(baseURL!, 'admin', adminPassword())
  const before = await admin.call('GET', '/theming')
  try {
    await signIn(page, 'admin', adminPassword())
    await expect(page.getByRole('button', { name: 'Account menu' })).toBeVisible()
    await page.goto('/admin/theming')
    await page.getByRole('radio', { name: 'Today' }).check()
    await page.getByRole('button', { name: 'Save' }).click()
    await expect.poll(async () => (await admin.call('GET', '/theming')).homeLayout).toBe('today')
    await shot(page, info, 'home-admin-default')
  } finally {
    await admin.call('PUT', '/theming', before)
    await admin.dispose()
  }
})

test('Customize: order and hide sections; kept across a reload and across layouts', async ({ page, baseURL }, info) => {
  const name = unique(info, 'hc')
  await person(baseURL!, name, 'files')
  await open(page, name)
  await expect(region(page, 'Tasks')).toBeVisible()
  const side = page.locator('.hma-side h2')
  await expect(side.first()).toHaveText('Agenda')
  await page.getByRole('button', { name: 'Customize' }).click()
  const dlg = page.getByRole('dialog', { name: 'Customize' })
  // A switch per section, no tick boxes.
  await expect(dlg.getByRole('checkbox')).toHaveCount(0)
  await dlg.getByRole('switch', { name: 'Show Favourites' }).click()
  const up = dlg.getByRole('button', { name: 'Move Tasks up' })
  while (await up.isEnabled()) await up.click()
  await shot(page, info, 'home-customize')
  await dlg.getByRole('button', { name: 'Save' }).click()
  await expect(region(page, 'Favourites')).toHaveCount(0)
  await expect(side.first()).toHaveText('Tasks')
  await page.reload()
  await expect(region(page, 'Recent')).toBeVisible()
  await expect(region(page, 'Favourites')).toHaveCount(0)
  await expect(page.locator('.hma-side h2').first()).toHaveText('Tasks')
  // The same choice holds on another layout: Tasks leads there too, and
  // what was hidden there before stays untouched.
  const a = await api(baseURL!, name, password)
  await a.call('PUT', '/me/theming', { ...(await a.call('GET', '/me/theming')), homeLayout: 'overview' })
  await a.dispose()
  await page.goto('/')
  await expect(page.locator('.hmb-panel h2').first()).toHaveText('Tasks')
  await page.getByRole('button', { name: 'Customize' }).click()
  await page.getByRole('dialog', { name: 'Customize' }).getByRole('switch', { name: 'Show Devices' }).click()
  await page.getByRole('dialog', { name: 'Customize' }).getByRole('button', { name: 'Save' }).click()
  await expect(region(page, 'Devices')).toHaveCount(0)
  // Hiding Devices hides its figure too.
  await expect(page.locator('.hmb-stats')).not.toContainText('Devices signed in')
  const b = await api(baseURL!, name, password)
  expect((await b.call('GET', '/me/home')).hidden.sort()).toEqual(['devices', 'favourites'])
  await b.dispose()
})

test('Home is usable from what came with the page, within the budget', async ({ page, baseURL }, info) => {
  const name = unique(info, 'hq')
  await person(baseURL!, name, 'files')
  await signIn(page, name, password)
  await expect(page.getByRole('button', { name: 'Account menu' })).toBeVisible()
  const times: number[] = []
  let apiBefore = 0
  for (const layout of ['files', 'overview', 'today'] as const) {
    const a = await api(baseURL!, name, password)
    await a.call('PUT', '/me/theming', { ...(await a.call('GET', '/me/theming')), homeLayout: layout })
    await a.dispose()
    for (let i = 0; i < 4; i++) {
      await page.goto('/')
      await page.waitForFunction(() => performance.getEntriesByName('hearth-usable').length > 0)
      const m = await page.evaluate(() => {
        const usable = performance.getEntriesByName('hearth-usable')[0].startTime
        const res = performance.getEntriesByType('resource') as PerformanceResourceTiming[]
        return { usable, api: res.filter((r) => r.name.includes('/api/v1/') && !r.name.includes('/events') && r.startTime < usable).map((r) => new URL(r.name).pathname) }
      })
      if (i === 0) continue // the first load fills the cache
      times.push(m.usable)
      apiBefore = Math.max(apiBefore, m.api.length)
    }
  }
  times.sort((x, y) => x - y)
  console.log(`home usable (${info.project.name}): median ${Math.round(times[times.length >> 1])} ms, worst ${Math.round(times[times.length - 1])} ms`)
  // Nothing is asked of the API before Home can be used, and it is there
  // well inside the budget every first screen has (speed.spec.ts).
  expect(apiBefore).toBe(0)
  expect(times[times.length >> 1]).toBeLessThan(1500)
})
