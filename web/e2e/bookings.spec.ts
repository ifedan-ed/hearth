// The owner's way to a booking's meeting, from a page made to the call's
// page opened: the booking page's own link, then for each kind of meeting
// the link in Bookings, the notification, the owner's mail and the calendar
// event, all for bookings really made by a guest. Then the past ones, also
// after the booking page was deleted. What a test cannot make happen (a
// connected account's meeting on its way or refused, one kept open or
// forgotten, a long history) is answered by the test; the server's side of
// those is internal/httpapi TestBookingMeetingStates. Screenshots bookings-*.
import { expect, test, type Browser, type BrowserContext, type Locator, type Page, type TestInfo } from '@playwright/test'
import { api, bookerAddress, expectInside, isPhone, makeUser, nav, password, shot, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'
import { pickTime, way } from './booking'
import { mailOn, newest } from './mailbox'

test.use({ locale: 'en-GB', timezoneId: 'UTC' })

async function owner(page: Page, info: TestInfo, baseURL: string) {
  const who = unique(info, 'bk')
  await makeUser(baseURL, who, { email: `${who}@hearth.test`, displayName: 'Alex Morgan' })
  const a = await api(baseURL, who, password)
  await a.call('PUT', '/me/timezone', { timeZone: 'UTC' })
  await signIn(page, who, password)
  await signedIn(page)
  return { a, email: `${who}@hearth.test` }
}

// book makes a booking as someone without an account does.
async function book(browser: Browser, baseURL: string, url: string, name: string, about?: string) {
  const ctx = await browser.newContext({ baseURL, timezoneId: 'UTC' })
  const guest = await ctx.newPage()
  await guest.goto(url)
  await pickTime(guest)
  await guest.getByLabel('Name').fill(name)
  await guest.getByLabel('Email').fill(bookerAddress(name))
  if (about) await guest.getByLabel('What is it about?').fill(about)
  await guest.getByRole('button', { name: 'Book' }).click()
  await expect(guest.getByRole('status')).toHaveText('Booked')
  await ctx.close()
}

const row = (page: Page, name: string) => page.locator('.appt-booking').filter({ hasText: name })
const joins = (scope: Locator) => scope.getByRole('link', { name: /^(Join|Start)$/ })

// Nothing sticks out of a card, and the page does not scroll sideways.
async function tidy(page: Page) {
  for (const card of await page.locator('.appt-day .card').all()) await expectInside(card)
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
}

// opens presses a link that opens a tab, and gives the tab.
async function opens(context: BrowserContext, link: Locator) {
  const [tab] = await Promise.all([context.waitForEvent('page'), link.click()])
  await tab.waitForLoadState()
  return tab
}

const typed = 'https://meet.example.net/alex-morgan'

for (const [kind, type, name] of [['Hearth Talk', 'talk', 'Hearth Talk'], ['plugNmeet', 'plugnmeet', 'plugNmeet'], ['a pasted link', 'link', 'Own video link']]) {
  test(`the owner finds and opens a booking's meeting everywhere: ${kind}`, async ({ page, context, browser, baseURL }, info) => {
    test.setTimeout(120_000)
    const { a, email } = await owner(page, info, baseURL!)
    if (type !== 'link') {
      const can = await a.call('GET', '/appointments/pages')
      test.skip(!(type === 'talk' ? can.talkMeetings : can.plugNmeet), 'this server does not make these meetings')
    }
    const policy = watchPolicy(page)
    await context.route('https://meet.example.net/**', (r) => r.fulfill({ contentType: 'text/html', body: '<title>Alex</title><h1>Pasted room</h1>' }))

    // The booking page, made on the screen, and its own link in the list.
    await page.goto('/appointments/pages/new')
    await page.getByLabel('Name', { exact: true }).fill('Consultation')
    await way(page, name).check()
    if (type === 'link') await page.getByRole('textbox', { name: 'Video link', exact: true }).fill(typed)
    await expect(page.getByLabel('Email me about bookings')).toBeChecked()
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    const card = page.locator('.appt-card').filter({ hasText: 'Consultation' })
    // The page is listed once it is saved: only then is it asked for.
    await expect(card).toBeVisible()
    const pg = (await a.call('GET', '/appointments/pages')).pages[0]
    await expect(card.getByLabel('Link', { exact: true })).toHaveText(pg.url)
    await expect(card.getByLabel('Link', { exact: true })).toBeInViewport()
    await expect(card.getByRole('button', { name: 'Copy' })).toBeVisible()
    await expectInside(card)
    await shotThemes(page, info, `bookings-${type}-1-page`)
    const pub = await opens(context, card.getByRole('link', { name: 'Open' }))
    expect(pub.url()).toContain(new URL(pg.url).pathname)
    await expect(pub.getByRole('heading', { level: 1, name: 'Consultation' })).toBeVisible()
    await pub.close()

    await book(browser, baseURL!, pg.url, 'Sam Okafor')
    const [booked] = (await a.call('GET', '/appointments/bookings')).bookings
    const link = type === 'link' ? typed : `${baseURL}/${type === 'talk' ? 'meet' : 'join'}/${booked.meeting}`
    expect(booked).toMatchObject({ joinState: 'open', joinUrl: link })
    // Hearth's meetings are started, days before they are due; a pasted
    // address is only opened. Either way in a tab of its own.
    const check = async (scope: Locator, open: boolean) => {
      await expect(scope.getByLabel('Meeting link')).toHaveText(link)
      await expect(scope.getByRole('button', { name: 'Copy' })).toBeVisible()
      await expect(joins(scope)).toHaveText(type === 'link' ? 'Join' : 'Start')
      if (!open) return
      const tab = await opens(context, joins(scope))
      if (type === 'link') await expect(tab.getByRole('heading', { name: 'Pasted room' })).toBeVisible()
      else {
        await expect(tab.getByText('Joining as Alex Morgan')).toBeVisible()
        await expect(tab.getByRole('button', { name: 'Start', exact: true })).toBeEnabled()
        await expect(tab.getByRole('button', { name: 'End meeting' })).toBeVisible()
      }
      await tab.close()
    }

    // The notification opens the booking.
    await page.goto('/')
    await page.getByRole('button', { name: /^Notifications/ }).click()
    await page.getByRole('dialog', { name: 'Notifications' }).getByRole('link', { name: /Sam Okafor booked Consultation/ }).click()
    await expect(page).toHaveURL(new RegExp(`/appointments/bookings\\?booking=${booked.id}$`))
    const mine = row(page, 'Sam Okafor')
    await expect(mine).toHaveAttribute('aria-current', 'true')
    await expect(joins(mine)).toBeInViewport()
    await check(mine, true)

    // Bookings, by its own way in.
    await page.goto('/appointments')
    await (await nav(page, 'Appointments')).getByRole('link', { name: 'Bookings' }).click()
    await check(mine, false)
    await tidy(page)
    await shotThemes(page, info, `bookings-${type}-2-list`)

    // The event in the calendar.
    await page.goto('/calendar/day/' + booked.start.slice(0, 10))
    await page.getByRole('button', { name: /^Consultation: Sam Okafor,/ }).click()
    const event = page.getByRole('dialog', { name: 'Edit event' })
    await joins(event).scrollIntoViewIfNeeded()
    await expectInside(event.locator('.ed-booked'))
    await shot(page, info, `bookings-${type}-3-event`)
    await check(event, true)

    // The owner's mail, as delivered.
    if (mailOn) {
      await expect.poll(() => newest(email, /^New booking: Consultation, Sam Okafor/), { timeout: 30_000 }).not.toBe('')
      const text = newest(email, /^New booking:/).replace(/=\r?\n/g, '').replace(/=3D/g, '=')
      expect(text).toContain(link)
      expect(text).toContain(`${baseURL}/appointments/bookings?booking=${booked.id}`)
    }
    await a.dispose()
    expect(policy).toEqual([])
  })
}

test('past and cancelled bookings keep who, when and their links, without their booking page', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(120_000)
  const { a } = await owner(page, info, baseURL!)
  const policy = watchPolicy(page)
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const all = [{ from: '00:00', to: '24:00' }]
  const pg = await a.call('POST', '/appointments/pages', { title: 'Consultation', active: true, calendarId: cal, rules: {
    description: '', durations: [30], location: 'Room 4', link: typed, questions: [{ label: 'What is it about?', required: false }], busyCalendars: [], zone: 'UTC',
    weekly: [all, all, all, all, all, all, all], overrides: [], bufferBefore: 0, bufferAfter: 0, minNotice: 1440, maxPerDay: 0, horizon: 30, step: 30, reminder: 0 } })
  for (const name of ['Sam Okafor', 'Priya Nair', 'Kim Lee']) await book(browser, baseURL!, pg.url, name, 'Plans of ' + name)
  const booked = (await a.call('GET', '/appointments/bookings')).bookings as { id: number; name: string; eventUri: string }[]
  expect(booked).toHaveLength(3)
  const of = (name: string) => booked.find((b) => b.name === name)!
  // Sam's took place two days ago; Priya's is cancelled; the page goes.
  const at = `/pim/calendars/${cal}/events/${encodeURIComponent(of('Sam Okafor').eventUri)}`
  const ev = await a.call('GET', at)
  const day = new Date(Date.now() - 2 * 86_400_000).toISOString().slice(0, 10)
  await a.call('PUT', at, { event: { ...ev, start: `${day}T10:00:00`, end: `${day}T10:30:00` }, etag: ev.etag })
  await a.call('POST', `/appointments/bookings/${of('Priya Nair').id}/cancel`)
  await a.call('DELETE', `/appointments/pages/${pg.id}`)

  await page.goto('/appointments/bookings')
  await expect(page.locator('.appt-booking')).toHaveCount(1)
  const kim = row(page, 'Kim Lee')
  await expect(joins(kim)).toHaveAttribute('href', typed)
  await expect(kim.getByLabel('Meeting link')).toHaveText(typed)

  await page.getByRole('navigation', { name: 'Bookings' }).getByRole('link', { name: 'Past' }).click()
  await expect(page).toHaveURL(/\/appointments\/bookings\/past$/)
  // Newest first: Priya's was to come.
  await expect(page.locator('.appt-booking')).toContainText([/Priya Nair/, /Sam Okafor/])
  const priya = row(page, 'Priya Nair'), sam = row(page, 'Sam Okafor')
  await expect(priya.getByText('Cancelled', { exact: true })).toBeVisible()
  await expect(priya.getByText('Meeting cancelled')).toBeVisible()
  await expect(sam.getByText('10:00 – 10:30')).toBeVisible()
  await expect(sam.getByText('Consultation', { exact: true })).toBeVisible()
  await expect(sam.getByText('Room 4')).toBeVisible()
  await expect(sam.getByText('Plans of Sam Okafor')).toBeVisible()
  await expect(sam.getByText('Meeting ended')).toBeVisible()
  for (const r of [priya, sam]) {
    await expect(joins(r)).toHaveCount(0)
    await expect(r.getByLabel('Meeting link')).toHaveText(typed)
    await expect(r.getByRole('button', { name: 'Copy' })).toBeVisible()
    await expect(r.getByRole('button', { name: 'Cancel' })).toHaveCount(0)
  }
  await tidy(page)
  await shotThemes(page, info, 'bookings-past')

  // An older notification of a booking that is over finds it here.
  await page.goto(`/appointments/bookings?booking=${of('Sam Okafor').id}`)
  await expect(page).toHaveURL(/\/past\?booking=\d+$/)
  await expect(sam).toHaveAttribute('aria-current', 'true')

  // One to come is shown once: words typed after that stay in this list.
  await page.goto(`/appointments/bookings?booking=${of('Kim Lee').id}`)
  await expect(kim).toHaveAttribute('aria-current', 'true')
  await page.getByLabel('Search bookings').fill('Nobody')
  await expect(page.locator('.appt-booking')).toHaveCount(0)
  await page.waitForTimeout(500)
  await expect(page).toHaveURL(/\/bookings\?booking=\d+/)

  // Its calendar event says the same.
  await page.goto('/calendar/day/' + day)
  await page.getByRole('button', { name: /^Consultation: Sam Okafor,/ }).click()
  const event = page.getByRole('dialog', { name: 'Edit event' })
  await expect(event.getByText('Meeting ended')).toBeVisible()
  await expect(event.getByLabel('Meeting link')).toHaveText(typed)
  await expect(joins(event)).toHaveCount(0)

  // Deleted, one with its calendar event and then the rest: the coming
  // booking stays.
  await page.goto('/appointments/bookings/past')
  await sam.getByRole('button', { name: "Delete Sam Okafor's booking" }).click()
  const question = page.getByRole('dialog', { name: 'Delete booking' })
  const also = question.getByRole('switch', { name: 'Also remove it from my calendar' })
  await expect(also).not.toBeChecked()
  await expectInside(question)
  await shotThemes(page, info, 'bookings-delete')
  await also.click()
  await question.getByRole('button', { name: 'Delete', exact: true }).click()
  await expect(question).toHaveCount(0)
  await expect(page.locator('.appt-booking')).toContainText([/Priya Nair/])
  await expect(sam).toHaveCount(0)
  await expect(a.call('GET', at)).rejects.toThrow()
  await page.getByRole('button', { name: 'Clear past' }).click()
  await shotThemes(page, info, 'bookings-clear-past')
  await page.getByRole('dialog', { name: 'Clear past' }).getByRole('button', { name: 'Delete', exact: true }).click()
  await expect(page.getByText('No past bookings')).toBeVisible()
  expect((await a.call('GET', '/appointments/bookings')).bookings).toHaveLength(1)
  await a.dispose()
  expect(policy).toEqual([])
})

