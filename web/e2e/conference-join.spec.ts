// Exercise the public invitation and Hearth lobby: a visitor stays in
// one tab, whoever lets people in gets the meeting in a new one. The
// account, admission and HTTPS destination are local test responses.
import { expect, test, type BrowserContext, type Request } from '@playwright/test'
import { isPhone, shotThemes, watchPolicy, watchPopupPolicy } from './helpers'

const meeting = '/join/abcdefghijklmnopqrstuv'
const api = '/api/v1/talk/meet/abcdefghijklmnopqrstuv'
const guest = 'test-visitor'
const address = 'https://meeting.invalid/join?ticket=private-example'
const view = {
  title: 'Review', startsAt: '2027-01-05T10:00:00Z', organiser: 'Alex', me: 'Alex',
  calls: true, door: false, ended: false, admits: false, organising: false, untilSet: false,
  provider: 'teams', providerState: 'ready',
}

async function destination(context: BrowserContext) {
  const policy = await watchPopupPolicy(context)
  const visits: Request[] = []
  await context.route(/^https?:\/\/meeting\.invalid\//, (route) => {
    visits.push(route.request())
    return route.fulfill({ contentType: 'text/html', body: '<title>Conference</title><link rel="icon" href="data:,"><p>Meeting client</p>' })
  })
  return { policy, visits }
}

test('a provider invitation checks pending status and never falls back to Talk or phone controls', async ({ page }, info) => {
  const policy = watchPolicy(page)
  const writes: string[] = []
  let state = 'pending'
  await page.route((url) => url.pathname.startsWith(api), (route) => {
    if (route.request().method() !== 'GET') writes.push(route.request().method())
    const service = state === 'older' ? { provider: undefined, providerState: undefined } : { providerState: state }
    return route.fulfill({ json: { ...view, lobby: 'ask', ...service, title: 'Review ' + state, dialIn: { numbers: [], pin: '123456' } } })
  })
  await page.goto(meeting)
  const join = page.getByRole('button', { name: /^Join/ })
  const refresh = async (value: string) => {
    state = value
    await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
    await expect(page.getByRole('heading', { name: 'Review ' + value })).toBeVisible()
  }
  await expect(page.getByText('Preparing Microsoft Teams.', { exact: false })).toBeVisible()
  await shotThemes(page, info, 'conference-preparing')
  for (const [value, message] of [
    ['failed', 'could not be set up'], ['uncertain', 'could not confirm'], ['unavailable', 'Microsoft Teams is no longer available'],
    ['unexpected', 'is unavailable'], ['older', 'is unavailable'],
  ]) {
    await refresh(value)
    await expect(page.getByText(message, { exact: false })).toBeVisible()
    await expect(join).toHaveCount(0)
    await expect(page.getByText('Join by phone')).toHaveCount(0)
  }
  await refresh('ready')
  await expect(join).toHaveText('Join')
  await expect(page.getByText('Joining opens Microsoft Teams', { exact: false })).toBeVisible()
  expect(writes).toEqual([])
  expect(policy).toEqual([])
})

test('a guest waits on Hearth’s page and the same tab joins with no Hearth URL or guest header', async ({ page, context }, info) => {
  const policy = watchPolicy(page)
  const remote = await destination(context)
  const knocks: Request[] = []
  const unexpected: string[] = []
  let allowed = false
  await page.route((url) => url.pathname.startsWith(api), (route) => {
    const r = route.request()
    const action = new URL(r.url()).pathname.slice(api.length)
    if (!action) return route.fulfill({ json: {
      ...view, provider: 'google_meet', me: r.headers()['x-talk-guest'] === guest ? 'Gail' : '', lobby: 'ask',
    } })
    if (action === '/guest') return route.fulfill({ json: { token: guest } })
    if (action === '/conference') {
      knocks.push(r)
      if (!allowed) return route.fulfill({ status: 409, json: { code: 'talk_meeting_lobby' } })
      return route.fulfill({ json: { url: address } })
    }
    unexpected.push(action)
    return route.abort()
  })
  await page.goto(meeting)
  await page.getByLabel('Your name').fill('Gail')
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByText('Joining opens Google Meet.', { exact: false })).toBeVisible()
  expect(knocks).toHaveLength(0)
  await page.getByRole('button', { name: 'Join', exact: true }).click()
  await expect(page.getByText('Waiting for someone to let you in')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Cancel' })).toBeVisible()
  await shotThemes(page, info, 'conference-waiting')
  expect(context.pages()).toHaveLength(1)
  expect(remote.visits).toHaveLength(0)
  allowed = true
  // A phone hands a tapped link to the service's own app, not a script's
  // navigation: there the last step is the person's.
  if (isPhone(info)) {
    const open = page.getByRole('link', { name: 'Open in Google Meet' })
    await expect(open).toBeVisible({ timeout: 20_000 })
    await shotThemes(page, info, 'conference-open-in-app')
    expect(remote.visits).toHaveLength(0)
    await open.click()
  }
  await expect(page.getByText('Meeting client')).toBeVisible({ timeout: 20_000 })
  expect(context.pages()).toHaveLength(1)
  expect(knocks.length).toBeGreaterThanOrEqual(2)
  for (const r of knocks) {
    expect(r.method()).toBe('POST')
    expect(r.headers()['x-talk-guest']).toBe(guest)
    expect(r.postData() || '').toBe('')
  }
  expect(remote.visits).toHaveLength(1)
  expect(remote.visits[0].headers().referer).toBeUndefined()
  expect(remote.visits[0].headers()['x-talk-guest']).toBeUndefined()
  expect(await page.evaluate(() => window.opener === null && !document.referrer)).toBe(true)
  // Back is the meeting's page, ready to join again.
  await page.goBack()
  await expect(page).toHaveURL(meeting)
  await expect(page.getByRole('button', { name: 'Join', exact: true }).or(page.getByRole('link', { name: 'Open in Google Meet' }))).toBeVisible()
  expect(await page.evaluate(() => JSON.stringify([history.state, localStorage, sessionStorage]))).not.toContain('private-example')
  if (!isPhone(info)) await expect(page.locator('body')).not.toContainText('private-example')
  expect(unexpected).toEqual([])
  expect([...policy, ...remote.policy]).toEqual([])
})

