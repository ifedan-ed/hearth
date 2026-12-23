// Browser contract for optional plugNmeet. Stand in for the configured
// server and capture the browser's real cross-origin navigation locally.
// No external meeting service or credentials are required.
import { expect, test, type BrowserContext, type Request } from '@playwright/test'
import { way } from './booking'
import { makeUser, password, shot, shotThemes, signIn, signedIn, unique, watchPolicy, watchPopupPolicy } from './helpers'

const token = 'abcdefghijklmnopqrstuv'
const meeting = `/join/${token}`
const api = '/api/v1/talk/meet/' + token
const view = {
  title: 'Review', startsAt: '2027-01-05T10:00:00Z', organiser: 'Alex', me: 'Alex', provider: 'plugnmeet',
  calls: true, door: false, ended: false, admits: false, organising: false, untilSet: false,
}
const ticket = 'https://meeting.invalid/join?ticket=one-use-'

async function provider(context: BrowserContext) {
  const policy = await watchPopupPolicy(context)
  const visits: Request[] = []
  await context.route(/^https?:\/\/meeting\.invalid\//, (route) => {
    visits.push(route.request())
    return route.fulfill({ contentType: 'text/html', body: '<title>Conference</title><link rel="icon" href="data:,"><p>Meeting client</p>' })
  })
  return { policy, visits }
}

test('plugNmeet is offered only where it is set up, and can be the one way to meet', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const owner = unique(info, 'plug')
  await makeUser(baseURL!, owner, { email: `${owner}@hearth.test` })
  await signIn(page, owner, password)
  await signedIn(page)
  let enabled = false
  let saved: Record<string, unknown> | undefined
  await page.route((u) => u.pathname.startsWith('/api/v1/appointments/pages'), (route) => {
    const request = route.request()
    if (request.method() === 'GET') return route.fulfill({ json: { talkMeetings: true, plugNmeet: enabled, pages: saved ? [saved] : [] } })
    saved = { ...request.postDataJSON(), id: 45, url: '/book/review' }
    return route.fulfill({ json: saved })
  })
  await page.goto('/appointments/pages/new')
  const plug = way(page, 'plugNmeet')
  const save = page.getByRole('button', { name: 'Save', exact: true })
  await expect(way(page, 'In person')).toBeVisible()
  await expect(plug).toHaveCount(0)
  enabled = true
  await page.reload()
  await page.getByLabel('Name', { exact: true }).fill('Review')
  await way(page, 'Own video link').check()
  await page.getByRole('textbox', { name: 'Video link' }).fill('https://example.invalid/old')
  await way(page, 'Own video link').uncheck()
  await plug.check()
  await shotThemes(page, info, 'appt-plugnmeet')
  await save.click()
  const edit = page.getByRole('link', { name: 'Review', exact: true })
  await expect(edit).toBeVisible()
  expect(saved).toMatchObject({ rules: { plugNmeet: true, talkMeeting: false, callback: false, link: '' } })
  await edit.click()
  await expect(plug).toBeChecked()
  enabled = false
  await page.reload()
  await expect(plug).toBeChecked()
  await expect(page.getByText('plugNmeet is unavailable.')).toBeVisible()
  await shot(page, info, 'appt-plugnmeet-off')
  await expect(save).toBeDisabled()
  await plug.uncheck()
  await way(page, 'Hearth Talk').check()
  await save.click()
  await expect(edit).toBeVisible()
  expect(saved).toMatchObject({ rules: { plugNmeet: false, talkMeeting: true, callback: false, link: '' } })
  expect(policy).toEqual([])
})

