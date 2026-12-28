// Where people are after a meeting (screens/meet/Meeting.tsx): someone with
// Hearth's Meetings goes there; a visitor reads on the meeting's own page
// that they left, with a way back in, or that it has ended. BigBlueButton
// sends people back to that page with ?left (internal/talk conference.go);
// its server is stood in for here. Talk's own call needs E2E_CALLS=1.
// Screenshots ml1-ml4.
import { expect, test as base, type BrowserContext, type Page } from '@playwright/test'
import { chromeArgs } from './calls'
import { api, makeUser, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

const test = base.extend<object, object>({
  launchOptions: [async ({ browserName }, use) => { await use(browserName === 'chromium' ? { args: chromeArgs } : {}) }, { scope: 'worker' }],
})

const link = '/join/abcdefghijklmnopqrstuv'
const at = '/api/v1/talk/meet/abcdefghijklmnopqrstuv'
const left = (page: Page) => page.getByRole('status').filter({ hasText: 'You left the meeting' })
const join = (page: Page) => page.getByRole('button', { name: 'Join', exact: true })

// standIn is a BigBlueButton meeting: Hearth's answers about it, and the
// service, whose Leave goes where Hearth asked it to send people.
async function standIn(context: BrowserContext, view: object = {}) {
  const meeting = {
    title: 'Planning for the new year', startsAt: '2027-01-05T10:00:00Z', endsAt: '2027-01-05T11:00:00Z', organiser: 'Alex Morgan', me: 'Gail Guest',
    provider: 'bigbluebutton', providerState: 'ready', calls: true, door: true, ended: false, admits: false, organising: false, untilSet: false, ...view,
  }
  await context.route((u) => u.pathname.startsWith(at), (route) => {
    const action = new URL(route.request().url()).pathname.slice(at.length)
    if (action === '/conference') return route.fulfill({ json: { url: 'https://class.invalid/html5client/join' } })
    if (action === '/end') { meeting.ended = true; return route.fulfill({ status: 204 }) }
    return route.fulfill({ json: meeting })
  })
  await context.route(/^https:\/\/class\.invalid\//, (route) => route.fulfill({ contentType: 'text/html',
    body: `<!doctype html><title>Class</title><link rel="icon" href="data:,"><a href="${new URL(link, test.info().project.use.baseURL)}?left=1">Leave the class</a>` }))
  return meeting
}

test('BigBlueButton: a visitor who leaves reads so, may join again, and reads when it has ended', async ({ page, context }, info) => {
  test.skip(info.project.name === 'iphone', 'the test WebKit fails ("Assertion error") on leaving a page of a stood-in site')
  const policy = watchPolicy(page)
  const meeting = await standIn(context)
  await page.goto(link)
  await join(page).click()
  await page.getByRole('link', { name: 'Leave the class' }).click()
  await expect(left(page)).toBeVisible()
  await expect(join(page)).toHaveCount(0)
  await expect(page).toHaveURL(new RegExp(link + '$'))
  await shotThemes(page, info, 'ml1-visitor-left')
  await page.getByRole('button', { name: 'Join again' }).click()
  await join(page).click()
  // Back in the browser, or a reload, is not leaving.
  await expect(page.getByRole('link', { name: 'Leave the class' })).toBeVisible()
  await page.goBack()
  await expect(join(page)).toBeVisible()
  await expect(left(page)).toHaveCount(0)
  await page.goto(link + '?left=1')
  await expect(left(page)).toBeVisible()
  await page.reload()
  await expect(join(page)).toBeVisible()
  await expect(left(page)).toHaveCount(0)

  meeting.ended = true
  await page.goto(link + '?left=1')
  await expect(page.getByText('This meeting has ended')).toBeVisible()
  await expect(page.getByRole('button', { name: /^Join/ })).toHaveCount(0)
  await shotThemes(page, info, 'ml2-visitor-ended')
  expect(policy).toEqual([])
})