const token = (c: string) => c.repeat(22)
const hour = 3_600_000

test('Bookings follows a meeting being prepared, refused or over, and never offers a dead link', async ({ page, baseURL }, info) => {
  const { a } = await owner(page, info, baseURL!)
  await a.dispose()
  const policy = watchPolicy(page)
  const booking = (id: number, name: string, start: number, joinState: string, more: object = {}) => ({
    id, name, title: 'Consultation', email: `guest${id}@hearth.test`, pageId: 0, calendarId: 1, eventUri: `${id}.ics`, zone: 'UTC', status: 'booked',
    start: new Date(start).toISOString(), end: new Date(start + hour).toISOString(), answers: [{ question: 'What is it about?', answer: 'The extension at the back of the house' }],
    joinUrl: `${baseURL}/meet/${token(String(id % 10))}`, meeting: token(String(id % 10)), joinState, ...more,
  })
  const now = Date.now()
  let ended = false, made = false
  const calls: string[] = []
  await page.route((u) => u.pathname.startsWith('/api/v1/appointments/bookings'), (route) => {
    const u = new URL(route.request().url())
    if (!u.pathname.endsWith('/past')) return route.fulfill({ json: { bookings: [
      booking(1, 'Now On', now - hour / 2, ended ? 'ended' : 'open'),
      booking(2, 'Coming Zoom', now + 24 * hour, made ? 'open' : 'preparing', { provider: 'zoom' }),
      booking(7, 'Refused Meet', now + 25 * hour, 'failed', { provider: 'google_meet', mailRefused: true }),
      booking(8, 'Unsure Teams', now + 26 * hour, 'uncertain', { provider: 'teams' }),
      booking(9, 'Switched Off', now + 27 * hour, 'unavailable', { provider: 'plugnmeet' }),
    ] } })
    const after = u.searchParams.get('after')!
    calls.push(after)
    if (after) return route.fulfill({ json: { next: '', bookings: [booking(6, 'Long Ago', now - 900 * 24 * hour, 'ended', { meeting: undefined })] } })
    return route.fulfill({ json: { next: '17_5', bookings: [
      booking(3, 'Kept Open', now - 5 * hour, 'open'),
      booking(4, 'All Over', now - 48 * hour, 'ended'),
      booking(5, 'Called Off', now - 49 * hour, 'ended', { status: 'cancelled' }),
    ] } })
  })
  await page.goto('/appointments/bookings')
  const zoom = row(page, 'Coming Zoom'), refused = row(page, 'Refused Meet')
  await expect(joins(row(page, 'Now On'))).toHaveText('Join')
  await expect(zoom.getByText('Zoom is preparing this meeting…')).toBeVisible()
  await expect(joins(zoom)).toHaveCount(0)
  await expect(refused.getByText('Google Meet could not set up this meeting. Check the account, then change the booking’s time to try again.')).toBeVisible()
  await expect(refused.getByRole('link', { name: 'Meeting accounts' })).toHaveAttribute('href', '/settings/meetings')
  await expect(refused.getByText('The email to guest7@hearth.test could not be delivered')).toBeVisible()
  await expect(page.getByText('could not be delivered')).toHaveCount(1)
  await expect(row(page, 'Unsure Teams').getByText('may not have set up this meeting')).toBeVisible()
  await expect(row(page, 'Switched Off').getByText('plugNmeet is not connected')).toBeVisible()
  for (const name of ['Refused Meet', 'Unsure Teams', 'Switched Off']) await expect(joins(row(page, name))).toHaveCount(0)
  await tidy(page)
  await shotThemes(page, info, 'bookings-states')
  // The meeting is made: Start is there, with no reload of the page.
  await page.evaluate(() => { Reflect.set(window, 'kept', true) })
  made = true
  await expect(joins(zoom)).toHaveText('Start', { timeout: 15_000 })
  await expect(joins(zoom)).toHaveAttribute('href', '/join/' + token('2'))
  expect(await page.evaluate(() => Reflect.get(window, 'kept'))).toBe(true)
  // One ends while the list is open: coming back, it is not offered.
  ended = true
  await page.evaluate(() => { document.dispatchEvent(new Event('visibilitychange')) })
  await expect(row(page, 'Now On').getByText('Meeting ended')).toBeVisible()
  await expect(joins(row(page, 'Now On'))).toHaveCount(0)

  await page.getByRole('navigation', { name: 'Bookings' }).getByRole('link', { name: 'Past' }).click()
  await expect(joins(row(page, 'Kept Open'))).toHaveText('Join')
  const over = row(page, 'All Over')
  await expect(joins(over)).toHaveCount(0)
  await expect(over.getByText('Meeting ended')).toBeVisible()
  await expect(over.getByRole('link', { name: 'Meeting page' })).toHaveAttribute('href', '/meet/' + token('4'))
  await expect(over.getByLabel('Meeting link')).toHaveText(`${baseURL}/meet/${token('4')}`)
  await expect(row(page, 'Called Off').getByText('Meeting cancelled')).toBeVisible()
  await expect(joins(row(page, 'Called Off'))).toHaveCount(0)
  await tidy(page)
  await shotThemes(page, info, 'bookings-past-meetings')
  await page.getByRole('button', { name: 'Next', exact: true }).click()
  await expect(page).toHaveURL(/page=2/)
  const old = row(page, 'Long Ago')
  await expect(old.getByText('Meeting ended')).toBeVisible()
  await expect(old.getByRole('link', { name: 'Meeting page' })).toHaveCount(0)
  await expect(page.locator('.appt-booking')).toHaveCount(1)
  await expect(page.getByRole('button', { name: 'Next', exact: true })).toBeDisabled()
  expect(calls).toEqual(['', '17_5'])
  expect(policy).toEqual([])
})

