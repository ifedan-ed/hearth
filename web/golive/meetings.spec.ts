// Opt-in check against a real conference host. Calendar, the lobby and
// the provider are unmodified. Keep both admission tickets out of traces,
// screenshots and assertion messages. Use a disposable account only.
import { randomUUID } from 'node:crypto'
import { expect, test as base, type BrowserContext, type Page } from '@playwright/test'
import { pickTime, way } from '../e2e/booking'
import { isPhone, signedIn, watchPolicy } from '../e2e/helpers'
import { account, liveOrigin, privateStep, secondBrowser } from './account'

const conference = process.env.GOLIVE_MEETING_ORIGIN

type Account = Awaited<ReturnType<typeof account>>
type Run = {
  owner: Account; visitor: BrowserContext; origin: string; provider: string
  title: string; slug: string; calendar: number; day: string
  inbox?: string; bookingId?: number
  makingPage: boolean; pageId?: number; makingEvent: boolean; eventPath?: string
}

const pages = '/appointments/pages'
const events = (r: Run) => '/pim/calendars/' + r.calendar + '/events'

// A save can have committed before its response or the next screen fails.
// Recover only this run's unique page from the owner's list.
async function removePage(r: Run) {
  if (!r.makingPage) return
  const listing = await r.owner.call('GET', pages)
  const own = listing.pages.filter((p: { slug: string }) => p.slug === r.slug)
  if (own.length > 1 || (own.length && (!Number.isSafeInteger(own[0].id) || own[0].id <= 0 ||
      own[0].title !== r.title || (r.pageId && own[0].id !== r.pageId)))) {
    throw new Error('Cannot identify the temporary page')
  }
  if (own.length) await r.owner.call('DELETE', pages + '/' + own[0].id)
  r.makingPage = false
}

// An optional second flow sends the normal appointment mail only to
// a disposable inbox the operator controls. Recover a booking even if
// the response or the browser is lost after the visitor pressed Book.
type Reservation = {
  pageId: number; title: string; id: number; email: string; name: string
  calendarId: number; eventUri: string; start: string; status: string
}
async function reservation(r: Run) {
  const { bookings } = await r.owner.call('GET', '/appointments/bookings')
  const rows = (bookings as Reservation[]).filter(b => b.pageId === r.pageId)
  const b = rows[0]
  if (rows.length > 1 || (b && (b.name !== 'Review guest' || b.email !== r.inbox || b.title !== r.title ||
      b.status !== 'booked' || !Number.isSafeInteger(b.id) || b.id <= 0 ||
      (r.bookingId && b.id !== r.bookingId)))) {
    throw new Error('Cannot identify the temporary reservation')
  }
  return b
}

async function clearBooking(r: Run) {
  try {
    if (r.inbox) {
      const booked = await reservation(r)
      if (booked) await r.owner.call('POST', '/appointments/bookings/' + booked.id + '/cancel')
      if (await reservation(r)) throw new Error('Temporary reservation still open')
      r.inbox = undefined
    }
  } finally {
    await removePage(r)
  }
}

async function bookAndMove(form: Page, r: Run, inbox: string) {
  if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(inbox)) throw new Error('Use a disposable booking inbox')
  const join = form.locator('dl a[href*="/join/"]')
  const inspect = async () => {
    const b = await reservation(r)
    if (!b || !Number.isSafeInteger(b.calendarId) || !b.eventUri) throw new Error('Missing booking event')
    const ev = await r.owner.call('GET', '/pim/calendars/' + b.calendarId + '/events/' + encodeURIComponent(b.eventUri))
    const path = '/join/' + ev.talkMeeting
    if (!/^[\w-]{22}$/.test(ev.talkMeeting) || ev.url !== r.origin + path ||
        await join.getAttribute('href') !== ev.url || JSON.stringify(ev).includes(r.provider)) {
      throw new Error('The invitation does not match the booking')
    }
    const view = await r.owner.call('GET', '/talk' + path)
    expect(ev.booking === true && view.title === b.title && ev.title === b.title + ': ' + b.name).toBe(true)
    expect(view.organising && view.provider === 'plugnmeet' && view.calls && !view.ended &&
      Date.parse(view.startsAt) === Date.parse(b.start)).toBe(true)
    return { b, path }
  }
  await form.getByLabel('Name', { exact: true }).fill('Review guest')
  await form.getByLabel('Email', { exact: true }).fill(inbox)
  r.inbox = inbox
  await form.getByRole('button', { name: 'Book', exact: true }).click()
  await expect(form.getByRole('status')).toHaveText('Booked')
  const first = await inspect()
  r.bookingId = first.b.id
  await form.getByRole('link', { name: 'Reschedule' }).click()
  await pickTime(form, 2)
  await form.getByRole('button', { name: 'Move here' }).click()
  await expect(form.getByRole('status')).toHaveText('Moved')
  const moved = await inspect()
  expect(moved.path === first.path && moved.b.eventUri === first.b.eventUri &&
    moved.b.calendarId === first.b.calendarId && Date.parse(moved.b.start) !== Date.parse(first.b.start)).toBe(true)
  return moved.path
}