test('the list of booking pages names a service that was switched off', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const owner = unique(info, 'plugoff')
  await makeUser(baseURL!, owner, { email: `${owner}@hearth.test` })
  await signIn(page, owner, password)
  await signedIn(page)
  const rules = { zone: 'UTC', durations: [30], weekly: [[], [{ from: '09:00', to: '12:00' }], [], [], [], [], []], talkMeeting: false, plugNmeet: true }
  const row = (id: number, title: string, rest: object) => ({ id, title, slug: `p${id}`, url: `/p/book/p${id}`, active: true, calendarId: 1, rules, ...rest })
  await page.route((u) => u.pathname === '/api/v1/appointments/pages', (route) => route.fulfill({ json: { talkMeetings: true, plugNmeet: false, pages: [
    row(1, 'Only there', { unavailable: ['plugNmeet'], closed: true }), row(2, 'Also by phone', { unavailable: ['plugNmeet'] }), row(3, 'Fine', {}),
    row(4, 'Resting', { active: false, unavailable: ['plugNmeet'], closed: true })] } }))
  await page.goto('/appointments')
  const card = (name: string) => page.getByRole('listitem').filter({ has: page.getByRole('link', { name, exact: true }) })
  await expect(card('Only there').getByRole('status')).toHaveText('plugNmeet is unavailable. This page takes no bookings.')
  await expect(card('Also by phone').getByRole('status')).toHaveText('plugNmeet is unavailable.')
  await expect(card('Fine').getByRole('status')).toHaveCount(0)
  await expect(card('Resting').getByRole('status')).toHaveCount(0)
  await shotThemes(page, info, 'appt-pages-service-off')
  expect(policy).toEqual([])
})

test('only an ordinary Talk invitation offers Talk controls', async ({ page }) => {
  const policy = watchPolicy(page)
  let response: Record<string, unknown> = {}
  await page.route('**' + api, (r) => r.fulfill({ json: response }))
  for (const fields of [{ calls: false }, { provider: 'unrecognised' }, { ended: true }]) {
    response = { ...view, ...fields }
    await page.goto(meeting)
    await expect(page.getByText(/meeting service is unavailable|meeting has ended/)).toBeVisible()
    await expect(page.getByRole('button', { name: /^Join/ })).toHaveCount(0)
  }
  // Its service was switched off: said to each, and nothing to press.
  for (const [organising, text] of [
    [true, 'plugNmeet is no longer available here. Set up the meeting again with another service.'],
    [false, 'plugNmeet is no longer available for this meeting. Contact the organiser.']] as const) {
    response = { ...view, organising, calls: false, providerState: 'unavailable' }
    await page.goto(meeting)
    await expect(page.getByText(text)).toBeVisible()
    await expect(page.getByRole('button', { name: /^(Join|Start)/ })).toHaveCount(0)
  }
  response = { ...view, provider: undefined }
  await page.goto(meeting)
  await expect(page.getByRole('button', { name: 'Join', exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Your camera' })).toBeVisible()
  expect(policy).toEqual([])
})

test('a guest waits for approval and joins once in the same tab without a referrer', async ({ page, context }) => {
  const policy = watchPolicy(page)
  const remote = await provider(context)
  const knocks: Request[] = []
  const unexpected: string[] = []
  let allowed = false
  const session = 'test-visitor'
  // A stale Talk resume marker must never launch a provider meeting.
  await page.addInitScript((way) => sessionStorage.setItem('hearth.call', JSON.stringify({ way, video: true, at: Date.now() })), 'meet:' + token)
  await page.route((url) => url.pathname.startsWith(api), (route) => {
    const r = route.request()
    const action = new URL(r.url()).pathname.slice(api.length)
    if (!action) return route.fulfill({ json: { ...view, me: r.headers()['x-talk-guest'] === session ? 'Gail' : '', lobby: 'ask' } })
    if (action === '/guest') return route.fulfill({ json: { token: session } })
    if (action === '/plugnmeet') {
      knocks.push(r)
      if (!allowed) return route.fulfill({ status: 409, json: { code: 'talk_meeting_lobby' } })
      return route.fulfill({ json: { url: ticket + knocks.length } })
    }
    unexpected.push(action)
    return route.abort()
  })
  await page.goto(meeting)
  await page.getByLabel('Your name').fill('Gail')
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByText('Joining as Gail')).toBeVisible()
  await expect(page.getByRole('button', { name: /Join with/ })).toHaveCount(0)
  expect(knocks).toHaveLength(0)
  expect(remote.visits).toHaveLength(0)
  const join = page.getByRole('button', { name: 'Join', exact: true })
  await join.click()
  await expect(page.getByText('Waiting for someone to let you in')).toBeVisible()
  expect(remote.visits).toHaveLength(0)
  allowed = true
  await expect(page.getByText('Meeting client')).toBeVisible({ timeout: 20_000 })
  expect(knocks.length).toBeGreaterThanOrEqual(2)
  for (const r of knocks) {
    expect(r.method()).toBe('POST')
    expect(r.headers()['x-talk-guest']).toBe(session)
    expect(r.postData() || '').toBe('')
  }
  expect(remote.visits).toHaveLength(1)
  expect(remote.visits[0].headers().referer).toBeUndefined()
  expect(remote.visits[0].headers()['x-talk-guest']).toBeUndefined()
  expect(await page.evaluate(() => window.opener === null && !document.referrer)).toBe(true)
  await page.goBack()
  await expect(page).toHaveURL(meeting)
  await expect(join).toBeEnabled()
  expect(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage, document.body.innerHTML]))).not.toContain('one-use-')
  await join.click()
  await expect(page.getByText('Meeting client')).toBeVisible()
  expect(remote.visits).toHaveLength(2)
  expect(remote.visits[1].url()).not.toBe(remote.visits[0].url())
  expect(context.pages()).toHaveLength(1)
  expect(unexpected).toEqual([])
  expect([...policy, ...remote.policy]).toEqual([])
})

