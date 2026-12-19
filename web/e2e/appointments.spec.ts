// Appointments: an owner sets up a booking page; someone without an
// account books it from its link in another time zone, moves it and
// cancels it; the owner sees the booking and its event. A date poll is
// made, answered by name and scheduled. Calendar answers one occurrence
// of a repeating invitation. The public booking page's first paint is
// measured on a throttled phone. Desktop, phone and the iPhone (WebKit).
// Screenshots appt-*. With the throwaway mail server (E2E_SMTP and
// MAIL_TEST_DOVECOT_IMAP) the booker's three mails are read back.
import { execFileSync } from 'node:child_process'
import { expect, test, type Browser, type BrowserContext, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, nav, openApp, password, shot, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

test.setTimeout(180_000)

const imap = process.env.MAIL_TEST_DOVECOT_IMAP ?? ''
const mailOn = !!process.env.E2E_SMTP && !!imap

// booker is a browser of someone without an account, with the project's
// screen, in a zone of their own.
async function booker(browser: Browser, info: TestInfo, baseURL: string, timezoneId: string) {
  const { viewport, userAgent, deviceScaleFactor, isMobile, hasTouch } = info.project.use
  const ctx = await browser.newContext({ viewport, userAgent, deviceScaleFactor, isMobile, hasTouch, baseURL, timezoneId })
  return { ctx, page: await ctx.newPage() }
}

// subjects lists the subjects of the mail in a test mailbox (any address
// signs in to the throwaway Dovecot with "pass").
async function subjects(addr: string): Promise<string[]> {
  const out: string[] = []
  const list = execFileSync('curl', ['-s', `imap://${imap}/INBOX`, '-u', `${addr}:pass`, '-X', 'SEARCH ALL'], { encoding: 'utf8' })
  for (const id of (list.match(/\d+/g) ?? [])) {
    const head = execFileSync('curl', ['-s', `imap://${imap}/INBOX;MAILINDEX=${id};SECTION=HEADER.FIELDS%20(SUBJECT)`, '-u', `${addr}:pass`], { encoding: 'utf8' })
    out.push(head.replace(/^Subject:\s*/i, '').trim())
  }
  return out
}

// mailNamed is the whole of the newest mail in a test mailbox whose
// subject starts with prefix ("" when none).
async function mailNamed(addr: string, prefix: string): Promise<string> {
  const list = execFileSync('curl', ['-s', `imap://${imap}/INBOX`, '-u', `${addr}:pass`, '-X', 'SEARCH ALL'], { encoding: 'utf8' })
  for (const id of (list.match(/\d+/g) ?? []).reverse()) {
    const msg = execFileSync('curl', ['-s', `imap://${imap}/INBOX;MAILINDEX=${id}`, '-u', `${addr}:pass`], { encoding: 'utf8' })
    if (new RegExp(`^Subject: ${prefix}`, 'm').test(msg)) return msg
  }
  return ''
}

async function owner(page: Page, info: TestInfo, baseURL: string) {
  const who = unique(info, 'appt')
  await makeUser(baseURL, who, { email: `${who}@hearth.test`, displayName: 'Ada Owner' })
  const a = await api(baseURL, who, password)
  await a.call('PUT', '/me/timezone', { timeZone: 'Africa/Lagos' })
  await signIn(page, who, password)
  await signedIn(page)
  return { who, a }
}

test('phone appointments collect a callable number without creating a meeting', async ({ page, browser, baseURL }, info) => {
  const { a } = await owner(page, info, baseURL!)
  await openApp(page, 'Appointments')
  await page.getByRole('button', { name: 'New page' }).click()
  await page.getByLabel('Name', { exact: true }).fill('Phone consultation')
  await page.getByLabel('Appointment type').selectOption('phone')
  await shot(page, info, 'appt-phone-editor')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('link', { name: 'Phone consultation' })).toBeVisible()
  const pg = (await a.call('GET', '/appointments/pages')).pages[0]
  const b = await booker(browser, info, baseURL!, 'Asia/Kolkata')
  await b.page.goto(pg.url)
  await b.page.locator('a.slot').first().click()
  await b.page.getByLabel('Name').fill('Sam Booker')
  await b.page.getByLabel('Email').fill(`${unique(info, 'sam')}@hearth.test`)
  await expect(b.page.getByLabel('Phone number')).toHaveAttribute('required', '')
  const phone = b.page.getByLabel('Phone number')
  await phone.fill('+1 202 555 0142')
  await expect(phone).toHaveCSS('font-size', '16px')
  expect(await phone.evaluate((el) => el.getBoundingClientRect().height)).toBeGreaterThanOrEqual(44)
  await shotThemes(b.page, info, 'appt-phone-form')
  await b.page.getByRole('button', { name: 'Book' }).click()
  await expect(b.page.getByRole('status')).toHaveText('Booked')
  await expect(b.page.locator('body')).toContainText('will call you')
  await expect(b.page.getByText('Join', { exact: true })).toHaveCount(0)
  await shotThemes(b.page, info, 'appt-phone-confirmation')
  await (await nav(page, 'Appointments')).getByRole('link', { name: 'Bookings' }).click()
  await expect(page.getByRole('link', { name: '+1 202 555 0142' })).toHaveAttribute('href', 'tel:+12025550142')
  await shot(page, info, 'appt-phone-call')
  await b.page.context().close()
})

