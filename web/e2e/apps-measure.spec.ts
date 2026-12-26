// How every app of the web opens, measured (docs/performance.md, "Every app,
// opened"): for the first time from Home in a browser with nothing kept,
// again after another app, and moving inside it (the next folder, list, chat,
// note, and back), with nothing in the way and with 150 ms on every answer.
// Every frame is looked at (film.ts), so what shows before the content is
// told too. One person with a real amount of made-up data. On a test machine
// alone, never the live server: the projects apps-measure and
// apps-measure-phone, with NO_MAIL_SERVER=1 (without it for Mail) and
// E2E_COPILOT_STANDIN=1; -g ' Notes' for one app.
//
// It prints OPEN lines and holds nothing to a budget; the pictures of each
// opening are in screenshots/film.
import { mkdirSync, writeFileSync } from 'node:fs'
import { expect, test, type BrowserContext, type Page } from '@playwright/test'
import { makeEpub } from './epubgen'
import { film, installFilm, told, type Film } from './film'
import { adminPassword, api, chooseView, isPhone, makeUser, password, signedIn, signIn } from './helpers'
import { boxes, connect, deliver, message } from './mail'
import { bookPages, makePdf } from './pdfgen'
import { makePng } from './png'
import { savedPagesFor } from './savedpages'

type Api = Awaited<ReturnType<typeof api>>
const enc = encodeURIComponent
const two = (n: number) => String(n).padStart(2, '0')
const three = (n: number) => String(n).padStart(3, '0')
const REPEAT = 3
const day = (n: number) => new Date(Date.now() + n * 86_400_000).toISOString().slice(0, 10)

// many runs n jobs, eight at a time.
async function many(n: number, job: (i: number) => Promise<unknown>) {
  let next = 0
  await Promise.all(Array.from({ length: 8 }, async () => { while (next < n) await job(next++) }))
}

const para = (text: string) => ({ type: 'doc', content: Array.from({ length: 12 }, (_, i) => ({ type: 'paragraph', content: [{ type: 'text', text: `${text}, line ${i + 1}: the quick brown fox jumps over the lazy dog.` }] })) })

// plain is a Standard room's message (docs/talk-format.md), in base64.
function plain(room: number, sender: number, text: string, n: number): string {
  const head = Buffer.alloc(54)
  head.write('HRTC', 0, 'latin1')
  head[4] = 1
  head[5] = 1
  head.writeBigInt64BE(BigInt(room), 6)
  head.writeBigInt64BE(BigInt(sender), 18)
  head.writeUInt32BE(n + 1, 38)
  head.writeUInt32BE(room, 42)
  return Buffer.concat([head, Buffer.from(JSON.stringify({ v: 1, text }))]).toString('base64')
}

