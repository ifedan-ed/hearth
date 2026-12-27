// Links people cannot open (shell/NoAccess.tsx; docs/decisions.md, "No
// access, and asking to join"). Every module's links
// (src/modules/links.cases.json, kept whole by links.test.ts) opened as
// their owner through sign-in, as a stranger, as a person without the app
// and as a guest: always a page that says something, never a bare "Not
// found", a blank page or a spinner that stays. Then a space one is
// not in (asking to join, approving, declining, switching account), and
// coming back to the link after each way of signing in. Screenshots
// no-access-*.
import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'
import { api, fillSignIn, makeUser, password, shot, signIn, signedIn, totp, unique, uploadFile } from './helpers'
import { linkIn, mailOn, newest } from './mailbox'

type Case = { path: string; says: string | string[] | null }
const cases = JSON.parse(readFileSync(new URL('../src/modules/links.cases.json', import.meta.url), 'utf8')) as Record<string, Case[]>
const all = Object.entries(cases).flatMap(([id, list]) => list.map((c) => ({ id, ...c })))

const NONE = '999999999'
// missing fills a link's names with things that do not exist.
const missing = (path: string) => path.replace(':event', `${NONE}%2Fnone.ics%2F`).replace(/:(contact|task)/, `${NONE}/none.ics`).replace(':note', 'none')
  .replace(':space', 'no-such-space').replace(/:\w+/g, NONE)

// settled waits for the screen to have something to say and checks it is
// not one of the faults: blank, loading for ever, a bare "Not found", a
// screen that failed.
async function settled(page: Page, what: string) {
  const body = page.locator('.shell-body')
  // (Attached, not visible: a phone's open chat covers it, fixed.)
  await expect(body, `${what}: the shell`).toBeAttached()
  await expect(body.locator('.loading:visible'), `${what}: still loading`).toHaveCount(0, { timeout: 20_000 })
  await expect.poll(async () => (await body.innerText()).trim().length, { message: `${what}: blank` }).toBeGreaterThan(0)
  await expect(body.getByText(/^Not found$/), `${what}: a bare "Not found"`).toHaveCount(0)
  // Nor the server's refusal in its own words.
  await expect(body.getByText(/^Not allowed$/), `${what}: a bare "Not allowed"`).toHaveCount(0)
  await expect(body.getByText('This page could not be shown'), what).toHaveCount(0)
}

const refused = (page: Page) => page.locator('.shell-body [data-no-access]:visible')

