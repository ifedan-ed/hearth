// Calendar: the week, day, month and agenda views; making an event by
// dragging over empty time, moving and resizing by dragging, editing one
// occurrence of a repeating event; an invitation answered; calendars
// made, shared, published, subscribed to and imported into; the time zone
// setting; every screen at desktop and phone width. On a phone the editor
// is a page with its bar on top; an event one may only see opens as
// details with "Copy to my calendar"; closing with changes asks first.
import { expect, test } from '@playwright/test'
import { join } from 'node:path'
import { api, isPhone, makeUser, nav, openApp, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test.use({ timezoneId: 'Europe/Berlin', locale: 'en-GB' })

const WEEK = '2026-12-07' // a Monday
const fx = (name: string) => join(import.meta.dirname, 'fixtures', name)

// seed fills ada's calendar for the week shown, puts an invitation from
// bob in it, and has carol share her calendar with ada to read only
// (carol is invited to nothing, so only her own event shows from it).
async function seed(baseURL: string, ada: string, bob: string, carol: string, adaId: number) {
  const a = await api(baseURL, ada, password)
  await a.call('PUT', '/me/timezone', { timeZone: 'Europe/Berlin' })
  const cals = (await a.call('GET', '/pim/collections?kind=calendar')).collections
  const cal = cals[0].id as number
  const mk = (ev: Record<string, unknown>) => a.call('POST', `/pim/calendars/${cal}/events`, { timeZone: 'Europe/Berlin', ...ev })
  await mk({ title: 'Standup', start: '2026-11-30T09:00:00', end: '2026-11-30T09:15:00', rrule: 'FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR;COUNT=20' })
  await mk({ title: 'Lunch with Grace', start: `2026-12-08T12:00:00`, end: '2026-12-08T13:00:00', location: 'Canteen' })
  await mk({ title: 'Budget call', start: '2026-12-08T12:30:00', end: '2026-12-08T13:30:00' })
  await mk({ title: 'Conference', allDay: true, start: '2026-12-09', end: '2026-12-12', timeZone: '' })
  await mk({ title: 'Dentist', start: '2026-12-10T16:00:00', end: '2026-12-10T16:45:00', alarms: [{ action: 'DISPLAY', trigger: '-PT30M' }] })
  const ics = [
    'BEGIN:VCALENDAR', 'VERSION:2.0', 'PRODID:-//t//EN', 'BEGIN:VEVENT', 'UID:inv-e2e-' + ada, 'DTSTAMP:20261201T000000Z',
    'DTSTART:20261211T100000Z', 'DTEND:20261211T110000Z', 'SUMMARY:Quarterly review',
    `ORGANIZER;CN=Bob Builder:mailto:${bob}@example.org`, `ATTENDEE;CN=Bob Builder;PARTSTAT=ACCEPTED:mailto:${bob}@example.org`,
    `ATTENDEE;CN=Ada;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:${ada}@example.org`, 'END:VEVENT', 'END:VCALENDAR', '',
  ].join('\r\n')
  await a.call('POST', `/pim/calendars/${cal}/import`, ics)
  await a.dispose()
  const b = await api(baseURL, carol, password)
  const bcal = (await b.call('POST', '/pim/collections', { kind: 'calendar', name: 'Town events', components: ['VEVENT'] })).id as number
  await b.call('POST', `/pim/calendars/${bcal}/events`, { timeZone: 'Europe/Berlin', title: 'Holiday talk', start: '2026-12-08T15:00:00', end: '2026-12-08T16:00:00', location: 'Town hall' })
  await b.call('POST', `/pim/collections/${bcal}/shares`, { type: 'user', withId: adaId, writable: false })
  await b.dispose()
}

test('the calendar', async ({ page, baseURL }, info) => {
  const phone = isPhone(info)
  const ada = unique(info, 'ada')
  const bob = unique(info, 'bob')
  const adaUser = await makeUser(baseURL!, ada, { displayName: 'Ada', email: `${ada}@example.org` })
  await makeUser(baseURL!, bob, { displayName: 'Bob Builder', email: `${bob}@example.org` })
  const carol = unique(info, 'carol')
  await makeUser(baseURL!, carol, { displayName: 'Carol', email: `${carol}@example.org` })
  await seed(baseURL!, ada, bob, carol, adaUser.id)
  const policy = watchPolicy(page)
  await signIn(page, ada, password)
  await signedIn(page)
  // The launcher takes us there.
  await page.getByRole('button', { name: 'Apps', exact: true }).click()
  await shot(page, info, '90-launcher')
  await page.keyboard.press('Escape')
  await openApp(page, 'Calendar')
  await page.goto(`/calendar/${phone ? 'day' : 'week'}/${phone ? '2026-12-08' : WEEK}`)
  await expect(page.getByRole('button', { name: /^Lunch with Grace,/ })).toBeVisible()
  await expect(page.getByRole('button', { name: /^Budget call,/ })).toBeVisible()
  await shot(page, info, phone ? '91-calendar-day' : '91-calendar-week')

  if (!phone) {
    // Drag over Thursday 14:00–15:30 to make an event. The grid opens
    // scrolled to the time of day when the week holds today (TimeGrid),
    // so at night 14:00 is out of sight: scroll it in first, whatever
    // the clock says.
    const hour = 48
    const grid = page.locator('.tg-body')
    // show scrolls the grid so hour h is near its top.
    const show = (h: number) => grid.evaluate((el, top) => { el.scrollTop = top }, h * hour)
    await show(13)
    const col = page.locator('.tg-col[data-day="2026-12-10"]')
    const box = (await col.boundingBox())!
    // The column's box is in page terms, its scroll already counted.
    const yAt = (h: number) => box.y + h * hour
    await page.mouse.move(box.x + box.width / 2, yAt(14) + 2)
    await page.mouse.down()
    await page.mouse.move(box.x + box.width / 2, yAt(15.5), { steps: 6 })
    await page.mouse.up()
    const ed = page.getByRole('dialog', { name: 'New event' })
    await expect(ed).toBeVisible()
    await expect(ed.getByLabel('Start time')).toHaveValue('14:00')
    await expect(ed.getByLabel('End time')).toHaveValue('15:30')
    await ed.getByLabel('Title').fill('Design review')
    await ed.getByLabel('Add a reminder').selectOption('-PT15M')
    await ed.getByLabel('Attendees').fill('Bob')
    // Every project's run makes its own Bob Builder on the one test
    // server, so "Bob" finds as many as have run before this one (three
    // by desktop-webkit's turn): take this test's Bob by his address.
    await ed.getByRole('button', { name: new RegExp(`Bob Builder ${bob}@`) }).click()
    await ed.getByRole('button', { name: 'Show busy times' }).click()
    await expect(ed.getByLabel('Busy times')).toBeVisible()
    await shot(page, info, '92-editor')
    await ed.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('button', { name: /^Design review,/ })).toBeVisible()

    // Drag the lunch from Tuesday to Wednesday, an hour later.
    await show(11)
    const lunch = page.getByRole('button', { name: /^Lunch with Grace,/ })
    const lb = (await lunch.boundingBox())!
    await page.mouse.move(lb.x + lb.width / 2, lb.y + 8)
    await page.mouse.down()
    await page.mouse.move(lb.x + lb.width / 2 + box.width, lb.y + 8 + hour, { steps: 8 })
    await page.mouse.up()
    await expect(page.locator('.tg-col[data-day="2026-12-09"]').getByRole('button', { name: /^Lunch with Grace, 13:00/ })).toBeVisible()
    // Make the dentist longer by its bottom edge, twice in a row before
    // the week reloads (its reloads held back here): the second drag is
    // saved over the first one's version, not refused as stale and put
    // back.
    const held: (() => Promise<void>)[] = []
    await page.route(/\/api\/v1\/pim\/events\?/, (r) => { held.push(() => r.continue().catch(() => {})) })
    const put = () => page.waitForResponse((r) => r.request().method() === 'PUT' && r.request().postDataJSON()?.event?.title === 'Dentist')
    await show(14)
    const dentist = page.getByRole('button', { name: /^Dentist,/ })
    const db = (await dentist.boundingBox())!
    const first = put()
    await page.mouse.move(db.x + db.width / 2, db.y + db.height - 3)
    await page.mouse.down()
    await page.mouse.move(db.x + db.width / 2, db.y + db.height - 3 + hour / 2, { steps: 5 })
    await page.mouse.up()
    await expect(page.getByRole('button', { name: /^Dentist, 16:00 – 17:15/ })).toBeVisible()
    expect((await first).status()).toBe(200)
    const again = (await dentist.boundingBox())!
    const second = put()
    await page.mouse.move(again.x + again.width / 2, again.y + again.height - 3)
    await page.mouse.down()
    await page.mouse.move(again.x + again.width / 2, again.y + again.height - 3 + hour / 2, { steps: 5 })
    await page.mouse.up()
    expect((await second).status()).toBe(200)
    await page.unroute(/\/api\/v1\/pim\/events\?/)
    await Promise.all(held.map((f) => f()))
    // The reloaded week shows what the server kept.
    await expect(page.getByRole('button', { name: /^Dentist, 16:00 – 17:45/ })).toBeVisible()
  } else {
    // On a phone: tap empty time to make an event.
    await page.getByRole('main').getByRole('button', { name: 'New event' }).click()
    const ed = page.getByRole('dialog', { name: 'New event' })
    await ed.getByLabel('Title').fill('Design review')
    await shot(page, info, '92-editor')
    // A page: the whole screen, 16 px gutters, the date and time on one
    // row, and the bar (Close, the title, Save) on top while it scrolls.
    const vw = page.viewportSize()!.width
    const dlg = (await ed.boundingBox())!
    expect(dlg.x).toBe(0)
    expect(dlg.width).toBe(vw)
    const title = (await ed.getByLabel('Title').boundingBox())!
    expect(title.x).toBeGreaterThanOrEqual(16)
    expect(title.x + title.width).toBeLessThanOrEqual(vw - 16)
    const date = (await ed.getByLabel('Starts').boundingBox())!
    const time = (await ed.getByLabel('Start time').boundingBox())!
    expect(Math.abs(date.y - time.y)).toBeLessThan(4)
    expect(time.x + time.width).toBeLessThanOrEqual(vw - 16)
    await ed.evaluate((d) => d.scrollTo(0, d.scrollHeight))
    const bar = ed.locator('.dialog-head')
    await expect(bar.getByRole('button', { name: 'Close' })).toBeInViewport()
    await expect(bar.getByRole('heading', { name: 'New event' })).toBeInViewport()
    await expect(bar.getByRole('button', { name: 'Save' })).toBeInViewport()
    expect((await bar.boundingBox())!.y).toBe(0)
    await shot(page, info, '92b-editor-scrolled')
    await bar.getByRole('button', { name: 'Save' }).click()
    await expect(ed).toBeHidden()
  }

  // Closing with changes asks first: the browser's back on a phone,
  // Escape on a computer. Keeping on keeps what was typed.
  await page.getByRole('main').getByRole('button', { name: 'New event' }).click()
  const fresh = page.getByRole('dialog', { name: 'New event' })
  await fresh.getByLabel('Title').fill('Half typed')
  const leave = () => (phone ? page.goBack() : page.keyboard.press('Escape'))
  await leave()
  const asked = page.getByRole('dialog', { name: 'Discard' })
  await expect(asked).toBeVisible()
  await asked.getByRole('button', { name: 'Cancel' }).click()
  // The question gone first: a key or back pressed while it still closes
  // went to it, not to the editor (GitHub, run 46915010940).
  await expect(asked).toBeHidden()
  await expect(fresh.getByLabel('Title')).toHaveValue('Half typed')
  await leave()
  await asked.getByRole('button', { name: 'Discard' }).click()
  await expect(fresh).toBeHidden()
  await expect(page.getByRole('button', { name: /^Half typed,/ })).toHaveCount(0)
  // Nothing typed: back closes at once.
  if (phone) {
    await page.getByRole('main').getByRole('button', { name: 'New event' }).click()
    await expect(fresh).toBeVisible()
    await page.goBack()
    await expect(fresh).toBeHidden()
  }

  // An event of a calendar shared to read only: details, not a form; on
  // a phone its name is the bar's title, with Back. Copied, it is one's own.
  await page.getByRole('button', { name: /^Holiday talk,/ }).click()
  const view = page.getByRole('dialog', { name: phone ? 'Holiday talk' : 'Event' })
  await expect(view.getByText('Town hall')).toBeVisible()
  await expect(view.getByRole('textbox')).toHaveCount(0)
  await expect(view.getByRole('button', { name: 'Save' })).toHaveCount(0)
  if (phone) await expect(view.getByRole('button', { name: 'Back' })).toBeInViewport()
  await shot(page, info, '92c-event-read-only')
  await view.getByRole('button', { name: 'Copy to my calendar' }).click()
  await expect(view).toBeHidden()
  await expect(page.getByRole('button', { name: /^Holiday talk,/ })).toHaveCount(2)

  // One occurrence of the standup changed: "This event".
  await page.getByRole('button', { name: /^Standup,/ }).first().click()
  const ed = page.getByRole('dialog', { name: 'Edit event' })
  await expect(ed.getByLabel('Title')).toHaveValue('Standup')
  await ed.getByLabel('Title').fill('Standup (planning)')
  await ed.getByRole('button', { name: 'Save' }).click()
  const scope = page.getByRole('dialog', { name: 'Change a repeating event' })
  await expect(scope).toBeVisible()
  await shot(page, info, '93-repeat-scope')
  await scope.getByRole('button', { name: 'This event' }).click()
  await expect(page.getByRole('button', { name: /^Standup \(planning\),/ })).toHaveCount(1)

  // Month, agenda, day by keyboard (m, a, d).
  await page.locator('body').press('m')
  await expect(page.locator('.mv')).toBeVisible()
  await shot(page, info, '94-calendar-month')
  await page.locator('body').press('a')
  await expect(page.getByRole('list', { name: 'Agenda' })).toBeVisible()
  await shot(page, info, '95-calendar-agenda')
  await page.goto('/calendar/day/2026-12-11')
  await expect(page.getByRole('button', { name: /^Quarterly review,/ })).toBeVisible()
  await shot(page, info, '96-calendar-day')

  // An invitation can be answered, but the grid must not offer to
  // reschedule someone else's meeting on the attendee's copy.
  const review = page.getByRole('button', { name: /^Quarterly review,/ })
  await expect(review.locator('.ev-resize')).toHaveCount(0)
  const invitation = page.waitForResponse((r) => r.request().method() === 'GET' && /\/pim\/calendars\/\d+\/events\//.test(r.url()))
  await review.click()
  const version = (await (await invitation).json()).etag
  expect(version).toBeTruthy()
  const inv = page.getByRole('dialog', { name: phone ? 'Quarterly review' : 'Event' })
  await expect(inv.getByText('Invitation from')).toBeVisible()
  await shot(page, info, '97-invitation')
  const answer = page.waitForRequest('**/events/*/respond')
  await inv.getByRole('button', { name: 'Accept' }).click()
  expect((await answer).postDataJSON()).toMatchObject({ partStat: 'ACCEPTED', etag: version })
  await expect(inv).toBeHidden()

  // The calendars: make one, share it, publish it, subscribe, import.
  // On a phone the navigation closes after each pick: open it each time.
  const side = () => nav(page, 'Calendars')
  await side()
  if (phone) await shot(page, info, '98-calendar-drawer')
  await (await side()).getByRole('button', { name: 'New calendar' }).click()
  let d = page.getByRole('dialog', { name: 'New calendar' })
  await d.getByLabel('Name').fill('Work')
  await d.getByRole('radio').nth(2).click()
  await shot(page, info, '99-new-calendar')
  await d.getByRole('button', { name: 'Create' }).click()
  await expect((await side()).getByText('Work', { exact: true })).toBeVisible()
  await (await side()).getByRole('button', { name: 'Actions for Work' }).click()
  await page.getByRole('menuitem', { name: 'Share' }).click()
  d = page.getByRole('dialog', { name: 'Share “Work”' })
  await d.getByLabel('Share with a person, group or team').fill(bob)
  await d.getByRole('button', { name: /Bob Builder/ }).click()
  await expect(d.getByLabel('Access for Bob Builder')).toBeVisible()
  await d.getByLabel('Access for Bob Builder').selectOption('w')
  await shot(page, info, 'a0-share-calendar')
  await d.getByRole('button', { name: 'Done' }).click()
  await (await side()).getByRole('button', { name: 'Actions for Work' }).click()
  await page.getByRole('menuitem', { name: 'Publish' }).click()
  d = page.getByRole('dialog', { name: 'Publish “Work”' })
  await d.getByRole('button', { name: 'Publish' }).click()
  await expect(d.getByLabel('Subscription address')).toContainText('webcal://')
  await shot(page, info, 'a1-publish')
  await d.getByRole('button', { name: 'Done' }).click()
  await (await side()).getByRole('button', { name: 'Subscribe to a calendar' }).click()
  d = page.getByRole('dialog', { name: 'Subscribe to a calendar' })
  await d.getByLabel('Web address').fill('webcal://example.org/holidays.ics')
  await shot(page, info, 'a2-subscribe')
  await d.getByRole('button', { name: 'Subscribe' }).click()
  await expect((await side()).getByText('holidays', { exact: true })).toBeVisible()
  await (await side()).getByRole('button', { name: 'Import' }).click()
  d = page.getByRole('dialog', { name: 'Import events' })
  await d.getByLabel('File (.ics)').setInputFiles(fx('events.ics'))
  await d.getByLabel('Into').selectOption({ label: 'Work' })
  await d.getByRole('button', { name: 'Import' }).click()
  await expect(d.getByRole('status')).toContainText('2 added')
  await shot(page, info, 'a3-import')
  await d.getByRole('button', { name: 'Done' }).click()
  if (phone) await page.keyboard.press('Escape')

  // The time zone setting.
  await page.goto('/settings/time-zone')
  await expect(page.getByRole('combobox', { name: 'Time zone' })).toHaveValue('Europe/Berlin')
  await shot(page, info, 'a4-settings-time-zone')

  expect(policy).toEqual([])
})

// The Discard question asked again right after Cancel: the browser's
// close event for the question's last closing comes a moment later, and
// once answered the new question "no" before it was seen (ui.tsx,
// Dialog). Rounds, because it depends on that moment: before the fix
// nearly every round failed on GitHub's runners.
test('the Discard question, asked again at once', async ({ page, baseURL }, info) => {
  const name = unique(info, 'cdq')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/calendar')
  const phone = isPhone(info)
  const fresh = page.getByRole('dialog', { name: 'New event' })
  const asked = page.getByRole('dialog', { name: 'Discard' })
  const leave = () => (phone ? page.goBack() : page.keyboard.press('Escape'))
  for (let round = 0; round < 6; round++) {
    await page.getByRole('main').getByRole('button', { name: 'New event' }).click()
    await fresh.getByLabel('Title').fill('Half typed')
    await leave()
    await asked.getByRole('button', { name: 'Cancel' }).click()
    await expect(fresh.getByLabel('Title')).toHaveValue('Half typed')
    await leave()
    await asked.getByRole('button', { name: 'Discard' }).click()
    await expect(fresh).toBeHidden()
  }
  if (phone) return
  // Escape again and again, with no other key or press between: the
  // question each time, never the form closed under it.
  await page.getByRole('main').getByRole('button', { name: 'New event' }).click()
  await fresh.getByLabel('Title').fill('Half typed')
  for (let round = 0; round < 3; round++) {
    await page.keyboard.press('Escape')
    await expect(asked).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(asked).toBeHidden()
    await expect(fresh.getByLabel('Title')).toHaveValue('Half typed')
  }
})

// Saving new events keeps the hours where they were: four events made
// one after another by dragging, each editor pictured before its Save
// (a full-page picture used to drop the grid's scroll to 00:00 whenever
// the editor made the page taller: helpers.ts, shot).
test('making events keeps the hours in sight', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'dragging over the hours is the desktop grid')
  const ada = unique(info, 'adh')
  const bob = unique(info, 'bbh')
  await makeUser(baseURL!, ada, { displayName: 'Ada', email: `${ada}@example.org` })
  await makeUser(baseURL!, bob, { displayName: 'Bob Builder', email: `${bob}@example.org` })
  const a = await api(baseURL!, ada, password)
  await a.call('PUT', '/me/timezone', { timeZone: 'Europe/Berlin' })
  await a.dispose()
  await signIn(page, ada, password)
  await signedIn(page)
  await page.goto(`/calendar/week/${WEEK}`)
  const grid = page.locator('.tg-body')
  await expect(grid).toBeVisible()
  const hour = 48
  await grid.evaluate((el, top) => { el.scrollTop = top }, 13 * hour)
  const at = await grid.evaluate((el) => el.scrollTop)
  expect(at).toBeGreaterThan(0)
  for (const [i, day] of ['2026-12-07', '2026-12-08', '2026-12-09', '2026-12-10'].entries()) {
    const box = (await page.locator(`.tg-col[data-day="${day}"]`).boundingBox())!
    await page.mouse.move(box.x + box.width / 2, box.y + (14 + i * 0.5) * hour + 2)
    await page.mouse.down()
    await page.mouse.move(box.x + box.width / 2, box.y + (15 + i * 0.5) * hour, { steps: 4 })
    await page.mouse.up()
    const ed = page.getByRole('dialog', { name: 'New event' })
    await expect(ed).toBeVisible()
    await ed.getByLabel('Title').fill(`Block ${i + 1}`)
    // With someone invited and their busy times shown, the editor is as
    // tall as it gets.
    await ed.getByLabel('Attendees').fill(bob)
    await ed.getByRole('button', { name: new RegExp(`Bob Builder ${bob}@`) }).click()
    await ed.getByRole('button', { name: 'Show busy times' }).click()
    await expect(ed.getByLabel('Busy times')).toBeVisible()
    await shot(page, info, `93-editor-${i + 1}`)
    await ed.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('button', { name: new RegExp(`^Block ${i + 1},`) })).toBeVisible()
    expect(await grid.evaluate((el) => el.scrollTop), `after saving Block ${i + 1}`).toBe(at)
  }
})