const seeds: Record<string, (a: Api, who: { id: number; username: string }, base: string) => Promise<unknown>> = {
  async files(a) {
    for (let i = 1; i <= 30; i++) await a.call('POST', '/files/folder', { path: `/Folder ${two(i)}` })
    await many(300, (i) => a.raw('PUT', `/files/content?path=${enc(`/Folder 0${1 + (i % 2)}/paper ${1 + (i % 2)}-${three(i)}.txt`)}`, Buffer.from('x' + i), 'text/plain'))
    await many(60, (i) => a.raw('PUT', `/files/content?path=${enc(`/Folder 03/pic ${two(i)}.png`)}`, makePng(300 + i, 200), 'image/png'))
    await many(8, (i) => a.raw('PUT', `/files/content?path=${enc(`/Folder 04/report ${i}.pdf`)}`, makePdf(bookPages(12)), 'application/pdf'))
  },
  async notes(a) {
    for (let b = 1; b <= 3; b++) {
      const nb = await a.call('POST', '/notes/notebooks', { name: `Book ${b}` })
      const secs = [nb.sections[0].id as number]
      if (b === 1) secs.push((await a.call('POST', `/notes/notebooks/${nb.id}/sections`, { name: 'Second part' })).id)
      for (const [k, s] of secs.entries()) await many(40, (i) => a.call('POST', `/notes/sections/${s}/pages`, { title: `Leaf ${b}${k}-${two(i)}`, doc: para(`Text ${b}${k}-${two(i)}`) }))
    }
  },
  async calendar(a) {
    await a.call('PUT', '/me/timezone', { timeZone: 'UTC' })
    const cal = (await a.call('GET', '/pim/collections')).collections.find((c: { kind: string }) => c.kind === 'calendar').id as number
    // Three a day for a hundred days, one of them a video meeting.
    await many(300, (i) => {
      const d = day(Math.floor(i / 3) - 50), h = 8 + (i % 3) * 3
      return a.call('POST', `/pim/calendars/${cal}/events`, { title: `Event ${three(i)}`, start: `${d}T${two(h)}:00:00`, end: `${d}T${two(h + 1)}:00:00`, timeZone: 'UTC', ...(i % 3 === 2 ? { location: `https://us02web.zoom.us/j/55${1000 + i}` } : {}) })
    })
    for (let i = 1; i <= 5; i++) {
      const page = [{ from: '09:00', to: '17:00' }]
      await a.call('POST', '/appointments/pages', { title: `Booking ${i}`, active: true, calendarId: cal, rules: {
        description: '', durations: [30], location: 'Room 4', link: '', questions: [], busyCalendars: [cal], zone: 'UTC',
        weekly: [[], page, page, page, page, page, []], overrides: [], bufferBefore: 0, bufferAfter: 0, minNotice: 0, maxPerDay: 0, horizon: 60, step: 15, reminder: 60 } })
      await a.call('POST', '/appointments/polls', { title: `Poll ${i}`, description: '', location: '', calendarId: cal, zone: 'UTC', options: [{ start: '2027-06-01T09:00:00Z', end: '2027-06-01T10:00:00Z' }, { start: '2027-06-02T09:00:00Z', end: '2027-06-02T10:00:00Z' }] })
    }
  },
  async contacts(a) {
    const book = (await a.call('GET', '/pim/collections')).collections.find((c: { kind: string }) => c.kind !== 'calendar').id as number
    const cards = Array.from({ length: 400 }, (_, i) => `BEGIN:VCARD\r\nVERSION:3.0\r\nUID:p${i}\r\nFN:Person ${three(i)}\r\nN:${three(i)};Person;;;\r\nEMAIL;TYPE=WORK:p${i}@example.org\r\nEND:VCARD\r\n`).join('')
    await a.raw('POST', `/contacts/import?book=${book}`, Buffer.from(cards), 'application/octet-stream')
  },
  async tasks(a) {
    for (let l = 1; l <= 3; l++) {
      const list = (await a.call('POST', '/pim/collections', { kind: 'calendar', name: `Jobs ${l}`, components: ['VTODO'] })).id as number
      await many(100, (i) => a.call('POST', '/tasks', { list, task: { summary: `Task ${l}-${three(i)}`, ...(i % 4 ? {} : { due: day(i % 9) }) } }))
    }
  },
  async deck(a) {
    for (let b = 1; b <= 4; b++) {
      const board = await a.call('POST', '/deck/boards', { title: `Board ${b}`, color: '0082c9' })
      for (let s = 1; s <= 4; s++) {
        const st = await a.call('POST', `/deck/boards/${board.id}/stacks`, { title: `Stack ${b}${s}` })
        for (let c = 1; c <= 15; c++) await a.call('POST', `/deck/stacks/${st.id}/cards`, { title: `Card ${b}${s}-${two(c)}` })
      }
    }
  },
  async tables(a) {
    for (let t = 1; t <= 6; t++) {
      const table = await a.call('POST', '/tables', { title: `Table ${t}`, template: 'tasks' })
      await a.call('POST', `/tables/${table.id}/rows`, { rows: Array.from({ length: 300 }, (_, i) => ({ title: `Row ${t}-${three(i)}`, status: 'In progress' })) })
    }
  },
  async forms(a) {
    for (let f = 1; f <= 8; f++) {
      const made = await a.call('POST', '/forms', { title: `Form ${f}` })
      await a.call('PUT', `/forms/${made.id}`, { version: made.version, title: `Form ${f}`, body: { sections: [{ id: 's1', questions: Array.from({ length: 8 }, (_, i) => ({ id: `q${i}`, kind: 'text', title: `Question ${f}-${i}` })) }] } }).catch(() => {})
    }
  },
  async talk(a, me) {
    for (let r = 1; r <= 20; r++) {
      const room = (await a.call('POST', '/talk/rooms', { kind: 'group', name: `Room ${two(r)}`, description: '', members: [], standard: true })).id as number
      const n = r > 16 ? 80 : 3
      for (let i = 1; i <= n; i++) await a.call('POST', `/talk/rooms/${room}/messages`, { body: plain(room, me.id, `Said ${two(r)}-${two(i)}: the quick brown fox`, i) })
    }
  },
  async copilot(_a, me, base) {
    if (!process.env.E2E_COPILOT_STANDIN) return
    const c = await api(base, me.username, password)
    for (let i = 1; i <= 20; i++) await c.raw('POST', '/copilot/send', Buffer.from(JSON.stringify({ chat: 0, text: `Question ${two(i)}: what is new?`, key: crypto.randomUUID() })), 'application/json')
    await c.dispose()
  },
  async references(a) {
    const lib = (await a.call('GET', '/references/libraries')).libraries[0].id as number
    const coll = (await a.call('POST', `/references/libraries/${lib}/collections`, { name: 'Reading list' })).id as number
    const ris = (from: number, n: number, what: string) => Buffer.from(Array.from({ length: n }, (_, i) => `TY  - JOUR\r\nTI  - ${what} ${three(from + i)}\r\nAU  - Hopper, Grace\r\nPY  - ${1950 + (i % 70)}\r\nJO  - Journal\r\nER  - \r\n`).join('\r\n'))
    await a.raw('POST', `/references/libraries/${lib}/import?name=a.ris`, ris(0, 400, 'Study'), 'application/octet-stream')
    await a.raw('POST', `/references/libraries/${lib}/import?name=b.ris&collection=${coll}`, ris(0, 60, 'Listed'), 'application/octet-stream')
  },
  async library(a) {
    for (let i = 1; i <= 12; i++) {
      const at = `/Folder 05/book ${i}.epub`
      const chapters = Array.from({ length: 6 }, (_, c) => ({ file: `c${c}.xhtml`, title: `Chapter ${c + 1}`, body: `<h1>Chapter ${c + 1}</h1>` + `<p>Tale ${i}: the quick brown fox jumps over the lazy dog.</p>`.repeat(40) }))
      await a.raw('PUT', `/files/content?path=${enc(at)}`, makeEpub(`Novel ${two(i)}`, chapters), 'application/epub+zip')
      const f = (await a.call('GET', `/files/list?path=${enc('/Folder 05')}`)).children.find((x: { path: string }) => x.path === at)
      await a.call('POST', `/reader/${f.id}/open`)
    }
    for (const f of (await a.call('GET', `/files/list?path=${enc('/Folder 04')}`)).children) await a.call('GET', `/pdf/${f.id}`).catch(() => {})
  },
  async spaces(a) {
    for (let s = 1; s <= 5; s++) {
      const team = (await a.call('POST', '/teams', { name: `Crew ${s}` })).team
      const space = await a.call('GET', `/space-of-team/${team.id}`)
      const lib = (await a.call('GET', `/spaces/${space.id}/contents`)).libraries[0].id as number
      if (s > 2) continue
      await many(40, (i) => a.raw('PUT', `/spaces/${space.id}/libraries/${lib}/content?path=${enc(`/minutes ${s}-${two(i)}.txt`)}`, Buffer.from('m'), 'text/plain'))
      const list = await a.call('POST', `/spaces/${space.id}/lists`, { title: `Works ${s}`, template: 'custom' })
      await many(60, (i) => a.call('POST', `/spaces/${space.id}/lists/${list.id}/items`, { data: { title: `Work ${s}-${two(i)}` } }))
      for (let p = 1; p <= 5; p++) {
        const page = await a.call('POST', `/spaces/${space.id}/pages`, { kind: 'wiki', title: `Wiki ${s}-${p}` })
        await a.call('POST', `/spaces/${space.id}/pages/${page.id}/publish`, {}).catch(() => {})
      }
    }
  },
  saved: (_a, me, base) => savedPagesFor(base, me.username),
  async people(_a, _me, base) {
    const adm = await api(base, 'admin', adminPassword())
    const tag = Date.now().toString(36)
    await many(60, (i) => adm.call('POST', '/admin/users', { username: `m${tag}${two(i)}`, password, displayName: `Member ${two(i)}` }))
    await adm.dispose()
  },
  async mail(_a, me, base) {
    if (process.env.NO_MAIL_SERVER || !process.env.MAIL_TEST_USERS) return
    const [box] = boxes()
    for (let i = 1; i <= 60; i++) await deliver(box, message({ from: `sender${i}@example.org`, fromName: `Sender ${two(i)}`, to: box.login, subject: `Letter ${two(i)}`, text: `Body of letter ${two(i)}. `.repeat(20) }))
    await connect(base, me.username, password, [box])
  },
}

