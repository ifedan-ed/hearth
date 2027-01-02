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
import { pickDay, pickTime, way } from './booking'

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
  await way(page, 'Phone, I call them').check()
  await shot(page, info, 'appt-phone-editor')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('link', { name: 'Phone consultation' })).toBeVisible()
  const pg = (await a.call('GET', '/appointments/pages')).pages[0]
  const b = await booker(browser, info, baseURL!, 'Asia/Kolkata')
  await b.page.goto(pg.url)
  await pickTime(b.page)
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
  // A failed owner action must leave the card and a way to try again.
  // The retry goes to the real booking service.
  async function retry(path: string, button: string, action: string, message: string) {
    await page.route('**/api/v1/appointments/' + path,
      (route) => route.fulfill({ status: 503, json: { message } }), { times: 1 })
    const trigger = page.getByRole('button', { name: button, exact: true })
    const confirm = page.getByRole('dialog', { name: action }).getByRole('button', { name: action, exact: true })
    await trigger.click()
    await confirm.click()
    await expect(page.getByRole('alert')).toHaveText(message)
    await expect(trigger).toBeEnabled()
    await trigger.press('Enter')
    await confirm.click()
    await expect(page.getByRole('alert')).toHaveCount(0)
  }
  const [booked] = (await a.call('GET', '/appointments/bookings')).bookings
  await retry(`bookings/${booked.id}/cancel`, 'Cancel', 'Cancel booking', 'Could not cancel this booking')
  await expect(page.getByText('No bookings', { exact: true })).toBeVisible()
  await b.page.reload()
  await expect(b.page.getByRole('status')).toHaveText('Cancelled')
  await (await nav(page, 'Appointments')).getByRole('link', { name: 'Booking pages' }).click()
  await retry(`pages/${pg.id}`, 'Delete', 'Delete', 'Could not delete this page')
  await expect(page.getByText('No booking pages', { exact: true })).toBeVisible()
  await a.dispose()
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
  await expect(page.getByLabel('Location')).toHaveCount(0)
  // A chat-only server must not offer a Talk meeting.
  const capabilities = await a.call('GET', '/appointments/pages')
  expect(typeof capabilities.talkMeetings).toBe('boolean')
  await expect(way(page, 'Hearth Talk')).toHaveCount(capabilities.talkMeetings ? 1 : 0)
  const videoLink = page.getByRole('textbox', { name: 'Video link', exact: true })
  await expect(videoLink).toHaveCount(0)
  await way(page, 'Own video link').check()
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
  const time = await pickTime(bp)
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
  await expect(page.getByText('Times shown in Africa/Lagos')).toBeVisible()
  await expect(page.getByText('The new garden plan')).toBeVisible()
  await shot(page, info, 'appt-07-bookings')
  const booked = (await a.call('GET', '/appointments/bookings')).bookings[0]
  expect(Date.parse(booked.end) - Date.parse(booked.start)).toBe(3600_000)
  const day = (iso: string, n: number) => new Date(Date.parse(iso) + n * 86400_000).toISOString()
  const evs = (await a.call('GET', `/pim/events?from=${encodeURIComponent(day(booked.start, -1))}&to=${encodeURIComponent(day(booked.start, 1))}`)).events
  expect(evs.map((e: { title: string }) => e.title)).toContain('Consultation: Sam Booker')

  // Sam moves it, then cancels it.
  await bp.getByRole('link', { name: 'Reschedule' }).click()
  await expect(bp.getByText(/^Now: /)).toBeVisible()
  await shot(bp, info, 'appt-08-public-move')
  // Leave a different proposed time open in another tab. The first
  // confirmation must survive a submission from this older form.
  const stale = await b.ctx.newPage()
  const alternate = '/p/book/' + pg.slug + '/' + await (await pickDay(bp, 2)).nth(1).getAttribute('data-t') + '?' + await bp.locator('main').getAttribute('data-query')
  await stale.goto(new URL(alternate!, bp.url()).href)
  const oldMove = stale.getByRole('button', { name: 'Move here' })
  await expect(oldMove).toBeVisible()
  await expect(stale.locator('input[name="moveRevision"]')).toHaveValue(/^[A-Za-z0-9_-]{43}$/)
  await bp.bringToFront()
  await pickTime(bp, 2)
  await bp.getByRole('button', { name: 'Move here' }).click()
  await expect(bp.getByRole('status')).toHaveText('Moved')
  const moved = (await a.call('GET', '/appointments/bookings')).bookings[0]
  expect(moved.start).not.toBe(booked.start)
  await stale.bringToFront()
  const [rejected] = await Promise.all([
    stale.waitForResponse((response) => response.request().isNavigationRequest() && response.request().method() === 'POST'),
    oldMove.click(),
  ])
  expect(rejected.status()).toBe(409)
  await expect(stale.getByRole('heading', { name: 'Cannot change booking' })).toBeVisible()
  await expect(stale.locator('form')).toHaveCount(0)
  expect((await a.call('GET', '/appointments/bookings')).bookings).toMatchObject([{ id: booked.id, start: moved.start, end: moved.end }])
  await stale.close()
  await bp.bringToFront()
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
  expect((await a.call('GET', '/appointments/bookings/past')).bookings).toMatchObject([{ id: booked.id, status: 'cancelled', joinState: 'ended' }])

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