test('a month in a low window, a cancelled meeting and a subscription that fails', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'a phone\'s month shows two events a day')
  const ada = unique(info, 'adm')
  await makeUser(baseURL!, ada, { displayName: 'Ada', email: `${ada}@example.org` })
  const a = await api(baseURL!, ada, password)
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id as number
  for (const [i, title] of ['One', 'Two', 'Three', 'Four', 'Five'].entries()) {
    await a.call('POST', `/pim/calendars/${cal}/events`, { timeZone: 'Europe/Berlin', title, start: `2026-12-08T${10 + i}:00:00`, end: `2026-12-08T${10 + i}:30:00` })
  }
  await a.call('POST', `/pim/calendars/${cal}/import`, ['BEGIN:VCALENDAR', 'VERSION:2.0', 'PRODID:-//t//EN', 'BEGIN:VEVENT', 'UID:off-' + ada, 'DTSTAMP:20261201T000000Z',
    'DTSTART:20261211T100000Z', 'DTEND:20261211T110000Z', 'SUMMARY:Called off', 'STATUS:CANCELLED', 'ORGANIZER;CN=Bob:mailto:bob@example.org',
    `ATTENDEE;CN=Ada;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:${ada}@example.org`, 'END:VEVENT', 'END:VCALENDAR', ''].join('\r\n'))
  await a.dispose()
  await page.route(/\/pim\/collections(\?|$)/, async (r) => {
    if (r.request().method() !== 'GET') return r.continue()
    const res = await r.fetch()
    const body = await res.json()
    body.collections.push({ ...body.collections[0], id: 999999, name: 'Holidays abroad', kind: 'subscription', writable: false, sourceUrl: 'https://example.org/gone.ics', refreshError: 'the calendar\'s server answered 404' })
    await r.fulfill({ response: res, json: body })
  })
  await page.setViewportSize({ width: 1366, height: 650 })
  await signIn(page, ada, password)
  await signedIn(page)
  await page.goto('/calendar/month/2026-12-08')
  const third = (await page.getByRole('button', { name: /^Three,/ }).boundingBox())!
  const more = (await page.getByRole('button', { name: '+2 more' }).boundingBox())!
  expect(more.y).toBeGreaterThanOrEqual(third.y + third.height - 1)
  await page.getByRole('button', { name: /^Called off/ }).click()
  const ev = page.getByRole('dialog')
  await expect(ev.getByText('Cancelled', { exact: true })).toBeVisible()
  await expect(ev.getByRole('button', { name: 'Accept' })).toHaveCount(0)
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: /^Not refreshed: the calendar's server answered 404/ }).click()
  await expect(page.getByRole('dialog', { name: 'Edit calendar' })).toContainText('https://example.org/gone.ics')
})