let me: { id: number; username: string }
let state: Awaited<ReturnType<BrowserContext['storageState']>>

test.describe.configure({ mode: 'default', timeout: 900_000 })
test.beforeAll(async ({ browser }, info) => {
  test.setTimeout(900_000)
  const baseURL = info.project.use.baseURL!
  me = await makeUser(baseURL, `mea${Date.now().toString(36)}`, { displayName: 'Alex Morgan', isAdmin: true })
  const a = await api(baseURL, me.username, password)
  for (const [name, seed] of Object.entries(seeds)) {
    const t = Date.now()
    await seed(a, me, baseURL).then(() => console.log(`seeded ${name} in ${Date.now() - t} ms`), (e) => console.log(`SEED FAILED ${name}: ${String(e).slice(0, 300)}`))
  }
  await a.dispose()
  const ctx = await browser.newContext({ ...info.project.use })
  const page = await ctx.newPage()
  await signIn(page, me.username, password)
  await signedIn(page)
  state = await ctx.storageState()
  await ctx.close()
})

// tile opens the launcher and gives the press on an app's tile.
async function tile(page: Page, name: string) {
  await page.getByRole('button', { name: 'Apps', exact: true }).click()
  const all = page.getByRole('navigation', { name: 'All apps' })
  await expect(all).toBeVisible()
  const link = all.getByRole('link', { name: new RegExp(`^${name}(, \\d+ unread)?$`) })
  if (!(await link.count())) await all.getByRole('button', { name: 'All apps' }).click()
  await expect(link).toBeVisible()
  await page.waitForTimeout(150)
  return () => link.click()
}
// inNav gives the press on a line of the app's navigation (opened first on a
// phone).
async function inNav(page: Page, name: string | RegExp) {
  const n = page.locator('.app-navigation')
  const toggle = page.getByRole('button', { name: 'Open navigation' })
  if (await toggle.isVisible()) { await toggle.click(); await page.waitForTimeout(400) }
  const link = n.getByRole('link', { name }).or(n.getByRole('button', { name })).first()
  return () => link.click()
}
const text = (sel: string, t: string | RegExp) => (page: Page) => async () => page.locator(sel).filter({ hasText: t }).first().click()
const back = (page: Page) => async () => { await page.evaluate(() => history.back()) }
const line = (t: string | RegExp) => (page: Page) => inNav(page, t)