test('booking pages: set up, book from another zone, move, cancel', async ({ page, browser, baseURL }, info) => {
  const { a } = await owner(page, info, baseURL!)
  await openApp(page, 'Appointments')
  await expect(page.getByRole('heading', { level: 1, name: 'Booking pages' })).toBeVisible()
  await shot(page, info, 'appt-01-empty')
  await page.getByRole('button', { name: 'New page' }).click()
  await page.getByLabel('Name', { exact: true }).fill('Consultation')
  await page.getByRole('button', { name: '1 h', exact: true }).click()
  await page.getByLabel('Location').fill('Room 4, Main building')
  const meeting = page.getByLabel('Appointment type')
  await expect(meeting).toHaveValue('place')
  // A chat-only server must not offer a Talk meeting.
  const capabilities = await a.call('GET', '/appointments/pages')
  expect(typeof capabilities.talkMeetings).toBe('boolean')
  await expect(meeting.locator('option[value="talk"]')).toHaveCount(capabilities.talkMeetings ? 1 : 0)
  const videoLink = page.getByRole('textbox', { name: 'Video link', exact: true })
  await expect(videoLink).toHaveCount(0)
  await meeting.selectOption('link')
  await videoLink.fill('https://meet.jit.si/hearth-e2e')
  await page.getByRole('button', { name: 'Add question' }).click()
  await page.getByLabel('Question 1').fill('What would you like to discuss?')
  await page.getByLabel('Required').check()
  await shot(page, info, 'appt-02-editor')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('link', { name: 'Consultation' })).toBeVisible()
  await shot(page, info, 'appt-03-pages')
  const pg = (await a.call('GET', '/appointments/pages')).pages[0]
  expect(pg.rules.durations).toEqual([30, 60])
  expect(pg.rules.zone).toBe('Africa/Lagos')

  // Someone in India books it: the page asks again in their zone.
  const b = await booker(browser, info, baseURL!, 'Asia/Kolkata')
  const bp = b.page
  const email = `${unique(info, 'sam')}@hearth.test`
  await bp.goto(pg.url)
  await expect(bp.locator('html')).toHaveAttribute('data-zone', /^Asia\/(Kolkata|Calcutta)$/) // Chromium still says Calcutta
  await expect(bp.getByRole('heading', { level: 1, name: 'Consultation' })).toBeVisible()
  await expect(bp.getByText('Ada Owner')).toBeVisible()
  await shot(bp, info, 'appt-04-public-week')
  await bp.getByRole('link', { name: '1 hour' }).click()
  await expect(bp.getByRole('link', { name: '1 hour' })).toHaveAttribute('aria-current', 'true')
  const slot = bp.locator('a.slot').first()
  const time = (await slot.innerText()).trim()
  await slot.click()
  await expect(bp.locator('.when')).toContainText(time)
  await bp.getByLabel('Name').fill('Sam Booker')
  await bp.getByLabel('Email').fill(email)
  await bp.getByLabel('What would you like to discuss?').fill('The new garden plan')
  await shot(bp, info, 'appt-05-public-form')
  await bp.getByRole('button', { name: 'Book' }).click()
  await expect(bp.getByRole('status')).toHaveText('Booked')
  await expect(bp.getByText('Sam Booker')).toBeVisible()
  const external = bp.getByRole('link', { name: 'Join meeting' })
  await expect(external).toHaveAttribute('href', 'https://meet.jit.si/hearth-e2e')
  await expect(external).toHaveAttribute('rel', /noreferrer/)
  await expect(bp.getByText('meet.jit.si', { exact: true })).toBeVisible()
  expect(await external.evaluate((el) => el.getBoundingClientRect().height)).toBeGreaterThanOrEqual(44)
  const confirmation = bp.url()
  await shotThemes(bp, info, 'appt-06-public-booked')

  // The owner: the booking, and its event in Calendar with Sam invited.
  await (await nav(page, 'Appointments')).getByRole('link', { name: 'Bookings' }).click()
  await expect(page.getByText('Sam Booker')).toBeVisible()
  await expect(page.getByText('The new garden plan')).toBeVisible()
  await shot(page, info, 'appt-07-bookings')
  const booked = (await a.call('GET', '/appointments/bookings')).bookings[0]
  expect(Date.parse(booked.end) - Date.parse(booked.start)).toBe(3600_000)
  const day = (iso: string, n: number) => new Date(Date.parse(iso) + n * 86400_000).toISOString()
  const evs = (await a.call('GET', `/pim/events?from=${encodeURIComponent(day(booked.start, -1))}&to=${encodeURIComponent(day(booked.start, 1))}`)).events
  expect(evs.map((e: { title: string }) => e.title)).toContain('Consultation: Sam Booker')

  // Sam moves it, then cancels it.
  await bp.getByRole('link', { name: 'Change time' }).click()
  await expect(bp.getByText(/^Now: /)).toBeVisible()
  await shot(bp, info, 'appt-08-public-move')
  await bp.locator('a.slot').nth(2).click()
  await bp.getByRole('button', { name: 'Move here' }).click()
  await expect(bp.getByRole('status')).toHaveText('Moved')
  const moved = (await a.call('GET', '/appointments/bookings')).bookings[0]
  expect(moved.start).not.toBe(booked.start)
  await bp.getByRole('link', { name: 'Cancel' }).click()
  await shotThemes(bp, info, 'appt-09-public-cancel')
  await bp.getByRole('button', { name: 'Cancel booking' }).click()
  await expect(bp.getByRole('status')).toHaveText('Cancelled')
  await expect(bp.getByText('Cancelled', { exact: true })).toHaveCount(1)
  await expect(external).toHaveCount(0)
  await shotThemes(bp, info, 'appt-10-public-cancelled')
  await bp.goto(confirmation)
  await expect(bp.getByRole('status')).toHaveText('Cancelled')
  await expect(bp.getByText('Booked', { exact: true })).toHaveCount(0)
  await expect(external).toHaveCount(0)
  expect((await a.call('GET', '/appointments/bookings')).bookings).toHaveLength(0)

  if (mailOn) {
    await expect.poll(() => subjects(email), { timeout: 30_000 }).toEqual(expect.arrayContaining([
      'Booked: Consultation with Ada Owner', 'Moved: Consultation with Ada Owner', 'Cancelled: Consultation with Ada Owner']))
    // The confirmation as delivered: the event as an invitation (inline
    // and as invite.ics), the link to change or cancel, the meeting link.
    const booked = (await mailNamed(email, 'Booked:')).replace(/=\r?\n/g, '')
    expect(booked).toMatch(/text\/calendar; charset="?utf-8"?; method=REQUEST/i)
    expect(booked).toContain('invite.ics')
    expect(booked).toMatch(/\/p\/booking\/[A-Za-z0-9_-]{20,}/)
    expect(booked).toContain('https://meet.jit.si/hearth-e2e')
    const cancelled = await mailNamed(email, 'Cancelled:')
    expect(cancelled).toMatch(/method=CANCEL/i)
  }
  await b.ctx.close()
  await a.dispose()
})

