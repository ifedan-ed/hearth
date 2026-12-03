// How the apps are organised (docs/decisions.md): the one order the
// launcher shows them in, their groups (and nothing to make), what lives
// inside another app (Signing in PDF, the Library in Files), the
// addresses that moved, and a person's own order of the apps (Appearance)
// with the admins' default (Theming). Desktop and phone, light and dark.
// The launcher's own behaviour (keys, find, recent apps, the phone's
// sheet) is launcher.spec.ts.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { adminPassword, api, gotoSettings, isPhone, makeUser, nav, password, signIn, signedIn, unique, watchPolicy } from './helpers'

// Hearth's order, as the migration writes it.
const DEFAULT = ['home', 'mail', 'calendar', 'contacts', 'tasks', 'files', 'notes', 'teams', 'spaces', 'pdf', 'passwords']
// The launcher's lead as the registrations place the apps the list does
// not name: Talk after Mail, the Copilot after Files (Maintainer, 2026-11-29:
// it is in the first eight), then Photos, then Notes; each where the
// person has it.
const LEAD = ['Dashboard', 'Mail', 'Talk', 'Calendar', 'Contacts', 'Tasks', 'Files', 'Copilot', 'Photos', 'Notes']
const leadOf = (names: string[]) => LEAD.filter((n) => names.includes(n))

// person makes an account in a team (so it has Spaces) and signs in.
async function person(page: Page, baseURL: string, info: TestInfo, base: string) {
  const name = unique(info, base)
  await makeUser(baseURL, name)
  const a = await api(baseURL, name, password)
  await a.call('POST', '/teams', { name: `Crew ${name}` })
  await a.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  // Loaded afresh, so the page carries the signed-in data (#boot), as
  // every later page does.
  await page.goto('/')
  await signedIn(page)
  return name
}

// view saves what the window shows (the helpers' shot takes the whole
// page, which for a menu over a short window is mostly not the menu).
async function view(page: Page, info: TestInfo, name: string) {
  await page.waitForLoadState('networkidle', { timeout: 5_000 }).catch(() => {})
  await page.screenshot({ path: `screenshots/${info.project.name}/${name}.png` })
}

const plain = (s: string) => s.replace(/, \d+ unread$/, '').replace(/\s*\d+$/, '').trim()

// readMenu opens the launcher and reads it: the first apps as its grid
// shows them, and every app under its group's caption ("All apps", left
// open).
async function readMenu(page: Page) {
  await page.getByRole('button', { name: 'Apps', exact: true }).click()
  const all = page.getByRole('navigation', { name: 'All apps' })
  await expect(all).toBeVisible()
  const apps = (await all.getByRole('link').allInnerTexts()).map(plain)
  await all.getByRole('button', { name: 'All apps' }).click()
  const groups: Record<string, string[]> = {}
  for (const g of await all.locator('section').all()) groups[await g.locator('h4').innerText()] = (await g.getByRole('link').allInnerTexts()).map(plain)
  return { apps, groups }
}
// launcherApps is the launcher's grid alone, read and closed again.
async function launcherApps(page: Page) {
  await page.getByRole('button', { name: 'Apps', exact: true }).click()
  const apps = (await page.getByRole('navigation', { name: 'All apps' }).getByRole('link').allInnerTexts()).map(plain)
  await page.keyboard.press('Escape')
  return apps
}
const closeMenu = (page: Page) => page.keyboard.press('Escape')

// inOrder keeps only the entries of got that want names: the known apps
// in their known order, wherever a later app (Deck, Photos) takes its
// place among them. A test about the ordering rules should not break
// when an app is added; a missing or misplaced known app still fails.
const inOrder = (got: string[], want: string[]) => got.filter((x) => want.includes(x))

// bootApps is the order the page itself came with (nothing is asked for
// after the first paint).
const bootApps = (page: Page) => page.evaluate(() => JSON.parse(document.getElementById('boot')!.textContent!).theming.apps as { order: string[]; hidden: string[] })