// says checks a link's page against its line, and gives the page's words.
async function says(page: Page, c: Case, what: string): Promise<string> {
  await settled(page, what)
  if (c.says === null) return ''
  const lines = [c.says].flat()
  const line = page.locator('.shell-body').getByText(new RegExp(lines.map((l) => l.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|'))).first()
  await expect(line, `${what}: ${lines.join(' or ')}`).toBeVisible()
  return (await refused(page).count()) ? (await refused(page).first().innerText()) : ''
}

type Links = { path: string; shows: string }[]
// garden is one person's things of every kind, all private: their links,
// and what each shows its owner. fill makes a listed address one of them.
async function garden(baseURL: string, who: string) {
  const a = await api(baseURL, who, password)
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id as number
  const book = (await a.call('GET', '/pim/collections?kind=addressbook')).collections[0].id as number
  const event = await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Seed swap', start: '2027-03-27T09:00:00', end: '2027-03-27T10:00:00', timeZone: 'Europe/Berlin' })
  await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Plot call', start: '2027-06-27T09:00:00', end: '2027-06-27T10:00:00', timeZone: 'Europe/Berlin', location: 'https://us02web.zoom.us/j/5550100' })
  const meeting = (await a.call('GET', '/meetings/coming')).meetings.find((m: { title: string }) => m.title === 'Plot call')
  const interview = await a.call('POST', '/interviews', { title: 'Garden apprentices', day: '2032-03-27', zone: 'Europe/Berlin' })
  const season = await a.call('POST', '/interview-seasons', { title: 'Garden season' })
  const task = await a.call('POST', '/tasks', { list: cal, task: { summary: 'Order bulbs' } })
  const contact = await a.call('POST', '/contacts', { book, contact: { fn: 'Pat Card' } })
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Garden' })
  const note = await a.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title: 'Quince jelly' })
  const board = await a.call('POST', '/deck/boards', { title: 'Allotment', color: '31CC7C' })
  const table = await a.call('POST', '/tables', { title: 'Seeds in stock', template: 'custom' })
  const form = await a.call('POST', '/forms', { title: 'Volunteers' })
  const team = (await a.call('POST', '/teams', { name: `Garden Club ${who}` })).team
  const space = await a.call('GET', `/space-of-team/${team.id}`)
  const list = await a.call('POST', `/spaces/${space.id}/lists`, { title: 'Events', template: 'events' })
  const room = await a.call('POST', '/talk/rooms', { kind: 'group', name: 'Growers', members: [], standard: true }).catch(() => null)
  const nine = [{ from: '09:00', to: '17:00' }]
  const bookingPage = await a.call('POST', '/appointments/pages', { title: 'Plot visit', active: true, calendarId: cal, rules: {
    description: '', durations: [30], location: 'Gate', link: '', questions: [], busyCalendars: [cal], zone: 'Europe/London',
    weekly: [[], nine, nine, nine, nine, nine, []], overrides: [], bufferBefore: 0, bufferAfter: 0, minNotice: 0, maxPerDay: 0, horizon: 30, step: 30, reminder: 60 } })
  const poll = await a.call('POST', '/appointments/polls', { title: 'Summer fete', description: '', location: '', zone: 'Europe/London', calendarId: cal,
    options: [{ start: '2027-06-05T10:00:00Z', end: '2027-06-05T12:00:00Z' }] })
  await a.dispose()
  const file = await uploadFile(baseURL, who, '/Lease.pdf', readFileSync(new URL('fixtures/doc.pdf', import.meta.url)))
  const at = (x: { uri: string }, of: number) => `${of}/${encodeURIComponent(x.uri)}`
  const ids: Record<string, string> = {
    interview: String(interview.id), season: String(season.id),
    event: encodeURIComponent(`${cal}/${event.uri}/`), task: at(task, task.list ?? cal), contact: at(contact, contact.book ?? book), note: note.id, section: String(nb.sections[0].id),
    board: String(board.id), table: String(table.id), form: String(form.id), team: String(team.id), space: space.slug, list: String(list.id), room: String(room?.id ?? NONE),
    bookingPage: String(bookingPage.id), poll: String(poll.id), meeting: meeting.key, file: String(file), none: NONE,
  }
  const fill = (path: string) => path.replace(/:(\w+)/g, (_, k: string) => ids[k])
  const links: Links = [
    { path: `/spaces/${space.slug}/lists/${list.id}`, shows: 'Events' },
    { path: `/deck/board/${board.id}`, shows: 'Allotment' },
    { path: `/tables/${table.id}`, shows: 'Seeds in stock' },
    { path: `/forms/${form.id}`, shows: 'Volunteers' },
    { path: `/teams/${team.id}`, shows: `Garden Club ${who}` },
    { path: `/notes/p/${note.id}`, shows: 'Quince jelly' },
    { path: fill('/tasks/t/:task'), shows: 'Order bulbs' },
    { path: fill('/contacts/c/:contact'), shows: 'Pat Card' },
    { path: fill('/calendar/day/2027-03-27?event=:event'), shows: 'Seed swap' },
    { path: `/appointments/polls/${poll.id}`, shows: 'Summer fete' },
    { path: `/meetings/${meeting.key}`, shows: 'Plot call' },
    { path: `/meetings/interviews/${interview.id}`, shows: 'Garden apprentices' },
    { path: `/meetings/interviews/season/${season.id}`, shows: 'Garden season' },
    { path: `/files/id/${file}`, shows: 'Lease.pdf' },
    { path: '/settings/security', shows: 'Two-factor and passkeys' },
    ...(room ? [{ path: `/talk/r/${room.id}`, shows: 'Growers' }] : []),
  ]
  return { links, fill, space: space as { id: number; slug: string; title: string }, list: list.id as number, team: team.id as number }
}

test('every link opened signed out lands on its page after signing in', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const who = unique(info, 'nal')
  await makeUser(baseURL!, who)
  const { links } = await garden(baseURL!, who)
  for (const l of links) {
    await page.context().clearCookies()
    await page.goto(l.path)
    await fillSignIn(page, who, password)
    await settled(page, l.path)
    await expect(page.locator('body').getByText(l.shows).filter({ visible: true }).or(page.locator(`input[value="${l.shows}"]:visible`)).first(), l.path).toBeVisible()
    await expect(refused(page), l.path).toHaveCount(0)
    // The address is the link's, but where its screen goes on from it
    // (a file's own folder).
    if (!l.path.startsWith('/files/id/')) expect(new URL(page.url()).pathname, l.path).toBe(new URL(l.path, baseURL).pathname)
  }
})