test('a host keeps the Hearth lobby controls after opening plugNmeet', async ({ page, context }, info) => {
  const policy = watchPolicy(page)
  const remote = await provider(context)
  const host = { ...view, admits: true, organising: true }
  let waiting = [{ name: 'Gail', who: -7 }]
  await page.route('**' + api, (r) => r.fulfill({ json: { ...host, waiting } }))
  await page.route('**' + api + '/plugnmeet', (r) => r.fulfill({ json: { url: ticket + 'host' } }))
  await page.route('**' + api + '/lobby', (r) => {
    waiting = []
    return r.fulfill({ json: { ...host, waiting } })
  })
  await page.goto(meeting)
  const opened = context.waitForEvent('page')
  // Before the meeting is due the organiser starts it.
  await page.getByRole('button', { name: 'Start', exact: true }).click()
  const tab = await opened
  await expect(tab.getByText('Meeting client')).toBeVisible()
  await page.bringToFront()
  await expect(page.getByRole('button', { name: 'Let Gail in' })).toBeVisible()
  await shotThemes(page, info, 'plugnmeet-host-lobby')
  const decision = page.waitForRequest('**' + api + '/lobby')
  await page.getByRole('button', { name: 'Let Gail in' }).click()
  expect((await decision).postDataJSON()).toEqual({ who: [-7], admit: true })
  await expect(page.getByText('Waiting to join')).toBeHidden()
  await expect(page.getByRole('button', { name: 'End meeting' })).toBeVisible()
  await tab.close()
  expect([...policy, ...remote.policy]).toEqual([])
})

for (const action of ['admitting a visitor', 'ending the meeting']) {
  test('a stale plugNmeet lobby refresh cannot undo ' + action, async ({ page }) => {
    const policy = watchPolicy(page)
    const host = { ...view, admits: true, organising: true, waiting: [{ name: 'Gail', who: -7 }] }
    let hold = false
    let reads = 0
    let release!: () => void
    const gate = new Promise<void>((done) => { release = done })
    await page.route('**' + api, async (route) => {
      if (!hold) return route.fulfill({ json: host })
      reads++
      const old = structuredClone(host)
      await gate
      await route.fulfill({ json: old, headers: { 'X-Old-Lobby': '1' } })
    })
    await page.route('**' + api + '/lobby', (r) => r.fulfill({ json: { ...host, waiting: [] } }))
    await page.route('**' + api + '/end', (r) => r.fulfill({ json: {} }))
    await page.goto(meeting)
    const admit = page.getByRole('button', { name: 'Let Gail in' })
    const ended = page.getByText('This meeting has ended')
    await expect(admit).toBeVisible()
    try {
      hold = true
      // Simulate returning to Hearth twice during a single slow read.
      // Keep the periodic poll out of the test after the two events.
      await page.evaluate(() => {
        for (const value of ['visible', 'hidden', 'visible', 'hidden']) {
          Object.defineProperty(document, 'visibilityState', { configurable: true, value })
          document.dispatchEvent(new Event('visibilitychange'))
        }
      })
      await expect.poll(() => reads).toBe(1)
      if (action === 'admitting a visitor') await admit.click()
      else {
        await page.getByRole('button', { name: 'End meeting' }).click()
        await page.getByRole('button', { name: 'End for everyone' }).click()
        await expect(ended).toBeVisible()
      }
      await expect(admit).toHaveCount(0)
      expect(reads).toBe(1)
      // Later polls answer as the server would by now.
      hold = false
      host.waiting = []
      const stale = page.waitForResponse((response) => response.headers()['x-old-lobby'] === '1')
      release()
      await (await stale).finished()
      await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))))
      await expect(admit).toHaveCount(0)
      if (action === 'ending the meeting') await expect(ended).toBeVisible()
      expect(policy).toEqual([])
    } finally {
      release()
    }
  })
}

