// An app come back to is drawn at once from what it last had, and the
// server's answer takes its place (lib/seen.ts), as folders are in Files
// (files-remembered.spec.ts). The answers are held back here, so what shows
// before them is really the memory. What a memory could get wrong: what
// changed elsewhere meanwhile, one list drawn as another, and saying that
// something is not there which is only newer than the memory.
import { expect, test, type Page } from '@playwright/test'
import { api, isIPhone, isPhone, makeUser, nav, openApp, password, signIn, signedIn, unique, watchPolicy } from './helpers'

type Api = Awaited<ReturnType<typeof api>>

// held keeps back every reading of the API until let go.
async function held(page: Page) {
  let go = () => {}
  const wait = new Promise<void>((done) => { go = done })
  const at = (u: URL) => u.pathname.startsWith('/api/v1/') && !u.pathname.endsWith('/events')
  await page.route(at, async (r) => {
    if (r.request().method() === 'GET') await wait
    await r.continue().catch(() => {})
  })
  return async () => { go(); await page.unroute(at) }
}

// still says nothing on screen is waiting.
const still = (page: Page) => expect(page.locator('.shell-body .loading, .shell-body [aria-busy=true]').filter({ visible: true })).toHaveCount(0)

async function setUp(page: Page, baseURL: string, who: string) {
  await makeUser(baseURL, who)
  const a = await api(baseURL, who, password)
  await a.call('PUT', '/me/timezone', { timeZone: 'UTC' })
  const colls = (await a.call('GET', '/pim/collections')).collections as { id: number; kind: string }[]
  await signIn(page, who, password)
  await signedIn(page)
  return { a, cal: colls.find((c) => c.kind === 'calendar')!.id, book: colls.find((c) => c.kind !== 'calendar')!.id }
}

const day = (n: number) => new Date(Date.now() + n * 86_400_000).toISOString().slice(0, 10)

test('every app come back to is there at once, then as it is now', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const policy = watchPolicy(page)
  const { a, cal, book } = await setUp(page, baseURL!, unique(info, 'apr'))
  const task = (summary: string) => a.call('POST', '/tasks', { list: cal, task: { summary, due: day(0) } })
  const event = (title: string, on: string, location = '') => a.call('POST', `/pim/calendars/${cal}/events`, { title, start: `${on}T00:00:00`, end: `${on}T23:59:00`, timeZone: 'UTC', location })
  const { sectionId } = await a.call('POST', '/notes/default')
  const lib = (await a.call('GET', '/references/libraries')).libraries[0].id as number
  // Each app: what puts one thing more in it, under the name given.
  const apps: [app: string, add: (name: string, a: Api) => Promise<unknown>][] = [
    ['Tasks', task],
    ['Calendar', (n) => event(n, day(0))],
    ['Meetings', (n) => event(n, day(1), 'https://us02web.zoom.us/j/5550100')],
    ['Contacts', (n) => a.call('POST', '/contacts', { book, contact: { fn: n, emails: [{ type: 'work', value: 'a@example.org' }] } })],
    ['Notes', (n) => a.call('POST', `/notes/sections/${sectionId}/pages`, { title: n })],
    ['Deck', (n) => a.call('POST', '/deck/boards', { title: n, color: '0082c9' })],
    ['Tables', (n) => a.call('POST', '/tables', { title: n, template: 'custom' })],
    ['Forms', (n) => a.call('POST', '/forms', { title: n })],
    ['Teams', (n) => a.call('POST', '/teams', { name: n })],
    ['Spaces', (n) => a.call('POST', '/teams', { name: n })],
    ['References', (n) => a.call('POST', `/references/libraries/${lib}/items`, { csl: { type: 'book', title: n } })],
    ['Appointments', (n) => a.call('POST', '/appointments/pages', { title: n, active: true, calendarId: cal, rules: {
      description: '', durations: [30], location: 'Room 4', link: '', questions: [], busyCalendars: [cal], zone: 'UTC',
      weekly: [[], [], [], [], [], [], []], overrides: [], bufferBefore: 0, bufferAfter: 0, minNotice: 0, maxPerDay: 0, horizon: 60, step: 15, reminder: 60 } })],
  ]
  for (const [app, add] of apps) await add(`${app} before`, a)
  // Spaces is among the apps of someone who has one: read with the page.
  await page.goto('/')
  await signedIn(page)
  for (const [app, add] of apps) {
    await test.step(app, async () => {
      // Safari refuses more than 100 changes of the history in ten seconds.
      if (isIPhone(info)) await page.waitForTimeout(700)
      const main = page.locator('.app-content')
      const thing = (when: string) => main.getByText(`${app} ${when}`, { exact: true }).filter({ visible: true }).first()
      await openApp(page, app)
      await expect(thing('before')).toBeVisible()
      await openApp(page, 'Dashboard')
      await signedIn(page)
      await add(`${app} after`, a)
      const go = await held(page)
      await openApp(page, app)
      await expect(thing('before')).toBeVisible({ timeout: 2000 })
      await still(page)
      await go()
      await expect(thing('after')).toBeVisible()
      await openApp(page, 'Dashboard')
    })
  }
  // The dashboard itself.
  await signedIn(page)
  await openApp(page, 'Tasks')
  const go = await held(page)
  await openApp(page, 'Dashboard')
  await expect(page.getByRole('heading', { level: 1, name: /^Good / })).toBeVisible({ timeout: 2000 })
  await go()
  await a.dispose()
  expect(policy, 'policy violations').toEqual([])
})