test('the calendar event of a booking has the same link in the same state', async ({ page, baseURL }, info) => {
  const { a } = await owner(page, info, baseURL!)
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const day = new Date(Date.now() + 7 * 86_400_000).toISOString().slice(0, 10)
  const ev = await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Clinic: Sam', start: `${day}T10:00:00`, end: `${day}T11:00:00`, timeZone: 'UTC' })
  await a.dispose()
  const policy = watchPolicy(page)
  const tok = token('a')
  await page.route((u) => u.pathname === `/api/v1/pim/calendars/${cal}/events/${encodeURIComponent(ev.uri)}`, async (route) => {
    const response = await route.fetch()
    await route.fulfill({ response, json: { ...await response.json(), booking: true, talkMeeting: tok, url: `${baseURL}/meet/${tok}` } })
  })
  const view = { title: 'Clinic', organiser: 'Alex Morgan', startsAt: `${day}T10:00:00Z`, me: 'Alex Morgan', door: false, admits: true, organising: true, untilSet: false, ended: false }
  let answer: { status?: number; json: object } = { json: { ...view, provider: 'zoom', providerState: 'pending', calls: false } }
  await page.route('**/api/v1/talk/meet/' + tok, (route) => route.fulfill(answer))
  const dialog = page.getByRole('dialog', { name: 'Edit event' })
  const open = async () => {
    await page.goto(`/calendar/${isPhone(info) ? 'day' : 'week'}/${day}`)
    await page.getByRole('button', { name: /^Clinic: Sam,/ }).click()
    await expect(dialog.getByLabel('Meeting link')).toHaveText(`${baseURL}/${'provider' in answer.json ? 'join' : 'meet'}/${tok}`)
  }
  await open()
  await expect(dialog.getByText('Zoom is preparing this meeting…')).toBeVisible()
  await expect(joins(dialog)).toHaveCount(0)
  answer = { json: { ...view, provider: 'zoom', providerState: 'ready', calls: true } }
  await expect(joins(dialog)).toHaveText('Start', { timeout: 15_000 })
  await expect(joins(dialog)).toHaveAttribute('href', '/join/' + tok)
  answer = { json: { ...view, provider: 'zoom', providerState: 'failed', calls: false } }
  await open()
  await expect(dialog.getByText(/^Zoom could not set up this meeting/)).toBeVisible()
  await expect(dialog.getByRole('link', { name: 'Meeting accounts' })).toBeVisible()
  await expect(joins(dialog)).toHaveCount(0)
  await dialog.locator('.ed-booked').scrollIntoViewIfNeeded()
  await expectInside(dialog.locator('.ed-booked'))
  await shot(page, info, 'bookings-event-failed')
  answer = { json: { ...view, calls: true, ended: true } }
  await open()
  await expect(dialog.getByText('Meeting ended')).toBeVisible()
  await expect(dialog.getByRole('link', { name: 'Meeting page' })).toHaveAttribute('href', '/meet/' + tok)
  await expect(joins(dialog)).toHaveCount(0)
  answer = { status: 404, json: { code: 'talk_no_meeting', message: 'That meeting is not there' } }
  await open()
  await expect(dialog.getByText('Meeting ended')).toBeVisible()
  await expect(dialog.getByRole('link', { name: 'Meeting page' })).toHaveCount(0)
  // The browser itself reports the refused request.
  expect(policy.filter((m) => !m.includes('404'))).toEqual([])
})

