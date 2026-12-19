// Opt-in check against a real conference host. Calendar, the lobby and
// the provider are unmodified. Keep both admission tickets out of traces,
// screenshots and assertion messages. Use a disposable account only.
import { expect, test, type BrowserContext, type Page } from '@playwright/test'
import { isPhone, signedIn, watchPolicy } from '../e2e/helpers'
import { account } from './account'

const conference = process.env.GOLIVE_MEETING_ORIGIN
test.skip(!conference, 'needs a configured plugNmeet server and its public origin')
test.use({
  channel: async ({ browserName }, use) => use(browserName === 'chromium' ? 'chromium' : undefined),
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

function openMeeting(page: Page) {
  const opened = page.context().waitForEvent('page')
  return Promise.all([opened, page.getByRole('button', { name: 'Join', exact: true }).click()]).then(([tab]) => tab)
}

async function enter(tab: Page, host: boolean, media: boolean) {
  // Avoid printing the URL. The browser received a short-lived access token.
  await expect.poll(() => new URL(tab.url()).origin === conference).toBe(true)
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

test('plugNmeet through a real booking page, Calendar invitation and Hearth lobby', async ({ browser, page, baseURL }, info) => {
  expect(new URL(conference!).origin).toBe(conference)
  expect(conference!.startsWith('https://') && conference !== new URL(baseURL!).origin).toBe(true)
  const media = browser.browserType().name() === 'chromium'
  const phone = isPhone(info)
  const day = new Date(Date.now() + 7 * 86400_000).toISOString().slice(0, 10)
  const title = 'Meeting check ' + Date.now().toString(36)
  const { viewport, userAgent, deviceScaleFactor, isMobile, hasTouch } = info.project.use
  const a = await account(page, new URL(baseURL!).origin, process.env.GOLIVE_A!)
  const visitor = await browser.newContext({ baseURL, viewport, userAgent, deviceScaleFactor, isMobile, hasTouch, locale: 'en-US' })
  let eventPath = ''
  let bookingPage = 0
  try {
    const seen = { host: false, guest: false, leaked: false }
    for (const [ctx, role] of [[page.context(), 'host'], [visitor, 'guest']] as const) {
      ctx.on('request', r => {
        if (new URL(r.url()).origin !== conference) return
        seen[role] = true
        if (r.headers()['x-talk-guest'] || r.headers().referer?.startsWith(baseURL!)) seen.leaked = true
      })
      if (media) await monitor(ctx)
    }
    const policy = watchPolicy(page)
    await a.call('PUT', '/me/timezone', { timeZone: 'Europe/Berlin' })
    await page.goto('/')
    await signedIn(page)
    const guest = await visitor.newPage()
    const guestPolicy = watchPolicy(guest)
    await page.goto('/appointments/pages/new')
    await page.getByLabel('Name', { exact: true }).fill(title)
    await page.getByLabel('Appointment type').selectOption('plugnmeet')
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByRole('link', { name: title, exact: true })).toBeVisible()
    const pages = await a.call('GET', '/appointments/pages')
    const pg = pages.pages.find((p: { title: string }) => p.title === title)
    bookingPage = pg.id
    expect(pg.rules.plugNmeet).toBe(true)
    await guest.goto(pg.url)
    await expect(guest.locator('a.slot').first()).toBeVisible()
    // Never submit an address or send a live invitation. Use an event
    // without attendees for the call and share its link in memory.
    const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
    const events = '/pim/calendars/' + cal + '/events'
    const made = await a.call('POST', events, {
      title, start: day + 'T10:00:00', end: day + 'T11:00:00', timeZone: 'Europe/Berlin',
    })
    eventPath = events + '/' + encodeURIComponent(made.uri)
    await page.goto('/calendar/' + (phone ? 'day/' : 'week/') + day)
    await page.getByRole('button', { name: new RegExp('^' + title + ',') }).click()
    const editor = page.getByRole('dialog', { name: 'Edit event' })
    const toggle = editor.getByRole('switch', { name: 'Add plugNmeet meeting' })
    await toggle.click()
    await expect(toggle).toHaveAttribute('aria-checked', 'true')
    await editor.getByRole('button', { name: 'Save', exact: true }).first().click()
    await expect(editor).toBeHidden()
    const ev = await a.call('GET', eventPath)
    const link = '/meet/' + ev.talkMeeting
    expect(/^[\w-]{22}$/.test(ev.talkMeeting) && ev.location === baseURL + link && ev.url === ev.location).toBe(true)
    expect(JSON.stringify(ev).includes(conference!)).toBe(false)
    await page.goto(link)
    await guest.goto(link)
    await guest.getByLabel('Your name').fill('Review guest')
    await guest.getByRole('button', { name: 'Continue' }).click()
    await expect(guest.getByText('Joining as Review guest')).toBeVisible()
    expect(seen).toEqual({ host: false, guest: false, leaked: false })
    const hostTab = await openMeeting(page)
    await enter(hostTab, true, media)
    await guest.bringToFront()
    const guestTab = await openMeeting(guest)
    await expect(guest.getByText('Waiting for someone to let you in')).toBeVisible()
    await page.bringToFront()
    const admit = page.getByRole('button', { name: 'Let Review guest in' })
    await expect(admit).toBeVisible()
    expect(seen.guest).toBe(false)
    await admit.click()
    await enter(guestTab, false, media)
    expect(seen).toEqual({ host: true, guest: true, leaked: false })
    if (media) await Promise.all([advancing(hostTab), advancing(guestTab)])
    await page.bringToFront()
    await page.getByRole('button', { name: 'End meeting', exact: true }).click()
    await page.getByRole('button', { name: 'End for everyone' }).click()
    await expect(page.getByText('This meeting has ended')).toBeVisible()
    await guest.reload()
    await expect(guest.getByText('This meeting has ended')).toBeVisible()
    for (const tab of [hostTab, guestTab]) {
      await expect(tab.locator('main.plugNmeet-app')).toBeHidden({ timeout: 60_000 })
      await tab.close()
    }
    expect(policy.length + guestPolicy.length).toBe(0)
  } finally {
    try {
      if (eventPath) await a.call('DELETE', eventPath)
    } finally {
      try {
        if (bookingPage) await a.call('DELETE', '/appointments/pages/' + bookingPage)
      } finally {
        await visitor.close()
      }
    }
  }
})