test('the launcher lists every app once in the one order, with its groups and nothing to make', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await person(page, baseURL!, info, 'ap')
  // PDF needs its engine and Passwords its Vaultwarden: listed when the
  // test server has them.
  const booted = await page.evaluate(() => JSON.parse(document.getElementById('boot')!.textContent!).apps as { id: string; name: string }[])
  const has = booted.map((a) => a.id)
  // Every app the person has, by name: each is shown exactly once.
  const every = booted.map((a) => a.name).sort()
  const pdf = has.includes('pdf')
  const tools = [...(pdf ? ['PDF'] : []), ...(has.includes('passwords') ? ['Passwords'] : [])]
  // Talk sits beside Mail in Communicate (docs/plans/talk.md, section 5)
  // where it is on.
  const talk = has.includes('talk') ? ['Talk'] : []
  const lead = ['Dashboard', 'Mail', ...talk, 'Calendar', 'Contacts', 'Tasks', 'Files']

  // The header has no row of apps: the launcher's button, the name,
  // search, and the right-hand buttons.
  await expect(page.getByRole('navigation', { name: 'Apps', exact: true })).toHaveCount(0)
  await page.locator('.topbar').screenshot({ path: `screenshots/${info.project.name}/apps-header.png` })

  const m = await readMenu(page)
  // The grid: the first eight of the one order, no app twice.
  expect(m.apps.length).toBeLessThanOrEqual(8)
  expect(new Set(m.apps).size).toBe(m.apps.length)
  expect(m.apps.slice(0, lead.length)).toEqual(lead)
  // The Copilot right after Files, among the first eight (Maintainer,
  // 2026-11-29); Spaces, an everyday app for anyone in a space (Maintainer,
  // 2026-12-02; HearthModule.everyday), takes the grid's last place when
  // the order leaves it out. This person's team has a space, so with the
  // Copilot and Talk the eight are full and Spaces takes the Copilot's
  // place (which of the two the eighth tile should be waits for Maintainer:
  // docs/todo.md, Tests).
  const eighth = has.includes('spaces') && lead.length === 7 ? 'Spaces' : 'Copilot'
  if (has.includes('copilot')) expect(m.apps[lead.length]).toBe(eighth)
  if (has.includes('spaces')) expect(m.apps).toContain('Spaces')
  // Under "All apps": every app once, the known ones in their groups (the
  // dashboard, which has none, leads the first).
  expect(Object.values(m.groups).flat().sort()).toEqual(every)
  const groups: Record<string, string[]> = {
    Communicate: ['Dashboard', 'Mail', ...talk],
    Organise: ['Calendar', 'Contacts', 'Tasks', 'Teams'],
    // The Copilot is an app of its own where it is set up and on
    // (Maintainer, 2026-11-26), as well as the header's panel.
    Work: ['Files', ...(has.includes('copilot') ? ['Copilot'] : []), 'Notes', 'Spaces'],
    ...(tools.length ? { Tools: tools } : {}),
  }
  for (const [g, apps] of Object.entries(groups)) expect(inOrder(m.groups[g] ?? [], apps), g).toEqual(apps)
  // What lives inside another app is no entry.
  const all = page.getByRole('navigation', { name: 'All apps' })
  for (const gone of ['Signing', 'Library', 'Office']) await expect(all.getByRole('link', { name: gone, exact: true })).toHaveCount(0)
  // Nothing that can be made is in the launcher (Maintainer, 2026-11-25:
  // making things is Files' own New menu).
  await expect(page.getByRole('navigation', { name: 'Create' })).toHaveCount(0)
  await expect(page.locator('.launcher').getByRole('button', { name: 'New', exact: true })).toHaveCount(0)
  const pop = page.locator('.launcher')
  // Every icon is drawn (none is an empty square).
  expect(await pop.locator('svg:not(:has(path[d]))').count()).toBe(0)
  // The launcher is inside the window.
  const box = (await pop.boundingBox())!, vp = page.viewportSize()!
  expect(box.x).toBeGreaterThanOrEqual(0)
  expect(box.x + box.width).toBeLessThanOrEqual(vp.width)
  expect(box.y + box.height).toBeLessThanOrEqual(vp.height)
  await view(page, info, 'apps-menu')
  await page.emulateMedia({ colorScheme: 'dark' })
  await view(page, info, 'apps-menu-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  await closeMenu(page)

  // A short window: the launcher scrolls inside itself, and its last
  // entry can still be reached and used.
  await page.setViewportSize({ width: vp.width, height: 420 })
  await page.getByRole('button', { name: 'Apps', exact: true }).click()
  await all.getByRole('button', { name: 'All apps' }).click()
  const fit = await pop.evaluate((el) => {
    const body = el.querySelector('.launcher-body')!
    return { bottom: el.getBoundingClientRect().bottom, scrolls: body.scrollHeight > body.clientHeight, inner: innerHeight }
  })
  expect(fit.bottom).toBeLessThanOrEqual(fit.inner)
  expect(fit.scrolls).toBe(true)
  await view(page, info, 'apps-menu-short')
  const last = all.getByRole('link').last()
  await last.scrollIntoViewIfNeeded()
  await last.click()
  await expect(page.getByRole('navigation', { name: 'All apps' })).toBeHidden()
  await page.setViewportSize(vp)
  expect(policy).toEqual([])
})

