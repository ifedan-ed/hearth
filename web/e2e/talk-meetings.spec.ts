// Talk meetings (internal/talk meetings.go; docs/decisions.md, "Talk
// meetings for events and bookings"), at desktop, phone and iPhone
// (WebKit) sizes: the organiser turns on "Add Talk meeting" in an event
// and saves; the event then carries the link and a Join button; the link
// opened in a second browser with nobody signed in asks for a name and
// joins as a guest; the organiser opens it too and joins as themselves.
// With E2E_CALLS=1 (a real LiveKit, scripts/e2e-server.sh): the guest
// waits in the lobby until the organiser lets them in, both are in the
// call's screen, they write to each other in the meeting's chat (the
// unread count, the panel), and with "Let people in directly" on a late
// guest comes straight in and finds what was said so far. The meeting is
// in neither person's Talk list. Screenshots m0-m9.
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
    await expect(guest.getByText(/wait in the lobby/)).toBeVisible()
    await expect(page.getByText(/wait in the lobby/)).toHaveCount(0)
    // A failed join must explain what happened and allow a fresh attempt.
    await guest.route(`**/talk/meet/${ev.talkMeeting}/call`, route =>
      route.fulfill({ status: 503, json: { message: 'Meeting temporarily unavailable' } }), { times: 1 })
    await guest.getByRole('button', { name: 'Join with audio only' }).click()
    await expect(guest.getByRole('alert')).toHaveText('Meeting temporarily unavailable')
    // The guest waits in the lobby; the organiser sees them there and
    // lets them in, and the guest's page joins by itself.
    await guest.getByRole('button', { name: 'Join with video' }).click()
    await expect(guest.getByRole('status').filter({ hasText: 'Waiting for someone to let you in' })).toBeVisible()
    await guest.getByRole('button', { name: 'Cancel' }).click()
    await expect(guest.getByRole('alert')).toHaveCount(0)
    await guest.getByRole('button', { name: 'Join with video' }).click()
    await expect(guest.getByText('Waiting for someone to let you in')).toBeVisible()
    await shot(guest, info, 'm4-guest-waiting')
    const lobby = page.getByRole('region', { name: 'Waiting to join' })
    await expect(lobby.getByText('Gail Guest')).toBeVisible({ timeout: 15_000 })
    await shot(page, info, 'm5-organiser-lobby')
    await lobby.getByRole('button', { name: 'Let Gail Guest in' }).click()
    await inCall(guest, title)
    await page.getByRole('button', { name: 'Join with video' }).click()
    await inCall(page, title)
    // Each sees the other in the call.
    const adaCall = page.getByRole('dialog', { name: `Call: ${title}` })
    const gailCall = guest.getByRole('dialog', { name: `Call: ${title}` })
    await expect(adaCall.getByText('Gail Guest')).toBeVisible({ timeout: 20_000 })
    await expect(gailCall.getByText('Ada Organiser')).toBeVisible({ timeout: 20_000 })
    await shot(page, info, 'm6-organiser-in-call')

    // The meeting's chat: the guest writes, the organiser sees a count on
    // Chat, opens it and answers.
    await gailCall.getByRole('button', { name: 'Chat', exact: true }).click()
    const gailChat = guest.getByRole('complementary', { name: 'Meeting chat' })
    await gailChat.getByLabel('Message').fill('Hello from Gail')
    await gailChat.getByLabel('Message').press('Enter')
    await expect(gailChat.getByText('Hello from Gail')).toBeVisible()
    await expect(adaCall.getByRole('button', { name: 'Chat, 1 new' })).toBeVisible({ timeout: 10_000 })
    await adaCall.getByRole('button', { name: 'Chat, 1 new' }).click()
    const adaChat = page.getByRole('complementary', { name: 'Meeting chat' })
    await expect(adaChat.getByText('Hello from Gail')).toBeVisible()
    await adaChat.getByLabel('Message').fill('Welcome, Gail')
    await adaChat.getByRole('button', { name: 'Send' }).click()
    await expect(gailChat.getByText('Welcome, Gail')).toBeVisible({ timeout: 10_000 })
    await shot(guest, info, 'm7-guest-chat')
    await adaChat.getByRole('button', { name: 'Close the chat' }).click()

    // "Let people in directly": a late guest comes straight in and finds
    // what was said so far in the chat. The organiser leaves the call for
    // the meeting's page (a reload would bring them back into the call).
    await adaCall.getByRole('button', { name: 'Leave' }).click()
    await expect(adaCall).toBeHidden()
    await page.getByRole('switch', { name: 'Let people in directly' }).click()
    await expect(page.getByRole('switch', { name: 'Let people in directly' })).toHaveAttribute('aria-checked', 'true')
    await shot(page, info, 'm8-door-open')
    const lateCtx = await browser.newContext({ ...opts, baseURL, timezoneId: 'Europe/Berlin', locale: 'en-GB' })
    if (browser.browserType().name() === 'chromium') await lateCtx.grantPermissions(['camera', 'microphone'])
    const late = await lateCtx.newPage()
    await late.goto(`/meet/${ev.talkMeeting}`)
    await late.getByLabel('Your name').fill('Hal Late')
    await late.getByRole('button', { name: 'Continue' }).click()
    await late.getByRole('button', { name: 'Join with audio only' }).click()
    await inCall(late, title)
    const halCall = late.getByRole('dialog', { name: `Call: ${title}` })
    await halCall.getByRole('button', { name: /^Chat/ }).click()
    const halChat = late.getByRole('complementary', { name: 'Meeting chat' })
    await expect(halChat.getByText('Hello from Gail')).toBeVisible({ timeout: 15_000 })
    await expect(halChat.getByText('Welcome, Gail')).toBeVisible()
    await shot(late, info, 'm9-late-chat-history')
    await lateCtx.close()
    // On a phone the chat covers the call: closed first.
    await gailChat.getByRole('button', { name: 'Close the chat' }).click()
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
