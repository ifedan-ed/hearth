// Appointments: an owner sets up a booking page; someone without an
// account books it from its link in another time zone, moves it and
// cancels it; the owner sees the booking and its event. A date poll is
// made, answered by name and scheduled. Calendar answers one occurrence
// of a repeating invitation. The public booking page's first paint is
// measured on a throttled phone. Desktop, phone and the iPhone (WebKit).
// Screenshots appt-*. With the throwaway mail server (E2E_SMTP and
// MAIL_TEST_DOVECOT_IMAP) the booker's three mails are read back.
import { execFileSync } from 'node:child_process'
import { expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, nav, openApp, password, shot, signIn, signedIn, unique } from './helpers'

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

test('booking pages: set up, book from another zone, move, cancel', async ({ page, browser, baseURL }, info) => {
  const { a } = await owner(page, info, baseURL!)
  await openApp(page, 'Appointments')
  await expect(page.getByRole('heading', { level: 1, name: 'Booking pages' })).toBeVisible()
  await shot(page, info, 'appt-01-empty')
  await page.getByRole('button', { name: 'New page' }).click()
  await page.getByLabel('Name', { exact: true }).fill('Consultation')
  await page.getByRole('button', { name: '1 h', exact: true }).click()
  await page.getByLabel('Location').fill('Room 4, Main building')
  // A video link to another service instead of a Talk meeting: the
  // meeting (on by default where Talk is) goes off first, and only then
  // is there a Video link to type.
  const meeting = page.getByRole('switch', { name: 'Talk meeting for each booking' })
  if (await meeting.count()) {
    await expect(meeting).toHaveAttribute('aria-checked', 'true')
    await expect(page.getByLabel('Video link')).toHaveCount(0)
    await meeting.click()
  }
  await page.getByLabel('Video link').fill('https://meet.jit.si/hearth-e2e')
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
  await shot(bp, info, 'appt-06-public-booked')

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
  await shot(bp, info, 'appt-09-public-cancel')
  await bp.getByRole('button', { name: 'Cancel booking' }).click()
  await expect(bp.getByRole('status')).toHaveText('Cancelled')
  await shot(bp, info, 'appt-10-public-cancelled')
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