test('Signing inside PDF, the Library inside Files', async ({ page, baseURL }, info) => {
  await person(page, baseURL!, info, 'in')
  test.skip(!(await page.evaluate(() => !!JSON.parse(document.getElementById('boot')!.textContent!).pdf)), 'needs the PDF engine (scripts/build-pdf-engine.sh)')
  await page.goto('/pdf')
  await expect(page.getByRole('heading', { name: 'Recent PDFs', level: 1 })).toBeVisible()
  const n = await nav(page, 'PDF')
  await expect(n.getByRole('button', { name: 'New PDF' })).toBeVisible()
  // PDF's own entries, then Signing's under its caption.
  expect(await n.locator('.nav-item-name, .nav-caption').allInnerTexts()).toEqual(expect.arrayContaining(['Recent', 'Merge', 'Signing', 'To sign', 'Sent', 'Request signatures', 'Sign a PDF', 'My signatures', 'Certificates', 'Verify']))
  await view(page, info, 'apps-pdf-nav')
  await n.getByRole('link', { name: 'Sent' }).click()
  await expect(page).toHaveURL(/\/pdf\/signing\/sent$/)
  await expect(page.getByRole('heading', { name: 'Sent', level: 1 })).toBeVisible()
  if (!isPhone(info)) {
    // Still the PDF app: its icon is the open one, its navigation stays.
    await expect(page.getByRole('navigation', { name: 'PDF' }).getByRole('link', { name: 'Sent' })).toHaveAttribute('aria-current', 'page')
    await expect(page.getByRole('navigation', { name: 'PDF' }).getByRole('link', { name: 'Recent' })).not.toHaveAttribute('aria-current', 'page')
  }
  await view(page, info, 'apps-pdf-signing')
  await page.emulateMedia({ colorScheme: 'dark' })
  await view(page, info, 'apps-pdf-signing-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  // Merge opens its tool over the PDF home, from the navigation.
  await (await nav(page, 'PDF')).getByRole('link', { name: 'Merge' }).click()
  await expect(page.getByRole('dialog', { name: 'PDFs to merge' })).toBeVisible()
  await page.keyboard.press('Escape')

  await page.goto('/files')
  const f = await nav(page, 'Files')
  await f.getByRole('link', { name: 'Library' }).click()
  await expect(page).toHaveURL(/\/files\/library$/)
  await expect(page.getByRole('heading', { name: 'Library', level: 1 })).toBeVisible()
  await expect(page.getByRole('tab', { name: 'Books' })).toBeVisible()
  await view(page, info, 'apps-files-library')
  // Files' own foot (trash, space used) is still there beside it.
  await expect((await nav(page, 'Files')).getByRole('link', { name: 'Trash' })).toBeVisible()
})

test('addresses that moved still open', async ({ page, baseURL }, info) => {
  const me = await person(page, baseURL!, info, 'mv')
  const boot = await page.evaluate(() => JSON.parse(document.getElementById('boot')!.textContent!) as { pdf?: unknown; copilot: boolean })
  const moved: [string, string, string?][] = [['/reader', '/files/library', 'Library']]
  if (boot.pdf) {
    moved.push(
      ['/signing', '/pdf/signing', 'To sign'], ['/signing/sent', '/pdf/signing/sent', 'Sent'], ['/signing/new', '/pdf/signing/new'],
      ['/signing/sign', '/pdf/signing/sign'], ['/signing/signatures', '/pdf/signing/signatures'],
      ['/signing/certificates', '/pdf/signing/certificates'], ['/signing/verify', '/pdf/signing/verify'],
    )
    // A request's own page, as the notification about it links to it.
    const signer = unique(info, 'sg')
    await makeUser(baseURL!, signer)
    const a = await api(baseURL!, me, password)
    const put = await page.request.put('/api/v1/files/content?path=%2FLease.pdf', { data: readFileSync(new URL('fixtures/doc.pdf', import.meta.url)), headers: { 'X-CSRF-Token': await page.evaluate(() => JSON.parse(document.getElementById('boot')!.textContent!).csrf) } })
    expect(put.status()).toBeLessThan(300)
    const r = await a.call('POST', '/signing/requests', { fileId: (await put.json()).id, name: 'Lease', ordered: false, signers: [{ username: signer, verify: 'account' }],
      fields: [{ signer: 0, kind: 'signature', box: { page: 1, x: 100, y: 100, w: 160, h: 40 } }] })
    await a.dispose()
    moved.push([`/signing/requests/${r.id}`, `/pdf/signing/requests/${r.id}`, 'Lease'])
    // With its query kept (the file a tool was opened for).
    moved.push([`/signing/verify?file=${r.fileId}`, `/pdf/signing/verify?file=${r.fileId}`])
  }
  for (const [from, to, heading] of moved) {
    await page.goto('/files')
    await page.goto(from)
    await expect(page, from).toHaveURL(new RegExp(to.replace(/[?/]/g, '\\$&') + '$'))
    await expect(page.getByText('Not found'), from).toHaveCount(0)
    if (heading) await expect(page.getByRole('heading', { name: heading, level: 1 })).toBeVisible()
    // The old address left no step behind: Back goes to where one was.
    await page.goBack()
    await expect(page, `back from ${from}`).toHaveURL(/\/files$/)
  }
  // What did not move: the reading view, the PDF tools, the Copilot's
  // screen and a signer's link keep their addresses (the file and the
  // token here are made up; only where the address leads is checked).
  for (const same of ['/reader/999999', '/pdf', '/sign/not-a-token', ...(boot.copilot ? ['/copilot'] : [])]) {
    await page.goto(same)
    await page.waitForLoadState('networkidle')
    expect(new URL(page.url()).pathname, same).toBe(same)
  }
  if (boot.copilot) await expect(page.getByRole('heading', { name: 'How can I help?' })).toBeVisible()
})

test('a person orders and hides their own apps; another account is unaffected', async ({ page, browser, baseURL }, info) => {
  const policy = watchPolicy(page)
  const me = await person(page, baseURL!, info, 'or')
  const other = unique(info, 'ot')
  await makeUser(baseURL!, other)
  const mine = await api(baseURL!, me, password)
  const nb = await mine.call('POST', '/notes/notebooks', { name: 'Garden' })
  await mine.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title: 'Quince jelly' })

  expect((await bootApps(page)).order).toEqual(DEFAULT)
  await gotoSettings(page, 'Appearance')
  const list = page.getByRole('list', { name: 'Apps' })
  const rows = () => list.getByRole('listitem').locator('.app-order-name').allInnerTexts()
  // The list is drawn once the settings have been read.
  await expect(list.getByRole('listitem').first()).toBeVisible()
  const before = await rows()
  // Talk, where it is on, follows Mail (docs/plans/talk.md, section 5).
  const talk = before.includes('Talk') ? ['Talk'] : []
  const core = ['Dashboard', 'Mail', ...talk, 'Calendar', 'Contacts', 'Tasks', 'Files', 'Notes', 'Teams', 'Spaces']
  expect(inOrder(before, core)).toEqual(core)
  const lead = leadOf(before)
  expect(before.slice(0, lead.length)).toEqual(lead)
  const reset = page.getByRole('button', { name: 'Reset', exact: true })
  await expect(reset).toBeDisabled()
  await list.scrollIntoViewIfNeeded()
  await view(page, info, 'apps-order')

  // By keyboard: Files up to second. The handle keeps the focus, the
  // launcher follows at once, and it is kept with the account.
  const handle = (name: string) => list.getByRole('button', { name: new RegExp(`^Move ${name},`) })
  await handle('Files').focus()
  for (let i = 0; i < before.indexOf('Files') - 1; i++) {
    await page.keyboard.press('ArrowUp')
    await expect(handle('Files')).toBeFocused()
  }
  await expect(handle('Files')).toHaveAccessibleName(`Move Files, 2 of ${before.length}`)
  expect((await rows()).slice(0, 3)).toEqual(['Dashboard', 'Files', 'Mail'])
  await expect(reset).toBeEnabled()
  await expect.poll(async () => (await launcherApps(page)).slice(0, 3)).toEqual(['Dashboard', 'Files', 'Mail'])

  // By dragging the handle: Tasks to the top.
  const from = (await handle('Tasks').boundingBox())!, to = (await handle('Dashboard').boundingBox())!
  await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2)
  await page.mouse.down()
  await page.mouse.move(from.x + from.width / 2, to.y + to.height / 2, { steps: 8 })
  await expect(list.getByRole('listitem').first()).toContainText('Tasks')
  await page.mouse.up()
  await expect.poll(async () => (await rows()).slice(0, 4)).toEqual(['Tasks', 'Dashboard', 'Files', 'Mail'])

  // Hide Notes: out of the launcher.
  await list.getByRole('checkbox', { name: 'Show Notes' }).uncheck()
  await expect(list.getByRole('checkbox', { name: 'Show Notes' })).not.toBeChecked()
  await list.scrollIntoViewIfNeeded()
  await view(page, info, 'apps-order-changed')
  await page.emulateMedia({ colorScheme: 'dark' })
  await view(page, info, 'apps-order-changed-dark')
  await page.emulateMedia({ colorScheme: 'light' })

  // It comes with the page, so nothing reorders after the first paint.
  await page.goto('/')
  await signedIn(page)
  const sent = await bootApps(page)
  expect(sent.order.slice(0, 4)).toEqual(['tasks', 'home', 'files', 'mail'])
  expect(sent.hidden).toEqual(['notes'])
  const m = await readMenu(page)
  expect(m.apps.slice(0, 5 + talk.length)).toEqual(['Tasks', 'Dashboard', 'Files', 'Mail', ...talk, 'Calendar'])
  expect(Object.values(m.groups).flat()).not.toContain('Notes')
  // The groups stay; inside each the person's order holds.
  expect(inOrder(m.groups.Organise, ['Tasks', 'Calendar', 'Contacts', 'Teams'])).toEqual(['Tasks', 'Calendar', 'Contacts', 'Teams'])
  expect(inOrder(m.groups.Work, ['Files', 'Notes', 'Spaces'])).toEqual(['Files', 'Spaces'])
  await view(page, info, 'apps-menu-own-order')
  await closeMenu(page)

  // A hidden app still opens by its address and from search.
  await page.goto('/notes')
  await expect(page.getByText('Not found')).toHaveCount(0)
  await expect(page).toHaveURL(/\/notes/)
  await expect(page.getByRole('button', { name: 'New page' }).or(page.getByRole('button', { name: 'Open navigation' })).first()).toBeVisible()
  await page.goto('/')
  if (isPhone(info)) await page.getByRole('button', { name: 'Search' }).click()
  await page.getByRole('combobox', { name: 'Search' }).fill('quince')
  await page.getByRole('option', { name: /Quince jelly Garden/ }).click()
  await expect(page).toHaveURL(/\/notes\/p\//)

  // The other account has Hearth's order, untouched.
  const ctx = await browser.newContext({ viewport: page.viewportSize()! })
  const second = await ctx.newPage()
  await signIn(second, other, password)
  await signedIn(second)
  expect(await bootApps(second)).toEqual({ order: DEFAULT, hidden: [] })
  const sm = await readMenu(second)
  expect(inOrder(sm.groups.Work, ['Files', 'Notes', 'Spaces'])).toEqual(['Files', 'Notes'])
  await ctx.close()

  // Reset: back to the admins' order, with no list of one's own kept.
  await gotoSettings(page, 'Appearance')
  await reset.click()
  await expect(reset).toBeDisabled()
  await expect.poll(rows).toEqual(before)
  await expect(list.getByRole('checkbox', { name: 'Show Notes' })).toBeChecked()
  expect((await mine.call('GET', '/me/theming')).apps).toEqual({ custom: false, order: [], hidden: [] })
  await page.reload()
  expect(await bootApps(page)).toEqual({ order: DEFAULT, hidden: [] })
  await mine.dispose()
  expect(policy).toEqual([])
})

