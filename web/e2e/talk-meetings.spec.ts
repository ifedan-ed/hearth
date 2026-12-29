// Talk meetings (internal/talk meetings.go; docs/decisions.md, "Talk
// meetings for events and bookings"), at desktop, phone and iPhone
// (WebKit) sizes: the organiser chooses Hearth Talk under Video
// meeting in an event and saves; the event then carries the link and a Join button; the link
// opened in a second browser with nobody signed in asks for a name and
// joins as a guest; the organiser opens it too and joins as themselves.
// With E2E_CALLS=1 (a real LiveKit, scripts/e2e-server.sh): the guest
// waits in the lobby until the organiser lets them in, both are in the
// call's screen, they write to each other in the meeting's chat (the
// unread count, the panel), and with "Let people in directly" on a late
// guest comes straight in, finds what was said so far and is put out
// again by the organiser. The meeting is
// in neither person's Talk list. Screenshots m0-m12.
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'
import { keyboard } from './steady'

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

test('Calendar keeps the draft when a meeting needs a different repeat choice', async ({ page, baseURL }, info) => {
  test.skip(!calls, 'E2E_CALLS=1 runs meetings with a real LiveKit')
  const user = unique(info, 'series')
  await makeUser(baseURL!, user)
  const owner = await api(baseURL!, user, password)
  await owner.call('PUT', '/me/timezone', { timeZone: 'Europe/Berlin' })
  const cal = (await owner.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const events = `/pim/calendars/${cal}/events`
  const first = Date.now() + 7 * 86_400_000
  const day = new Date(first).toISOString().slice(0, 10)
  const second = new Date(first + 86_400_000).toISOString().slice(0, 10)
  const original = await owner.call('POST', events, {
    title: 'Series planning', start: `${day}T10:00:00`, end: `${day}T11:00:00`, timeZone: 'Europe/Berlin', rrule: 'FREQ=DAILY;COUNT=4',
  })
  const path = events + '/' + encodeURIComponent(original.uri)
  const policy = watchPolicy(page)
  await signIn(page, user, password)
  await signedIn(page)
  const editor = page.getByRole('dialog', { name: 'Edit event' })
  const alert = editor.getByRole('alert')
  const open = async () => {
    await page.goto('/calendar/day/' + second)
    await page.getByRole('button', { name: /^Series planning,/ }).click()
    await expect(editor.getByLabel('Starts')).toHaveValue(second)
  }
  const save = async (choice: string) => {
    await editor.getByRole('button', { name: 'Save', exact: true }).first().click()
    const dialog = page.getByRole('dialog', { name: 'Change a repeating event' })
    const sent = page.waitForResponse((r) => r.request().method() === 'PUT' && new URL(r.url()).pathname === '/api/v1' + path)
    await dialog.getByRole('button', { name: choice, exact: true }).click()
    return sent
  }

  // An individual exception cannot own a room. Keep the request to
  // create one so the organiser can apply it to the whole series.
  await open()
  const add = editor.getByLabel('Video meeting', { exact: true })
  await add.selectOption({ label: 'Hearth Talk' })
  const refused = await save('This event')
  expect(refused.status()).toBe(422)
  expect((await refused.json()).code).toBe('meeting_occurrence')
  await expect(alert).toContainText('All events')
  await expect(alert).toBeInViewport()
  await expect(add).toHaveValue('new')
  expect((await owner.call('GET', path)).etag).toBe(original.etag)
  expect((await save('All events')).status()).toBe(200)
  await expect(editor).toBeHidden()
  const linked = await owner.call('GET', path)
  expect(linked.talkMeeting).toBeTruthy()
  expect(linked.start).toBe(original.start)

  // Keep the first half's room and split the later dates without it.
  await open()
  await editor.getByLabel('Title').fill('Revised planning')
  const split = await save('This and following')
  expect(split.status()).toBe(422)
  expect((await split.json()).code).toBe('meeting_series_split')
  await expect(alert).toContainText('turn off “Keep meeting link”')
  await expect(alert).toBeInViewport()
  await expect(editor.getByLabel('Title')).toHaveValue('Revised planning')
  await expect(editor.getByRole('link', { name: 'Join' })).toHaveAttribute('href', '/meet/' + linked.talkMeeting)
  expect((await owner.call('GET', path)).etag).toBe(linked.etag)
  await editor.getByRole('switch', { name: 'Keep meeting link' }).click()
  await expect(alert).toHaveCount(0)
  const retry = await save('This and following')
  expect(retry.status()).toBe(200)
  await expect(editor).toBeHidden()
  const next = await retry.json()
  expect(next.uid).not.toBe(original.uid)
  const tail = await owner.call('GET', events + '/' + encodeURIComponent(next.uri))
  expect(tail).toMatchObject({ title: 'Revised planning', rrule: 'FREQ=DAILY;COUNT=3' })
  expect(tail.talkMeeting).toBeUndefined()
  expect(tail.url).toBeUndefined()
  expect(await owner.call('GET', path)).toMatchObject({ title: original.title, talkMeeting: linked.talkMeeting })
  await owner.dispose()
  expect(policy).toEqual([])
})

test('a late meeting ticket is left on Cancel or pagehide and kept by a fresh Join', async ({ page, baseURL, browserName }, info) => {
  test.skip(!calls, 'E2E_CALLS=1 runs meetings with a real LiveKit')
  test.setTimeout(90_000)
  const ada = unique(info, 'ada')
  await makeUser(baseURL!, ada)
  const a = await api(baseURL!, ada, password)
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const day = new Date(Date.now() + 7 * 86_400_000).toISOString().slice(0, 10)
  const title = `Catch up ${ada}`
  const ev = await a.call('POST', `/pim/calendars/${cal}/events`, {
    title, start: `${day}T10:00:00`, end: `${day}T11:00:00`, timeZone: 'UTC', talkMeeting: 'new',
  })
  const base = `/talk/meet/${ev.talkMeeting}`
  await a.call('PUT', `${base}/door`, { open: true })
  const current = async () => (await a.call('GET', base)).call?.id
  const policy = watchPolicy(page)
  if (browserName === 'chromium') await page.context().grantPermissions(['microphone'])
  // A ticket reaching the dialog is separate from connecting, enabling
  // playback, opening the microphone and publishing. Observe the actual
  // promises through the call's diagnostic handle, without an extra
  // browser gesture during Join. Record no arguments, media or credentials.
  await page.addInitScript(() => {
    const steps: Record<string, string> = {}
    const observe = (target: object, key: string) => {
      const method = Reflect.get(target, key)
      if (typeof method !== 'function') return
      Reflect.set(target, key, new Proxy(method, {
        apply(fn, receiver, args) {
          steps[key] = 'pending'
          const result = Reflect.apply(fn, receiver, args) as Promise<unknown>
          result.then(() => { steps[key] = 'done' }, () => { steps[key] = 'failed' })
          return result
        },
      }))
    }
    Object.defineProperty(window, 'hearthCall', {
      configurable: true,
      set(room: { localParticipant: object }) {
        Object.defineProperty(window, 'hearthCall', { configurable: true, writable: true, value: room })
        observe(room, 'connect')
        observe(room, 'startAudio')
        observe(room.localParticipant, 'createTracks')
        observe(room.localParticipant, 'publishTrack')
      },
    })
    Object.defineProperty(window, '__meetingSteps', { value: steps })
  })
  await page.goto(`/meet/${ev.talkMeeting}`)
  await page.getByLabel('Your name').fill('Gail Guest')
  await page.getByRole('button', { name: 'Continue' }).click()
  const join = page.getByRole('button', { name: 'Join', exact: true })
  const cancel = page.getByRole('button', { name: 'Cancel' })
  const call = page.getByRole('dialog', { name: `Call: ${title}` })
  const leaves: string[] = []
  page.on('request', (r) => {
    if (r.url().includes(`${base}/calls/`) && r.url().endsWith('/leave')) leaves.push(r.url())
  })

  // Hold a real, accepted ticket after Hearth has started its call.
  // Only the browser has yet to hear that the join succeeded.
  // Keep the same interceptor for overlapping requests. Removing and
  // reinstalling it while Chromium has a paused response can resume the
  // first request behind the test's back.
  type Gate = { accept: (id: number) => void; ready: Promise<void> }
  const gates: Gate[] = []
  const intercept = (target: Page) => target.route(`**${base}/call`, async (route) => {
    const gate = gates.shift()
    if (!gate) return route.continue()
    const response = await route.fetch()
    expect(response.ok()).toBe(true)
    gate.accept((await response.json()).call.id)
    await gate.ready
    await route.fulfill({ response })
  })
  await intercept(page)
  const hold = async (target = page) => {
    let accept!: (id: number) => void
    const accepted = new Promise<number>((resolve) => { accept = resolve })
    let send!: () => void
    const ready = new Promise<void>((resolve) => { send = resolve })
    gates.push({ accept, ready })
    await target.getByRole('button', { name: 'Join', exact: true }).click()
    const id = await accepted
    expect(await current()).toBe(id)
    return { id, send }
  }
  for (const reason of ['cancel', 'pagehide']) {
    const late = await hold()
    if (reason === 'cancel') {
      await shotThemes(page, info, 'm10-cancel-join')
      await cancel.click()
    } else {
      // The page can be kept for Back, including the outstanding reply.
      await page.evaluate(() => dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true })))
    }
    await expect(join).toBeEnabled()
    const left = page.waitForResponse(`**${base}/calls/${late.id}/leave`)
    late.send()
    expect((await left).ok()).toBe(true)
    expect(await current()).toBeUndefined()
    await expect(call).toHaveCount(0)
    if (reason === 'pagehide') await page.evaluate(() => dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true })))
  }
  expect(leaves).toHaveLength(2)

  // Cancel and try again before the old answer arrives. Both tickets
  // name the same call. Leaving it would tear down the new one too.
  const old = await hold()
  await cancel.click()
  const fresh = await hold()
  expect(fresh.id).toBe(old.id)
  const delivered = page.waitForResponse(`**${base}/call`)
  old.send()
  await (await delivered).finished()

  // Hold the call's Whiteboard code. On an iPhone its button can wrap
  // Leave onto another row between aiming at it and lifting a finger.
  let showExtras!: () => void
  const extras = new Promise<void>((resolve) => { showExtras = resolve })
  let held = false
  await page.route(/\/Extras(?:-[\w-]+\.js|\.tsx)(?:\?|$)/, async (route) => {
    held = true
    await extras
    await route.continue()
  }, { times: 1 })
  fresh.send()
  try {
    await inCall(page, title)
    await expect(call.getByRole('button', { name: 'Raise hand' })).toBeEnabled()
  } catch (error) {
    const progress = await page.evaluate(() => {
      const room = Reflect.get(window, 'hearthCall')
      return {
        steps: Reflect.get(window, '__meetingSteps'), visibility: document.visibilityState,
        connection: room?.state, playback: room?.canPlaybackAudio, publications: room?.localParticipant.trackPublications.size,
      }
    }).catch(() => null)
    console.log('Delayed meeting join', progress)
    throw error
  }
  expect(leaves).toHaveLength(2)
  expect(await current()).toBe(fresh.id)
  const leave = call.getByRole('button', { name: 'Leave' })
  await expect.poll(() => held).toBe(true)
  await expect(leave).toBeEnabled()
  const target = await leave.boundingBox()
  expect(target).not.toBeNull()
  await page.screenshot({ path: `screenshots/${info.project.name}/m12-loading-call-controls.png` })
  showExtras()
  await expect(call.getByRole('button', { name: 'Whiteboard', exact: true })).toBeEnabled()
  expect(await leave.boundingBox(), 'Leave stays under the finger as Whiteboard loads').toEqual(target)
  await leave.click()
  await expect(call).toBeHidden()
  await page.getByRole('button', { name: 'Join again' }).click()
  await expect(join).toBeEnabled()
  expect(leaves).toHaveLength(3)
  expect(await current()).toBeUndefined()

  // A second tab shares the guest session. Cancelling the first while
  // both replies are outstanding leaves the second tab's place intact.
  const other = await page.context().newPage()
  const otherPolicy = watchPolicy(other)
  await intercept(other)
  await other.goto(`/meet/${ev.talkMeeting}`)
  await expect(other.getByText('Joining as Gail Guest')).toBeVisible()
  const firstTab = await hold()
  const secondTab = await hold(other)
  expect(secondTab.id).toBe(firstTab.id)
  const cancelTab = async (target: Page, ticket: typeof firstTab) => {
    await target.getByRole('button', { name: 'Cancel' }).click()
    const left = target.waitForResponse(`**${base}/calls/${ticket.id}/leave`)
    ticket.send()
    expect((await left).ok()).toBe(true)
    await expect(target.getByRole('dialog', { name: `Call: ${title}` })).toHaveCount(0)
  }
  await cancelTab(page, firstTab)
  expect(await current()).toBe(secondTab.id)
  await cancelTab(other, secondTab)
  expect(await current()).toBeUndefined()
  await other.close()
  expect(otherPolicy).toEqual([])
  await a.dispose()
  expect(policy).toEqual([])
})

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
  const sw = ed.getByLabel('Video meeting', { exact: true })
  if (!calls) {
    // Talk can be available for chat while calls are off. Editing the
    // event must still work without adding a meeting to the invitation.
    await expect(ed.getByLabel('Title')).toHaveValue(title)
    await expect(sw.getByRole('option', { name: 'Hearth Talk' })).toHaveCount(0)
    await expect(ed.getByRole('link', { name: 'Join' })).toHaveCount(0)
    await ed.getByLabel('Location', { exact: true }).fill('Room 4')
    await ed.getByRole('button', { name: 'Save', exact: true }).first().click()
    await expect(ed).toBeHidden()
    const plain = await a.call('GET', `/pim/calendars/${cal}/events/${encodeURIComponent(made.uri)}`)
    expect(plain.location).toBe('Room 4')
    expect(plain.talkMeeting ?? '').toBe('')
    expect(plain.url ?? '').not.toContain('/meet/')
    expect(plain.description ?? '').not.toContain('/meet/')
    await a.dispose()
    expect(policy).toEqual([])
    return
  }
  await sw.scrollIntoViewIfNeeded()
  await sw.selectOption({ label: 'Hearth Talk' })
  await expect(sw).toHaveValue('new')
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
    await guest.getByRole('button', { name: 'Join', exact: true }).click()
    await expect(guest.getByRole('alert')).toHaveText('Meeting temporarily unavailable')
    // The guest waits in the lobby; the organiser sees them there and
    // lets them in, and the guest's page joins by itself.
    await guest.getByRole('button', { name: 'Join', exact: true }).click()
    await expect(guest.getByRole('status').filter({ hasText: 'Waiting for someone to let you in' })).toBeVisible()
    // Cancelled, or the page closed: off the organiser's list with its next
    // look (every 3 seconds), not when they have been quiet for a while.
    const lobby = page.getByRole('region', { name: 'Waiting to join' })
    await expect(lobby).toBeVisible({ timeout: 15_000 })
    await guest.getByRole('button', { name: 'Cancel' }).click()
    await expect(lobby).toHaveCount(0, { timeout: 8_000 })
    await expect(guest.getByRole('alert')).toHaveCount(0)
    await guest.getByRole('button', { name: 'Join', exact: true }).click()
    await expect(lobby).toBeVisible({ timeout: 15_000 })
    await guest.goto('about:blank')
    await expect(lobby).toHaveCount(0, { timeout: 8_000 })
    await guest.goto(`/meet/${ev.talkMeeting}`)
    await guest.getByRole('button', { name: 'Join', exact: true }).click()
    await expect(guest.getByText('Waiting for someone to let you in')).toBeVisible()
    await shot(guest, info, 'm4-guest-waiting')
    await expect(lobby.getByRole('button', { name: 'Let Gail Guest in' })).toBeVisible({ timeout: 15_000 })
    await shot(page, info, 'm5-organiser-lobby')
    await lobby.getByRole('button', { name: 'Let Gail Guest in' }).click()
    await inCall(guest, title)
    await page.getByRole('button', { name: /^(Start|Join)$/ }).click()
    await inCall(page, title)
    // Each sees the other in the call.
    const adaCall = page.getByRole('dialog', { name: `Call: ${title}` })
    const gailCall = guest.getByRole('dialog', { name: `Call: ${title}` })
    await expect(adaCall.getByText('Gail Guest (guest)')).toBeVisible({ timeout: 20_000 })
    await expect(gailCall.getByText('Ada Organiser', { exact: true })).toBeVisible({ timeout: 20_000 })
    await expect(gailCall.getByRole('button', { name: /^Remove / })).toHaveCount(0)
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
    if (phone) {
      // The keyboard takes 280 px. Safari can also pan the page to
      // reveal the field. Both ends of the panel must stay reachable.
      for (const pan of [0, 140]) {
        await keyboard(page, 280, pan)
        const bounds = await adaChat.evaluate((el) => {
          const vv = window.visualViewport!
          const top = el.querySelector('header')!.getBoundingClientRect().top
          const bottom = el.querySelector('form')!.getBoundingClientRect().bottom
          return { header: top - vv.offsetTop, form: vv.offsetTop + vv.height - bottom }
        })
        expect(bounds.header, 'Close above the keyboard').toBeGreaterThanOrEqual(-1)
        expect(bounds.form, 'Message and Send above the keyboard').toBeGreaterThanOrEqual(-1)
      }
    }
    await adaChat.getByRole('button', { name: 'Send' }).click()
    if (phone) await keyboard(page, 0)
    await expect(gailChat.getByText('Welcome, Gail')).toBeVisible({ timeout: 10_000 })
    await shot(guest, info, 'm7-guest-chat')
    await adaChat.getByRole('button', { name: 'Close the chat' }).click()

    // Lengthen just the waiting list in the organiser's real call.
    // Two dozen extra browsers would need to knock every few seconds.
    const meeting = `**/talk/meet/${ev.talkMeeting}`
    const waiting = Array.from({ length: 24 }, (_, i) => ({
      who: -(i + 1), name: `Visitor ${i + 1}`, since: new Date().toISOString(),
    }))
    await page.route(meeting, async (route) => {
      const response = await route.fetch()
      await route.fulfill({ response, json: { ...await response.json(), waiting } })
    })
    const refresh = () => page.evaluate(() => { document.dispatchEvent(new Event('visibilitychange')) })
    await page.bringToFront()
    await refresh()
    const queue = page.locator('.meet-lobby-float')
    const all = queue.getByRole('button', { name: 'Let everyone in' })
    await expect(all).toBeVisible({ timeout: 15_000 })
    await all.scrollIntoViewIfNeeded()
    await expect(all).toBeInViewport({ ratio: 0.99 })
    expect(await queue.evaluate((el) => el.scrollTop)).toBeGreaterThan(0)
    const panel = (await queue.boundingBox())!
    const controls = adaCall.getByRole('toolbar', { name: 'Call controls' })
    expect(panel.y + panel.height).toBeLessThanOrEqual((await controls.boundingBox())!.y)
    await controls.getByRole('button', { name: 'Leave' }).click({ trial: true })
    await shot(page, info, 'm11-crowded-lobby')
    await page.unroute(meeting)
    await refresh()
    await expect(queue).toHaveCount(0, { timeout: 15_000 })

    // "Let people in directly": a late guest comes straight in and finds
    // what was said so far in the chat. The organiser leaves the call, which
    // is Meetings for them, and opens the meeting's page again.
    await adaCall.getByRole('button', { name: 'Leave' }).click()
    await expect(page).toHaveURL(/\/meetings$/)
    await page.goto(`/meet/${ev.talkMeeting}`)
    await page.getByRole('switch', { name: 'Let people in directly' }).click()
    await expect(page.getByRole('switch', { name: 'Let people in directly' })).toHaveAttribute('aria-checked', 'true')
    await shot(page, info, 'm8-door-open')
    const lateCtx = await browser.newContext({ ...opts, baseURL, timezoneId: 'Europe/Berlin', locale: 'en-GB' })
    if (browser.browserType().name() === 'chromium') await lateCtx.grantPermissions(['camera', 'microphone'])
    const late = await lateCtx.newPage()
    await late.goto(`/meet/${ev.talkMeeting}`)
    await late.getByLabel('Your name').fill('Hal Late')
    await late.getByRole('button', { name: 'Continue' }).click()
    await late.getByRole('button', { name: 'Join', exact: true }).click()
    await inCall(late, title)
    const halCall = late.getByRole('dialog', { name: `Call: ${title}` })
    await halCall.getByRole('button', { name: /^Chat/ }).click()
    const halChat = late.getByRole('complementary', { name: 'Meeting chat' })
    await expect(halChat.getByText('Hello from Gail')).toBeVisible({ timeout: 15_000 })
    await expect(halChat.getByText('Welcome, Gail')).toBeVisible()
    await shot(late, info, 'm9-late-chat-history')
    // The organiser puts the late guest out again, from their tile: they
    // leave the call and cannot come back, open door or not.
    await page.getByRole('button', { name: /^(Start|Join)$/ }).click()
    await inCall(page, title)
    await adaCall.getByRole('button', { name: 'Remove Hal Late' }).click({ timeout: 20_000 })
    const sure = page.getByRole('dialog', { name: 'Remove Hal Late?' })
    await expect(sure).toBeVisible()
    await shot(page, info, 'm10-remove-guest')
    await sure.getByRole('button', { name: 'Remove', exact: true }).click()
    await expect(sure).toBeHidden()
    await expect(halCall).toBeHidden({ timeout: 20_000 })
    await expect(late.getByText('You were not let into this meeting')).toBeVisible()
    await expect(adaCall.getByText('Hal Late')).toHaveCount(0, { timeout: 20_000 })
    await expect(adaCall.getByText('Gail Guest (guest)')).toBeVisible()
    await adaCall.getByRole('button', { name: 'Leave' }).click()
    await expect(page).toHaveURL(/\/meetings$/)
    await lateCtx.close()
    // On a phone the chat covers the call: closed first.
    await gailChat.getByRole('button', { name: 'Close the chat' }).click()
    await guest.getByRole('button', { name: 'Leave' }).click()
    await expect(guest.getByRole('dialog', { name: `Call: ${title}` })).toBeHidden()
  }

  // Never in a Talk list.
  const rooms = (await a.call('GET', '/talk/rooms')).rooms as { kind: string }[]
  expect(rooms.filter((r) => r.kind === 'meeting')).toHaveLength(0)

  // Ended by the organiser: the guest's page says so.
  await page.goto(`/meet/${ev.talkMeeting}`)
  await page.getByRole('button', { name: 'End meeting' }).click()
  await page.getByRole('button', { name: 'End for everyone' }).click()
  await expect(page).toHaveURL(/\/meetings$/)
  await guest.reload()
  await expect(guest.getByText('This meeting has ended')).toBeVisible()
  await a.dispose()
  await guestCtx.close()
  expect(policy).toEqual([])
  expect(guestPolicy).toEqual([])
})