async function removeEvent(r: Run) {
  if (!r.makingEvent) return
  if (!r.eventPath) {
    const list = await r.owner.call('GET', '/pim/events?calendars=' + r.calendar +
      '&from=' + r.day + 'T00:00:00Z&to=' + r.day + 'T23:59:59Z')
    const own = (list.events ?? []).filter((e: { title: string; calendarId: number }) => e.title === r.title && e.calendarId === r.calendar)
    if (own.length === 0) return
    if (own.length !== 1 || !own[0].uri) throw new Error('Cannot identify the temporary event')
    r.eventPath = events(r) + '/' + encodeURIComponent(own[0].uri)
  }
  const ev = await r.owner.call('GET', r.eventPath)
  if (ev.uid !== r.slug || ev.calendarId !== r.calendar || ev.title !== r.title || !ev.etag || ev.attendees?.length) {
    throw new Error('Unexpected temporary event identity')
  }
  try {
    if (ev.talkMeeting) {
      if (!/^[\w-]{22}$/.test(ev.talkMeeting)) throw new Error('Unexpected meeting identity')
      const path = '/talk/meet/' + ev.talkMeeting
      const view = await r.owner.call('GET', path)
      if (!view.organising || view.provider !== 'plugnmeet') throw new Error('Unexpected meeting owner or service')
      // Also close the room if the test stopped between Join and End.
      if (!view.ended) await r.owner.call('POST', path + '/end')
    }
  } finally {
    await r.owner.call('DELETE', r.eventPath + '?etag=' + encodeURIComponent(ev.etag))
  }
}

// Teardown has a separate time allowance, even when the conference wait
// hits the test timeout. Only the optional reservation sends any mail.
const test = base.extend<{ live: Run }>({
  live: [async ({ browser, page, baseURL }, use, info) => {
    const origin = liveOrigin(baseURL)
    const provider = liveOrigin(conference)
    if (new URL(origin).hostname.replace(/\.$/, '') === new URL(provider).hostname.replace(/\.$/, '')) {
      throw new Error('Use separate hostnames for Hearth and the meeting service')
    }
    const owner = await account(page, origin, process.env.GOLIVE_A!)
    const capabilities = await owner.call('GET', pages)
    if (capabilities.plugNmeet !== true) throw new Error('Enable plugNmeet for this installation first')
    const { collections } = await owner.call('GET', '/pim/collections?kind=calendar')
    const calendar = collections.find((c: { id: number; owned: boolean; writable: boolean; hidden: boolean; components: string[] }) =>
      c.owned && c.writable && !c.hidden && c.components.includes('VEVENT') && Number.isSafeInteger(c.id))
    if (!calendar) throw new Error('The temporary account needs its own visible, writable calendar')
    const { timeZone } = await owner.call('GET', '/me/timezone')
    if (typeof timeZone !== 'string') throw new Error('Could not read the temporary time zone')
    const visitor = await secondBrowser(browser, info, origin, 'Europe/Berlin')
    const run: Run = {
      owner, visitor, origin, provider, calendar: calendar.id,
      title: 'Meeting check ' + randomUUID().slice(0, 12), slug: 'review-' + randomUUID(),
      day: new Date(Date.now() + 7 * 86400_000).toISOString().slice(0, 10),
      makingPage: false, makingEvent: false,
    }
    const changed = timeZone !== 'Europe/Berlin'
    try {
      if (changed) await owner.call('PUT', '/me/timezone', { timeZone: 'Europe/Berlin' })
      await use(run)
    } finally {
      const tasks = {
        page: clearBooking(run),
        event: removeEvent(run),
        visitor: visitor.close(),
        tabs: Promise.all(page.context().pages().filter(p => p !== page).map(p => p.close())),
        timezone: changed ? owner.call('PUT', '/me/timezone', { timeZone }) : Promise.resolve(),
      }
      const result = await Promise.allSettled(Object.values(tasks))
      const failed = Object.keys(tasks).filter((_, i) => result[i].status === 'rejected')
      if (failed.length) throw new Error('Temporary meeting cleanup failed for ' + failed.join(', '))
    }
  }, { timeout: 150_000 }],
})