test('admins set the default order of the apps', async ({ page, browser, baseURL }, info) => {
  // Someone with an order of their own, made before the admins change
  // the default.
  const own = unique(info, 'ow')
  await makeUser(baseURL!, own)
  const o = await api(baseURL!, own, password)
  const theirs = await o.call('GET', '/me/theming')
  await o.call('PUT', '/me/theming', { ...theirs, apps: { custom: true, order: ['mail', 'home'], hidden: [] } })
  const admin = await api(baseURL!, 'admin', adminPassword())
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/theming')
    const list = page.getByRole('list', { name: 'Apps' })
    await expect(list.getByRole('listitem').first()).toContainText('Dashboard')
    const reset = page.getByRole('button', { name: 'Reset', exact: true })
    await expect(reset).toBeDisabled()
    await list.scrollIntoViewIfNeeded()
    await view(page, info, 'apps-order-admin')
    // Files first (Home key), Teams hidden by default.
    await list.getByRole('button', { name: /^Move Files,/ }).focus()
    await page.keyboard.press('Home')
    await expect(list.getByRole('listitem').first()).toContainText('Files')
    await list.getByRole('checkbox', { name: 'Show Teams' }).uncheck()
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByText('Saved')).toBeVisible()
    // The admin has no team space: Spaces is not a row here, and keeps its
    // place in the stored default all the same.
    const saved = (await admin.call('GET', '/theming')).apps as { order: string[]; hidden: string[] }
    expect(saved.order[0]).toBe('files')
    expect(saved.order).toContain('spaces')
    expect(saved.hidden).toEqual(['teams'])

    // Everyone who has not made their own order follows it...
    const fresh = unique(info, 'fr')
    await makeUser(baseURL!, fresh)
    const ctx = await browser.newContext({ viewport: page.viewportSize()! })
    const p2 = await ctx.newPage()
    await signIn(p2, fresh, password)
    await signedIn(p2)
    const m = await readMenu(p2)
    expect(m.groups.Work[0]).toBe('Files')
    expect(m.groups.Organise).not.toContain('Teams')
    expect(m.apps[0]).toBe('Files')
    await p2.goto('/teams')
    await expect(p2.getByText('Not found')).toHaveCount(0)
    await ctx.close()
    // ...and the one who has keeps theirs.
    expect((await o.call('GET', '/auth/me')).theming.apps).toEqual({ order: ['mail', 'home'], hidden: [] })

    // Reset puts Hearth's order back.
    await page.reload()
    await expect(reset).toBeEnabled()
    await reset.click()
    await expect(list.getByRole('listitem').first()).toContainText('Dashboard')
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByText('Saved')).toBeVisible()
    // Reset writes the registry's whole order: the migration's list with
    // the apps added since (Photos) in their places.
    const reset2 = (await admin.call('GET', '/theming')).apps as { order: string[]; hidden: string[] }
    expect(reset2.hidden).toEqual([])
    expect(reset2.order.filter((id) => DEFAULT.includes(id))).toEqual(DEFAULT)
  } finally {
    // The tests share one server: the default goes back whatever happened.
    // (A fresh sign-in: changing theming asks for a recent password.)
    const again = await api(baseURL!, 'admin', adminPassword())
    const t = await again.call('GET', '/theming')
    await again.call('PUT', '/theming', { ...t, apps: { order: DEFAULT, hidden: [] } })
    await again.dispose()
    await admin.dispose()
    await o.dispose()
  }
})
