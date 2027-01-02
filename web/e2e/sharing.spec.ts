// The Sharing section of a file's details: share a folder with a person,
// change their role (Can view, Can edit; under More, May share on), see
// who has access and why (on the folder and on a file inside it), make a
// link with a password, an expiry and as an upload drop, see the people
// and globe marks in the list, the Shared view's three tabs as both
// sides, copy the internal link and follow it as the recipient; a share
// is in the recipient's files at once, unless they add shares by hand
// (Settings, Files). Fails on any Content Security Policy or Trusted
// Types violation.
import { expect, request, test } from '@playwright/test'
import { api, gotoSettings, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { mailOn, newest } from './mailbox'

test('sharing a folder', async ({ page, browser, baseURL }, info) => {
  const owner = unique(info, 'sho')
  const friend = unique(info, 'shf')
  await makeUser(baseURL!, owner, { displayName: 'Sharon Sharer' })
  await makeUser(baseURL!, friend, { displayName: 'Felix Friend' })
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: owner, password } })).json()).csrf as string
  await ctx.post('/api/v1/files/folder', { data: { path: '/Holiday' }, headers: { 'X-CSRF-Token': csrf } })
  await ctx.put('/api/v1/files/content?path=%2FHoliday%2Fplan.txt', { data: 'beach', headers: { 'X-CSRF-Token': csrf } })
  await ctx.dispose()

  const bad = watchPolicy(page)
  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto('/files')
  await page.getByRole('button', { name: 'Actions for Holiday' }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const details = page.getByRole('complementary', { name: 'Details' })
  // Sharing is open when the pane opens.
  const sharing = details.getByRole('region', { name: 'Sharing' })
  await expect(sharing).toBeVisible()
  await expect(sharing.getByRole('list', { name: 'People with access' }).getByText('Sharon Sharer')).toBeVisible()
  // By username: earlier runs left other people called Felix Friend.
  await sharing.getByRole('combobox').fill(friend)
  await sharing.getByRole('option', { name: new RegExp(friend) }).click()
  await expect(sharing.getByRole('listitem').filter({ hasText: 'Felix Friend' })).toBeVisible()
  const rights = sharing.getByLabel('Role of Felix Friend')
  await expect(rights).toHaveValue('view')
  await expect(rights.locator('option')).toHaveText(['Can view', 'Can edit'])
  await rights.selectOption('edit')
  await expect(rights).toHaveValue('edit')
  const felixRow = sharing.getByRole('listitem').filter({ hasText: 'Felix Friend' })
  await expect(felixRow).toContainText('Shared by you')
  // No single rights any more: under More, only whether they may share on.
  await sharing.getByRole('button', { name: 'More for Felix Friend' }).click()
  await expect(sharing.getByLabel('Edit', { exact: true })).toHaveCount(0)
  await sharing.getByLabel('May share on').check()
  await expect(sharing.getByLabel('May share on')).toBeChecked()
  // The folder is marked shared with people in its list.
  // (By its class: on a phone the details sheet keeps the list from the
  // accessibility tree while it is open.)
  await expect(page.locator('.frow', { hasText: 'Holiday' }).locator('.share-mark[aria-label="Shared"]').first()).toBeAttached()

  await sharing.getByRole('button', { name: 'Create link', exact: true }).dblclick({ delay: 150 })
  // A double click makes one link.
  const link = sharing.getByRole('article', { name: 'Link' })
  await expect(link).toHaveCount(1)
  await expect(link.getByLabel('Link address')).toContainText('/s/')
  await link.getByRole('button', { name: 'Add' }).click()
  await link.getByLabel('New link password').fill('summer')
  await link.getByRole('button', { name: 'Set' }).click()
  await expect(link.getByText('On', { exact: true })).toBeVisible()
  const soon = new Date(Date.now() + 7 * 864e5).toISOString().slice(0, 10)
  await link.getByLabel('Expiry date').fill(soon)
  await link.getByLabel('Link access').selectOption('upload')
  await expect(link.getByLabel('Link access')).toHaveValue('upload')
  await shot(page, info, '87-sharing')

  // What the server holds now.
  const check = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
  await check.post('/api/v1/auth/signin', { data: { login: owner, password } })
  const held = (await (await check.get('/api/v1/shares?path=%2FHoliday')).json()).shares as { type: string; permissions: number; expiresAt?: string; hasPassword: boolean }[]
  expect(held.find((x) => x.type === 'user')!.permissions).toBe(1 | 2 | 4 | 8 | 16)
  const l = held.find((x) => x.type === 'link')!
  expect([l.permissions, l.hasPassword, new Date(l.expiresAt!).toISOString().slice(0, 10)]).toEqual([4, true, soon])
  // The field shows the day chosen, after the server's answer too (it
  // once showed the day after: the server writes its own offset).
  await expect(link.getByLabel('Expiry date')).toHaveValue(soon)
  await check.dispose()

  // With a link the folder is marked as reachable by anyone.
  await expect(page.locator('.frow', { hasText: 'Holiday' }).locator('.share-mark.public').first()).toBeAttached()

  // A file inside: who has access and why, all through the folder.
  await page.goto('/files/all/Holiday')
  await page.getByRole('button', { name: 'Actions for plan.txt' }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const inner = details.getByRole('region', { name: 'Sharing' }).getByRole('list', { name: 'People with access' })
  await expect(inner.getByRole('listitem').first()).toContainText('Sharon Sharer')
  await expect(inner.getByRole('listitem').first()).toContainText('Owner')
  await expect(inner.getByRole('listitem').filter({ hasText: 'Felix Friend' })).toContainText('Through Holiday')
  await expect(inner.getByRole('listitem').filter({ hasText: 'Felix Friend' })).toContainText('Can edit')
  await expect(inner.getByRole('listitem').filter({ hasText: 'Upload only' })).toContainText('Through Holiday')
  await shot(page, info, 'sharing-why')

  // Shared, By you and Links, as the owner.
  await page.goto('/files/shared/by-you')
  await expect(page.getByRole('link', { name: 'By you' })).toHaveAttribute('aria-current', 'page')
  await expect(page.getByRole('list', { name: 'Shared by you' }).getByRole('listitem').filter({ hasText: 'Holiday' })).toContainText('Felix Friend · Can edit')
  await shot(page, info, 'shared-by-you')
  await page.getByRole('link', { name: 'Links', exact: true }).click()
  await expect(page.getByRole('list', { name: 'Links' }).getByRole('listitem').filter({ hasText: 'Holiday' })).toContainText('Upload only')
  await shot(page, info, 'shared-links')
  await page.goto('/files')
  await page.getByRole('button', { name: 'Actions for Holiday' }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()

  // The internal link, followed by Felix, opens the folder's details.
  const internal = (await sharing.getByLabel('Internal link').textContent())!
  expect(internal).toMatch(/\/files\/id\/\d+$/)

  // Felix: in his files at once, and listed under
  // Shared with its place, nothing to add.
  const other = await browser.newContext()
  const fp = await other.newPage()
  await signIn(fp, friend, password)
  await signedIn(fp)
  await fp.goto('/files')
  await expect(fp.locator('.frow', { hasText: 'Holiday' }).first()).toBeVisible()
  await fp.goto('/files/shared')
  const withYou = fp.getByRole('list', { name: 'Shared with you' }).getByRole('listitem').filter({ hasText: 'Holiday' })
  await expect(withYou).toContainText('Sharon Sharer · Can edit')
  await expect(withYou.getByRole('button', { name: 'Add to My files' })).toHaveCount(0)
  await shot(fp, info, 'shared-with-you')
  await withYou.getByRole('link', { name: 'Holiday' }).click()
  await expect(fp).toHaveURL(/\/files\/all\/Holiday/)
  await fp.goto('/files')
  await expect(fp.locator('.frow', { hasText: 'Holiday' }).first()).toBeVisible()
  await fp.goto(new URL(internal).pathname)
  const fd = fp.getByRole('complementary', { name: 'Details' })
  await expect(fd.getByRole('heading', { name: 'Holiday' })).toBeVisible()
  // Felix sees the owner and his own access, never the owner's link.
  const fl = fd.getByRole('region', { name: 'Sharing' }).getByRole('list', { name: 'People with access' })
  await expect(fl.getByRole('listitem').first()).toContainText('Sharon Sharer')
  await expect(fl.getByRole('listitem').first()).toContainText('Owner')
  await expect(fl.getByRole('listitem').filter({ hasText: 'Felix Friend' })).toContainText('Shared by Sharon Sharer')
  await expect(fl.getByRole('listitem').filter({ hasText: 'Upload only' })).toHaveCount(0)
  await other.close()

  // Stop sharing with Felix.
  await sharing.getByRole('button', { name: 'Stop sharing with Felix Friend' }).click()
  await expect(sharing.getByRole('listitem').filter({ hasText: 'Felix Friend' })).toHaveCount(0)
  expect(bad).toEqual([])
})

// Send link by mail sends that link's own address and makes no second
// link; one made for an address (by the API) is a card with Delete link.
// Without the test mail server the sending itself is answered here.
test('a link sent by mail', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'shm')
  const to = `${owner}x@hearth.test`
  await makeUser(baseURL!, owner, { displayName: 'Mona Mailer' })
  const o = await api(baseURL!, owner, password)
  await o.call('POST', '/files/folder', { path: '/Letters' })
  const made = await o.call('POST', '/shares', { path: '/Letters', type: 'link', permissions: 1, password: 'keep out' })
  if (mailOn) await o.call('POST', '/shares', { path: '/Letters', type: 'email', with: `old-${to}`, permissions: 1 })
  else await page.route(`**/api/v1/shares/${made.id}/mail`, (r) => r.fulfill({ status: 204 }))

  const bad = watchPolicy(page)
  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto('/files')
  await page.getByRole('button', { name: 'Actions for Letters' }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const sharing = page.getByRole('complementary', { name: 'Details' }).getByRole('region', { name: 'Sharing' })
  const link = sharing.getByRole('article', { name: 'Link', exact: true })
  await link.getByRole('button', { name: 'More options for Link' }).click()
  await link.getByRole('button', { name: 'Send link by mail' }).click()
  await link.getByLabel('Mail address').fill(to)
  await link.getByLabel('Mail address').scrollIntoViewIfNeeded()
  await shot(page, info, 'sharing-mail-form')
  const sent = page.waitForRequest((r) => r.method() === 'POST' && r.url().endsWith(`/shares/${made.id}/mail`))
  await link.getByRole('button', { name: 'Send', exact: true }).click()
  expect((await sent).postDataJSON()).toEqual({ to })
  await expect(page.getByText('Mail sent')).toBeVisible()
  const links = async () => (await o.call('GET', '/shares?path=%2FLetters')).shares.length as number
  expect(await links()).toBe(mailOn ? 2 : 1)

  if (mailOn) {
    let mail = ''
    await expect.poll(() => (mail = newest(to, /shared Letters with you/)), { timeout: 20_000 }).not.toBe('')
    mail = mail.replace(/=\r?\n/g, '').replace(/=3D/g, '=')
    expect(mail).toContain(new URL(made.url).pathname)
    expect(mail).toContain('It needs a password')
    expect(mail).not.toContain('keep out')
    // The one made for an address: seen, and ended.
    const old = sharing.getByRole('article', { name: `Mail to old-${to}` })
    await expect(old.getByLabel('Link address')).toContainText('/s/')
    await old.scrollIntoViewIfNeeded()
    await shot(page, info, 'sharing-mailed-link')
    await old.getByRole('button', { name: 'Delete link' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Delete link' }).click()
    await expect(old).toHaveCount(0)
    await expect.poll(links).toBe(1)
  }
  await o.dispose()
  expect(bad).toEqual([])
})

// On one's own file, what somebody shared on has the same buttons as one's
// own shares; and a change the server refuses is not said to be made.
test('the owner stops what others shared on', async ({ page, baseURL }, info) => {
  const own = unique(info, 'soo'), bob = unique(info, 'sob'), cy = unique(info, 'soc')
  await makeUser(baseURL!, own, { displayName: 'Olga Owner' })
  const b = await makeUser(baseURL!, bob, { displayName: 'Bob Between' })
  const c = await makeUser(baseURL!, cy, { displayName: 'Cy Last' })
  const o = await api(baseURL!, own, password)
  await o.call('POST', '/files/folder', { path: '/Work' })
  await o.call('POST', '/shares', { path: '/Work', type: 'user', withId: b.id, permissions: 17 })
  await o.call('POST', '/shares', { path: '/Work', type: 'link', permissions: 1 })
  const between = await api(baseURL!, bob, password)
  await between.call('POST', '/shares', { path: '/Work', type: 'user', withId: c.id, permissions: 1 })
  await between.dispose()
  await signIn(page, own, password)
  await signedIn(page)
  await page.goto('/files')
  await page.getByRole('button', { name: 'Actions for Work' }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const sharing = page.getByRole('complementary', { name: 'Details' }).getByRole('region', { name: 'Sharing' })
  const row = sharing.getByRole('listitem').filter({ hasText: 'Cy Last' })
  await expect(row).toContainText('Shared by Bob Between')
  await row.scrollIntoViewIfNeeded()
  await shot(page, info, 'sharing-shared-on')
  await row.getByRole('button', { name: 'Stop sharing with Cy Last' }).click()
  await expect(row).toHaveCount(0)
  // The row goes at the press, the share with the server's answer.
  await expect.poll(async () => ((await o.call('GET', '/shares?path=%2FWork')).shares as { withId?: number }[]).some((s) => s.withId === c.id)).toBe(false)

  const link = sharing.getByRole('article', { name: 'Link', exact: true })
  await page.route('**/api/v1/shares/*', (r) => (r.request().method() === 'PATCH'
    ? r.fulfill({ status: 422, contentType: 'application/json', body: '{"code":"share_password","message":"Not saved"}' }) : r.continue()))
  await link.getByRole('button', { name: 'Add', exact: true }).click()
  await link.getByLabel('New link password').fill('x1')
  await link.getByRole('button', { name: 'Set', exact: true }).click()
  await expect(sharing.getByText('Not saved')).toBeVisible()
  await expect(link.getByLabel('New link password')).toHaveValue('x1')
  await expect(page.getByText('Password set')).toHaveCount(0)
  await page.unroute('**/api/v1/shares/*')
  await link.getByRole('button', { name: 'Set', exact: true }).click()
  await expect(page.getByText('Password set')).toBeVisible()
  await o.dispose()
})

for (const timezoneId of ['Europe/Berlin', 'America/New_York']) {
  test.describe(timezoneId, () => {
    test.use({ timezoneId, locale: 'en-GB' })
    test('a link says the day it ends', async ({ page, baseURL }, info) => {
      const who = unique(info, 'sed')
      await makeUser(baseURL!, who)
      const o = await api(baseURL!, who, password)
      await o.call('POST', '/files/folder', { path: '/Dated' })
      const y = new Date().getUTCFullYear() + 1
      await o.call('POST', '/shares', { path: '/Dated', type: 'link', permissions: 1, expiresAt: `${y}-03-15` })
      await o.dispose()
      await signIn(page, who, password)
      await signedIn(page)
      await page.goto('/files/shared/links')
      await expect(page.getByRole('list', { name: 'Links' })).toContainText(`Ends 15/03/${y}`)
    })
  })
}

// Settings, Files: a person who adds shares by hand finds a new share
// under Shared only, adds it there, and it is in their files; switched
// back, the next share is in their files at once.
test('adding shares by hand', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'sbo')
  const friend = unique(info, 'sbf')
  await makeUser(baseURL!, owner, { displayName: 'Hana Owner' })
  const them = await makeUser(baseURL!, friend, { displayName: 'Ike Hand' })
  const o = await api(baseURL!, owner, password)
  await o.call('POST', '/files/folder', { path: '/Waiting' })
  await o.call('POST', '/files/folder', { path: '/Straight' })

  const bad = watchPolicy(page)
  await signIn(page, friend, password)
  await signedIn(page)
  await gotoSettings(page, 'Files')
  const auto = page.getByRole('switch', { name: 'Add shares to My files automatically' })
  await expect(auto).toHaveAttribute('aria-checked', 'true')
  await auto.click()
  await expect(auto).toHaveAttribute('aria-checked', 'false')
  await expect(page.getByText('Saved', { exact: true }).first()).toBeVisible()
  await shot(page, info, 'files-settings-shares')

  await o.call('POST', '/shares', { path: '/Waiting', type: 'user', withId: them.id, permissions: 1 })
  await page.goto('/files')
  await expect(page.getByRole('grid', { name: 'Files' }).or(page.getByText('Empty folder'))).toBeVisible()
  await expect(page.locator('.frow', { hasText: 'Waiting' })).toHaveCount(0)
  await page.goto('/files/shared')
  const row = page.getByRole('list', { name: 'Shared with you' }).getByRole('listitem').filter({ hasText: 'Waiting' })
  // Who and what role are read whole, and Add to My files stands clear of
  // them (on a phone it goes under the text): never cut off or overlapped.
  const sub = row.locator('.shared-sub')
  await expect(sub).toHaveText(/Hana Owner · Can view/)
  expect(await sub.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true)
  const add = row.getByRole('button', { name: 'Add to My files' })
  const [t, b] = [(await row.locator('.shared-text').boundingBox())!, (await add.boundingBox())!]
  const apart = b.y >= t.y + t.height || b.x >= t.x + t.width
  expect(apart, `button ${JSON.stringify(b)} over the text ${JSON.stringify(t)}`).toBe(true)
  if (isPhone(info)) {
    expect(b.y).toBeGreaterThanOrEqual(t.y + t.height)
    expect(b.height).toBeGreaterThanOrEqual(44)
  }
  await shot(page, info, 'shared-with-you-waiting')
  // In the report too, so the row is looked at from any run (GitHub keeps
  // no screenshots of passing tests otherwise).
  await info.attach('shared-with-you-waiting', { path: `screenshots/${info.project.name}/shared-with-you-waiting.png`, contentType: 'image/png' })
  await row.getByRole('button', { name: 'Add to My files' }).click()
  await expect(row.getByRole('button', { name: 'Add to My files' })).toHaveCount(0)
  // A file can be read from its own granted place before adding it.
  await o.call('PUT', '/files/content?path=%2FWaiting.txt', Buffer.from('Ready to read'))
  await o.call('POST', '/shares', { path: '/Waiting.txt', type: 'user', withId: them.id, permissions: 1 })
  await page.goto('/files/shared')
  const pending = page.getByRole('listitem').filter({ has: page.getByRole('link', { name: 'Waiting.txt', exact: true }) })
  const pendingReader = page.getByRole('dialog', { name: 'Waiting.txt', exact: true })
  await pending.getByRole('link').click()
  await expect(pendingReader.locator('pre')).toHaveText('Ready to read')
  await expect(pendingReader.getByRole('button', { name: 'Edit', exact: true })).toHaveCount(0)
  await page.goto('/files/shared')
  await pending.getByRole('button', { name: 'Add to My files' }).click()
  await page.getByRole('button', { name: 'Open', exact: true }).click()
  await expect(pendingReader.locator('pre')).toHaveText('Ready to read')
  await page.goto('/files')
  await expect(page.locator('.frow', { hasText: 'Waiting' }).first()).toBeVisible()

  // Back to the default: the next share is there at once.
  await gotoSettings(page, 'Files')
  await auto.click()
  await expect(auto).toHaveAttribute('aria-checked', 'true')
  await o.call('POST', '/shares', { path: '/Straight', type: 'user', withId: them.id, permissions: 1 })
  await page.goto('/files')
  await expect(page.locator('.frow', { hasText: 'Straight' }).first()).toBeVisible()
  await o.dispose()
  expect(bad).toEqual([])
})

for (const kind of ['member', 'guest']) {
  test(`a ${kind} opens a file from Shared and its Details with read-only access`, async ({ page, baseURL }, info) => {
    const owner = unique(info, 'sro')
    const friend = unique(info, 'srf')
    await makeUser(baseURL!, owner)
    const them = await makeUser(baseURL!, friend, kind === 'guest' ? { kind } : {})
    const o = await api(baseURL!, owner, password)
    const plan = await o.call('PUT', '/files/content?path=%2FPlan.txt', Buffer.from('Approval needed'))
    await o.call('PUT', '/files/content?path=%2FUnknown.bin', Buffer.from([0, 7, 0xff, 0, 12]))
    for (const path of ['/Plan.txt', '/Unknown.bin']) {
      await o.call('POST', '/shares', { path, type: 'user', withId: them.id, permissions: 1 })
    }
    await o.dispose()
    const bad = watchPolicy(page)
    await signIn(page, friend, password)
    await signedIn(page)
    await page.goto('/files/shared')
    const shared = page.getByRole('list', { name: 'Shared with you' })
    const dialog = page.getByRole('dialog', { name: 'Plan.txt', exact: true })
    const details = page.getByRole('complementary', { name: 'Details' })
    const open = details.getByRole('button', { name: 'Open', exact: true })
    const lookups: string[] = []
    page.on('request', (r) => { if (r.url().includes('/files/by-id/')) lookups.push(r.url()) })
    const content = page.waitForRequest((r) => new URL(r.url()).pathname === '/api/v1/files/content')
    await shared.getByRole('link', { name: 'Plan.txt', exact: true }).click()
    await expect(dialog.locator('pre')).toHaveText('Approval needed')
    const selected = new URL((await content).url()).searchParams
    expect(selected.get('expectedFileId')).toBe(String(plan.id))
    expect(selected.get('expectedEtag')).toBe(plan.etag)
    await expect(dialog.getByRole('button', { name: 'Edit', exact: true })).toHaveCount(0)
    await dialog.getByRole('button', { name: 'Details', exact: true }).click()
    await expect(dialog).toHaveCount(0)
    await expect(open).toBeFocused()
    if (isPhone(info)) expect((await open.boundingBox())!.height).toBeGreaterThanOrEqual(44)
    if (kind === 'member') await shot(page, info, 'shared-open-details')
    await open.click()
    await expect(dialog.locator('pre')).toHaveText('Approval needed')
    await expect(dialog.getByRole('button', { name: 'Close', exact: true })).toBeFocused()
    await expect(dialog.getByRole('button', { name: 'Edit', exact: true })).toHaveCount(0)
    if (isPhone(info)) await page.goBack()
    else await page.keyboard.press('Escape')
    await expect(dialog).toHaveCount(0)
    await expect(open).toBeFocused()
    await open.click()
    await expect(dialog.locator('pre')).toHaveText('Approval needed')
    await dialog.getByRole('button', { name: 'Close', exact: true }).click()
    await expect(open).toBeFocused()
    await details.getByRole('button', { name: 'Close details' }).click()
    await expect(details).toHaveCount(0)
    expect(lookups).toEqual([])
    // A format with no reader still opens the details, as before.
    await page.goto('/files/shared')
    await shared.getByRole('link', { name: 'Unknown.bin', exact: true }).click()
    await expect(details).toContainText('Unknown.bin')
    await expect(open).toHaveCount(0)
    await expect(page.getByRole('dialog')).toHaveCount(0)
    expect(bad).toEqual([])
  })
}

test('opening a shared Markdown file keeps edits safe and refuses an old link after a move', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'smd')
  await makeUser(baseURL!, owner)
  const o = await api(baseURL!, owner, password)
  await o.call('PUT', '/files/content?path=%2FNotes.md', Buffer.from('# Morning notes'))
  await o.call('POST', '/shares', { path: '/Notes.md', type: 'link', permissions: 1 })
  const bad = watchPolicy(page)
  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto('/files/shared/links')
  const link = page.getByRole('list', { name: 'Links' }).getByRole('link', { name: 'Notes.md', exact: true })
  const before = (await link.getAttribute('href'))!
  await link.click()
  const reader = page.getByRole('dialog', { name: 'Notes.md', exact: true })
  await expect(reader.getByRole('heading', { name: 'Morning notes' })).toBeVisible()
  await reader.getByRole('button', { name: 'Edit', exact: true }).click()
  const source = reader.getByRole('textbox', { name: 'Markdown' })
  await source.fill('My unsaved notes')
  if (isPhone(info)) await page.goBack()
  else await page.keyboard.press('Escape')
  const ask = page.getByRole('dialog', { name: 'Discard changes' })
  await ask.getByRole('button', { name: 'Cancel' }).click()
  await expect(source).toHaveValue('My unsaved notes')
  await reader.getByRole('button', { name: 'Details', exact: true }).click()
  await ask.getByRole('button', { name: 'Discard changes', exact: true }).click()
  await expect(ask).toHaveCount(0)
  await expect(reader).toHaveCount(0)
  const details = page.getByRole('complementary', { name: 'Details' })
  const open = details.getByRole('button', { name: 'Open', exact: true })
  await expect(open).toBeFocused()
  // Real keystrokes must start at Open without the test focusing it.
  await page.keyboard.press('ArrowDown')
  await expect(open).toBeFocused()
  await page.keyboard.press('F2')
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(open).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(reader.getByRole('heading', { name: 'Morning notes' })).toBeVisible()
  await reader.getByRole('button', { name: 'Details', exact: true }).click()
  await expect(reader).toHaveCount(0)
  await expect(open).toBeFocused()
  await details.getByRole('button', { name: 'Close details' }).click()
  await expect(details).toHaveCount(0)

  // Both the old id at another name and a replacement at this name
  // remain readable to the owner. The old selection must open neither.
  await o.call('POST', '/files/move', { from: '/Notes.md', to: '/Archive.md' })
  await o.call('PUT', '/files/content?path=%2FNotes.md', Buffer.from('# Replacement'))
  await o.dispose()
  await page.goto(before)
  await expect(page.getByText("This file or folder doesn't exist, or isn't shared with you any more")).toBeVisible()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(details).toHaveCount(0)
  expect(bad).toEqual([])
})