test("someone else's links say so, exactly as links to nothing do", async ({ page, baseURL }, info) => {
  test.setTimeout(420_000)
  const owner = unique(info, 'nao')
  const stranger = unique(info, 'nas')
  await makeUser(baseURL!, owner)
  await makeUser(baseURL!, stranger, { displayName: 'Stan Stranger' })
  const { fill } = await garden(baseURL!, owner)
  await signIn(page, stranger, password)
  await signedIn(page)
  for (const c of all) {
    const real = fill(c.path)
    await page.goto(real)
    const theirs = await says(page, c, real)
    if (theirs && c.id !== 'devices') {
      expect(theirs, real).toContain(`Signed in as Stan Stranger (${stranger})`)
      await expect(refused(page).getByRole('button', { name: 'Switch account' }), real).toBeVisible()
      await expect(refused(page).getByRole('link', { name: 'Dashboard' }), real).toBeVisible()
    }
    if (real === c.path) continue
    await page.goto(missing(c.path))
    expect(await says(page, c, missing(c.path)), `${real} reads as a link to nothing`).toBe(theirs)
  }
  // Settings and Administration by name; an address nothing owns is the
  // one plain "Not found".
  await page.goto('/no-such-place')
  await expect(refused(page)).toContainText('Not found')
  await expect(refused(page).getByRole('link', { name: 'Dashboard' })).toBeVisible()
  await expect(refused(page).getByRole('button')).toHaveCount(0)
})

// Office answers as it would with its engine here (none runs in the
// tests), and a space's own wrong address.
test('a document in Office and an address inside a space say so too', async ({ page, baseURL }, info) => {
  const who = unique(info, 'nof')
  await makeUser(baseURL!, who)
  const a = await api(baseURL!, who, password)
  const team = (await a.call('POST', '/teams', { name: `Garden ${who}` })).team
  const space = await a.call('GET', `/space-of-team/${team.id}`)
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  await page.route('**/api/v1/office/open', (r) => r.fulfill({ status: 404, json: { status: 404, code: 'not_found', message: 'Not found' } }))
  await page.goto(`/office/${NONE}`)
  await settled(page, '/office')
  await expect(refused(page)).toContainText("This file or folder doesn't exist")
  await expect(refused(page).getByRole('button', { name: 'Switch account' })).toBeVisible()
  await shot(page, info, 'no-access-office')
  await page.goto(`/spaces/${space.slug}/no-such-place`)
  await settled(page, 'inside a space')
  await expect(refused(page)).toContainText("This page doesn't exist")
  await expect(refused(page).getByRole('link', { name: 'Home' })).toBeVisible()
})

test('an app that is off for the person says so at every address of it', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const who = unique(info, 'nap')
  await makeUser(baseURL!, who)
  await signIn(page, who, password)
  await signedIn(page)
  // The server says which apps a person has in the page itself: each
  // app's own is taken out of it here, as it would be were it off.
  // (Read after a load: the page signed in on still holds the signed-out
  // page's list, which is empty.)
  await page.reload()
  await signedIn(page)
  const names = await page.evaluate(() => Object.fromEntries((JSON.parse(document.getElementById('boot')!.textContent!).apps as { id: string; name: string }[]).map((a) => [a.id, a.name])))
  let off = ''
  await page.route((u) => u.origin === new URL(baseURL!).origin && !u.pathname.startsWith('/api/') && !u.pathname.startsWith('/assets/'), async (route) => {
    if (route.request().resourceType() !== 'document') return route.fallback()
    const res = await route.fetch()
    const html = (await res.text()).replace(/(<script id="boot"[^>]*>)([\s\S]*?)(<\/script>)/, (_, open: string, json: string, close: string) => {
      const boot = JSON.parse(json)
      boot.apps = boot.apps.filter((a: { id: string }) => a.id !== off)
      return open + JSON.stringify(boot).replace(/</g, '\\u003c') + close
    })
    await route.fulfill({ response: res, body: html })
  })
  // These open by address without the app (HearthModule.reach).
  const reached = ['home', 'spaces', 'photos']
  const theirs = all.filter((x) => names[x.id] && !reached.includes(x.id))
  expect(theirs.length).toBeGreaterThan(10)
  for (const c of theirs) {
    off = c.id
    await page.goto(missing(c.path))
    await settled(page, `${c.id} off, ${c.path}`)
    await expect(refused(page), c.path).toContainText(`${names[c.id]} isn't available to this account`)
  }
  await shot(page, info, 'no-access-app-off')
  off = 'spaces'
  await page.goto('/spaces')
  await settled(page, '/spaces in no space')
  await expect(page.getByRole('heading', { name: 'Spaces', level: 1 })).toBeVisible()
})

