// The way back in the apps back-everywhere.spec.ts does not walk: Mail,
// Office, Photos and Immich, Passwords, the Copilot, Administration,
// Tables, Forms, Teams, Appointments, Meetings, Saved pages, Trash, Notes' links, the
// header's search, Calendar's events, signature requests and Verify. Each
// is left with the app's own Back or Close, the browser's Back and Escape
// (back.ts). Mail needs MAIL_TEST_DOVECOT, Office E2E_OFFICE and the Copilot
// E2E_COPILOT_STANDIN; without them those tests skip.
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test, type Page } from '@playwright/test'
import { arrow, button, here, person, walk } from './back'
import { adminPassword, hasPictures, isPhone, makeUser, openApp, openCopilot, openSources, password, sendChat, signIn, signedIn, unique, uploadFile, watchPolicy } from './helpers'
import { connectDovecot, mailFiles, openMail, row } from './mail'
import { session } from './office-helpers'
import { opened, past } from './meetings-sample'
import { bookPages, makePdf } from './pdfgen'
import { tool } from './pdfpage'
import { makePng } from './png'
import { savedPagesFor } from './savedpages'

test.use({ actionTimeout: 10_000 })

const pdf = makePdf(bookPages(2, 6))
const signed = readFileSync(join(import.meta.dirname, 'fixtures', 'signed.pdf'))
const two = (n: number) => String(n).padStart(2, '0')
const main = (page: Page) => page.locator('.app-content').first()
const dialog = (page: Page, name: string | RegExp) => page.getByRole('dialog', { name })
const shut = (page: Page, name: string | RegExp) => () => dialog(page, name).getByRole('button', { name: /^(Close|Back)$/ }).first().click()

let violations: string[] = []
test.beforeEach(({ page }) => { violations = watchPolicy(page) })
test.afterEach(() => expect(violations, 'policy violations').toEqual([]))

test('Mail', async ({ page, baseURL }, info) => {
  test.setTimeout(600_000)
  const { who, enter } = await person(page, baseURL!, info, 'bam')
  const sender = unique(info, 'bas')
  await makeUser(baseURL!, sender)
  const me = `${who}@dovecot.test`, them = `${sender}@dovecot.test`
  await connectDovecot(baseURL!, who, password, [me])
  const [theirs] = await connectDovecot(baseURL!, sender, password, [them])
  await uploadFile(baseURL!, sender, '/Lease.pdf', pdf)
  const subject = `Lease ${unique(info, 'q')}`
  await mailFiles(baseURL!, sender, theirs, them, me, subject, ['/Lease.pdf'])
  await enter()
  await openMail(page)
  await expect(row(page, subject)).toBeVisible({ timeout: 90_000 })
  const phone = isPhone(info)
  const reader = page.getByRole('region', { name: 'Conversation' })
  const thread = () => reader.getByRole('heading', { name: subject })
  const read = async () => { await row(page, subject).click(); await expect(thread()).toBeVisible() }
  const attachment = () => page.locator('.mail-file-open').filter({ hasText: 'Lease.pdf' })
  await walk(page, info, [
    // On a computer the conversation stands beside the list: no address of
    // its own, and nothing to go back from.
    { place: 'Mail, a folder', at: '/mail', opens: 'a conversation', open: () => row(page, subject), shown: thread, browser: phone, escape: 'back',
      back: phone ? () => reader.getByRole('button', { name: 'Back', exact: true }).click() : undefined, kept: () => expect(row(page, subject)).toBeVisible() },
    { place: 'Mail, a conversation', at: '/mail', opens: 'an attached PDF', before: read, open: attachment, shown: () => dialog(page, 'Lease.pdf'), back: shut(page, 'Lease.pdf'), browser: phone, escape: 'back',
      kept: () => expect(thread()).toBeVisible() },
    { place: 'Mail, a conversation', at: '/mail', opens: 'its settings', open: () => button(page, 'Mail settings').or(page.getByRole('link', { name: 'Mail settings' })).first(), before: async () => { if (phone) await button(page, 'Open navigation').first().click() },
      shown: () => /\/mail\/settings$/, back: arrow(page), escape: 'stays' },
    { place: 'Mail settings', at: '/mail/settings', opens: 'signatures', open: () => page.getByRole('link', { name: 'Edit', exact: true }).first(), shown: () => /\/mail\/settings\/signatures$/, back: arrow(page), escape: 'stays' },
  ])

  // Signed from the mail: saved to Files, opened over there, and back to
  // the conversation.
  await openMail(page)
  await read()
  await attachment().click()
  await dialog(page, 'Lease.pdf').getByRole('button', { name: 'Sign', exact: true }).click()
  await dialog(page, 'Save to Files to sign').getByRole('button', { name: 'Save here' }).click()
  await expect(page).toHaveURL(/\/pdf\/\d+$/, { timeout: 30_000 })
  await expect(page.locator('.pdf-scroll .page').first()).toBeVisible({ timeout: 30_000 })
  if (phone) await tool(page, 'Sign')
  else await page.getByRole('link', { name: 'Sign', exact: true }).click()
  await expect(page).toHaveURL(/\/pdf\/signing\/sign/)
  await arrow(page)()
  await expect(page).toHaveURL(/\/pdf\/\d+$/)
  await arrow(page)()
  await expect(page).toHaveURL(/\/mail$/)
  await expect(thread()).toBeVisible()

  // A message found from another app's screen: on a phone, where it covers
  // the mailbox, its Back leads to that screen, as the browser's does.
  for (const way of phone ? ['app', 'browser'] : ['browser']) {
    await page.goto('/calendar/month/2026-12-01')
    if (phone) await button(page, 'Search').first().click()
    await page.getByRole('combobox', { name: 'Search' }).fill(subject)
    await page.getByRole('listbox', { name: 'Search results' }).getByRole('option').filter({ hasText: subject }).first().click()
    await expect(thread()).toBeVisible({ timeout: 30_000 })
    if (way === 'app') await reader.getByRole('button', { name: 'Back', exact: true }).click()
    else await page.goBack()
    await expect(page, `a message found from Calendar (${way})`).toHaveURL(/\/calendar\/month\/2026-12-01$/)
    console.log(`| ${info.project.name} | Calendar, the header's search | a message | ${way} | ${await here(page)} | yes |`)
  }
})