// A move: its name, the press, and what is on screen when it is done.
type Move = [name: string, press: (page: Page) => (() => Promise<unknown>) | Promise<() => Promise<unknown>>, sel: string, re: RegExp, only?: 'computer' | 'phone']
type App = {
  // tile: the launcher's name; or how a person gets there from Home.
  tile?: string; from?: (page: Page) => Promise<() => Promise<unknown>>
  sel: string; re: RegExp; moves: Move[]
  needs?: () => boolean
}

const account = (name: string) => async (page: Page) => {
  await page.getByRole('button', { name: 'Account menu' }).click()
  const card = page.getByRole('dialog', { name: 'Account' })
  await expect(card).toBeVisible()
  return () => card.getByRole('link', { name }).click()
}
// inFiles is a view inside Files: Files is open already.
const inFiles = (name: string) => async (page: Page) => {
  if (!/\/files/.test(page.url())) {
    await (await tile(page, 'Files'))()
    await expect(page.locator('.files-main').getByText('Folder 01', { exact: true })).toBeVisible()
    await page.waitForTimeout(300)
  }
  return inNav(page, name)
}

const apps: Record<string, App> = {
  Home: { tile: 'Dashboard', sel: '.shell-body', re: /Good (morning|afternoon|evening)[\s\S]*(Event|Task|paper|report|pic) /, moves: [] },
  Files: { tile: 'Files', sel: '.files-main', re: /Folder 01/, moves: [
    ['a folder', text('.files-main a', 'Folder 01'), '.files-main', /paper 1-000/],
    ['Back', back, '.files-main', /Folder 02/],
    ['another folder', text('.files-main a', 'Folder 02'), '.files-main', /paper 2-001/],
    ['Back again', back, '.files-main', /Folder 02/],
    ['the first folder again', text('.files-main a', 'Folder 01'), '.files-main', /paper 1-000/],
  ] },
  Photos: { from: async (page) => {
    await (await inFiles('All files')(page))()
    await page.locator('.files-main a').filter({ hasText: 'Folder 03' }).first().click()
    // (The second time the folder opens as the Timeline it was left in.)
    await expect(page.getByRole('heading', { name: 'Folder 03' }).or(page.locator('.files-main').getByText('Folder 03')).first()).toBeVisible()
    await page.waitForTimeout(800)
    await chooseView(page, 'List')
    await expect(page.locator('.files-main')).toContainText('pic 00')
    return () => chooseView(page, 'Timeline')
  }, sel: '.ph-tile', re: /^/, moves: [
    ['a picture', (p) => async () => p.locator('.ph-tile').first().click(), '.ph-viewer, [class*=viewer]', /^/],
    ['Back', back, '.ph-tile', /^/],
  ] },
  Notes: { tile: 'Notes', sel: '.notes-list, .app-content', re: /Leaf \d\d-\d\d|No pages/, moves: [
    ['the first section', line(/^Book 1/), '.app-content', /Leaf 10-/],
    ['a section', line(/^Second part/), '.app-content', /Leaf 11-/],
    ['a note', text('.app-content a, .app-content button', 'Leaf 11-05'), '.notes-page', /Text 11-05, line 1:/],
    ['the next note', text('.app-content a, .app-content button', 'Leaf 11-06'), '.notes-page', /Text 11-06, line 1:/, 'computer'],
    ['Back', back, '.app-content', /Leaf 11-07/],
  ] },
  Calendar: { tile: 'Calendar', sel: '.app-content', re: /Event \d/, moves: [
    ['the next days', (p) => async () => p.getByRole('button', { name: 'Next', exact: true }).click(), '.app-content', /Event \d/],
    ['the days before', (p) => async () => p.getByRole('button', { name: 'Previous', exact: true }).click(), '.app-content', /Event \d/],
  ] },
  Contacts: { tile: 'Contacts', sel: '.app-content', re: /Person 00\d/, moves: [
    ['a contact', text('.crow', 'Person 003'), '.app-content', /p3@example\.org[\s\S]*(Work|work)|Edit/],
    ['Back', back, '.crow', /Person 004/],
  ] },
  Tasks: { tile: 'Tasks', sel: '.app-content', re: /Task \d-\d/, moves: [
    ['a list', line(/^Jobs 2/), '.app-content', /Task 2-0/],
    ['another list', line(/^Jobs 3/), '.app-content', /Task 3-0/],
    ['a task', text('.app-content button', /Task 3-0/), '.app-sidebar, .task-panel, [class*=panel]', /Task 3-0|Due/],
    ['Back', back, '.app-content', /Task 3-0/],
  ] },
  Deck: { tile: 'Deck', sel: '.deck-grid', re: /Board 1/, moves: [
    ['a board', text('.deck-tile a, .deck-tile button', 'Board 1'), '.app-content', /Card 11-01/],
    ['Back', back, '.deck-grid', /Board 2/],
    ['another board', text('.deck-tile a, .deck-tile button', 'Board 2'), '.app-content', /Card 21-01/],
    ['Back again', back, '.deck-grid', /Board 2/],
    ['the first board again', text('.deck-tile a, .deck-tile button', 'Board 1'), '.app-content', /Card 11-01/],
  ] },
  Tables: { tile: 'Tables', sel: '.tables-list', re: /Table 1/, moves: [
    ['a table', text('.tables-item', 'Table 1'), '.app-content', /Row 1-000/],
    ['Back', back, '.tables-list', /Table 2/],
    ['the table again', text('.tables-item', 'Table 1'), '.app-content', /Row 1-000/],
  ] },
  Forms: { tile: 'Forms', sel: '.forms-list', re: /Form 1/, moves: [
    ['a form', text('.forms-item', 'Form 1'), '.forms-tabs', /Questions/],
    ['its answers', text('.forms-tabs a', 'Answers'), '.app-content', /No answers|Summary|answers yet/i],
    ['Back', back, '.forms-list', /Form 2/],
    ['the form again', text('.forms-item', 'Form 1'), '.forms-tabs', /Questions/],
  ] },
  Talk: { tile: 'Talk', sel: '.talk', re: /Room 20/, moves: [
    ['a chat', (p) => async () => p.getByRole('listitem').filter({ hasText: 'Room 20' }).click(), '.talk-messages', /Said 20-80/],
    ['Back', back, '.talk', /Room 19/, 'phone'],
    ['another chat', (p) => async () => p.getByRole('listitem').filter({ hasText: 'Room 19' }).click(), '.talk-messages', /Said 19-80/],
    ['Back again', back, '.talk', /Room 19/],
    ['the first chat again', (p) => async () => p.getByRole('listitem').filter({ hasText: 'Room 20' }).click(), '.talk-messages', /Said 20-80/],
  ] },
  Meetings: { tile: 'Meetings', sel: '.mtg-group', re: /Event \d/, moves: [
    ['Past', text('.tabs a', 'Past'), '.mtg-was', /Event \d/],
    ['Back', back, '.mtg-group', /Today|Tomorrow|Now/],
    ['Past again', text('.tabs a', 'Past'), '.mtg-was', /Event \d/],
    ['Interviews', text('.tabs a', 'Interviews'), '.app-content', /No interview/i],
  ] },
  Appointments: { tile: 'Appointments', sel: '.appt-cards', re: /Booking 1/, moves: [
    ['Bookings', line('Bookings'), '.app-content', /No (coming |upcoming )?bookings/i],
    ['Polls', line('Polls'), '.app-content', /Poll 1/],
    ['a poll', text('.app-content a', 'Poll 1'), '.app-content', /Poll 1[\s\S]*(09:00|9:00)/],
    ['Back', back, '.app-content', /Poll 2/],
    ['Booking pages', line('Booking pages'), '.appt-cards', /Booking 1/],
    ['a page', text('.appt-card-title', 'Booking 1'), '.app-content', /Save|Durations|Duration/],
    ['Back again', back, '.appt-cards', /Booking 1/],
  ] },
  Copilot: { tile: 'Copilot', sel: '.app-content', re: /How can I help/, needs: () => !!process.env.E2E_COPILOT_STANDIN, moves: [
    ['a chat', line(/Question 20/), '.cp-turn', /Question 20/],
    ['another chat', line(/Question 19/), '.cp-turn', /Question 19/],
    ['Back', back, '.cp-turn', /Question 20/],
  ] },
  References: { tile: 'References', sel: '.ref-list', re: /Study|Listed/, moves: [
    ['a collection', line(/^Reading list/), '.ref-list', /Listed/],
    ['a record', (p) => async () => p.locator('.ref-row-main').first().click(), '.app-sidebar, .ref-panel, .ref-side', /Hopper|Journal/],
    ['Back', back, '.ref-list', /Listed/],
    ['the library', (page) => inNav(page, /^Alex Morgan|library/i), '.ref-list', /Study/],
  ] },
  PDF: { tile: 'PDF', sel: '.pdf-recent', re: /report/, moves: [
    ['a PDF', (p) => async () => p.locator('.pdf-recent a').first().click(), '.shell-body', /Page 1, line 1/],
    ['Back', back, '.pdf-recent', /report/],
  ] },
  Spaces: { tile: 'Spaces', sel: '.space-cards', re: /Crew 1/, moves: [
    ['a space', text('.space-card', 'Crew 1'), '.space-header', /Crew 1/],
    ['its files', line(/^(Documents|Files|Library)/), '.space-page, .app-content', /minutes 1-0/],
    ['a list', line(/^Works 1/), '.app-content', /Work 1-0/],
    ['Back', back, '.app-content', /minutes 1-0/],
    ['Spaces', line('All spaces'), '.space-cards', /Crew 2/],
    ['the space again', text('.space-card', 'Crew 1'), '.space-header', /Crew 1/],
  ] },
  Teams: { tile: 'Teams', sel: '.app-content', re: /Crew 1/, moves: [
    ['a team', text('.app-content a', 'Crew 1'), '.app-content', /Alex Morgan/],
    ['Back', back, '.app-content', /Crew 2/],
  ] },
  Passwords: { tile: 'Passwords', sel: '.app-content', re: /Set up Passwords|All items/, needs: () => !!process.env.TEST_VAULTWARDEN_URL, moves: [] },
  Library: { from: inFiles('Library'), sel: '.app-content', re: /Novel 01/, moves: [
    ['Highlights', line('Highlights'), '.app-content', /No highlights|Highlights/],
    ['Back', back, '.app-content', /Novel 01/],
    ['a book', (p) => async () => p.locator('.app-content button, .app-content a').filter({ hasText: 'Novel 01' }).first().click(), '.shell-body, body', /Tale 1|Chapter 1/],
    ['Back again', back, '.app-content', /Novel 02/],
  ] },
  'Saved pages': { from: inFiles('Saved pages'), sel: '.app-content ul, .app-content [class*=saved]', re: /example|archive|\d{4}/, moves: [
    ['a page', (p) => async () => p.locator('.app-content ul a').first().click(), '.app-content', /Original|Open|Back/],
    ['Back', back, '.app-content ul', /\w/],
  ] },
  Search: { from: async (page) => {
    if (isPhone(test.info())) {
      await page.locator('header').getByRole('button', { name: /^Search/ }).or(page.locator('header').getByRole('link', { name: /^Search/ })).first().click()
    }
    const box = page.locator('header input[type=search], header [role=combobox], dialog input[type=search]').first()
    await box.fill('paper')
    await page.waitForTimeout(800)
    return () => page.keyboard.press('Enter')
  }, sel: '.app-content', re: /paper \d-\d/, moves: [] },
  Settings: { from: account('Manage account'), sel: '.settings-body', re: /\w{3}/, moves: [
    ['Security', line('Security'), '.settings-body', /Password/],
    ['Appearance', line('Appearance'), '.settings-body', /Theme|Accent/i],
    ['Back', back, '.settings-body', /Password/],
  ] },
  Administration: { from: account('Administration'), sel: '.settings-body', re: /\w{3}/, moves: [
    ['Accounts', line(/^(Accounts|Users|People)$/), '.settings-body', /Member \d\d|mea/],
    ['System', line('System'), '.settings-body', /Version|Database|Storage/i],
    ['Back', back, '.settings-body', /Member \d\d|mea/],
  ] },
  Help: { from: account('Help'), sel: '.app-content', re: /\w{3}/, moves: [] },
  Mail: { tile: 'Mail', sel: '.mail', re: /Letter 60/, needs: () => !!process.env.MAIL_TEST_USERS, moves: [
    ['a message', (p) => async () => p.getByText('Letter 60', { exact: true }).first().click(), '.mail', /Body of letter 60|1 of/],
    ['Back', back, '.mail', /Letter 59/, 'phone'],
    ['the next message', (p) => async () => p.getByText('Letter 59', { exact: true }).first().click(), '.mail', /Body of letter 59|1 of/],
  ] },
}

