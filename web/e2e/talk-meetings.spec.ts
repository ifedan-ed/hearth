// Talk meetings (internal/talk meetings.go; docs/decisions.md, "Talk
// meetings for events and bookings"), at desktop, phone and iPhone
// (WebKit) sizes: the organiser turns on "Add Talk meeting" in an event
// and saves; the event then carries the link and a Join button; the link
// opened in a second browser with nobody signed in asks for a name and
// joins as a guest; the organiser opens it too and joins as themselves.
// With E2E_CALLS=1 (a real LiveKit, scripts/e2e-server.sh) both are then
// in the call's screen. The meeting is in neither person's Talk list.
// Screenshots m0-m5.
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test.use({ timezoneId: 'Europe/Berlin', locale: 'en-GB' })

const calls = !!process.env.E2E_CALLS_PORT

// inCall waits for the call's screen to stand and connect: its dialog,
// with "Connecting" gone (the person is in, waiting or with others).
async function inCall(page: Page, title: string) {
  const call = page.getByRole('dialog', { name: `Call: ${title}` })
  await expect(call).toBeVisible()
  await expect(call.getByRole('status').filter({ hasText: 'Connecting' })).toHaveCount(0, { timeout: 30_000 })
  await expect(call.getByRole('toolbar', { name: 'Call controls' })).toBeVisible()
  await expect(call.getByText(/could not|cannot join/i)).toHaveCount(0)
}

test('a Talk meeting in an event, joined by a guest and the organiser', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(120_000)
  const phone = isPhone(info)
  const ada = unique(info, 'ada')
  await makeUser(baseURL!, ada, { displayName: 'Ada Organiser', email: `${ada}@example.org` })
  // An event next week, so the meeting is still open whenever this runs.
  const day = new Date(Date.now() + 7 * 86_400_000).toISOString().slice(0, 10)
  const title = `Planning ${ada}`
  const a = await api(baseURL!, ada, password)
  await a.call('PUT', '/me/timezone', { timeZone: 'Europe/Berlin' })
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id as number
  const made = await a.call('POST', `/pim/calendars/${cal}/events`, { title, start: `${day}T10:00:00`, end: `${day}T11:00:00`, timeZone: 'Europe/Berlin' })

  const policy = watchPolicy(page)
  await signIn(page, ada, password)
  await signedIn(page)
  await page.goto(`/calendar/${phone ? 'day' : 'week'}/${day}`)
  await page.getByRole('button', { name: new RegExp(`^${title},`) }).click()
  const ed = page.getByRole('dialog', { name: 'Edit event' })
  await expect(ed).toBeVisible()
  const sw = ed.getByRole('switch', { name: 'Add Talk meeting' })
  await sw.scrollIntoViewIfNeeded()
  await sw.click()
  await expect(sw).toHaveAttribute('aria-checked', 'true')
  await shot(page, info, 'm0-event-meeting-switch')
  await page.getByRole('button', { name: 'Save', exact: true }).first().click()
  await expect(ed).toBeHidden()

  // The event names its meeting: the link in its location, address and
  // description, and Join beside the switch.
  const ev = await a.call('GET', `/pim/calendars/${cal}/events/${encodeURIComponent(made.uri)}`)
  const link = `${baseURL}/meet/${ev.talkMeeting}`
  expect(ev.talkMeeting).toMatch(/^[\w-]{22}$/)
  expect(ev.location).toBe(link)
  expect(ev.description).toContain(`Join the Talk meeting: ${link}`)
  await page.getByRole('button', { name: new RegExp(`^${title},`) }).click()
  await expect(ed.getByRole('link', { name: 'Join' })).toHaveAttribute('href', `/meet/${ev.talkMeeting}`)
  await shot(page, info, 'm1-event-join')
  await page.keyboard.press('Escape')

  // A guest: the link in a browser where nobody is signed in.
  const { defaultBrowserType: _, ...opts } = info.project.use as Record<string, unknown> & { defaultBrowserType?: string }
  const guestCtx = await browser.newContext({ ...opts, baseURL, timezoneId: 'Europe/Berlin', locale: 'en-GB' })
  if (browser.browserType().name() === 'chromium') await guestCtx.grantPermissions(['camera', 'microphone'])
  const guest = await guestCtx.newPage()
  const guestPolicy = watchPolicy(guest)
  await guest.goto(`/meet/${ev.talkMeeting}`)
  await expect(guest.getByRole('heading', { level: 1, name: title })).toBeVisible()
  await expect(guest.getByText('Organised by Ada Organiser')).toBeVisible()
  await guest.getByLabel('Your name').fill('Gail Guest')
  await shot(guest, info, 'm2-guest-name')
  await guest.getByRole('button', { name: 'Continue' }).click()
  await expect(guest.getByText('Joining as Gail Guest')).toBeVisible()

  // The organiser by the same link: as themselves, with the organiser's
  // part (when the link stops, End meeting).
  await page.goto(`/meet/${ev.talkMeeting}`)
  await expect(page.getByText('Joining as Ada Organiser')).toBeVisible()
  await expect(page.getByRole('region', { name: 'Organiser' }).getByLabel('Link works until')).not.toHaveValue('')
  await shot(page, info, 'm3-organiser-page')

  if (calls) {
    await guest.getByRole('button', { name: 'Join with video' }).click()
    await inCall(guest, title)
    await page.getByRole('button', { name: 'Join with video' }).click()
    await inCall(page, title)
    // Each sees the other in the call.
    await expect(page.getByRole('dialog', { name: `Call: ${title}` }).getByText('Gail Guest')).toBeVisible({ timeout: 20_000 })
    await expect(guest.getByRole('dialog', { name: `Call: ${title}` }).getByText('Ada Organiser')).toBeVisible({ timeout: 20_000 })
    await shot(page, info, 'm4-organiser-in-call')
    await shot(guest, info, 'm5-guest-in-call')
    await guest.getByRole('button', { name: 'Leave' }).click()
    await expect(guest.getByRole('dialog', { name: `Call: ${title}` })).toBeHidden()
  } else {
    await expect(guest.getByRole('button', { name: 'Join with video' })).toBeVisible()
  }

  // Never in a Talk list.
  const rooms = (await a.call('GET', '/talk/rooms')).rooms as { kind: string }[]
  expect(rooms.filter((r) => r.kind === 'meeting')).toHaveLength(0)

  // Ended by the organiser: the guest's page says so.
  await page.goto(`/meet/${ev.talkMeeting}`)
  await page.getByRole('button', { name: 'End meeting' }).click()
  await page.getByRole('button', { name: 'End for everyone' }).click()
  await expect(page.getByText('This meeting has ended')).toBeVisible()
  await guest.reload()
  await expect(guest.getByText('This meeting has ended')).toBeVisible()
  await a.dispose()
  await guestCtx.close()
  expect(policy).toEqual([])
  expect(guestPolicy).toEqual([])
})
