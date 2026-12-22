// Real member, event editor and calendar. Replace the owner's connections
// and the final provider write so no external account or invitation is used.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, expectInside, isPhone, makeUser, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

test.use({ timezoneId: 'Europe/Berlin', locale: 'en-GB' })

const root = '/api/v1/meeting-connections'
const original = 'A'.repeat(43)
const replacement = 'B'.repeat(42) + 'A'
const server = 'a'.repeat(64)
const jitsiServer = 'c'.repeat(64)
const email = 'long-meeting-owner-' + 'e'.repeat(42) + '@events.example.test'

async function setup(page: Page, base: string, info: TestInfo) {
  const policy = watchPolicy(page)
  const who = unique(info, 'cc')
  const member = await makeUser(base, who, { email: who + '@hearth.test' })
  const owner = await api(base, who, password)
  await owner.call('PUT', '/me/timezone', { timeZone: 'Europe/Berlin' })
  const cal = (await owner.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  await signIn(page, who, password)
  await signedIn(page)
  const day = new Date(Date.now() + 7 * 86_400_000).toISOString().slice(0, 10)
  const path = `/calendar/${isPhone(info) ? 'day' : 'week'}/${day}`
  return { owner, member, cal, day, path, policy }
}

test('calendar checks accounts only when editing, blocks repeats and requires a fresh selection after replacement', async ({ page, baseURL }, info) => {
  const { owner, cal, path, policy } = await setup(page, baseURL!, info)
  await owner.dispose()
  let release!: () => void
  const gate = new Promise<void>((resolve) => { release = resolve })
  let gets = 0
  let id = original
  let offline = false
  await page.route('**' + root, async (route) => {
    gets++
    await gate
    if (offline) return route.fulfill({ status: 503, json: { message: 'Hidden response details' } })
    await route.fulfill({ json: {
      scheduling: true, bigbluebutton: true, bigbluebuttonConnectionId: server, jitsi: true, jitsiConnectionId: jitsiServer,
      available: ['google_meet', 'zoom', 'teams', 'webex'], connections: [
        { provider: 'google_meet', id, status: 'ready', email },
        { provider: 'zoom', id: replacement, status: 'refreshing' },
      ],
    } })
  })
  const writes: unknown[] = []
  await page.route(`**/api/v1/pim/calendars/${cal}/events`, (route) => {
    if (route.request().method() !== 'POST') return route.continue()
    const body = route.request().postDataJSON()
    writes.push(body)
    return route.fulfill({ status: 201, json: { ...body, uri: 'meeting.ics' } })
  })
  await page.goto(path)
  const create = page.getByRole('main').getByRole('button', { name: 'New event' })
  await expect(create).toBeVisible()
  expect(gets).toBe(0)
  await create.click()
  const editor = page.getByRole('dialog', { name: 'New event' })
  const save = editor.getByRole('button', { name: 'Save', exact: true }).first()
  try {
    await expect(editor.getByText('Checking meeting services…')).toBeVisible()
    await editor.getByLabel('Title').fill('Review')
    await expect(save).toBeEnabled()
  } finally { release() }
  const select = editor.getByLabel('Video meeting', { exact: true })
  const repeat = editor.getByLabel('Repeat', { exact: true })
  const refresh = editor.getByRole('button', { name: 'Refresh services' })
  await expect(select.locator('option').filter({ hasText: 'Zoom (pending)' })).toBeDisabled()
  await expect(select.locator('option').filter({ hasText: 'Microsoft Teams' })).toBeDisabled()
  await expect(select.locator('option').filter({ hasText: 'Webex (connect account)' })).toBeDisabled()
  await expect(editor.getByRole('link', { name: 'Meeting accounts' })).toHaveAttribute('href', '/settings/meetings')
  await select.selectOption({ label: 'Google Meet' })
  await expect(select).toHaveValue('new:google_meet:' + original)
  await expect(editor.getByText(email)).toBeVisible()
  await expectInside(editor)
  await shotThemes(page, info, 'conference-calendar')
  await repeat.selectOption('FREQ=DAILY')
  await expect(editor.getByRole('alert')).toContainText('Google Meet requires a single event')
  await expect(save).toBeDisabled()
  await editor.locator('form.ed').evaluate((f) => (f as HTMLFormElement).requestSubmit())
  await repeat.selectOption('none')
  await expect(select).toHaveValue('new:google_meet:' + original)
  offline = true
  await refresh.click()
  await expect(editor.getByText('Could not check meeting services.')).toBeVisible()
  await expect(editor).not.toContainText('Hidden response details')
  await expect(save).toBeDisabled()
  offline = false
  id = replacement
  await refresh.click()
  await expect(select.locator('option').filter({ hasText: /^Google Meet$/ })).toBeEnabled()
  await expect(select).toHaveValue('new:google_meet:' + original)
  await expect(save).toBeDisabled()
  expect(writes).toEqual([])
  await select.selectOption({ label: 'Google Meet' })
  await expect(save).toBeEnabled()
  await save.click()
  await expect(editor).toBeHidden()
  expect(writes).toMatchObject([{ title: 'Review', talkMeeting: 'new:google_meet:' + replacement, rrule: '' }])

  await create.click()
  await editor.getByLabel('Title').fill('Class')
  await select.selectOption({ label: 'BigBlueButton' })
  await save.click()
  await expect(editor).toBeHidden()
  expect(writes[1]).toMatchObject({ title: 'Class', talkMeeting: 'new:bigbluebutton:' + server })

  // Jitsi Meet: the organisation's server too, pinned the same way.
  await create.click()
  await editor.getByLabel('Title').fill('Seminar')
  await select.selectOption({ label: 'Jitsi Meet' })
  await save.click()
  await expect(editor).toBeHidden()
  expect(writes[2]).toMatchObject({ title: 'Seminar', talkMeeting: 'new:jitsi:' + jitsiServer })
  expect(policy).toEqual([])
})

test('changing to a shared calendar and a refused connection keep the choice without a plain event', async ({ page, baseURL }, info) => {
  const { owner, member, cal, day, path, policy } = await setup(page, baseURL!, info)
  await owner.dispose()
  const other = unique(info, 'share')
  await makeUser(baseURL!, other)
  const colleague = await api(baseURL!, other, password)
  const shared = (await colleague.call('POST', '/pim/collections', { kind: 'calendar', name: 'Team events', components: ['VEVENT'] })).id
  await colleague.call('POST', `/pim/collections/${shared}/shares`, { type: 'user', withId: member.id, writable: true })
  await colleague.dispose()
  let id = original
  await page.route('**' + root, (route) => route.fulfill({ json: {
    scheduling: true, available: ['zoom'], connections: [{ provider: 'zoom', id, status: 'ready' }],
  } }))
  const writes: string[] = []
  await page.route((url) => /^\/api\/v1\/pim\/calendars\/\d+\/events$/.test(url.pathname), (route) => {
    const r = route.request()
    if (r.method() !== 'POST') return route.continue()
    writes.push(r.postDataJSON().talkMeeting)
    if (writes.length === 1) {
      id = replacement
      return route.fulfill({ status: 409, json: { code: 'conference_unavailable', message: 'Hidden reply' } })
    }
    return route.fulfill({ status: 201, json: { ...r.postDataJSON(), uri: 'review.ics' } })
  })
  await page.goto(path)
  await page.getByRole('main').getByRole('button', { name: 'New event' }).click()
  const editor = page.getByRole('dialog', { name: 'New event' })
  const calendar = editor.getByLabel('Calendar', { exact: true })
  const select = editor.getByLabel('Video meeting', { exact: true })
  const save = editor.getByRole('button', { name: 'Save', exact: true }).first()
  await editor.getByLabel('Title').fill('Review')
  const allDay = editor.getByRole('checkbox', { name: 'All day' })
  if (await allDay.isChecked()) await allDay.uncheck()
  await editor.getByLabel('Starts', { exact: true }).fill(day)
  await editor.getByLabel('Start time', { exact: true }).fill('11:00')
  await editor.getByLabel('Ends', { exact: true }).fill(day)
  await editor.getByLabel('End time', { exact: true }).fill('11:00')
  await select.selectOption({ label: 'Zoom' })
  await calendar.selectOption(String(shared))
  await expect(select).toHaveValue('new:zoom:' + original)
  await expect(editor.getByRole('alert')).toContainText('a calendar you own')
  await expect(save).toBeDisabled()
  await editor.locator('form.ed').evaluate((f) => (f as HTMLFormElement).requestSubmit())
  await calendar.selectOption(String(cal))
  await save.click()
  await expect(editor.getByRole('alert')).toContainText('after the start')
  expect(writes).toEqual([])
  await editor.getByLabel('End time', { exact: true }).fill('11:30')
  await save.click()
  await expect(editor.getByRole('alert')).toContainText('Check your selection')
  await expect(select.locator('option:checked')).toHaveText('Zoom (unavailable)')
  await expect(save).toBeDisabled()
  await expect(editor.getByLabel('Title')).toHaveValue('Review')
  await select.selectOption({ label: 'Zoom' })
  await save.click()
  await expect(editor).toBeHidden()
  expect(writes).toEqual(['new:zoom:' + original, 'new:zoom:' + replacement])
  expect(policy).toEqual([])
})

test('an existing event can lose its meeting without contacting the account or the provider', async ({ page, baseURL }, info) => {
  const { owner, cal, day, path, policy } = await setup(page, baseURL!, info)
  const ev = await owner.call('POST', `/pim/calendars/${cal}/events`, {
    title: 'Saved review', start: day + 'T10:00:00', end: day + 'T11:00:00', timeZone: 'Europe/Berlin',
  })
  await owner.dispose()
  const token = 'abcdefghijklmnopqrstuv'
  const unexpected: string[] = []
  page.on('request', (r) => {
    const p = new URL(r.url()).pathname
    // The organiser's own recordings list (Editor's MeetingRecordings)
    // reads Hearth only, never the account or the provider.
    if (p === root || p.startsWith('/api/v1/talk/meet/') && !p.endsWith('/recordings')) unexpected.push(r.method())
  })
  const writes: string[] = []
  await page.route((url) => url.pathname === `/api/v1/pim/calendars/${cal}/events/${encodeURIComponent(ev.uri)}`, async (route) => {
    if (route.request().method() === 'GET') {
      const response = await route.fetch()
      return route.fulfill({ response, json: { ...await response.json(), talkMeeting: token } })
    }
    const { event } = route.request().postDataJSON()
    writes.push(event.talkMeeting)
    return route.fulfill({ json: event })
  })
  await page.goto(path)
  await page.getByRole('button', { name: /^Saved review,/ }).click()
  const editor = page.getByRole('dialog', { name: 'Edit event' })
  await expect(editor.getByRole('link', { name: 'Join' })).toHaveAttribute('href', '/meet/' + token)
  await editor.getByRole('switch', { name: 'Keep meeting link' }).click()
  await editor.getByRole('button', { name: 'Save', exact: true }).first().click()
  await expect(editor).toBeHidden()
  expect(writes).toEqual([''])
  expect(unexpected).toEqual([])
  expect(policy).toEqual([])
})