test('what is newer than the memory is never said to be gone', async ({ page, baseURL }, info) => {
  const { a, cal } = await setUp(page, baseURL!, unique(info, 'apn'))
  await a.call('POST', '/tasks', { list: cal, task: { summary: 'Old task' } })
  const board = await a.call('POST', '/deck/boards', { title: 'Plans', color: '0082c9' })
  const stack = (await a.call('POST', `/deck/boards/${board.id}/stacks`, { title: 'To do' })).id
  await a.call('POST', `/deck/stacks/${stack}/cards`, { title: 'Old card' })
  // to follows a link inside the app, as a notification's does.
  const to = (path: string) => page.evaluate((p) => {
    history.pushState({ at: 9, from: '/' }, '', p)
    dispatchEvent(new PopStateEvent('popstate'))
  }, path)

  await openApp(page, 'Tasks')
  await expect(page.getByText('Old task')).toBeVisible()
  await openApp(page, 'Deck')
  await page.locator('.deck-grid').getByText('Plans').click()
  await expect(page.getByText('Old card')).toBeVisible()
  await openApp(page, 'Dashboard')
  await signedIn(page)

  const t = await a.call('POST', '/tasks', { list: cal, task: { summary: 'New task' } })
  const c = await a.call('POST', `/deck/stacks/${stack}/cards`, { title: 'New card' })
  let go = await held(page)
  await to(`/tasks/t/${t.list}/${encodeURIComponent(t.uri)}`)
  await page.waitForTimeout(300)
  await expect(page.getByText(/could not be opened|not there|Not found/i)).toHaveCount(0)
  await go()
  await expect(page.getByText('New task').first()).toBeVisible()

  await to('/')
  await signedIn(page)
  go = await held(page)
  await to(`/deck/board/${board.id}/card/${c.id}`)
  await expect(page.getByText('Old card')).toBeAttached({ timeout: 2000 })
  await page.waitForTimeout(300)
  await expect(page.getByText("This card doesn't exist any more")).toHaveCount(0)
  await go()
  await expect(page.getByText('New card').first()).toBeVisible()
  await expect(page).toHaveURL(new RegExp(`/card/${c.id}$`))
  await a.dispose()
})

test('what the person renamed or deleted themselves is not drawn again', async ({ page, baseURL }, info) => {
  const { a, cal } = await setUp(page, baseURL!, unique(info, 'apd'))
  await a.call('POST', '/forms', { title: 'Survey' })
  for (const title of ['Boat day', 'Walk']) {
    await a.call('POST', '/appointments/polls', { title, description: '', location: '', calendarId: cal, zone: 'UTC',
      options: [{ start: '2028-06-01T09:00:00Z', end: '2028-06-01T10:00:00Z' }, { start: '2028-06-02T09:00:00Z', end: '2028-06-02T10:00:00Z' }] })
  }
  const main = page.locator('.app-content')
  await openApp(page, 'Forms')
  await main.getByText('Survey').click()
  const title = page.getByLabel('Form title')
  await title.fill('Census')
  await title.blur()
  await expect(page.getByRole('heading', { name: 'Census', level: 1 })).toBeVisible()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  let go = await held(page)
  await page.goBack()
  await page.waitForTimeout(400)
  await expect(main.getByText('Survey')).toHaveCount(0)
  await go()
  await expect(main.getByText('Census')).toBeVisible()

  await openApp(page, 'Appointments')
  await (await nav(page, 'Appointments')).getByRole('link', { name: 'Polls' }).click()
  await main.getByText('Boat day').click()
  await expect(page.getByRole('heading', { name: 'Boat day' })).toBeVisible()
  await page.getByRole('button', { name: 'Delete poll' }).click()
  go = await held(page)
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await expect(page).toHaveURL(/\/polls$/)
  await page.waitForTimeout(400)
  await expect(main.getByText('Boat day')).toHaveCount(0)
  await go()
  await expect(main.getByText('Walk')).toBeVisible()
  await expect(main.getByText('Boat day')).toHaveCount(0)
  await a.dispose()
})

test('Notes: the section stays beside a page being opened, and one section is never drawn as another', async ({ page, baseURL }, info) => {
  const { a } = await setUp(page, baseURL!, unique(info, 'apo'))
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Garden' })
  const beds = nb.sections[0].id as number
  const tools = (await a.call('POST', `/notes/notebooks/${nb.id}/sections`, { name: 'Tools' })).id as number
  for (const t of ['Beans', 'Leeks']) await a.call('POST', `/notes/sections/${beds}/pages`, { title: t })
  await a.call('POST', `/notes/sections/${tools}/pages`, { title: 'Spade' })
  await page.goto(`/notes/s/${beds}`)
  const list = page.getByRole('grid', { name: 'Pages' })
  await expect(list.getByText('Beans')).toBeVisible()

  let go = await held(page)
  await (await nav(page, 'Notebooks')).getByRole('link', { name: 'Tools' }).click()
  await expect(list.getByText('Beans')).toHaveCount(0)
  await go()
  await expect(list.getByText('Spade')).toBeVisible()

  // Back in the first section, from memory; then a page of it.
  go = await held(page)
  await page.goBack()
  await expect(list.getByText('Leeks')).toBeVisible({ timeout: 2000 })
  await expect(list.getByText('Spade')).toHaveCount(0)
  await list.getByText('Leeks').click()
  if (!isPhone(info)) {
    await page.waitForTimeout(200)
    await expect(list.getByText('Beans')).toBeVisible()
  }
  await go()
  await expect(page.locator('.notes-page')).toContainText('Leeks')
  if (!isPhone(info)) await expect(list.getByText('Beans')).toBeVisible()
  // Leaving a page (it takes one's presence away) forgets nothing.
  await openApp(page, 'Dashboard')
  await signedIn(page)
  await page.waitForTimeout(500)
  go = await held(page)
  await openApp(page, 'Notes')
  await expect(list.getByText('Beans')).toBeVisible({ timeout: 2000 })
  await go()
  await a.dispose()
})