test('a Talk booking keeps its live meeting when moved and closes it on cancellation', async ({ page, browser, baseURL, browserName }, info) => {
  test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 starts the local LiveKit server')
  // Only the throwaway Hearth and LiveKit from scripts/e2e-server.sh.
  // Refuse an external test target before creating an account or booking.
  const hearth = new URL(baseURL!)
  expect(hearth.origin).toMatch(/^http:\/\/(localhost|127\.0\.0\.1):\d+$/)
  if (process.env.E2E_SMTP) expect(process.env.E2E_SMTP).toMatch(/^(localhost|127\.0\.0\.1|\[::1\]):\d+$/)
  const media = `127.0.0.1:${process.env.E2E_CALLS_PORT}`
  const blocked: string[] = []
  async function localOnly(ctx: BrowserContext) {
    await ctx.route((url) => /^https?:$/.test(url.protocol) && url.origin !== hearth.origin && url.origin !== `http://${media}`, (route) => {
      blocked.push(new URL(route.request().url()).origin)
      return route.abort()
    })
    await ctx.routeWebSocket((url) => url.origin !== `ws://${media}` && url.origin !== `ws://${hearth.host}`, (socket) => {
      blocked.push(new URL(socket.url()).origin)
      return socket.close()
    })
    if (browserName === 'chromium') await ctx.grantPermissions(['microphone'])
  }
  await localOnly(page.context())
  const policies = [watchPolicy(page)]
  const { who, a } = await owner(page, info, baseURL!)
  const title = `Office hours ${who}`
  const visitor = `Sam ${unique(info, 'guest')}`
  const email = `${unique(info, 'sam')}@hearth.test`
  await openApp(page, 'Appointments')
  await page.getByRole('button', { name: 'New page' }).click()
  await page.getByLabel('Name', { exact: true }).fill(title)
  await page.getByLabel('Appointment type').selectOption('talk')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('link', { name: title })).toBeVisible()
  const pg = (await a.call('GET', '/appointments/pages')).pages[0]
  expect(pg.rules.talkMeeting).toBe(true)
  expect(new URL(pg.url).origin).toBe(hearth.origin)

  const b = await booker(browser, info, baseURL!, 'Asia/Kolkata')
  await localOnly(b.ctx)
  const bp = b.page
  policies.push(watchPolicy(bp))
  await bp.goto(pg.url)
  await bp.locator('a.slot').first().click()
  await bp.getByLabel('Name').fill(visitor)
  await bp.getByLabel('Email').fill(email)
  await bp.getByRole('button', { name: 'Book' }).click()
  await expect(bp.getByRole('status')).toHaveText('Booked')
  const join = bp.locator('dl a[href*="/meet/"]')
  await expect(join).toBeVisible()
  const link = (await join.getAttribute('href'))!
  const token = new URL(link).pathname.split('/').pop()!
  expect(token).toMatch(/^[\w-]{22}$/)
  expect(link).toBe(`${hearth.origin}/meet/${token}`)
  const meet = `/talk/meet/${token}`
  const view = () => a.call('GET', meet)
  const bookings = async () => (await a.call('GET', '/appointments/bookings')).bookings
  const [booked] = await bookings()
  const event = () => a.call('GET', `/pim/calendars/${booked.calendarId}/events/${encodeURIComponent(booked.eventUri)}`)
  const invitation = await event()
  expect(invitation).toMatchObject({ talkMeeting: token, url: link })
  expect(Date.parse((await view()).startsAt)).toBe(Date.parse(booked.start))
  await expect(join).toHaveText('Join meeting')
  await shotThemes(bp, info, 'appt-17-talk-booked')

  // The guest opens the booking's invitation in another tab, with no
  // account, while the organiser opens the calendar's copy.
  const guest = await b.ctx.newPage()
  policies.push(watchPolicy(guest))
  await guest.goto(link)
  await guest.getByLabel('Your name').fill(visitor)
  await guest.getByRole('button', { name: 'Continue' }).click()
  await guest.getByRole('button', { name: 'Join with audio only' }).click()
  await expect(guest.getByText('Waiting for someone to let you in')).toBeVisible()
  await expect(guest.getByRole('region', { name: 'Organiser' })).toHaveCount(0)
  await page.goto(invitation.url)
  await expect(page.getByText('Joining as Ada Owner')).toBeVisible()
  await page.getByRole('button', { name: `Let ${visitor} in` }).click()
  await page.getByRole('button', { name: 'Join with audio only' }).click()
  const dialog = (p: Page) => p.getByRole('dialog', { name: `Call: ${title}: ${visitor}` })
  await expect(dialog(page).getByText(visitor, { exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(dialog(guest).getByText('Ada Owner', { exact: true })).toBeVisible({ timeout: 30_000 })
  // These identities come from LiveKit's participant webhooks.
  await expect.poll(async () => (await view()).call?.people.length, { timeout: 20_000 }).toBe(2)
  const call = (await view()).call
  expect(call.people.some((id: number) => id < 0)).toBe(true)
  expect(call.people.some((id: number) => id > 0)).toBe(true)
  await shot(guest, info, 'appt-18-talk-call')

  // Changing the page's defaults applies only to future reservations.
  await a.call('PUT', `/appointments/pages/${pg.id}`, {
    title, active: true, slug: pg.slug, calendarId: pg.calendarId, rules: { ...pg.rules, talkMeeting: false, location: 'Room 4' },
  })
  await bp.getByRole('link', { name: 'Change time' }).click()
  await bp.locator('a.slot').nth(2).click()
  await bp.getByRole('button', { name: 'Move here' }).click()
  await expect(bp.getByRole('status')).toHaveText('Moved')
  await expect(join).toHaveAttribute('href', link)
  await expect(bp.getByText('Room 4')).toHaveCount(0)
  const [moved] = await bookings()
  expect(moved.id).toBe(booked.id)
  expect(moved.start).not.toBe(booked.start)
  expect(await event()).toMatchObject({ talkMeeting: token, url: link })
  const after = await view()
  expect(Date.parse(after.startsAt)).toBe(Date.parse(moved.start))
  expect(Date.parse(after.endsAt)).toBe(Date.parse(moved.end))
  expect(after.call.id).toBe(call.id)
  expect(after.call.people).toHaveLength(2)

  await bp.getByRole('link', { name: 'Cancel' }).click()
  await bp.getByRole('button', { name: 'Cancel booking' }).click()
  await expect(bp.getByRole('status')).toHaveText('Cancelled')
  await expect(join).toHaveCount(0)
  expect(await bookings()).toHaveLength(0)
  await expect(dialog(guest)).toHaveCount(0, { timeout: 20_000 })
  await expect(dialog(page)).toHaveCount(0, { timeout: 20_000 })
  expect((await view()).ended).toBe(true)
  await expect(a.call('POST', `${meet}/call`, { video: false })).rejects.toThrow(/: 410 .*talk_meeting_ended/)

  // An old copy of the invitation is unusable even in a fresh browser.
  const fresh = await booker(browser, info, baseURL!, 'Europe/Berlin')
  await localOnly(fresh.ctx)
  policies.push(watchPolicy(fresh.page))
  await fresh.page.goto(link)
  await expect(fresh.page.getByText('This meeting has ended')).toBeVisible()
  await expect(fresh.page.getByLabel('Your name')).toHaveCount(0)
  await expect(fresh.page.getByRole('button', { name: /^Join/ })).toHaveCount(0)
  const denied = await fresh.ctx.request.post(`/api/v1${meet}/guest`, { data: { name: 'Late Guest' } })
  expect(denied.status()).toBe(410)
  expect((await denied.json()).code).toBe('talk_meeting_ended')
  await fresh.ctx.close()
  await b.ctx.close()
  await a.dispose()
  expect(policies.flat()).toEqual([])
  expect(blocked).toEqual([])
})

test('date polls: propose, answer by name, schedule', async ({ page, browser, baseURL }, info) => {
  const { a } = await owner(page, info, baseURL!)
  await page.goto('/appointments/polls')
  await expect(page.getByRole('heading', { level: 1, name: 'Polls' })).toBeVisible()
  await page.getByRole('button', { name: 'New poll' }).click()
  await page.getByLabel('Name', { exact: true }).fill('Team dinner')
  await page.getByLabel('Location').fill('The Old Mill')
  await page.getByRole('button', { name: 'Add time' }).click()
  await page.getByRole('button', { name: 'Add time' }).click()
  await shot(page, info, 'appt-11-poll-editor')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Team dinner' })).toBeVisible()
  const poll = (await a.call('GET', '/appointments/polls')).polls[0]
  const full = await a.call('GET', `/appointments/polls/${poll.id}`)
  expect(full.options).toHaveLength(3)

  // Two people answer without an account; one comes back and changes.
  const b = await booker(browser, info, baseURL!, 'Europe/London')
  const bp = b.page
  await bp.goto(full.url)
  await expect(bp.getByRole('heading', { level: 1, name: 'Team dinner' })).toBeVisible()
  await bp.getByLabel('Name').fill('Pat')
  const opts = bp.locator('.opt')
  await opts.nth(0).getByText('Yes', { exact: true }).click()
  await opts.nth(1).getByText('Maybe', { exact: true }).click()
  await shot(bp, info, 'appt-12-poll-public')
  await bp.getByRole('button', { name: 'Send answers' }).click()
  await expect(bp.getByRole('status')).toHaveText('Saved')
  await expect(opts.nth(0)).toContainText('1 yes · 0 maybe')
  await expect(bp.getByLabel('Name')).toHaveValue('Pat')
  await opts.nth(2).getByText('Yes', { exact: true }).click()
  await bp.getByRole('button', { name: 'Save answers' }).click()
  await expect(opts.nth(2)).toContainText('1 yes')
  const c = await booker(browser, info, baseURL!, 'Africa/Lagos')
  await c.page.goto(full.url)
  await c.page.getByLabel('Name').fill('Quinn')
  await c.page.getByLabel('Email').fill(`${unique(info, 'quinn')}@hearth.test`)
  await c.page.locator('.opt').nth(0).getByText('Yes', { exact: true }).click()
  await c.page.getByRole('button', { name: 'Send answers' }).click()
  await expect(c.page.getByRole('status')).toHaveText('Saved')

  // The owner sees the answers and schedules the best time.
  await page.reload()
  const first = page.locator('.appt-option').first()
  await expect(first).toContainText('2 yes · 0 maybe')
  await expect(first).toHaveClass(/best/)
  await shot(page, info, 'appt-13-poll-answers')
  await first.getByRole('button', { name: 'Schedule' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Schedule' }).click()
  await expect(first.getByText('Scheduled')).toBeVisible()
  await shot(page, info, 'appt-14-poll-scheduled')
  await bp.reload()
  await expect(bp.getByText(/^Chosen: /)).toBeVisible()
  await expect(bp.getByRole('button', { name: /answers/ })).toHaveCount(0)
  await shot(bp, info, 'appt-15-poll-public-closed')
  await b.ctx.close()
  await c.ctx.close()
  await a.dispose()
})

test('calendar: one occurrence of a repeating invitation answered', async ({ page, baseURL }, info) => {
  const ada = unique(info, 'ada'), bob = unique(info, 'bob')
  await makeUser(baseURL!, ada, { email: `${ada}@hearth.test` })
  await makeUser(baseURL!, bob, { email: `${bob}@hearth.test` })
  const a = await api(baseURL!, ada, password)
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const d = new Date(Date.now() + 2 * 86400_000).toISOString().slice(0, 10)
  await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Daily sync', start: `${d}T10:00:00`, end: `${d}T10:30:00`, timeZone: 'UTC',
    rrule: 'FREQ=DAILY;COUNT=3', attendees: [{ email: `${bob}@hearth.test`, role: 'REQ-PARTICIPANT', partStat: 'NEEDS-ACTION', rsvp: true }] })
  const b = await api(baseURL!, bob, password)
  await b.call('PUT', '/me/timezone', { timeZone: 'UTC' })
  const second = new Date(Date.parse(`${d}T00:00:00Z`) + 86400_000).toISOString().slice(0, 10)
  await signIn(page, bob, password)
  await signedIn(page)
  await page.goto(`/calendar/day/${second}`)
  await page.getByRole('button', { name: /^Daily sync,/ }).click()
  // A read-only event is "Event" on a computer and, on a phone where it
  // is a page, named after the event (calendar/Editor.tsx).
  const inv = page.getByRole('dialog', { name: isPhone(info) ? 'Daily sync' : 'Event', exact: true })
  await inv.getByRole('button', { name: 'Accept' }).click()
  const scope = page.getByRole('dialog', { name: 'Answer a repeating event' })
  await expect(scope.getByRole('button', { name: 'This and following' })).toHaveCount(0)
  await shot(page, info, 'appt-16-answer-scope')
  await scope.getByRole('button', { name: 'This event' }).click()
  await expect(inv).toBeHidden()
  const from = `${d}T00:00:00Z`, to = new Date(Date.parse(from) + 3 * 86400_000).toISOString()
  const mine = (await b.call('GET', `/pim/events?from=${encodeURIComponent(from)}&to=${encodeURIComponent(to)}`)).events
    .filter((e: { title: string }) => e.title === 'Daily sync').map((e: { myPartStat: string }) => e.myPartStat)
  expect(mine).toEqual(['NEEDS-ACTION', 'ACCEPTED', 'NEEDS-ACTION'])
  await a.dispose()
  await b.dispose()
})

// The public booking page on a slow phone: a throttled network (150 ms
// round trips, 1.6 Mbit/s) and a CPU four times slower. One request, its
// first paint measured by the browser (Chromium: the throttling is
// Chromium's own).
test('the public booking page paints fast on a slow phone', async ({ browser, baseURL, browserName }, info) => {
  test.skip(browserName !== 'chromium' || !isPhone(info), 'measured once, on the Chromium phone')
  const who = unique(info, 'apspeed')
  await makeUser(baseURL!, who, { email: `${who}@hearth.test`, displayName: 'Ada Owner' })
  const a = await api(baseURL!, who, password)
  await a.call('PUT', '/me/timezone', { timeZone: 'Africa/Lagos' })
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const nine = [{ from: '09:00', to: '17:00' }]
  const pg = await a.call('POST', '/appointments/pages', { title: 'Consultation', active: true, calendarId: cal, rules: {
    description: '', durations: [30, 60], location: 'Room 4', link: '', questions: [], busyCalendars: [cal], zone: 'Africa/Lagos',
    weekly: [[], nine, nine, nine, nine, nine, []], overrides: [], bufferBefore: 0, bufferAfter: 0, minNotice: 0, maxPerDay: 0, horizon: 60, step: 15, reminder: 60 } })
  const b = await booker(browser, info, baseURL!, 'Africa/Lagos')
  const cdp = await b.ctx.newCDPSession(b.page)
  await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: 150, downloadThroughput: (1.6 * 1024 * 1024) / 8, uploadThroughput: (750 * 1024) / 8 })
  await cdp.send('Emulation.setCPUThrottlingRate', { rate: 4 })
  const runs: number[] = []
  let requests = 0
  b.page.on('request', () => requests++)
  for (let i = 0; i < 3; i++) {
    requests = 0
    await b.page.goto(pg.url, { waitUntil: 'load' })
    const fcp = await b.page.evaluate(() => new Promise<number>((r) => {
      const e = performance.getEntriesByName('first-contentful-paint')[0]
      if (e) r(e.startTime)
      else new PerformanceObserver((l) => r(l.getEntries()[0].startTime)).observe({ type: 'paint', buffered: true })
    }))
    runs.push(Math.round(fcp))
    expect(requests).toBe(1) // the page alone: style and script are inside it
  }
  runs.sort((x, y) => x - y)
  const median = runs[1]
  const size = await b.page.evaluate(() => document.documentElement.outerHTML.length)
  console.log(`public booking page: first paint ${runs.join(', ')} ms (median ${median}) at 150 ms RTT, 1.6 Mbit/s, 4x CPU; ${size} characters`)
  expect(median).toBeLessThan(1000)
  await b.ctx.close()
  await a.dispose()
})
