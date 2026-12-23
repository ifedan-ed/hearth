// Recording a plugNmeet meeting, in the browser: the booking type's
// "Allow recording" only where the server has a recorder, the organiser's
// switch and recordings on the meeting page, and the notice everyone sees.
// The provider and its recorder are stood in for; Go tests cover the
// download into Files (TestPlugNmeetRecording).
import { expect, test } from '@playwright/test'
import { way } from './booking'
import { makeUser, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

const token = 'abcdefghijklmnopqrstuv'
const meeting = `/join/${token}`
const api = '/api/v1/talk/meet/' + token
const view = {
  title: 'Review', startsAt: '2027-01-05T10:00:00Z', organiser: 'Alex', me: 'Alex', provider: 'plugnmeet',
  calls: true, door: false, ended: false, admits: false, organising: true, untilSet: false, recorder: true,
}

test('a booking type allows recording only on a server with a recorder', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const owner = unique(info, 'rec')
  await makeUser(baseURL!, owner, { email: `${owner}@hearth.test` })
  await signIn(page, owner, password)
  await signedIn(page)
  let recorder = true
  let saved: Record<string, unknown> | undefined
  await page.route((u) => u.pathname.startsWith('/api/v1/appointments/pages'), (route) => {
    const request = route.request()
    if (request.method() === 'GET') return route.fulfill({ json: { talkMeetings: true, plugNmeet: true, plugNmeetRecording: recorder, pages: saved ? [saved] : [] } })
    saved = { ...request.postDataJSON(), id: 46, url: '/book/review' }
    return route.fulfill({ json: saved })
  })
  await page.goto('/appointments/pages/new')
  const plug = way(page, 'plugNmeet')
  const allow = page.getByRole('switch', { name: 'Allow recording' })
  await page.getByLabel('Name', { exact: true }).fill('Review')
  // Under plugNmeet's own row, once it is ticked.
  await expect(allow).toHaveCount(0)
  await plug.check()
  await expect(allow).toHaveAttribute('aria-checked', 'false')
  await allow.click()
  await expect(allow).toHaveAttribute('aria-checked', 'true')
  await shotThemes(page, info, 'appt-plugnmeet-recording')
  await plug.uncheck()
  await expect(allow).toHaveCount(0)
  await plug.check()
  await expect(allow).toHaveAttribute('aria-checked', 'true')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByRole('link', { name: 'Review', exact: true })).toBeVisible()
  expect(saved).toMatchObject({ rules: { plugNmeet: true, plugNmeetRecording: true } })

  // Without a recorder a new booking type is not offered it.
  recorder = false
  await page.goto('/appointments/pages/new')
  await plug.check()
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeEnabled()
  await expect(allow).toHaveCount(0)
  expect(policy).toEqual([])
})

test('the organiser allows recording and finds the recordings; everyone is told', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const owner = unique(info, 'recm')
  await makeUser(baseURL!, owner)
  await signIn(page, owner, password)
  await signedIn(page)
  let current: Record<string, unknown> = { ...view }
  const puts: unknown[] = []
  await page.route('**' + api, (r) => r.fulfill({ json: current }))
  await page.route('**' + api + '/recording', (r) => {
    puts.push(r.request().postDataJSON())
    current = { ...current, recording: r.request().postDataJSON().allow }
    return r.fulfill({ json: current })
  })
  await page.route('**' + api + '/recordings', (r) => r.fulfill({
    json: { recordings: [{ file: 77, name: 'Review 2027-01-05 10.00.mp4', recordedAt: '2027-01-05T10:30:00Z' }] },
  }))
  await page.goto(meeting)
  const allow = page.getByRole('switch', { name: 'Allow recording' })
  const notice = page.getByText('This meeting may be recorded')
  await expect(allow).toHaveAttribute('aria-checked', 'false')
  await expect(notice).toHaveCount(0)
  await expect(page.getByText('Changing this closes the meeting if it is running.')).toBeVisible()
  await allow.click()
  await expect(allow).toHaveAttribute('aria-checked', 'true')
  await expect(notice).toBeVisible()
  expect(puts).toEqual([{ allow: true }])
  const link = page.getByRole('region', { name: 'Recordings' }).getByRole('link', { name: 'Review 2027-01-05 10.00.mp4' })
  await expect(link).toHaveAttribute('href', '/files/id/77')
  await shotThemes(page, info, 'meet-plugnmeet-recording')

  // A visitor sees the notice but neither the switch nor the recordings.
  current = { ...view, organising: false, recorder: undefined, recording: true }
  await page.reload()
  await expect(notice).toBeVisible()
  await expect(allow).toHaveCount(0)
  await expect(page.getByRole('region', { name: 'Recordings' })).toHaveCount(0)
  expect(policy).toEqual([])
})