test.skip(!conference, 'needs a configured plugNmeet server and its public origin')
test.use({
  channel: async ({ browserName }, use) => use(browserName === 'chromium' ? 'chromium' : undefined),
  actionTimeout: 25_000, navigationTimeout: 40_000,
  trace: 'off', screenshot: 'off', video: 'off', locale: 'en-US', timezoneId: 'Europe/Berlin',
})

// Track actual incoming media, excluding the local camera preview.
async function monitor(ctx: BrowserContext) {
  await ctx.addInitScript(() => {
    const peers = new Set<RTCPeerConnection>()
    window.RTCPeerConnection = new Proxy(window.RTCPeerConnection, {
      construct(target, args, ctor) {
        const pc = Reflect.construct(target, args, ctor) as RTCPeerConnection
        peers.add(pc)
        return pc
      },
    })
    Object.defineProperty(window, 'incomingMedia', { value: async () => {
      let frames = 0, samples = 0, energy = 0
      for (const pc of peers) {
        if (pc.connectionState !== 'connected') continue
        const stats = await pc.getStats()
        stats.forEach(s => {
          if (s.type !== 'inbound-rtp') return
          if (s.kind === 'video') frames += s.framesDecoded || 0
          if (s.kind === 'audio') {
            samples += s.totalSamplesReceived || 0
            energy += s.totalAudioEnergy || 0
          }
        })
      }
      return { frames, samples, energy }
    } })
  })
}

async function advancing(tab: Page) {
  const sample = () => tab.evaluate(() => (window as unknown as {
    incomingMedia(): Promise<{ frames: number; samples: number; energy: number }>
  }).incomingMedia())
  const first = await sample()
  await expect.poll(async () => {
    const current = await sample()
    return current.frames > first.frames + 3 && current.samples > first.samples && current.energy > first.energy
  }, { message: 'moving remote picture and audible remote audio', timeout: 45_000 }).toBe(true)
}

// openMeeting: a new tab for the organiser, the same one for a visitor.
function openMeeting(page: Page, visitor = false) {
  if (visitor) return page.getByRole('button', { name: 'Join', exact: true }).click().then(() => page)
  const opened = page.context().waitForEvent('page')
  return Promise.all([opened, page.getByRole('button', { name: /^(Start|Join)$/ }).click()]).then(([tab]) => tab)
}

async function enter(tab: Page, host: boolean, media: boolean, provider: string) {
  // Avoid printing the URL. The browser received a short-lived access token.
  await expect.poll(() => new URL(tab.url()).origin === provider).toBe(true)
  await tab.bringToFront()
  const dialog = tab.locator('#startupJoinModal')
  await expect(dialog.locator('#listenOnlyJoin')).toBeVisible({ timeout: 40_000 })
  expect(await tab.evaluate(() => !window.opener && !document.referrer)).toBe(true)
  if (media) {
    await dialog.getByRole('button', { name: 'Enable Microphone and Camera' }).click()
    await expect(dialog.getByRole('button', { name: 'Microphone', exact: true })).toBeVisible()
    await expect.poll(() => dialog.locator('.camera video').evaluateAll(v =>
      v.some(el => el instanceof HTMLVideoElement && el.videoWidth > 0))).toBe(true)
    await dialog.getByRole('button', { name: 'Join', exact: true }).click()
  } else {
    await dialog.locator('#listenOnlyJoin').click()
  }
  const main = tab.locator('main.plugNmeet-app')
  await expect(main).toBeVisible({ timeout: 40_000 })
  expect(await main.evaluate(el => el.parentElement?.classList.contains('admin'))).toBe(host)
  const controls = main.locator('#main-footer')
  await expect(controls.getByRole('button', { name: host ? 'End meeting' : 'Leave Meeting', exact: true })).toBeVisible()
  if (!host) await expect(controls.getByRole('button', { name: 'End meeting' })).toHaveCount(0)
}