test('a guest reads a page that says something at every address', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const guest = unique(info, 'nag')
  await makeUser(baseURL!, guest, { kind: 'guest' })
  await page.goto('/')
  await fillSignIn(page, guest, password)
  await signedIn(page)
  for (const c of all) {
    await page.goto(missing(c.path))
    // The app's own line, or that guests do not have the app.
    await says(page, { ...c, says: c.says && [c.says, "isn't available to this account"].flat() }, `guest, ${c.path}`)
  }
  // Tasks itself: a guest has no Inbox, and its settings are refused.
  await page.goto('/tasks')
  await settled(page, 'guest, /tasks')
  await expect(page.getByText('No tasks here')).toBeVisible()
  // Guests are in Hearth for what was shared with them: they cannot ask.
  await page.goto('/spaces/no-such-space')
  await expect(refused(page)).toContainText("you're not a member")
  await expect(page.getByRole('button', { name: 'Ask to join' })).toHaveCount(0)
})

test("a guest's mailed link comes back to the page it was asked for on", async ({ page, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  const guest = `${unique(info, 'nam')}@hearth.test`
  await makeUser(baseURL!, guest, { kind: 'guest', email: guest })
  await page.goto('/deck/shared')
  await page.getByRole('button', { name: 'Guest sign in' }).click()
  await page.getByLabel('Email').fill(guest)
  await page.getByRole('button', { name: 'Send code' }).click()
  let mail = ''
  await expect.poll(() => (mail = newest(guest, /^Your Hearth Suite code: \d{6}/)), { timeout: 20_000 }).not.toBe('')
  const tab = await page.context().newPage()
  await tab.goto(linkIn(mail, '/signin/code'))
  await expect(tab).toHaveURL(/\/deck\/shared$/)
  await expect(tab.getByRole('heading', { name: 'Shared with you' })).toBeVisible()
})

test('a space one is not in: said, asked to join, let in; switching account comes back to it', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(150_000)
  const owner = unique(info, 'njo')
  const stranger = unique(info, 'njs')
  const other = unique(info, 'njd')
  await makeUser(baseURL!, owner, { displayName: 'Olive Owner' })
  await makeUser(baseURL!, stranger, { displayName: 'Sam Okafor' })
  await makeUser(baseURL!, other, { displayName: 'Dee Clined' })
  const { space, list } = await garden(baseURL!, owner)
  const link = `/spaces/${space.slug}/lists/${list}`

  // Signed out, then in as someone in no space, whose launcher has no
  // Spaces: the page says so, and is the same for a space that is not.
  await page.goto(link)
  await fillSignIn(page, stranger, password)
  await expect(refused(page)).toContainText("This space doesn't exist, or you're not a member")
  const words = await refused(page).innerText()
  expect(words).not.toContain(space.title)
  await shot(page, info, 'no-access-space')
  await page.getByRole('button', { name: 'Ask to join' }).click()
  await expect(refused(page).getByRole('status')).toBeVisible()
  const asked = await refused(page).innerText()
  await shot(page, info, 'no-access-asked')
  await page.goto('/spaces/no-such-space/lists/31')
  await expect(refused(page)).toBeVisible()
  expect(await refused(page).innerText()).toBe(words)
  await page.getByRole('button', { name: 'Ask to join' }).click()
  await expect(refused(page).getByRole('status')).toBeVisible()
  expect(await refused(page).innerText()).toBe(asked)

  const d = await api(baseURL!, other, password)
  await d.call('POST', `/space-at/${space.slug}/join`)
  await d.dispose()

  // The owner is told, and answers on Members.
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const op = await ctx.newPage()
  const o = await api(baseURL!, owner, password)
  await expect.poll(async () => ((await o.call('GET', '/notifications')).items as { subject: string; link: string }[]).filter((n) => n.subject.includes('asks to join')).length).toBe(2)
  const told = ((await o.call('GET', '/notifications')).items as { subject: string; link: string }[]).find((n) => n.subject.startsWith('Sam Okafor asks to join'))!
  await op.goto(told.link)
  await fillSignIn(op, owner, password)
  const waiting = op.getByRole('list', { name: 'Asking to join' })
  const row = waiting.getByRole('listitem').filter({ hasText: 'Sam Okafor' })
  await expect(row).toBeVisible()
  await shot(op, info, 'no-access-requests')
  await waiting.getByRole('listitem').filter({ hasText: 'Dee Clined' }).getByRole('button', { name: 'Decline' }).click()
  await expect(waiting.getByRole('listitem')).toHaveCount(1)
  await row.getByLabel('Role for Sam Okafor').selectOption('edit')
  await row.getByRole('button', { name: 'Approve' }).click()
  await expect(waiting).toHaveCount(0)
  await expect(op.getByRole('list', { name: 'People' }).getByRole('listitem').filter({ hasText: 'Sam Okafor' })).toContainText('Can edit')

  // Let in: the link opens. Taken out again, switching to the owner's
  // account opens it too.
  await page.goto(link)
  await expect(page.getByRole('heading', { name: 'Events' })).toBeVisible()
  const perms = await o.call('GET', `/spaces/${space.id}/permissions?kind=space&object=${space.id}`)
  await o.call('PUT', `/spaces/${space.id}/permissions`, { object: { kind: 'space', id: space.id }, grants: perms.grants.filter((g: { kind: string }) => g.kind !== 'user') })
  await o.dispose()
  await page.goto(link)
  await refused(page).getByRole('button', { name: 'Switch account' }).click()
  await expect(page.getByLabel('Username or email')).toBeVisible()
  await fillSignIn(page, owner, password)
  await expect(page.getByRole('heading', { name: 'Events' })).toBeVisible()
  expect(new URL(page.url()).pathname).toBe(link)
  await ctx.close()
})