test('an older /meet link of a meeting held elsewhere turns into its /join address', async ({ page }) => {
  let provider: string | undefined = 'zoom'
  await page.route('**' + api, (route) => route.fulfill({ json: { ...view, lobby: 'ask', provider, providerState: provider && 'ready' } }))
  await page.goto(meeting.replace('join', 'meet'))
  await expect(page.getByRole('button', { name: 'Join', exact: true })).toBeVisible()
  await expect(page).toHaveURL(meeting)
  provider = undefined
  await page.goto(meeting.replace('join', 'meet'))
  await expect(page.getByRole('button', { name: 'Join', exact: true })).toBeVisible()
  await expect(page).toHaveURL(meeting.replace('join', 'meet'))
})

test('someone who comes straight in to Zoom joins with one press', async ({ page, context }, info) => {
  const policy = watchPolicy(page)
  const remote = await destination(context)
  await page.route('**' + api, (route) => route.fulfill({ json: { ...view, door: true, provider: 'zoom' } }))
  await page.route('**' + api + '/conference', (route) => route.fulfill({ json: { url: address } }))
  await page.goto(meeting)
  if (isPhone(info)) await page.getByRole('link', { name: 'Open in Zoom' }).click()
  else await page.getByRole('button', { name: 'Join', exact: true }).click()
  await expect(page.getByText('Meeting client')).toBeVisible()
  expect(remote.visits).toHaveLength(1)
  expect(remote.visits[0].headers().referer).toBeUndefined()
  expect(context.pages()).toHaveLength(1)
  expect([...policy, ...remote.policy]).toEqual([])
})

test('a disabled service closes the organiser’s waiting tab and abandons a delayed admission', async ({ page, context }) => {
  const policy = watchPolicy(page)
  const remote = await destination(context)
  let release!: () => void
  const gate = new Promise<void>((resolve) => { release = resolve })
  let delivered!: () => void
  const done = new Promise<void>((resolve) => { delivered = resolve })
  let available = true
  await page.route('**' + api, (route) => route.fulfill({ json: {
    ...view, admits: true, provider: 'bigbluebutton', providerState: available ? 'ready' : 'unavailable', calls: available,
  } }))
  await page.route('**' + api + '/conference', async (route) => {
    await gate
    await route.fulfill({ json: { url: address } }).catch(() => {})
    delivered()
  })
  await page.goto(meeting)
  await expect(page.getByText(/Joining opens BigBlueButton/)).toBeVisible()
  const requested = page.waitForRequest('**' + api + '/conference')
  const opened = context.waitForEvent('page')
  try {
    await page.getByRole('button', { name: 'Join', exact: true }).click()
    await requested
    const tab = await opened
    available = false
    await page.bringToFront()
    await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
    await expect(page.getByText(/^BigBlueButton is no longer available/)).toBeVisible()
    await expect.poll(() => tab.isClosed()).toBe(true)
  } finally { release() }
  await done
  expect(remote.visits).toHaveLength(0)
  expect([...policy, ...remote.policy]).toEqual([])
})

for (const [who, service, fields] of [
  ['a visitor', 'Zoom', { provider: 'zoom', lobby: 'ask' }],
  ['the organiser', 'Jitsi Meet', { provider: 'jitsi', admits: true }],
] as const) test(`errors and rejected destinations are private and leave no blank tab for ${who}`, async ({ page, context }) => {
  const policy = watchPolicy(page)
  const remote = await destination(context)
  await page.route('**' + api, (route) => route.fulfill({ json: { ...view, ...fields } }))
  await page.goto(meeting)
  const join = page.getByRole('button', { name: 'Join', exact: true })
  await expect(page.getByText(`Joining opens ${service}`)).toBeVisible()
  for (const reply of [
    { status: 409, json: { code: 'conference_pending', message: address }, text: 'being prepared' },
    { status: 409, json: { code: 'conference_unavailable', message: address }, text: 'is unavailable' },
    { status: 503, json: { code: 'meeting_service_busy', message: address }, text: 'no room free now' },
    { status: 503, json: { code: 'meeting_service_setup', message: address }, text: 'not fully set up' },
    { status: 503, json: { message: address }, text: 'Could not open ' + service },
    { status: 200, json: { url: address.replace('https:', 'http:') }, text: 'Could not open ' + service },
    { status: 200, json: { url: new URL('/private-example', page.url()).href }, text: 'Could not open ' + service },
  ]) {
    await page.route('**' + api + '/conference', (route) => route.fulfill({ status: reply.status, json: reply.json }), { times: 1 })
    const response = page.waitForResponse('**' + api + '/conference')
    await join.click()
    expect((await response).status()).toBe(reply.status)
    await expect(page.getByRole('alert')).toContainText(reply.text)
    await expect(page.locator('body')).not.toContainText('private-example')
    await expect.poll(() => context.pages().length).toBe(1)
  }
  expect(remote.visits).toHaveLength(0)
  expect([...policy, ...remote.policy]).toEqual([])
})