async function bookingPage(page: Page, guest: Page, run: Run, submit: boolean) {
  await page.goto('/appointments/pages/new')
  await page.getByLabel('Name', { exact: true }).fill(run.title)
  await page.getByLabel('Address', { exact: true }).fill(run.slug)
  await way(page, 'plugNmeet').check()
  run.makingPage = true
  const [created] = await Promise.all([
    page.waitForResponse(r => r.request().method() === 'POST' && r.url() === run.origin + '/api/v1' + pages),
    page.getByRole('button', { name: 'Save', exact: true }).click(),
  ])
  expect(created.status()).toBe(201)
  const pg = await created.json()
  if (!Number.isSafeInteger(pg.id) || pg.id <= 0 || pg.title !== run.title || pg.slug !== run.slug) {
    throw new Error('Unexpected public page identity')
  }
  run.pageId = pg.id
  expect(pg.active && pg.rules.plugNmeet && !pg.rules.talkMeeting && !pg.rules.conferenceProvider && !pg.rules.link).toBe(true)
  expect(pg.url === run.origin + '/p/book/' + run.slug).toBe(true)
  await expect(page.getByRole('link', { name: run.title, exact: true })).toBeVisible()
  await guest.goto(pg.url + '?tz=Europe%2FBerlin')
  await expect(guest.getByText('Video meeting with plugNmeet', { exact: true })).toBeVisible()
  // Avoid the first slot, which can fall inside the notice period while
  // the browser opens the form.
  await pickTime(guest, 1)
  await expect(guest.getByLabel('Email', { exact: true })).toBeVisible()
  await expect(guest.getByRole('button', { name: 'Book', exact: true })).toBeEnabled()
  expect(!(await guest.content()).includes(run.provider)).toBe(true)
  if (submit) return
  // The Calendar flow never submits any visitor data.
  await removePage(run)
  const removed = await guest.request.get(pg.url, { maxRedirects: 0 })
  expect(removed.status()).toBe(404)
}

async function calendarInvitation(page: Page, run: Run, phone: boolean) {
  run.makingEvent = true
  const made = await run.owner.call('POST', events(run), {
    uid: run.slug, title: run.title, start: run.day + 'T10:00:00', end: run.day + 'T11:00:00', timeZone: 'Europe/Berlin',
  })
  if (!made.uri || made.uid !== run.slug || made.calendarId !== run.calendar || made.title !== run.title) {
    throw new Error('Unexpected calendar event identity')
  }
  run.eventPath = events(run) + '/' + encodeURIComponent(made.uri)
  await page.goto('/calendar/' + (phone ? 'day/' : 'week/') + run.day)
  await page.getByRole('button', { name: new RegExp('^' + run.title + ',') }).click()
  const editor = page.getByRole('dialog', { name: 'Edit event' })
  const toggle = editor.getByRole('switch', { name: 'Add plugNmeet meeting' })
  const choice = editor.getByLabel('Video meeting', { exact: true })
  // Connected providers replace the switch with a shared selector.
  await expect(toggle.or(choice)).toBeVisible()
  await expect(editor.getByText('Checking meeting services…')).toBeHidden()
  if (await choice.isVisible()) {
    await choice.selectOption('new-plugnmeet')
    expect(await choice.inputValue() === 'new-plugnmeet').toBe(true)
  } else {
    await toggle.click()
    await expect(toggle).toHaveAttribute('aria-checked', 'true')
  }
  await editor.getByRole('button', { name: 'Save', exact: true }).first().click()
  await expect(editor).toBeHidden()
  const ev = await run.owner.call('GET', run.eventPath)
  const link = '/join/' + ev.talkMeeting
  expect(/^[\w-]{22}$/.test(ev.talkMeeting) && ev.location === run.origin + link && ev.url === ev.location).toBe(true)
  expect(!ev.attendees?.length && !JSON.stringify(ev).includes(run.provider)).toBe(true)
  const view = await run.owner.call('GET', '/talk/meet/' + ev.talkMeeting)
  expect(view.organising && view.provider === 'plugnmeet' && view.calls && !view.ended && !view.door).toBe(true)
  return link
}

