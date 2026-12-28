// A meeting held by another service, walked through from both sides at
// once: the organiser on Hearth's page with the meeting in a second tab,
// the visitor in one tab from the link to the meeting.
//
// plugNmeet: Hearth's own server keeps the meeting, the lobby, the door and
// the notification; only the service's address is a stand-in, handed out
// when Hearth let the person through (its answer then is that the made-up
// provider cannot be reached). Zoom: needs a connected account, so the
// meeting is a stand-in for the server too (standIn).
import { expect, test, type Browser, type BrowserContext, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

const host = 'Ada Organiser'
const visitor = 'Gail Guest'
const client = '<!doctype html><title>Conference</title><link rel="icon" href="data:,"><p>Meeting client</p>'

async function service(context: BrowserContext) {
  await context.route(/^https:\/\/meeting\.invalid\//, (route) => route.fulfill({ contentType: 'text/html', body: client }))
}

// admitted answers a join with the service's address once Hearth itself
// refuses neither the person nor the meeting.
async function admitted(context: BrowserContext) {
  await context.route(/\/api\/v1\/talk\/meet\/[\w-]+\/plugnmeet$/, async (route) => {
    const response = await route.fetch()
    if ([401, 403, 409, 410].includes(response.status())) return route.fulfill({ response })
    return route.fulfill({ json: { url: 'https://meeting.invalid/join?ticket=one-use' } })
  })
}

// standIn is a Zoom meeting's server for both browsers.
function standIn() {
  const token = 'abcdefghijklmnopqrstuv'
  const at = '/api/v1/talk/meet/' + token
  const s = { door: false, ended: false, lobby: 'ask', seen: 0 }
  const view = (organising: boolean, named: boolean) => ({
    title: 'Review', startsAt: '2027-01-05T10:00:00Z', organiser: host, provider: 'zoom', providerState: 'ready', calls: true,
    me: organising ? host : named ? visitor : '', admits: organising, organising, untilSet: false, door: s.door, ended: s.ended,
    lobby: organising || s.door ? '' : s.lobby,
    waiting: organising && s.lobby === 'waiting' && Date.now() - s.seen < 20_000 ? [{ who: -7, name: visitor, since: new Date().toISOString() }] : [],
  })
  const serve = (context: BrowserContext, organising: boolean) => context.route((u) => u.pathname.startsWith(at), (route) => {
    const r = route.request()
    const named = organising || !!r.headers()['x-talk-guest']
    const now = () => route.fulfill({ json: view(organising, named) })
    const action = new URL(r.url()).pathname.slice(at.length)
    if (!action) return now()
    if (action === '/guest') return route.fulfill({ json: { token: 'test-visitor' } })
    if (action === '/end') { s.ended = true; return route.fulfill({ status: 204 }) }
    if (action === '/door') { s.door = r.postDataJSON().open; if (s.door) s.lobby = 'admitted'; return now() }
    if (action === '/lobby') { s.lobby = r.postDataJSON().admit ? 'admitted' : 'refused'; return now() }
    if (action === '/stop-waiting') { s.seen = 0; return route.fulfill({ status: 204 }) }
    if (s.ended) return route.fulfill({ status: 410, json: { code: 'talk_meeting_ended' } })
    if (!organising && !s.door && s.lobby !== 'admitted') {
      if (s.lobby === 'refused') return route.fulfill({ status: 403, json: { code: 'talk_meeting_turned_away' } })
      s.lobby = 'waiting'
      s.seen = Date.now()
      return route.fulfill({ status: 409, json: { code: 'talk_meeting_lobby' } })
    }
    return route.fulfill({ json: { url: 'https://meeting.invalid/join' } })
  })
  return { link: '/join/' + token, serve }
}

type Way = 'plugnmeet' | 'zoom'

// sides opens a new meeting's page as the organiser and as a visitor in a
// browser of their own.
async function sides(way: Way, page: Page, browser: Browser, baseURL: string, info: TestInfo) {
  const { defaultBrowserType: _, ...opts } = info.project.use as Record<string, unknown> & { defaultBrowserType?: string }
  const other = await browser.newContext({ ...opts, baseURL })
  const guest = await other.newPage()
  const policies = [watchPolicy(page), watchPolicy(guest)]
  let link: string
  await service(page.context())
  await service(other)
  if (way === 'zoom') {
    const meeting = standIn()
    link = meeting.link
    await meeting.serve(page.context(), true)
    await meeting.serve(other, false)
  } else {
    const ada = unique(info, 'ada')
    await makeUser(baseURL, ada, { displayName: host, email: `${ada}@example.org` })
    const a = await api(baseURL, ada, password)
    const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
    const day = new Date(Date.now() + 7 * 86_400_000).toISOString().slice(0, 10)
    const made = await a.call('POST', `/pim/calendars/${cal}/events`, {
      title: 'Review', start: `${day}T10:00:00`, end: `${day}T11:00:00`, timeZone: 'Europe/Berlin', talkMeeting: 'new-plugnmeet',
    })
    const ev = await a.call('GET', `/pim/calendars/${cal}/events/${encodeURIComponent(made.uri)}`)
    // Not an address the Talk apps open: they cannot join it.
    link = `/join/${ev.talkMeeting}`
    expect(ev.url).toBe(baseURL + link)
    await a.dispose()
    await admitted(page.context())
    await admitted(other)
    await signIn(page, ada, password)
    await signedIn(page)
  }
  await guest.goto(link)
  await guest.getByLabel('Your name').fill(visitor)
  await guest.getByRole('button', { name: 'Continue' }).click()
  await expect(guest.getByText(`Joining as ${visitor}`)).toBeVisible()
  const wait = async () => {
    await guest.getByRole('button', { name: 'Join', exact: true }).click()
    await expect(guest.getByText('Waiting for someone to let you in')).toBeVisible()
  }
  // The last step to a service with an app of its own is the person's on
  // a phone: a link the phone can hand to the app.
  const arrive = async () => {
    if (way === 'zoom' && isPhone(info)) await guest.getByRole('link', { name: 'Open in Zoom' }).click({ timeout: 20_000 })
    await expect(guest.getByText('Meeting client')).toBeVisible({ timeout: 20_000 })
    expect(other.pages()).toHaveLength(1)
  }
  const close = async () => {
    await other.close()
    expect(policies.flat()).toEqual([])
  }
  return { guest, link, wait, arrive, close }
}

for (const way of ['plugnmeet', 'zoom'] as const) {
  const name = way === 'zoom' ? 'Zoom' : 'plugNmeet'

  test(`${name}: the organiser starts, hears of a visitor and lets them in`, async ({ page, browser, baseURL }, info) => {
    test.setTimeout(120_000)
    const { guest, link, wait, arrive, close } = await sides(way, page, browser, baseURL!, info)
    await shotThemes(guest, info, `flow-${way}-1-visitor`)
    await page.goto(link)
    const door = page.getByRole('switch', { name: 'Let people in directly' })
    await expect(door).not.toBeChecked()
    await shotThemes(page, info, `flow-${way}-2-organiser`)
    // The organiser's meeting is a second tab; Hearth's page stays.
    const opened = page.context().waitForEvent('page')
    if (way === 'zoom' && isPhone(info)) await page.getByRole('link', { name: 'Open in Zoom' }).click()
    else await page.getByRole('button', { name: 'Start', exact: true }).click()
    const tab = await opened
    await expect(tab.getByText('Meeting client')).toBeVisible()
    await expect(page.getByText('You let people in here: keep this page open.')).toBeVisible()
    await shotThemes(page, info, `flow-${way}-3-organiser-started`)
    await wait()
    await shotThemes(guest, info, `flow-${way}-4-visitor-waiting`)
    // Behind the meeting's tab, the page's title says who is there.
    await tab.bringToFront()
    await expect(page).toHaveTitle(`${visitor} (guest) is waiting - Review - Hearth Suite`, { timeout: 15_000 })
    await page.bringToFront()
    const letIn = page.getByRole('button', { name: `Let ${visitor} in` })
    await expect(letIn).toHaveText(`Let ${visitor} in`)
    await shotThemes(page, info, `flow-${way}-5-organiser-let-in`)
    // First on the page, in sight without scrolling, and the biggest button.
    const box = (await letIn.boundingBox())!
    expect(box.y + box.height).toBeLessThan(page.viewportSize()!.height)
    for (const b of await page.getByRole('main').getByRole('button').all()) {
      if (await b.textContent() === `Let ${visitor} in`) continue
      const o = (await b.boundingBox())!
      expect(o.y).toBeGreaterThanOrEqual(box.y - 1)
      if (o.y < box.y + box.height) expect(o.width).toBeLessThan(box.width)
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0)
    await letIn.click()
    await expect(letIn).toHaveCount(0)
    await expect(page).toHaveTitle('Review - Hearth Suite')
    await arrive()
    // Back is the meeting's page; joining again asks nobody.
    await guest.goBack()
    const again = way === 'zoom' && isPhone(info) ? guest.getByRole('link', { name: 'Open in Zoom' }) : guest.getByRole('button', { name: 'Join', exact: true })
    await expect(again).toBeVisible()
    await shotThemes(guest, info, `flow-${way}-6-visitor-back`)
    await again.click()
    await expect(guest.getByText('Meeting client')).toBeVisible()
    await tab.close()
    await close()
  })

  test(`${name}: an early visitor waits through a reload, and is let in or turned away`, async ({ page, browser, baseURL }, info) => {
    test.setTimeout(120_000)
    const { guest, link, wait, close } = await sides(way, page, browser, baseURL!, info)
    // Before the organiser is there. Cancel ends the wait, a reload does not.
    await wait()
    await guest.getByRole('button', { name: 'Cancel' }).click()
    await guest.reload()
    await expect(guest.getByRole('button', { name: 'Join', exact: true })).toBeEnabled()
    await wait()
    await guest.reload()
    await expect(guest.getByText('Waiting for someone to let you in')).toBeVisible()
    await page.goto(link)
    await page.getByRole('button', { name: `Turn ${visitor} away` }).click({ timeout: 20_000 })
    await expect(guest.getByText('You were not let into this meeting')).toBeVisible({ timeout: 15_000 })
    await expect(guest.getByRole('button', { name: 'Join', exact: true })).toHaveCount(0)
    await shotThemes(guest, info, `flow-${way}-7-visitor-turned-away`)
    await close()
  })

  test(`${name}: the door is opened while a visitor waits`, async ({ page, browser, baseURL }, info) => {
    test.setTimeout(120_000)
    const { guest, link, wait, arrive, close } = await sides(way, page, browser, baseURL!, info)
    await wait()
    await page.goto(link)
    await expect(page.getByRole('button', { name: `Let ${visitor} in` })).toBeVisible({ timeout: 20_000 })
    await page.getByRole('switch', { name: 'Let people in directly' }).click()
    await expect(page.getByRole('button', { name: `Let ${visitor} in` })).toHaveCount(0)
    await arrive()
    await close()
  })

  test(`${name}: the meeting is ended while a visitor waits`, async ({ page, browser, baseURL }, info) => {
    const { guest, link, wait, close } = await sides(way, page, browser, baseURL!, info)
    await wait()
    await page.goto(link)
    await page.getByRole('button', { name: 'End meeting' }).click()
    await page.getByRole('button', { name: 'End for everyone' }).click()
    await expect(guest.getByText('This meeting has ended')).toBeVisible({ timeout: 15_000 })
    await expect(guest.getByRole('alert')).toHaveCount(0)
    await expect(guest.getByText('Waiting for someone')).toHaveCount(0)
    await shotThemes(guest, info, `flow-${way}-8-visitor-ended`)
    await close()
  })
}

test('the bell’s notification opens the meeting with whoever waits on top', async ({ page, browser, baseURL }, info) => {
  const { guest, wait, arrive, close } = await sides('plugnmeet', page, browser, baseURL!, info)
  await page.goto('/')
  await wait()
  await page.getByRole('button', { name: /^Notifications/ }).click()
  await page.getByRole('dialog', { name: 'Notifications' }).getByRole('link', { name: `${visitor} (guest) is waiting to join Review` }).click()
  const letIn = page.getByRole('button', { name: `Let ${visitor} in` })
  await expect(letIn).toBeInViewport()
  await shotThemes(page, info, 'flow-notification')
  await letIn.click()
  await arrive()
  await expect(guest).toHaveURL(/meeting\.invalid/)
  await close()
})