test('a space everyone may read opens from its link for someone in no space', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'neo')
  const reader = unique(info, 'ner')
  await makeUser(baseURL!, owner)
  await makeUser(baseURL!, reader)
  const o = await api(baseURL!, owner, password)
  const s = await o.call('POST', '/spaces', { title: `Intranet ${owner}`, template: 'blank', everyone: true })
  try {
    await page.goto(`/spaces/${s.slug}`)
    await fillSignIn(page, reader, password)
    await expect(page.getByRole('heading', { name: `Intranet ${owner}`, level: 1 })).toBeVisible()
  } finally {
    // Its library is in everyone's Files: gone before the next spec, which
    // expects a new account's to be empty.
    await o.call('DELETE', `/spaces/${s.id}`)
    await o.dispose()
  }
})

test('a share that ended says so where its link leads', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'nsh')
  const friend = unique(info, 'nsf')
  await makeUser(baseURL!, owner)
  const f = await makeUser(baseURL!, friend)
  const o = await api(baseURL!, owner, password)
  const dir = await o.call('POST', '/files/folder', { path: '/Plans' })
  const share = await o.call('POST', '/shares', { path: '/Plans', type: 'user', withId: f.id, permissions: 1 })
  const link = `/files/id/${dir.id}`
  await page.goto(link)
  await fillSignIn(page, friend, password)
  await expect(page).toHaveURL(/details=|\/files\/all/)
  await expect(refused(page)).toHaveCount(0)
  const folder = page.url()
  await o.call('DELETE', `/shares/${share.id}`)
  await o.dispose()
  for (const at of [link, folder]) {
    await page.goto(at)
    await expect(refused(page), at).toContainText("isn't shared with you any more")
  }
  await shot(page, info, 'no-access-share')
})