test('visitors wait or come straight in, as the booking page says', async ({ page, browser, baseURL }, info) => {
  const { a } = await owner(page, info, baseURL!)
  test.skip(!(await a.call('GET', '/appointments/pages')).talkMeetings, 'this server does not make these meetings')
  const policy = watchPolicy(page)
  await page.goto('/appointments/pages/new')
  await page.getByLabel('Name', { exact: true }).fill('Consultation')
  const meet = page.getByRole('group', { name: 'How to meet' })
  const wait = meet.getByRole('switch', { name: 'Visitors wait until I let them in' })
  // Only for meetings whose visitors Hearth holds.
  await way(page, 'In person').check()
  await meet.getByLabel('Location').fill('Room 4')
  await expect(wait).toHaveCount(0)
  await way(page, 'In person').uncheck()
  await way(page, 'Hearth Talk').check()
  await expect(wait).toHaveAttribute('aria-checked', 'false')
  await wait.click()
  await wait.scrollIntoViewIfNeeded()
  await shotThemes(page, info, 'bookings-wait-1-editor')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.locator('.appt-card').filter({ hasText: 'Consultation' })).toBeVisible()
  const pg = (await a.call('GET', '/appointments/pages')).pages[0]
  expect(pg.rules.visitorsWait).toBe(true)

  // The visitor reads it before booking and after.
  const ctx = await browser.newContext({ baseURL, timezoneId: 'UTC', viewport: page.viewportSize() })
  const guest = await ctx.newPage()
  await guest.goto(pg.url)
  await expect(guest.getByText('You wait at the link until the organiser lets you in')).toBeVisible()
  await shotThemes(guest, info, 'bookings-wait-2-public')
  await pickTime(guest)
  await guest.getByLabel('Name').fill('Sam Okafor')
  await guest.getByLabel('Email').fill(bookerAddress('Sam'))
  await guest.getByRole('button', { name: 'Book' }).click()
  await expect(guest.getByText('You wait at the link until Alex Morgan lets you in')).toBeVisible()
  await shotThemes(guest, info, 'bookings-wait-3-booked')

  // The meeting's page says how it is now, and changes with the switch.
  const [booked] = (await a.call('GET', '/appointments/bookings')).bookings
  await page.goto(`/meet/${booked.meeting}`)
  const door = page.getByRole('switch', { name: 'Let people in directly' })
  await expect(door).toHaveAttribute('aria-checked', 'false')
  await expect(page.getByText('People wait until you let them in')).toBeVisible()
  await door.scrollIntoViewIfNeeded()
  await shotThemes(page, info, 'bookings-wait-4-meeting')
  await door.click()
  await expect(page.getByText('People with the link come straight in')).toBeVisible()
  await guest.reload()
  await expect(guest.getByText(/You wait at the link/)).toHaveCount(0)
  await ctx.close()
  await a.dispose()
  expect(policy).toEqual([])
})