test('BigBlueButton: a Hearth person goes to Meetings, or without it reads that they left', async ({ page, context, baseURL }, info) => {
  const who = unique(info, 'left')
  await makeUser(baseURL!, who)
  await standIn(context, { me: 'Alex Morgan', admits: true, organising: true })
  const policy = watchPolicy(page)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(link + '?left=1')
  await expect(page).toHaveURL(/\/meetings$/)
  await expect(page.getByRole('heading', { level: 1, name: 'Meetings' })).toBeVisible()
  // The organiser ending it is on the way there too.
  await page.goto(link)
  await page.getByRole('button', { name: 'End meeting' }).click()
  await page.getByRole('button', { name: 'End for everyone' }).click()
  await expect(page).toHaveURL(/\/meetings$/)

  // Meetings turned off: the server leaves it out of the page (TestMeetingPageWayBack).
  await context.unrouteAll()
  await standIn(context, { me: 'Alex Morgan' })
  await page.route((u) => u.pathname === link, async (route) => {
    const response = await route.fetch()
    const body = await response.text()
    expect(body).toContain('"meetings":true')
    return route.fulfill({ response, body: body.replace('"meetings":true', '"meetings":false') })
  })
  await page.goto(link + '?left=1')
  await expect(left(page)).toBeVisible()
  await expect(page.getByRole('button', { name: 'Join again' })).toBeVisible()
  await expect(page).toHaveURL(new RegExp(link + '$'))
  expect(policy).toEqual([])
})

test('Talk: leaving, being ended for everyone, a reload and a lost connection', async ({ page, browser, baseURL, browserName }, info) => {
  test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs meetings with a real LiveKit')
  test.skip(browserName !== 'chromium', 'the stand-in devices')
  test.setTimeout(300_000)
  const ada = unique(info, 'left')
  await makeUser(baseURL!, ada, { displayName: 'Ada Obi' })
  const a = await api(baseURL!, ada, password)
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const day = new Date(Date.now() + 7 * 86_400_000).toISOString().slice(0, 10)
  const ev = await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Weekly planning', start: `${day}T10:00:00`, end: `${day}T11:00:00`, timeZone: 'UTC', talkMeeting: 'new' })
  await a.call('PUT', `/talk/meet/${ev.talkMeeting}/door`, { open: true })
  const meeting = `/meet/${ev.talkMeeting}`
  const { defaultBrowserType: _, ...opts } = info.project.use as Record<string, unknown> & { defaultBrowserType?: string }
  const other = await browser.newContext({ ...opts, baseURL, permissions: ['camera', 'microphone'] })
  const guest = await other.newPage()
  await page.context().grantPermissions(['camera', 'microphone'])
  const policies = [watchPolicy(page), watchPolicy(guest)]
  const call = (p: Page) => p.getByRole('dialog', { name: 'Call: Weekly planning' })
  const connected = (p: Page) => expect(call(p).getByRole('button', { name: 'Raise hand' })).toBeEnabled({ timeout: 30_000 })
  const enter = async (p: Page) => {
    await p.getByRole('button', { name: /^(Start|Join)$/ }).click()
    await connected(p)
  }
  await signIn(page, ada, password)
  await signedIn(page)
  await page.goto(meeting)
  await enter(page)
  await guest.goto(meeting)
  await guest.getByLabel('Your name').fill('Gail Guest')
  await guest.getByRole('button', { name: 'Continue' }).click()
  await enter(guest)

  // A reload goes back into the call.
  await page.reload()
  await connected(page)
  await expect(page).toHaveURL(new RegExp(meeting + '$'))

  await guest.bringToFront()
  await call(guest).getByRole('button', { name: 'Leave' }).click()
  await expect(left(guest)).toBeVisible()
  await expect(call(guest)).toHaveCount(0)
  await shotThemes(guest, info, 'ml3-talk-visitor-left')
  await guest.getByRole('button', { name: 'Join again' }).click()
  await enter(guest)

  await call(page).getByRole('button', { name: 'Leave' }).click()
  await expect(page).toHaveURL(/\/meetings$/)

  // The host ends the call for everyone.
  await page.goto(meeting)
  await enter(page)
  await call(page).getByRole('button', { name: 'End for everyone' }).click({ timeout: 20_000 })
  await expect(page).toHaveURL(/\/meetings$/, { timeout: 15_000 })
  await expect(guest.getByRole('status').filter({ hasText: 'The call has ended' })).toBeVisible({ timeout: 15_000 })
  await shotThemes(guest, info, 'ml4-talk-call-ended')

  // A connection that does not come back is not leaving: Join is there.
  await page.goto(meeting)
  await enter(page)
  await page.route(`**/api/v1/talk${meeting}/call`, (route) => route.abort())
  await page.evaluate(() => (globalThis as unknown as { hearthCall: { simulateScenario(s: string): Promise<void> } }).hearthCall.simulateScenario('server-leave'))
  await expect(call(page).getByRole('status').filter({ hasText: 'Reconnecting' })).toBeVisible()
  await expect(call(page)).toHaveCount(0, { timeout: 120_000 })
  await expect(page.getByRole('button', { name: /^(Start|Join)$/ })).toBeVisible()
  await expect(page).toHaveURL(new RegExp(meeting + '$'))
  await other.close()
  await a.dispose()
  expect(policies.flat()).toEqual([])
})