// As in the Talk calls tests, Chromium needs both the fake capture
// device and automatic device selection. Scope these to this booking.
const bookingCall = test.extend({
  launchOptions: async ({ browserName, launchOptions }, use) => {
    if (browserName !== 'chromium') return use(launchOptions)
    await use({ ...launchOptions, args: [...(launchOptions.args ?? []), '--use-fake-ui-for-media-stream',
      '--use-fake-device-for-media-stream', '--autoplay-policy=no-user-gesture-required'] })
  },
})

async function microphoneStats(page: Page) {
  return page.evaluate(async () => {
    const room = Reflect.get(window, 'hearthCall') as import('livekit-client').Room | undefined
    let packets = 0
    let subscribed = false
    for (const person of room?.remoteParticipants.values() ?? []) {
      for (const pub of person.audioTrackPublications.values()) {
        if (pub.source !== 'microphone' || !pub.track) continue
        subscribed = true
        const stats = await pub.track.getRTCStatsReport()
        for (const s of stats?.values() ?? []) if (s.type === 'inbound-rtp') packets += s.packetsReceived ?? 0
      }
    }
    return { publishing: room?.localParticipant.isMicrophoneEnabled ?? false, subscribed, packets }
  })
}

// Report whether capture, subscription or incoming audio is missing.
// Packets must advance on each side, including after the reservation moves.
async function expectAudio(page: Page, baseline: number) {
  await expect.poll(async () => {
    const { publishing, subscribed, packets } = await microphoneStats(page)
    return { publishing, subscribed, receiving: packets > baseline }
  }, { timeout: 20_000 }).toEqual({ publishing: true, subscribed: true, receiving: true })
}