// A meeting that closes in nine minutes: both in its call read when, and
// the organiser keeps it open, which takes the words away for both.
test('a meeting about to close says so in the call, and can be kept open', async ({ page, browser, baseURL }, info) => {
  test.skip(!calls, 'E2E_CALLS=1 runs it')
  test.setTimeout(90_000)
  const ada = unique(info, 'cla')
  await makeUser(baseURL!, ada, { displayName: 'Ada Organiser' })
  const a = await api(baseURL!, ada, password)
  const title = `Short ${ada}`
  const { token } = await a.call('POST', '/meetings', { title, service: 'talk' })
  const path = `/meet/${token}`, meet = `/talk/meet/${token}`
  const until = new Date(Date.now() + 9 * 60_000).toISOString()
  await a.call('PUT', `${meet}/until`, { until })
  await a.call('PUT', `${meet}/door`, { open: true })

  const { defaultBrowserType: _, ...opts } = info.project.use as Record<string, unknown> & { defaultBrowserType?: string }
  const ctx = await browser.newContext({ ...opts, baseURL, timezoneId: 'Europe/Berlin', locale: 'en-GB' })
  if (browser.browserType().name() === 'chromium') await ctx.grantPermissions(['camera', 'microphone'])
  const guest = await ctx.newPage()
  await guest.goto(path)
  await guest.getByLabel('Your name').fill('Gail Guest')
  await guest.getByRole('button', { name: 'Continue' }).click()
  await guest.getByRole('button', { name: 'Join', exact: true }).click()
  await inCall(guest, title)
  await signIn(page, ada, password)
  await signedIn(page)
  await page.goto(path)
  await page.getByRole('button', { name: /^(Start|Join)$/ }).click()
  await inCall(page, title)

  const at = new Date(until).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit', timeZone: 'Europe/Berlin' })
  const said = (p: Page) => p.getByRole('region', { name: 'Closing time' })
  await expect(said(page)).toContainText(`This meeting closes at ${at}`)
  await expect(said(guest)).toContainText(`This meeting closes at ${at}. The organiser can keep it open`)
  await expect(said(guest).getByRole('button', { name: 'Keep open another hour' })).toHaveCount(0)
  await shotThemes(page, info, 'm20-closing-organiser')
  await shot(guest, info, 'm21-closing-guest')
  await said(page).getByRole('button', { name: 'Keep open another hour' }).click()
  await expect(said(page)).toHaveCount(0)
  await expect(said(guest)).toHaveCount(0, { timeout: 15_000 })
  expect(Date.parse((await a.call('GET', meet)).until)).toBe(Date.parse(until) + 3_600_000)
  await a.dispose()
  await ctx.close()
})