test('Office', async ({ page, baseURL }, info) => {
  test.skip(!process.env.E2E_OFFICE_URL, 'needs the Office engine (E2E_OFFICE=1; on GitHub, this spec by name)')
  test.setTimeout(600_000)
  const { who, a, enter } = await person(page, baseURL!, info, 'bao')
  await a.call('POST', '/files/folder', { path: '/Deep' })
  const s = await session(baseURL!, who)
  await s.json('POST', '/office/new', { folder: '/Deep', kind: 'document', name: 'Minutes' })
  await enter()
  // The bar and its Back are Hearth's own; whether the engine draws the
  // document is office.spec's.
  const doc = () => page.getByRole('link', { name: 'Minutes.docx', exact: true }).first()
  await walk(page, info, [
    { place: 'Files, a folder', at: '/files/all/Deep', opens: 'a document', open: doc, shown: () => /\/office\/\d+/, back: arrow(page) },
    { place: 'Files, Recent', at: '/files/recent', opens: 'a document', open: doc, shown: () => /\/office\/\d+/, back: arrow(page) },
  ])
})

test('Photos and Immich', async ({ page, baseURL }, info) => {
  test.skip(!(await hasPictures(baseURL!)), 'needs the picture engine')
  test.setTimeout(600_000)
  const { a, enter } = await person(page, baseURL!, info, 'bap')
  await a.call('POST', '/files/folder', { path: '/Trip' })
  const count = 60
  for (let i = 0; i < count; i++) await a.raw('PUT', `/files/content?path=${encodeURIComponent(`/Trip/p${two(i)}.png`)}`, makePng(120 + i, 90), 'image/png')
  await expect.poll(async () => (await a.call('GET', '/photos/timeline?folder=/')).count, { timeout: 90_000 }).toBe(count)
  await enter()
  const photo = () => dialog(page, 'Photo')
  const leave = () => photo().getByRole('button', { name: 'Back', exact: true }).click()
  const tile = () => page.locator('.ph-tile').nth(8)
  const kept = () => expect(page.locator('.ph-tile').first()).toBeVisible()
  await walk(page, info, [
    { place: 'Photos', at: '/files?view=timeline', opens: 'a photo', open: tile, shown: photo, back: leave, escape: 'back', kept },
    { place: 'A folder as a timeline', at: '/files/all/Trip?view=timeline', opens: 'a photo', open: tile, shown: photo, back: leave, escape: 'back', kept },
  ])
  const { defaultUrl } = await a.call('GET', '/immich')
  await a.call('PUT', '/immich', { url: defaultUrl, key: 'standin-immich-large' })
  await page.goto('/photos')
  const immich = page.getByRole('tablist', { name: 'Photos from' }).getByRole('tab', { name: 'Immich' })
  await immich.click()
  await expect(page.locator('.ph-tile img.in').first()).toBeVisible({ timeout: 30_000 })
  await walk(page, info, [
    { place: 'Immich', at: '/files?view=timeline', opens: 'a photo', open: tile, shown: photo, back: leave, escape: 'back', kept },
    { place: 'Immich, albums', at: '/files?view=timeline&im=albums', opens: 'an album', open: () => page.locator('.ip-page').getByRole('link').or(page.locator('.ip-page li button')).first(), shown: () => /im=albums&id=/,
      back: () => button(page, 'Albums').first().click(), escape: 'stays' },
  ])
})