for (const admits of [false, true]) test(`${admits ? 'the organiser' : 'a visitor'}: blocked popups, provider errors, invalid tickets and refusal never fall back to Talk`, async ({ page, context }) => {
  const policy = watchPolicy(page)
  const remote = await provider(context)
  const attempts: string[] = []
  const failure = { status: 503, json: { code: 'unavailable', message: ticket + 'private' } }
  const replies = [
    failure,
    { status: 200, json: { url: 'http://meeting.invalid/unsafe' } },
    { status: 200, json: { url: 'https://user@meeting.invalid/unsafe' } },
    { status: 200, json: { url: '/relative' } },
    { status: 403, json: { code: 'talk_meeting_turned_away' } },
  ]
  await page.route((url) => url.pathname.startsWith(api), (route) => {
    const action = new URL(route.request().url()).pathname.slice(api.length)
    if (!action) return route.fulfill({ json: { ...view, admits } })
    attempts.push(action)
    return route.fulfill(replies[attempts.length - 1] ?? failure)
  })
  await page.goto(meeting)
  const join = page.getByRole('button', { name: 'Join', exact: true })
  await expect(join).toBeVisible()
  if (admits) {
    await page.evaluate(() => {
      const open = window.open
      window.open = () => { window.open = open; return null }
    })
    await join.click()
    await expect(page.getByRole('alert')).toContainText('Allow pop-ups')
  }
  expect(attempts).toEqual([])
  for (const reply of replies) {
    const result = page.waitForResponse('**' + api + '/plugnmeet')
    await join.click()
    expect((await result).status()).toBe(reply.status)
    if (reply.status === 403) await expect(page.getByText('You were not let into this meeting')).toBeVisible()
    else {
      await expect(page.getByRole('alert')).toContainText('Try again')
      await expect(join).toBeEnabled()
    }
    await expect.poll(() => context.pages().length).toBe(1)
    await expect(page.locator('body')).not.toContainText('one-use-')
  }
  expect(attempts).toEqual(replies.map(() => '/plugnmeet'))
  expect(remote.visits).toHaveLength(0)
  expect([...policy, ...remote.policy]).toEqual([])
})

for (const admits of [false, true]) test(`Cancel and leaving the page discard ${admits ? 'the organiser’s' : 'a visitor’s'} pending admission`, async ({ page, context }) => {
  const policy = watchPolicy(page)
  const remote = await provider(context)
  await page.route('**' + api, (r) => r.fulfill({ json: { ...view, admits } }))
  const join = page.getByRole('button', { name: 'Join', exact: true })
  await page.goto(meeting)
  for (const reason of ['cancel', 'pagehide']) {
    let release!: () => void
    const gate = new Promise<void>((resolve) => { release = resolve })
    let delivered!: () => void
    const done = new Promise<void>((resolve) => { delivered = resolve })
    await page.route('**' + api + '/plugnmeet', async (route) => {
      await gate
      // The client may have closed the request as well as the tab.
      await route.fulfill({ json: { url: ticket + reason } }).catch(() => {})
      delivered()
    }, { times: 1 })
    const requested = page.waitForRequest('**' + api + '/plugnmeet')
    try {
      await join.click()
      await requested
      if (reason === 'cancel') await page.getByRole('button', { name: 'Cancel' }).click()
      else await page.evaluate(() => dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true })))
      await expect.poll(() => context.pages().length).toBe(1)
      await expect(join).toBeEnabled()
    } finally {
      release()
    }
    await done
  }
  expect(remote.visits).toHaveLength(0)
  expect([...policy, ...remote.policy]).toEqual([])
})