bookingCall('a Talk booking keeps its live meeting when moved and closes it on cancellation', async ({ page, browser, baseURL, browserName }, info) => {
  bookingCall.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 starts the local LiveKit server')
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
    // routeWebSocket relays even allowed LiveKit frames through the
    // test driver. Check the destination before opening a native socket
    // in every document, including child frames and later navigations.
    await ctx.exposeFunction('blockedBookingSocket', (origin: string) => { blocked.push(origin) })
    await ctx.addInitScript((allowed) => {
      const local = new Proxy(WebSocket, {
        construct(target, args, newTarget) {
          const url = new URL(String(args[0]), document.baseURI)
          if (url.protocol === 'http:') url.protocol = 'ws:'
          if (url.protocol !== 'ws:' || !allowed.includes(url.origin) || url.username || url.password) {
            void Reflect.get(window, 'blockedBookingSocket')(url.origin)
            throw new DOMException('Only the local test servers are allowed', 'SecurityError')
          }
          return Reflect.construct(target, [url.href, ...args.slice(1)], newTarget)
        },
      })
      Object.defineProperty(WebSocket.prototype, 'constructor', { value: local })
      Object.defineProperty(window, 'WebSocket', { value: local })
    }, [`ws://${media}`, `ws://${hearth.host}`])
    if (browserName === 'chromium') await ctx.grantPermissions(['microphone'], { origin: hearth.origin })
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
  await way(page, 'Hearth Talk').check()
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
  await pickTime(bp)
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
  expect(invitation).toMatchObject({ booking: true, talkMeeting: token, url: link })
  const day = new Date(booked.start).toLocaleDateString('sv-SE', { timeZone: 'Africa/Lagos' })
  await page.goto('/calendar/day/' + day)
  await page.getByRole('button', { name: new RegExp('^' + title + ': ' + visitor + ',') }).click()
  const appointment = page.getByRole('dialog', { name: 'Edit event' })
  await expect(appointment.getByText('This meeting link stays with the booking.')).toBeVisible()
  await expect(appointment.getByRole('switch', { name: 'Keep meeting link' })).toHaveCount(0)
  await expect(appointment.getByRole('link', { name: 'Start', exact: true })).toHaveAttribute('href', '/meet/' + token)
  await expect(appointment.getByLabel('Meeting link')).toHaveText(link)
  await shot(page, info, 'appt-booked-calendar')
  await appointment.getByRole('button', { name: 'Save', exact: true }).first().click()
  await expect(appointment).toBeHidden()
  expect(await event()).toMatchObject({ booking: true, talkMeeting: token, url: link })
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
  await guest.getByRole('button', { name: 'Join', exact: true }).click()
  // Who booked comes straight in, without waiting to be let in. The
  // meeting is named after the page alone: whoever has the link reads it.
  await expect(guest.getByRole('dialog', { name: `Call: ${title}`, exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(guest.getByText('Waiting for someone to let you in')).toHaveCount(0)
  await expect(guest.getByRole('region', { name: 'Organiser' })).toHaveCount(0)
  await page.goto(invitation.url)
  await expect(page.getByText('Joining as Ada Owner')).toBeVisible()
  await expect(page.getByRole('switch', { name: 'Let people in directly' })).toBeChecked()
  await page.getByRole('button', { name: /^(Start|Join)$/ }).click()
  const dialog = (p: Page) => p.getByRole('dialog', { name: `Call: ${title}`, exact: true })
  await expect(dialog(page).getByText(`${visitor} (guest)`, { exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(dialog(guest).getByText('Ada Owner', { exact: true })).toBeVisible({ timeout: 30_000 })
  // These identities come from LiveKit's participant webhooks.
  await expect.poll(async () => (await view()).call?.people.length, { timeout: 20_000 }).toBe(2)
  const call = (await view()).call
  expect(call.people.some((id: number) => id < 0)).toBe(true)
  expect(call.people.some((id: number) => id > 0)).toBe(true)
  const participants = [page, guest]
  if (browserName === 'chromium') {
    await Promise.all(participants.map((p) => expectAudio(p, 0)))
  }
  await shot(guest, info, 'appt-18-talk-call')

  // Changing the page's defaults applies only to future reservations.
  await a.call('PUT', `/appointments/pages/${pg.id}`, {
    title, active: true, slug: pg.slug, calendarId: pg.calendarId, rules: { ...pg.rules, talkMeeting: false, location: 'Room 4' },
  })
  await bp.getByRole('link', { name: 'Reschedule' }).click()
  await pickTime(bp, 2)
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
  if (browserName === 'chromium') {
    await Promise.all(participants.map(async (p) => {
      const { packets } = await microphoneStats(p)
      await expectAudio(p, packets)
    }))
  }

  await bp.getByRole('link', { name: 'Cancel' }).click()
  // Both meeting pages fetch the final view on leaving. Start listening
  // before cancellation so an immediate disconnect cannot be missed.
  const ended = (p: Page) => p.waitForResponse(async (response) =>
    response.url() === `${hearth.origin}/api/v1${meet}` && response.request().method() === 'GET' &&
    response.ok() && (await response.json()).ended === true, { timeout: 20_000 })
  const cancel = async () => {
    await bp.getByRole('button', { name: 'Cancel booking' }).click()
    await expect(bp.getByRole('status')).toHaveText('Cancelled')
    await expect(join).toHaveCount(0)
    expect(await bookings()).toHaveLength(0)
    expect((await view()).ended).toBe(true)
    await expect(a.call('POST', `${meet}/call`, { video: false })).rejects.toThrow(/: 410 .*talk_meeting_ended/)
  }
  await Promise.all([ended(page), ended(guest), cancel()])
  await Promise.all(participants.map(async (p) => {
    await expect(dialog(p)).toHaveCount(0, { timeout: 20_000 })
    // The owner has Meetings to go to; a visitor reads it on the page.
    if (p === page) await expect(p).toHaveURL(/\/meetings$/)
    else await expect(p.getByText('This meeting has ended', { exact: true })).toBeVisible()
  }))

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

// Deleting a calendar says how many bookings go with it, and its page then
// tells the owner that it takes none.
test('deleting a calendar cancels its bookings and meetings', async ({ page, browser, baseURL }, info) => {
  const { a } = await owner(page, info, baseURL!)
  const cal = await a.call('POST', '/pim/collections', { kind: 'calendar', name: 'Clinic', components: ['VEVENT'] })
  const rest = { bufferBefore: 0, bufferAfter: 0, minNotice: 0, maxPerDay: 0, horizon: 30, step: 30, reminder: 0, description: '', location: 'Room 4', link: '', questions: [], overrides: [], busyCalendars: [], talkMeeting: false }
  const pg = await a.call('POST', '/appointments/pages', { title: 'Visit', active: true, calendarId: cal.id,
    rules: { ...rest, durations: [30], zone: 'Africa/Lagos', weekly: Array.from({ length: 7 }, () => [{ from: '09:00', to: '17:00' }]) } })
  const b = await booker(browser, info, baseURL!, 'Africa/Lagos')
  await b.page.goto(pg.url)
  await pickTime(b.page)
  await b.page.getByLabel('Name').fill('Sam Booker')
  await b.page.getByLabel('Email').fill(`${unique(info, 'sam')}@hearth.test`)
  await b.page.getByRole('button', { name: 'Book' }).click()
  await expect(b.page.getByRole('status')).toHaveText('Booked')
  const day = new Date(Date.now() + 5 * 86400_000).toISOString().slice(0, 10)
  await a.call('POST', `/pim/calendars/${cal.id}/events`, { title: 'Ward round', start: `${day}T10:00:00`, end: `${day}T11:00:00`, timeZone: 'Africa/Lagos',
    attendees: [{ email: `${unique(info, 'kim')}@hearth.test`, name: 'Kim' }] })

  await openApp(page, 'Calendar')
  const remove = async (name: string) => {
    await (await nav(page, 'Calendars')).getByRole('button', { name: `Actions for ${name}` }).click()
    await page.getByRole('menuitem', { name: 'Delete' }).click()
    return page.getByRole('dialog', { name: 'Delete' })
  }
  let d = await remove('Personal')
  await expect(d).toContainText('every event in it? This cannot be undone.')
  await d.getByRole('button', { name: 'Cancel' }).click()
  d = await remove('Clinic')
  await expect(d).toContainText('1 upcoming booking and 1 upcoming meeting are cancelled, and the people invited are told.')
  await shotThemes(page, info, 'appt-delete-calendar')
  await d.getByRole('button', { name: 'Delete' }).click()
  await expect(d).toBeHidden()
  await expect.poll(async () => (await a.call('GET', '/appointments/bookings')).bookings.length).toBe(0)
  await b.page.reload()
  await expect(b.page.getByRole('status')).toHaveText('Cancelled')
  await b.page.goto(pg.url)
  await expect(b.page.locator('body')).toContainText('Not taking bookings')

  await page.goto('/appointments')
  await expect(page.getByRole('status').filter({ hasText: 'The calendar for its bookings was deleted or is no longer shared with you.' })).toBeVisible()
  await shotThemes(page, info, 'appt-page-no-calendar')
  await b.ctx.close()
})

test('ending a Talk invitation while a visitor changes time keeps the original booking cancellable', async ({ page, browser, baseURL }, info) => {
  test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 starts the local LiveKit server')
  const hearth = new URL(baseURL!)
  expect(hearth.origin).toMatch(/^http:\/\/(localhost|127\.0\.0\.1):\d+$/)
  if (process.env.E2E_SMTP) expect(process.env.E2E_SMTP).toMatch(/^(localhost|127\.0\.0\.1|\[::1\]):\d+$/)
  const { a } = await owner(page, info, baseURL!)
  const guest = await booker(browser, info, baseURL!, 'Asia/Kolkata')
  const bp = guest.page
  const policy = [watchPolicy(page), watchPolicy(bp)]
  try {
    await page.goto('/appointments/pages/new')
    await page.getByLabel('Name', { exact: true }).fill('Clinic')
    await way(page, 'Hearth Talk').check()
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByRole('link', { name: 'Clinic', exact: true })).toBeVisible()
    const pg = (await a.call('GET', '/appointments/pages')).pages[0]
    expect(new URL(pg.url).origin).toBe(hearth.origin)
    await bp.goto(pg.url)
    await pickTime(bp)
    await bp.getByLabel('Name').fill('Sam')
    await bp.getByLabel('Email').fill(unique(info, 'sam') + '@hearth.test')
    await bp.getByRole('button', { name: 'Book' }).click()
    await expect(bp.getByRole('status')).toHaveText('Booked')
    const join = bp.getByRole('link', { name: 'Join meeting' })
    const link = (await join.getAttribute('href'))!
    expect(new URL(link).origin).toBe(hearth.origin)
    const bookings = async () => (await a.call('GET', '/appointments/bookings')).bookings
    const [before] = await bookings()
    const change = bp.getByRole('link', { name: 'Reschedule' })
    await change.click()
    await pickTime(bp, 2)
    const move = bp.getByRole('button', { name: 'Move here' })
    await expect(move).toBeVisible()

    await page.goto(link)
    await page.getByRole('button', { name: 'End meeting' }).click()
    await page.getByRole('button', { name: 'End for everyone' }).click()
    await expect(page).toHaveURL(/\/meetings$/)
    await move.click()
    await expect(bp.getByText(/The video invitation is closed/)).toBeVisible()
    await expect(move).toHaveCount(0)
    await expect(change).toHaveCount(0)
    await expect(join).toHaveCount(0)
    // Kept as it was, among the past ones: its meeting never opens again.
    const past = async () => (await a.call('GET', '/appointments/bookings/past')).bookings
    expect(await bookings()).toHaveLength(0)
    expect(await past()).toMatchObject([{ id: before.id, start: before.start, end: before.end, status: 'booked' }])
    await bp.getByRole('link', { name: 'Cancel', exact: true }).click()
    await bp.getByRole('button', { name: 'Cancel booking' }).click()
    await expect(bp.getByRole('status')).toHaveText('Cancelled')
    expect(await past()).toMatchObject([{ id: before.id, status: 'cancelled' }])
    expect(policy.flat()).toEqual([])
  } finally {
    await guest.ctx.close()
    await a.dispose()
  }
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
  const saved = await a.call('GET', `/appointments/polls/${poll.id}`)
  expect(saved.options).toHaveLength(3)
  // Another client can give the second choice a different length.
  // The owner's next edit must preserve that exact time and its answers.
  const full = await a.call('PUT', `/appointments/polls/${poll.id}`, {
    title: saved.title, description: saved.description, location: saved.location, calendarId: saved.calendarId, zone: saved.zone,
    options: saved.options.map(({ start, end }: { start: string; end: string }, i: number) =>
      ({ start, end: i === 1 ? new Date(Date.parse(start) + 30 * 60_000).toISOString() : end })),
  })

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
  // Submitting an edit from ?done=1 must not claim success on an error.
  await bp.getByLabel('Email').fill('pat@example.org')
  await bp.getByRole('button', { name: 'Save answers' }).click()
  await expect(bp.getByRole('alert')).toHaveText('Give a real email address')
  await expect(bp.getByRole('status')).toHaveCount(0)
  await expect(opts.nth(2)).toContainText('0 yes')
  await expect(opts.nth(2).getByRole('radio', { name: 'Yes' })).toBeChecked()
  await bp.getByLabel('Email').fill('')
  await bp.getByRole('button', { name: 'Save answers' }).click()
  await expect(bp.getByRole('status')).toHaveText('Saved')
  await expect(opts.nth(2)).toContainText('1 yes')
  const c = await booker(browser, info, baseURL!, 'Africa/Lagos')
  await c.page.goto(full.url + '?done=1')
  await expect(c.page.getByRole('status')).toHaveCount(0)
  await c.page.getByLabel('Name').fill('Quinn')
  const email = `${unique(info, 'quinn')}@hearth.test`
  await c.page.getByLabel('Email').fill(email)
  await c.page.locator('.opt').nth(0).getByText('Yes', { exact: true }).click()
  await c.page.getByRole('button', { name: 'Send answers' }).click()
  await expect(c.page.getByRole('status')).toHaveText('Saved')
  await bp.reload()
  await expect(bp.getByLabel('Name')).toHaveValue('Pat')
  expect(await bp.content()).not.toContain(email)

  // The owner sees the answers and schedules the best time.
  await page.reload()
  const first = page.locator('.appt-option').first()
  await expect(first).toContainText('2 yes · 0 maybe')
  await expect(page.getByText('Times shown in Africa/Lagos')).toBeVisible()
  await expect(first).toHaveClass(/best/)
  await shot(page, info, 'appt-13-poll-answers')
  // Earlier answers do not opt anyone into a newly added time.
  await page.getByRole('button', { name: 'Edit poll' }).click()
  await page.getByRole('button', { name: 'Add time' }).click()
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  const options = page.locator('.appt-option')
  await expect(options).toHaveCount(4)
  await expect(options.nth(1)).toContainText('0 yes · 1 maybe')
  await expect(options.last().locator('.appt-mark')).toHaveText(['Pat: No answer', 'Quinn: No answer'])
  await expect(options.last().locator('.appt-mark.no')).toHaveCount(0)
  const confirm = page.getByRole('dialog', { name: 'Schedule' })
  await options.last().getByRole('button', { name: 'Schedule' }).click()
  await expect(confirm).toContainText('(Africa/Lagos)')
  await expect(confirm).toContainText('without sending invitations')
  await confirm.getByRole('button', { name: 'Cancel' }).click()
  await expect(confirm).toBeHidden()

  // Pat changes an answer and supplies an address while the owner's
  // confirmation is open. The first request must reach Hearth with
  // the old revision, and cannot send the unreviewed invitation.
  const schedule = `/api/v1/appointments/polls/${poll.id}/schedule`
  await first.getByRole('button', { name: 'Schedule' }).click()
  await expect(confirm).toContainText('invite 1 person')
  const pat = `${unique(info, 'pat')}@hearth.test`
  await bp.getByLabel('Email').fill(pat)
  await opts.first().getByText('Maybe', { exact: true }).click()
  await bp.getByRole('button', { name: 'Save answers' }).click()
  await expect(opts.first()).toContainText('1 yes · 1 maybe')
  await expect(confirm).toContainText('invite 1 person')

  // Hold only the request, so there is time to check the busy controls.
  // The real server decides whether this request can be accepted.
  let release!: () => void
  const gate = new Promise<void>((ready) => { release = ready })
  await page.route((url) => url.pathname === schedule, async (route) => {
    await gate
    await route.continue()
  }, { times: 1 })
  const pending = page.waitForRequest((req) => new URL(req.url()).pathname === schedule)
  const result = () => page.waitForResponse((res) => new URL(res.url()).pathname === schedule)
  const stale = result()
  try {
    await confirm.getByRole('button', { name: 'Schedule' }).press('Enter')
    await pending
    await expect(options.locator('button:enabled')).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'Edit poll' })).toBeDisabled()
    await expect(page.getByRole('button', { name: 'Delete poll' })).toBeDisabled()
    await expect(page.getByRole('button', { name: 'Remove Pat' })).toBeDisabled()
  } finally {
    release()
  }
  const refused = await stale
  expect(refused.status()).toBe(409)
  expect((await refused.json()).code).toBe('poll_changed')
  const reviewed = refused.request().postDataJSON().revision
  expect(reviewed).toBeTruthy()
  await expect(page.getByRole('alert')).toContainText('This poll changed')
  await expect(first).toContainText('1 yes · 1 maybe')
  // Pat submitted the earlier three-time form. Never infer a No for the
  // fourth time, which neither guest has seen yet.
  await expect(options.last().locator('.appt-mark')).toHaveText(['Pat: No answer', 'Quinn: No answer'])
  await shotThemes(page, info, 'appt-poll-changed')
  await first.getByRole('button', { name: 'Schedule' }).click()
  await expect(confirm).toContainText('invite 2 people')
  const retry = result()
  await confirm.getByRole('button', { name: 'Schedule' }).click()
  const accepted = await retry
  expect(accepted.status()).toBe(200)
  expect(accepted.request().postDataJSON().revision).toBeTruthy()
  expect(accepted.request().postDataJSON().revision).not.toBe(reviewed)
  await expect(first.getByText('Scheduled')).toBeVisible()
  await expect(page.getByRole('alert')).toHaveCount(0)
  await shot(page, info, 'appt-14-poll-scheduled')
  await bp.reload()
  await expect(bp.getByText(/^Chosen: /)).toBeVisible()
  expect(await bp.content()).not.toContain(email)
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