const inbox = process.env.GOLIVE_BOOKING_INBOX
for (const flow of inbox ? ['Calendar', 'Booking'] : ['Calendar']) {
  test('plugNmeet through ' + flow + ' and the Hearth lobby', async ({ browser, page, live }, info) => {
    const { visitor, provider } = live
    const media = browser.browserType().name() === 'chromium'
    const seen = { host: false, guest: false, leaked: false }
    for (const [ctx, role] of [[page.context(), 'host'], [visitor, 'guest']] as const) {
      ctx.on('request', r => {
        if (new URL(r.url()).origin !== provider) return
        seen[role] = true
        if (r.headers()['x-talk-guest'] || r.headers().referer?.startsWith(live.origin)) seen.leaked = true
      })
      if (media) await monitor(ctx)
    }
    const guest = await visitor.newPage()
    const policies = [watchPolicy(page), watchPolicy(guest)]
    let scriptErrors = 0
    for (const p of [page, guest]) p.on('pageerror', () => { scriptErrors++ })
    await page.goto('/')
    await signedIn(page)
    const form = flow === 'Booking' ? await visitor.newPage() : undefined
    if (form) policies.push(watchPolicy(form))
    await privateStep('Create and open public booking page', () => bookingPage(page, form ?? guest, live, !!form))
    const link = form
      ? await privateStep('Book, move and compare the Calendar invitation', () => bookAndMove(form, live, inbox!))
      : await privateStep('Save and verify the Calendar invitation', () => calendarInvitation(page, live, isPhone(info)))
    await privateStep('Open the invitation in separate browser sessions', async () => {
      await page.goto(link)
      // Who booked comes straight in; the lobby is what is tried here.
      if (form) await page.getByRole('switch', { name: 'Let people in directly' }).click()
      await guest.goto(link)
      await guest.getByLabel('Your name').fill('Review guest')
      await guest.getByRole('button', { name: 'Continue' }).click()
      await expect(guest.getByText('Joining as Review guest')).toBeVisible()
    })
    expect(seen).toEqual({ host: false, guest: false, leaked: false })
    const hostTab = await privateStep('Join as moderator', async () => {
      const tab = await openMeeting(page)
      await enter(tab, true, media, provider)
      return tab
    })
    const guestTab = await privateStep('Wait for a lobby decision', async () => {
      await guest.bringToFront()
      const tab = await openMeeting(guest, true)
      await expect(guest.getByText('Waiting for someone to let you in')).toBeVisible()
      await page.bringToFront()
      const admit = page.getByRole('button', { name: 'Let Review guest in' })
      await expect(admit).toBeVisible()
      expect(seen.guest).toBe(false)
      await admit.click()
      return tab
    })
    await privateStep('Join as an admitted guest', () => enter(guestTab, false, media, provider))
    expect(seen).toEqual({ host: true, guest: true, leaked: false })
    if (media) await privateStep('Verify media in both directions', () => Promise.all([advancing(hostTab), advancing(guestTab)]))
    await privateStep('End the room and verify both invitations are closed', async () => {
      if (form) {
        await form.bringToFront()
        await form.getByRole('link', { name: 'Cancel', exact: true }).click()
        await form.getByRole('button', { name: 'Cancel booking', exact: true }).click()
        await expect(form.getByRole('status')).toHaveText('Cancelled')
        await expect(form.locator('dl a[href*="/join/"]')).toHaveCount(0)
        expect(!!(await reservation(live))).toBe(false)
        await expect.poll(async () => (await live.owner.call('GET', '/talk' + link.replace('/join/', '/meet/'))).ended).toBe(true)
        await page.bringToFront()
      } else {
        await page.bringToFront()
        await page.getByRole('button', { name: 'End meeting', exact: true }).click()
        await page.getByRole('button', { name: 'End for everyone' }).click()
      }
      await expect(page.getByText('This meeting has ended')).toBeVisible()
      await Promise.all([hostTab, guestTab].map(tab =>
        expect(tab.locator('main.plugNmeet-app')).toBeHidden({ timeout: 60_000 })))
      await hostTab.close()
      await guest.goto(link)
      await expect(guest.getByText('This meeting has ended')).toBeVisible()
    })
    expect(seen.leaked).toBe(false)
    expect(policies.flat().length + scriptErrors).toBe(0)
  })
}
