// Exercise the Calendar editor against the provider choices published at
// boot. The test server needs no external meeting service for this spec.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

test.use({ timezoneId: 'Europe/Berlin', locale: 'en-GB' })

async function calendar(page: Page, info: TestInfo, baseURL: string, services: { talkMeetings?: boolean; plugNmeet?: boolean }) {
  const policy = watchPolicy(page)
  const who = unique(info, 'pc')
  const member = await makeUser(baseURL, who, { email: `${who}@hearth.test` })
  const owner = await api(baseURL, who, password)
  await owner.call('PUT', '/me/timezone', { timeZone: 'Europe/Berlin' })
  const cal = (await owner.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  await signIn(page, who, password)
  await signedIn(page)
  const day = new Date(Date.now() + 7 * 86_400_000).toISOString().slice(0, 10)
  const path = `/calendar/${isPhone(info) ? 'day' : 'week'}/${day}`
  // Keep the actual signed-in user and calendar. Change only the two
  // capabilities, including their absence when a service is off.
  await page.route((url) => url.pathname === path, async (route) => {
    const response = await route.fetch()
    const html = await response.text()
    const body = html.replace(/(<script id="boot"[^>]*>)([^<]*)(<\/script>)/, (_, start, raw, end) => {
      const boot = { ...JSON.parse(raw), talkMeetings: services.talkMeetings, plugNmeet: services.plugNmeet }
      return start + JSON.stringify(boot).replace(/</g, '\\u003c') + end
    })
    await route.fulfill({ response, body })
  })
  return { owner, member, cal, day, path, policy }
}

test('Calendar keeps the plugNmeet choice when Repeat changes and submits only a single event', async ({ page, baseURL }, info) => {
  const { owner, path, policy } = await calendar(page, info, baseURL!, { talkMeetings: true, plugNmeet: true })
  await owner.dispose()
  const writes: unknown[] = []
  await page.route((url) => /^\/api\/v1\/pim\/calendars\/\d+\/events$/.test(url.pathname), (route) => {
    const r = route.request()
    if (r.method() !== 'POST') return route.continue()
    writes.push(r.postDataJSON())
    return route.fulfill({ status: 201, json: { ...r.postDataJSON(), uri: 'review.ics' } })
  })
  await page.goto(path)
  await page.getByRole('main').getByRole('button', { name: 'New event' }).click()
  const editor = page.getByRole('dialog', { name: 'New event' })
  await editor.getByLabel('Title').fill('Review')
  const meeting = editor.getByLabel('Video meeting', { exact: true })
  const plug = meeting.locator('option[value="new-plugnmeet"]')
  const repeat = editor.getByLabel('Repeat', { exact: true })
  const save = editor.getByRole('button', { name: 'Save', exact: true }).first()
  // One list for every service, plugNmeet among them.
  await expect(meeting).toHaveValue('')
  await expect(meeting.locator('option')).toHaveText(['None', 'Hearth Talk', 'plugNmeet'])
  await meeting.selectOption({ label: 'plugNmeet' })
  await expect(meeting).toHaveValue('new-plugnmeet')
  await shotThemes(page, info, 'calendar-plugnmeet-editor')

  await repeat.selectOption('FREQ=DAILY')
  await expect(meeting).toHaveValue('new-plugnmeet')
  await expect(editor.getByRole('alert')).toContainText('plugNmeet requires a single event')
  await shot(page, info, 'calendar-plugnmeet-repeat')
  await expect(save).toBeDisabled()
  await editor.locator('form.ed').evaluate((f) => (f as HTMLFormElement).requestSubmit())
  await expect(editor).toBeVisible()
  await meeting.selectOption('')
  await expect(plug).toBeDisabled()
  await expect(repeat).toHaveValue('FREQ=DAILY')
  await expect(save).toBeEnabled()
  await expect(meeting.locator('option[value="new"]')).toBeEnabled()

  await repeat.selectOption('none')
  await meeting.selectOption('new-plugnmeet')
  await repeat.selectOption('custom')
  await expect(save).toBeDisabled()
  await repeat.selectOption('none')
  await expect(meeting).toHaveValue('new-plugnmeet')
  await expect(editor.getByRole('alert')).toHaveCount(0)
  expect(writes).toEqual([])
  await save.click()
  await expect(editor).toBeHidden()
  expect(writes).toMatchObject([{ title: 'Review', talkMeeting: 'new-plugnmeet', rrule: '' }])
  expect(policy).toEqual([])
})

test('Calendar requires a calendar you own and a positive duration for a new plugNmeet meeting', async ({ page, baseURL }, info) => {
  const { owner, member, cal, day, path, policy } = await calendar(page, info, baseURL!, { talkMeetings: true, plugNmeet: true })
  await owner.dispose()
  const other = unique(info, 'team')
  await makeUser(baseURL!, other)
  const colleague = await api(baseURL!, other, password)
  const shared = (await colleague.call('POST', '/pim/collections', { kind: 'calendar', name: 'Team events', components: ['VEVENT'] })).id
  await colleague.call('POST', `/pim/calendars/${shared}/events`, {
    title: 'Shared review', start: `${day}T09:00:00`, end: `${day}T09:30:00`, timeZone: 'Europe/Berlin',
  })
  await colleague.call('POST', `/pim/collections/${shared}/shares`, { type: 'user', withId: member.id, writable: true })
  await colleague.dispose()

  const writes: unknown[] = []
  await page.route((url) => /^\/api\/v1\/pim\/calendars\/\d+\/events$/.test(url.pathname), (route) => {
    const r = route.request()
    if (r.method() !== 'POST') return route.continue()
    writes.push({ path: new URL(r.url()).pathname, event: r.postDataJSON() })
    return route.fulfill({ status: 201, json: { ...r.postDataJSON(), uri: 'review.ics' } })
  })
  await page.goto(path)
  await page.getByRole('main').getByRole('button', { name: 'New event' }).click()
  const editor = page.getByRole('dialog', { name: 'New event' })
  const target = editor.getByLabel('Calendar', { exact: true })
  const meeting = editor.getByLabel('Video meeting', { exact: true })
  const plug = meeting.locator('option[value="new-plugnmeet"]')
  const save = editor.getByRole('button', { name: 'Save', exact: true }).first()
  await editor.getByLabel('Title').fill('Review')
  await target.selectOption(String(cal))
  await meeting.selectOption('new-plugnmeet')
  await target.selectOption(String(shared))
  await expect(meeting).toHaveValue('new-plugnmeet')
  await expect(editor.getByRole('alert')).toContainText('a calendar you own')
  await expect(save).toBeDisabled()
  await editor.locator('form.ed').evaluate((f) => (f as HTMLFormElement).requestSubmit())
  await meeting.selectOption('')
  await expect(plug).toBeDisabled()
  await expect(meeting.locator('option[value="new"]')).toBeEnabled()
  await expect(save).toBeEnabled()

  await target.selectOption(String(cal))
  await meeting.selectOption('new-plugnmeet')
  await editor.getByRole('checkbox', { name: 'All day' }).uncheck()
  await editor.getByLabel('Starts', { exact: true }).fill(day)
  await editor.getByLabel('Start time', { exact: true }).fill('11:00')
  await editor.getByLabel('Ends', { exact: true }).fill(day)
  const end = editor.getByLabel('End time', { exact: true })
  await end.fill('11:00')
  await save.click()
  await expect(editor.getByRole('alert')).toContainText('after the start')
  await expect(meeting).toHaveValue('new-plugnmeet')
  expect(writes).toEqual([])
  await end.fill('11:30')
  await expect(editor.getByRole('alert')).toHaveCount(0)
  await save.click()
  await expect(editor).toBeHidden()
  expect(writes).toMatchObject([{
    path: `/api/v1/pim/calendars/${cal}/events`,
    event: { title: 'Review', talkMeeting: 'new-plugnmeet', start: `${day}T11:00:00`, end: `${day}T11:30:00` },
  }])

  // Changing the destination does not make the original calendar ours.
  await page.getByRole('button', { name: /^Shared review,/ }).click()
  const edit = page.getByRole('dialog', { name: 'Edit event' })
  const add = edit.getByLabel('Video meeting', { exact: true }).locator('option[value="new-plugnmeet"]')
  await expect(add).toBeDisabled()
  await edit.getByLabel('Calendar', { exact: true }).selectOption(String(cal))
  await expect(add).toBeDisabled()
  expect(policy).toEqual([])
})

test('Calendar keeps Join, the exact saved token and removal when both services are off', async ({ page, baseURL }, info) => {
  const { owner, cal, day, path, policy } = await calendar(page, info, baseURL!, {})
  const title = 'Saved meeting'
  const ev = await owner.call('POST', `/pim/calendars/${cal}/events`, {
    title, start: `${day}T10:00:00`, end: `${day}T11:00:00`, timeZone: 'Europe/Berlin',
  })
  await owner.dispose()
  const token = 'abcdefghijklmnopqrstuv'
  const writes: string[] = []
  const meetingCalls: string[] = []
  page.on('request', (r) => { if (new URL(r.url()).pathname.includes('/talk/meet/')) meetingCalls.push(r.method()) })
  const eventPath = `/api/v1/pim/calendars/${cal}/events/${encodeURIComponent(ev.uri)}`
  await page.route((url) => url.pathname === eventPath, async (route) => {
    if (route.request().method() === 'GET') {
      const response = await route.fetch()
      return route.fulfill({ response, json: { ...await response.json(), talkMeeting: token } })
    }
    const { event } = route.request().postDataJSON()
    writes.push(event.talkMeeting)
    if (event.rrule && event.talkMeeting) {
      return route.fulfill({ status: 422, json: { code: 'plugnmeet_series', message: 'Remove the plugNmeet meeting before repeating this event' } })
    }
    if (event.start === event.end && event.talkMeeting) {
      return route.fulfill({ status: 422, json: { code: 'meeting_duration', message: 'Choose an end after the meeting starts' } })
    }
    return route.fulfill({ json: event })
  })
  await page.goto(path)
  await page.getByRole('main').getByRole('button', { name: 'New event' }).click()
  const fresh = page.getByRole('dialog', { name: 'New event' })
  await expect(fresh.getByLabel('Title')).toBeVisible()
  await expect(fresh.getByRole('switch', { name: /Add .* meeting/ })).toHaveCount(0)
  await expect(fresh.getByLabel('Video meeting', { exact: true })).toHaveCount(0)
  await page.keyboard.press('Escape')
  await expect(fresh).toBeHidden()

  const open = page.getByRole('button', { name: /^Saved meeting,/ })
  const editor = page.getByRole('dialog', { name: 'Edit event' })
  const save = editor.getByRole('button', { name: 'Save', exact: true }).first()
  const keep = editor.getByRole('switch', { name: 'Keep meeting link' })
  const join = editor.getByRole('link', { name: 'Join' })
  await open.click()
  await expect(join).toHaveAttribute('href', '/meet/' + token)
  await expect(keep).toHaveAttribute('aria-checked', 'true')
  // The token itself carries no provider information. A server refusal
  // leaves the user's changes and the existing meeting in the form.
  await editor.getByLabel('Repeat', { exact: true }).selectOption('FREQ=DAILY')
  await save.click()
  await expect(editor.getByRole('alert')).toContainText('Remove the plugNmeet meeting')
  await expect(join).toHaveAttribute('href', '/meet/' + token)
  await editor.getByLabel('Repeat', { exact: true }).selectOption('none')
  const end = editor.getByLabel('End time', { exact: true })
  await end.fill('10:00')
  await save.click()
  await expect(editor.getByRole('alert')).toContainText('Choose an end after the meeting starts')
  await expect(join).toHaveAttribute('href', '/meet/' + token)
  await end.fill('11:00')
  await expect(editor.getByRole('alert')).toHaveCount(0)
  await keep.click()
  await expect(join).toBeHidden()
  await expect(editor.getByText('Saving removes the meeting link from this event.')).toBeVisible()
  await keep.click()
  await expect(join).toHaveAttribute('href', '/meet/' + token)
  await save.click()
  await expect(editor).toBeHidden()
  await open.click()
  await keep.click()
  await save.click()
  await expect(editor).toBeHidden()
  expect(writes).toEqual([token, token, token, ''])
  expect(meetingCalls).toEqual([])
  expect(policy).toEqual([])
})