test('Passwords', async ({ page, baseURL }, info) => {
  test.skip(!process.env.TEST_VAULTWARDEN_URL, 'no test Vaultwarden')
  test.setTimeout(300_000)
  const { enter } = await person(page, baseURL!, info, 'baw')
  await enter()
  await page.goto('/passwords')
  await page.getByLabel('Vault password', { exact: true }).fill('Fake vault pass phrase 1')
  await page.getByLabel('Repeat the vault password').fill('Fake vault pass phrase 1')
  await button(page, 'Create vault').click()
  await expect(page.getByRole('heading', { name: 'All items', level: 1 })).toBeVisible({ timeout: 30_000 })
  const phone = isPhone(info)
  if (phone) await button(page, 'Open navigation').first().click()
  await button(page, 'New item').first().click()
  await page.getByRole('menuitem', { name: 'Secure note' }).click()
  await page.getByLabel('Name', { exact: true }).fill('Fake boat papers')
  await button(page, 'Save').click()
  const item = () => page.getByRole('article', { name: 'Fake boat papers' })
  await expect(item()).toBeVisible()
  const entry = () => main(page).getByText('Fake boat papers', { exact: true }).first()
  await walk(page, info, [
    { place: 'Passwords', at: '/passwords', opens: 'an item', open: entry, shown: item, escape: 'stays',
      back: () => button(page, phone ? 'Back to the list' : 'Close').first().click() },
    { place: 'Passwords, an item', at: '/passwords', opens: 'Edit', before: async () => { await entry().click(); await expect(item()).toBeVisible() },
      open: () => button(page, 'Edit').first(), shown: () => /\/edit\//, back: () => button(page, 'Cancel').first().click(), escape: 'stays' },
  ])
})

test('the Copilot', async ({ page, baseURL }, info) => {
  test.skip(!process.env.E2E_COPILOT_STANDIN, 'needs the stand-in model (E2E_COPILOT_STANDIN)')
  test.setTimeout(300_000)
  const { who, a, enter } = await person(page, baseURL!, info, 'bac')
  await a.call('POST', '/files/folder', { path: '/Taxes' })
  await uploadFile(baseURL!, who, '/Taxes/Tax budget.txt', Buffer.from('The tax budget.'))
  await enter()
  await openCopilot(page)
  await page.getByRole('textbox', { name: 'Ask the Copilot' }).fill("Find my 'budget'")
  await sendChat(page, page.locator('.cp-composer'))
  const log = page.getByRole('log')
  await openSources(log)
  await expect(log.locator('.cp-src')).toHaveCount(1, { timeout: 30_000 })
  const chat = new URL(page.url()).pathname
  expect(chat).toMatch(/\/copilot\/c\//)
  const answered = () => expect(log.locator('.cp-src').first()).toBeVisible()
  await walk(page, info, [
    { place: 'Copilot, a chat', at: chat, opens: 'a cited file', open: () => log.locator('.cp-src').first(), shown: () => dialog(page, 'Tax budget.txt'), back: shut(page, 'Tax budget.txt'), escape: 'back', kept: answered },
    { place: 'Copilot, a chat', at: chat, opens: 'a cited file, shown in Files', open: () => page.getByRole('link', { name: 'Show Tax budget.txt in Files' }), shown: () => /\/files\/all\/Taxes/, kept: answered },
  ])
})

test('Administration', async ({ page, baseURL }, info) => {
  test.setTimeout(300_000)
  const who = unique(info, 'baa')
  await makeUser(baseURL!, who)
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  const words = page.getByLabel('Search users')
  const found = () => main(page).getByText(who, { exact: true }).first()
  const kept = () => expect(words).toHaveValue(who)
  const section = async () => { await words.fill(who); await expect(found()).toBeVisible(); if (isPhone(info)) await button(page, 'Open navigation').first().click() }
  await walk(page, info, [
    { place: 'Administration, Users searched', at: '/admin/users', opens: 'another section', before: section,
      open: () => page.getByRole('navigation').getByRole('link', { name: 'Groups', exact: true }), shown: () => /\/admin\/groups$/, kept, escape: 'stays' },
  ])
})

test('Tables, Forms, Teams, Appointments, Saved pages, Trash, Notes', async ({ page, baseURL }, info) => {
  test.setTimeout(900_000)
  const phone = isPhone(info)
  const { who, a, enter } = await person(page, baseURL!, info, 'bag')
  const table = await a.call('POST', '/tables', { title: 'Stock', template: 'custom' })
  await a.call('POST', `/tables/${table.id}/rows`, { rows: [{ title: 'Pens' }, { title: 'Ink' }] })
  const form = await a.call('POST', '/forms', { title: 'Retreat' })
  await a.call('POST', '/teams', { name: 'Harbour crew' })
  const calendarId = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const nine = [{ from: '09:00', to: '17:00' }]
  await a.call('POST', '/appointments/pages', { title: 'Consultation', active: true, calendarId, rules: {
    description: '', durations: [30], location: 'Room 4', link: '', questions: [], busyCalendars: [calendarId], zone: 'UTC',
    weekly: [[], nine, nine, nine, nine, nine, []], overrides: [], bufferBefore: 0, bufferAfter: 0, minNotice: 0, maxPerDay: 0, horizon: 60, step: 15, reminder: 60 } })
  await a.call('POST', '/appointments/polls', { title: 'Boat day', description: '', location: '', calendarId, zone: 'UTC', options: [{ start: '2027-06-01T09:00:00Z', end: '2027-06-01T10:00:00Z' }, { start: '2027-06-02T09:00:00Z', end: '2027-06-02T10:00:00Z' }] })
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Plans' })
  const sec = nb.sections[0].id
  const line = (content: object[]) => ({ type: 'doc', content: [{ type: 'paragraph', content }] })
  const lagos = await a.call('POST', `/notes/sections/${sec}/pages`, { title: 'Lagos', doc: line([{ type: 'text', text: 'The harbour.' }]) })
  const minutes = await a.call('POST', `/notes/sections/${sec}/pages`, { title: 'Minutes', doc: line([{ type: 'text', text: 'See ' }, { type: 'text', text: 'the harbour page', marks: [{ type: 'link', attrs: { href: `note:${lagos.id}` } }] }]) })
  for (let i = 0; i < 40; i++) {
    await a.raw('PUT', `/files/content?path=/old%20${two(i)}.txt`, Buffer.from('x'), 'text/plain')
    await a.call('DELETE', `/files?path=/old%20${two(i)}.txt`)
  }
  await savedPagesFor(baseURL!, who)
  await enter()
  const link = (name: string | RegExp) => () => main(page).getByRole('link', { name }).first()
  await walk(page, info, [
    { place: 'Tables', at: '/tables', opens: 'a table', open: link(/Stock/), shown: () => new RegExp(`/tables/${table.id}`), escape: 'stays' },
    { place: 'Forms', at: '/forms', opens: 'a form', open: link(/Retreat/), shown: () => new RegExp(`/forms/${form.id}`), back: arrow(page), escape: 'stays' },
    { place: 'Teams', at: '/teams', opens: 'a team', open: link(/Harbour crew/), shown: () => /\/teams\/\d+$/, back: arrow(page), escape: 'stays' },
    { place: 'Appointments, booking pages', at: '/appointments', opens: 'a booking page', open: link('Consultation'), shown: () => /\/appointments\/pages\/\d+$/, back: () => button(page, 'Cancel').first().click(), escape: 'stays' },
    { place: 'Appointments, polls', at: '/appointments/polls', opens: 'a poll', open: link(/Boat day/), shown: () => /\/appointments\/polls\/\d+$/, back: arrow(page), escape: 'stays' },
    { place: 'Appointments, a poll', at: '/appointments/polls', opens: 'Edit', before: async () => { await link(/Boat day/)().click(); await expect(page).toHaveURL(/\/polls\/\d+$/) },
      open: () => button(page, 'Edit poll'), shown: () => /edit=1$/, back: () => button(page, 'Cancel').first().click(), escape: 'stays' },
    { place: 'Saved pages, searched', at: '/files/saved?q=garden', opens: 'a saved page', open: () => page.getByRole('list', { name: 'Saved pages' }).getByRole('link').first(), shown: () => /\/files\/saved\/[^?]/,
      back: () => page.getByRole('main').getByRole('button', { name: 'Saved pages' }).first().click(), escape: 'stays', kept: () => expect(page.getByRole('searchbox', { name: 'Find in Saved pages' })).toHaveValue('garden') },
    { place: 'Trash', at: '/files/trash', opens: 'another view', before: async () => {
      await page.waitForFunction(() => document.documentElement.scrollHeight > innerHeight + 300)
      if (phone) { await button(page, 'Open navigation').first().click() }
    }, open: () => page.getByRole('navigation', { name: 'Files' }).getByRole('link', { name: 'Recent', exact: true }), shown: () => /\/files\/recent$/, kept: () => expect(main(page).getByText('old 39.txt')).toBeAttached() },
    { place: 'Notes, a page', at: `/notes/p/${minutes.id}`, opens: 'a page it links to', open: () => page.locator('.ProseMirror').getByText('the harbour page').first(), shown: () => new RegExp(`/notes/p/${lagos.id}$`),
      back: phone ? () => button(page, 'Back to the pages').first().click() : undefined, escape: 'stays' },
  ])

  // Away and back by the browser: a table's search.
  await page.goto(`/tables/${table.id}`)
  const words = page.getByLabel('Search the table')
  if (await words.isVisible()) {
    await words.fill('Pens')
    await page.waitForTimeout(500)
    await openApp(page, 'Calendar')
    await expect(page).toHaveURL(/\/calendar/)
    await page.goBack()
    await expect(words).toHaveValue('Pens')
    console.log(`| ${info.project.name} | A table, searched | another app | browser | ${await here(page)} | yes |`)
  }
})

test('Meetings', async ({ page, baseURL }, info) => {
  test.setTimeout(300_000)
  const { who, a, enter } = await person(page, baseURL!, info, 'bae')
  const film = await uploadFile(baseURL!, who, '/Drawings.txt', Buffer.from('film'))
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const day = new Date(Date.now() + 2 * 86_400_000).toISOString().slice(0, 10)
  await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Kitchen plans', start: `${day}T14:00:00`, end: `${day}T14:30:00`, timeZone: 'UTC', location: 'https://us02web.zoom.us/j/5550100' })
  await a.call('POST', '/interviews', { title: 'Spring interviews', day, zone: 'UTC' })
  // Meetings that are over are made up here: four, and more on the next page,
  // the one opened among those.
  const over = [...past].reverse()
  await page.route((u) => u.pathname.startsWith('/api/v1/meetings/') && !u.pathname.endsWith('/coming'), (r) => {
    const u = new URL(r.request().url()), q = (u.searchParams.get('q') ?? '').toLowerCase()
    if (!u.pathname.endsWith('/past')) return u.pathname.endsWith('/' + opened.key) ? r.fulfill({ json: { ...opened, files: [{ ...opened.files[0], file: film }] } }) : r.continue()
    const rows = over.filter((m) => m.title.toLowerCase().includes(q))
    return r.fulfill({ json: { zone: 'UTC', ...(q ? { meetings: rows } : u.searchParams.get('after') ? { meetings: rows.slice(4) } : { meetings: rows.slice(0, 4), next: 'n1' }) } })
  })
  await enter()
  const wide = page.viewportSize()!.width >= 1000
  const rows = page.locator('.mtg-row')
  const was = () => page.getByRole('link', { name: opened.title, exact: true })
  const event = () => page.getByRole('dialog', { name: 'Edit event' })
  const shown = () => new RegExp(`/meetings/past/${opened.key}(\\?page=2)?$`)
  await walk(page, info, [
    { place: 'Meetings, coming up', at: '/meetings', opens: 'a meeting', open: () => page.getByRole('link', { name: 'Kitchen plans', exact: true }), shown: () => /\/meetings\/[^/]+$/, back: arrow(page), escape: 'stays' },
    { place: 'A meeting', at: '/meetings', opens: 'its event in Calendar', before: async () => { await page.getByRole('link', { name: 'Kitchen plans', exact: true }).click(); await expect(page).toHaveURL(/\/meetings\/[^/]+$/) },
      open: () => page.getByRole('link', { name: 'Open in Calendar' }), shown: () => event().getByLabel('Title'), back: () => event().getByRole('button', { name: /^(Close|Back|Cancel)$/ }).first().click(), escape: 'back' },
    { place: 'Meetings, interviews', at: '/meetings/interviews', opens: 'an interview day', open: () => page.locator('main').getByRole('link', { name: /Spring interviews/ }).first(), shown: () => /\/meetings\/interviews\/\d+$/, back: arrow(page), escape: 'stays' },
    // On a computer it opens beside the list, with nothing to go back from.
    { place: 'Meetings, past, the next page', at: '/meetings/past', opens: 'a meeting', before: async () => { await button(page, 'Next').click(); await expect(rows).toHaveCount(past.length - 4) },
      open: was, shown, back: wide ? undefined : arrow(page), escape: 'stays', kept: () => expect(rows).toHaveCount(past.length - 4) },
    { place: 'Meetings, past, searched', at: '/meetings/past', opens: 'a recording', before: async () => { await page.getByLabel('Find a past meeting').fill('drawings'); await expect(rows).toHaveCount(1); await was().click(); await expect(page).toHaveURL(shown()) },
      open: () => page.getByRole('link', { name: opened.files[0].name }), shown: () => new RegExp(`select=${film}$`), kept: () => expect(page.getByRole('region', { name: 'Recordings' })).toBeVisible() },
  ])
})

test("the header's search, events, signature requests and Verify", async ({ page, baseURL }, info) => {
  test.setTimeout(600_000)
  const phone = isPhone(info)
  const { who, a, enter } = await person(page, baseURL!, info, 'bav')
  const lease = await uploadFile(baseURL!, who, '/Lease harbour.pdf', pdf)
  const contract = await uploadFile(baseURL!, who, '/Contract.pdf', signed)
  await a.raw('PUT', '/files/content?path=/harbour%20notes.txt', Buffer.from('pier'), 'text/plain')
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections.find((c: { components: string[] }) => c.components.includes('VEVENT')).id
  await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Harbour walk', start: '2026-12-10T10:00:00', end: '2026-12-10T11:00:00', timeZone: 'UTC' })
  const req = await a.call('POST', '/signing/requests', { fileId: lease, name: 'Lease', ordered: false, signers: [{ name: 'Ann First', email: 'ann@example.org', verify: 'link' }],
    fields: [{ signer: 0, kind: 'signature', box: { page: 1, x: 60, y: 300, w: 180, h: 50 } }] })
  await enter()
  const words = (q: string) => async () => {
    if (phone) await button(page, 'Search').first().click()
    await page.getByRole('combobox', { name: 'Search' }).fill(q)
  }
  const hit = (name: string) => () => page.getByRole('listbox', { name: 'Search results' }).getByRole('option').filter({ hasText: name }).first()
  const event = () => page.getByRole('dialog').first()
  await walk(page, info, [
    { place: "Calendar, the header's search", at: '/calendar/month/2026-12-01', opens: 'a PDF', before: words('Lease harbour'), open: hit('Lease harbour.pdf'), shown: () => new RegExp(`/pdf/${lease}`), back: arrow(page), escape: 'stays' },
    { place: "Calendar, the header's search", at: '/calendar/month/2026-12-01', opens: 'a text file', before: words('harbour notes'), open: hit('harbour notes.txt'), shown: () => dialog(page, 'harbour notes.txt'), back: shut(page, 'harbour notes.txt'), escape: 'back' },
    { place: 'Calendar', at: '/calendar/day/2026-12-10', opens: 'an event', open: () => main(page).getByText('Harbour walk').first(), shown: event, back: () => event().getByRole('button', { name: /^(Close|Back|Cancel)$/ }).first().click(), browser: phone, escape: 'back' },
    { place: 'Signing, Sent', at: '/pdf/signing/sent', opens: 'a request', open: () => main(page).getByRole('link', { name: /Lease/ }).first(), shown: () => new RegExp(`/pdf/signing/requests/${req.id}$`), back: arrow(page), escape: 'stays' },
    { place: 'A signature request', at: `/pdf/signing/requests/${req.id}`, opens: 'Add signer', open: () => button(page, 'Add signer'), shown: () => /\/add$/, back: arrow(page), escape: 'stays' },
    { place: 'A signed PDF', at: `/pdf/${contract}`, opens: 'Verify', before: async () => { await expect(page.locator('.pdf-scroll .page').first()).toBeVisible({ timeout: 30_000 }); if (phone) await button(page, 'More').first().click() },
      open: () => page.getByRole(phone ? 'button' : 'link', { name: 'Verify signatures', exact: true }), shown: () => /\/pdf\/signing\/verify\?file=/, back: arrow(page), escape: 'stays' },
  ])
})