const median = (xs: number[]) => (xs.length ? [...xs].sort((a, b) => a - b)[Math.floor(xs.length / 2)] : -1)

for (const [name, app] of Object.entries(apps)) {
  test(name, async ({ browser }, info) => {
    test.skip(!!app.needs && !app.needs(), 'its server is not in this run')
    const phone = isPhone(info)
    const width = phone ? 'phone' : 'computer'
    const all: Record<string, unknown> = {}
    for (const delay of [0, 150]) {
      const took = new Map<string, { ms: number[]; last: Film; asked: string[]; spin: number; worst: Film }>()
      for (let n = 0; n < REPEAT; n++) {
        const ctx = await browser.newContext({ ...info.project.use, storageState: state })
        const page = await ctx.newPage()
        page.setDefaultTimeout(6000)
        await installFilm(page)
        const cdp = await ctx.newCDPSession(page)
        await cdp.send('Network.enable')
        await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: delay, downloadThroughput: -1, uploadThroughput: -1 })
        const shots: { at: number; data: string }[] = []
        const filming = delay > 0 && n === REPEAT - 1
        if (filming) {
          cdp.on('Page.screencastFrame', (f) => {
            shots.push({ at: (f.metadata.timestamp ?? 0) * 1000, data: f.data })
            void cdp.send('Page.screencastFrameAck', { sessionId: f.sessionId }).catch(() => {})
          })
          await cdp.send('Page.startScreencast', { format: 'jpeg', quality: 50, maxWidth: phone ? 300 : 640, maxHeight: phone ? 650 : 400, everyNthFrame: 1 })
        }
        const asked: string[] = []
        page.on('request', (r) => {
          const u = new URL(r.url())
          if (/\/api\//.test(u.pathname) && !/events$|preview|tier|thumb|cover/.test(u.pathname)) asked.push(`${r.method()} ${u.pathname.replace('/api/v1', '')}${u.search}`)
          else if (/\.js$/.test(u.pathname)) asked.push('js')
        })
        const step = async (what: string, sel: string, re: RegExp, press: () => Promise<unknown>) => {
          asked.length = 0
          shots.length = 0
          let f: Film
          try {
            f = await film(page, sel, re, press, 500 + 2 * delay)
          } catch (e) {
            console.log(`OPEN-FAILED ${name} | ${what} | ${width} | ${delay}: ${String(e).split('\n')[0].slice(0, 200)}`)
            return false
          }
          const was = took.get(what) ?? { ms: [], last: f, asked: [], spin: 0, worst: f }
          was.ms.push(f.ready)
          was.last = f
          was.asked = [...asked]
          if (f.states.some((s) => s.spin || (s.len < 8 && !s.ready))) was.spin++
          took.set(what, was)
          if (filming) {
            const dir = `screenshots/film/${width}/${name}/${what}`
            mkdirSync(dir, { recursive: true })
            const t0 = await page.evaluate(() => performance.timeOrigin + performance.now()) - (500 + 2 * delay) - Math.max(f.ready, 0)
            for (const s of shots) writeFileSync(`${dir}/${String(Math.max(0, Math.round(s.at - t0))).padStart(5, '0')}.jpg`, Buffer.from(s.data, 'base64'))
          }
          return f.ready >= 0
        }
        try {
          await page.goto('/')
          await signedIn(page)
          await page.waitForTimeout(1200)
          if (name === 'Home') await (await tile(page, 'Tasks'))().then(() => page.waitForTimeout(1200))
          const enter = app.from ?? ((p: Page) => tile(p, app.tile!))
          await step('first', app.sel, app.re, await enter(page))
          for (const [what, press, sel, re, only] of app.moves) {
            if (only && only !== width) continue
            if (!(await step(what, sel, re, await press(page)))) break
          }
          // Another app, then this one again.
          await (await tile(page, name === 'Tasks' ? 'Contacts' : 'Tasks'))()
          await page.waitForTimeout(700 + 2 * delay)
          await step('again', app.sel, app.re, await enter(page))
        } catch (e) {
          console.log(`OPEN-FAILED ${name} | ${width} | ${delay}: ${String(e).split('\n')[0].slice(0, 300)}`)
        }
        await ctx.close()
      }
      for (const [what, r] of took) {
        const api = r.asked.filter((x) => x !== 'js')
        const twice = [...new Set(api.filter((x, i) => api.indexOf(x) !== i))]
        console.log(`OPEN ${name} | ${what} | ${width} | ${delay} | ${median(r.ms)} ms (${r.ms.join(', ')}) | spinner ${r.spin}/${r.ms.length} | ${api.length} asked, ${r.asked.length - api.length} js${twice.length ? ' | TWICE ' + twice.join(' ; ') : ''} | ${told(r.last)}`)
        all[`${what} ${delay}`] = r
      }
    }
    mkdirSync('screenshots/film', { recursive: true })
    writeFileSync(`screenshots/film/${width}-${name}.json`, JSON.stringify(all))
  })
}