// The other ways in, each back at the link; the organisation's sign-in is
// in sso.spec.ts, a guest's mailed code above.
test.describe('back at the link', () => {
  // board makes an account with a board, and says how it is recognised.
  async function board(page: Page, baseURL: string, who: string, extra: Record<string, unknown> = {}) {
    await makeUser(baseURL, who, extra)
    const a = await api(baseURL, who, password)
    const link = `/deck/board/${(await a.call('POST', '/deck/boards', { title: 'Allotment', color: '31CC7C' })).id}`
    const there = async () => {
      await expect(page.getByRole('heading', { name: 'Allotment' })).toBeVisible()
      expect(new URL(page.url()).pathname).toBe(link)
    }
    return { a, link, there }
  }

  test('after an authenticator app', async ({ page, baseURL }, info) => {
    const who = unique(info, 'n2f')
    const { a, link, there } = await board(page, baseURL!, who)
    const setup = await a.call('POST', '/me/totp/begin') as { secret: string }
    await a.call('POST', '/me/totp/confirm', { code: totp(setup.secret) })
    await a.dispose()
    await page.goto(link)
    await fillSignIn(page, who, password)
    await page.getByLabel('Code').fill(totp(setup.secret, 1))
    await page.getByRole('button', { name: 'Verify' }).click()
    await there()
  })

  test('after a passkey', async ({ page, browserName, baseURL }, info) => {
    test.skip(browserName !== 'chromium', 'the virtual authenticator is Chromium only')
    const who = unique(info, 'npk')
    const { a, link, there } = await board(page, baseURL!, who)
    await a.dispose()
    await page.goto('/')
    const cdp = await page.context().newCDPSession(page)
    await cdp.send('WebAuthn.enable')
    await cdp.send('WebAuthn.addVirtualAuthenticator', {
      options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
    })
    await signIn(page, who, password)
    await signedIn(page)
    await page.goto('/settings/security')
    await page.getByRole('button', { name: 'Add passkey' }).click()
    await expect(page.getByText('Passkey added')).toBeVisible()
    await page.context().clearCookies()
    await page.goto(link)
    await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
    await there()
  })

  // An app's sign-in page (/connect/app/<request>) in somebody else's
  // browser session; the request itself is stood in for.
  test('after changing account on an app sign-in page', async ({ page, baseURL }, info) => {
    const first = unique(info, 'na1')
    const second = unique(info, 'na2')
    await makeUser(baseURL!, first)
    await makeUser(baseURL!, second)
    await page.route('**/api/v1/security/app-signins/r_test', (r) => r.fulfill({ json: {
      app: 'Hearth', device: 'Pixel 9', platform: 'android', server: new URL(baseURL!).host, address: '', sameAddress: true, started: Date.now() * 1000 } }))
    await page.goto('/connect/app/r_test')
    await fillSignIn(page, first, password)
    await expect(page.locator('.connect-from').getByText(first)).toBeVisible()
    await page.getByRole('button', { name: 'Use another account' }).click()
    await expect(page.getByLabel('Username or email')).toBeVisible()
    await fillSignIn(page, second, password)
    await expect(page.locator('.connect-from').getByText(second)).toBeVisible()
    expect(new URL(page.url()).pathname).toBe('/connect/app/r_test')
  })

  test('after a mailed reset', async ({ page, baseURL }, info) => {
    test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
    const who = unique(info, 'nrs')
    const { a, link, there } = await board(page, baseURL!, who, { email: `${who}@hearth.test` })
    await a.dispose()
    await page.goto(link)
    await page.getByLabel('Username or email').fill(who)
    await page.getByRole('button', { name: 'Next', exact: true }).click()
    await page.getByRole('button', { name: 'Forgot password' }).click()
    await page.getByRole('button', { name: 'Send link' }).click()
    let mail = ''
    await expect.poll(() => (mail = linkIn(newest(`${who}@hearth.test`, /Reset your Hearth Suite password/), '/invite/reset')), { timeout: 20_000 }).not.toBe('')
    await page.goto(mail)
    await page.getByLabel('Password', { exact: true }).fill('another long test password')
    await page.getByRole('button', { name: 'Save' }).click()
    await there()
  })
})
