// The signed-in page, calendars, dirty state and save path are real. Only
// the connection snapshot and the booking page records are fixtures.
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { way } from './booking'
import { expectInside, makeUser, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

const original = 'A'.repeat(43)
const replacement = 'B'.repeat(42) + 'A'
const server = 'a'.repeat(64)
const nextServer = 'b'.repeat(64)

async function bookingPage(page: Page, base: string, info: TestInfo) {
  const policy = watchPolicy(page)
  const owner = unique(info, 'cb')
  await makeUser(base, owner, { email: owner + '@hearth.test' })
  await signIn(page, owner, password)
  await signedIn(page)
  const services = {
    scheduling: true, bigbluebutton: true, bigbluebuttonConnectionId: server, available: ['zoom', 'teams'],
    connections: [
      { provider: 'zoom', id: original, status: 'ready', email: 'bookings-' + 'e'.repeat(52) + '@events.example.test' },
      { provider: 'teams', id: 'C'.repeat(42) + 'A', status: 'reconnect' },
    ],
  }
  await page.route('**/api/v1/meeting-connections', (route) => route.fulfill({ json: services }))
  const writes: { active: boolean; rules: Record<string, unknown> }[] = []
  await page.route((u) => u.pathname.startsWith('/api/v1/appointments/pages'), (route) => {
    const request = route.request()
    if (request.method() === 'GET') return route.fulfill({ json: { talkMeetings: true, plugNmeet: true, bigBlueButtonRecording: true, pages: writes.slice(-1) } })
    const saved = { ...request.postDataJSON(), id: 45, url: '/book/review' }
    writes.push(saved)
    return route.fulfill({ json: saved })
  })
  await page.goto('/appointments/pages/new')
  // The ways to meet: a service's own name once it can be ticked.
  const ways = page.getByRole('group', { name: 'How to meet' })
  const zoom = way(page, 'Zoom'), bbb = way(page, 'BigBlueButton')
  const save = page.getByRole('button', { name: 'Save', exact: true })
  const edit = page.getByRole('link', { name: 'Review', exact: true })
  await page.getByLabel('Name', { exact: true }).fill('Review')
  const commit = async () => {
    await save.click()
    await expect(edit).toBeVisible()
    return writes[writes.length - 1]
  }
  return { policy, ways, zoom, bbb, save, edit, services, commit, writes }
}

test('booking pages pin a delegated account and can be turned off or changed when it disappears', async ({ page, baseURL }, info) => {
  const { policy, ways, zoom, save, edit, services, commit, writes } = await bookingPage(page, baseURL!, info)
  await expect(ways.getByRole('checkbox', { checked: true })).toHaveCount(0)
  await expect(way(page, 'Microsoft Teams (sign in)')).toBeDisabled()
  await way(page, 'Own video link').check()
  await page.getByRole('textbox', { name: 'Video link' }).fill('https://old.example.test/meeting')
  await way(page, 'Own video link').uncheck()
  await zoom.check()
  await expect(page.getByText(services.connections[0].email!)).toBeVisible()
  await expectInside(ways)
  await shotThemes(page, info, 'conference-appointments')
  const only = { conferenceProvider: 'zoom', conferenceConnectionId: original, talkMeeting: false, plugNmeet: false, callback: false, link: '' }
  const first = await commit()
  expect(first).toMatchObject({ active: true, rules: only })
  // One way is saved as before there could be several.
  expect(first.rules).not.toHaveProperty('meet')
  services.connections[0].id = replacement
  await edit.click()
  await expect(page.getByText('The Zoom account has changed.')).toBeVisible()
  await expect(zoom).toBeChecked()
  await expect(save).toBeDisabled()
  await expect(page.getByText(/turn off Taking bookings, to save/)).toBeVisible()
  await page.locator('form.appt-form').evaluate((f) => (f as HTMLFormElement).requestSubmit())
  expect(writes).toHaveLength(1)
  const active = page.getByRole('switch', { name: 'Taking bookings' })
  await active.click()
  expect(await commit()).toMatchObject({ active: false, rules: only })
  await edit.click()
  await page.getByRole('button', { name: 'Use the new account' }).click()
  await active.click()
  expect(await commit()).toMatchObject({ active: true, rules: { ...only, conferenceConnectionId: replacement } })

  // Accounts are still listed in Settings with the Talk lobby off.
  services.scheduling = false
  await edit.click()
  await expect(page.getByText('Zoom is unavailable.')).toBeVisible()
  await expect(ways.getByRole('checkbox', { name: 'BigBlueButton' })).toHaveCount(0)
  await expect(save).toBeDisabled()
  await zoom.uncheck()
  const normal = await commit()
  expect(normal.rules).not.toHaveProperty('conferenceProvider')
  expect(normal.rules).not.toHaveProperty('conferenceConnectionId')
  expect(policy).toEqual([])
})

test('several ways to meet are saved in the order set, each with what it needs', async ({ page, baseURL }, info) => {
  const { policy, ways, zoom, edit, commit } = await bookingPage(page, baseURL!, info)
  await way(page, 'In person').check()
  await page.getByLabel('Location').fill('Room 4')
  await way(page, 'Phone, they call me').check()
  await page.getByLabel('Your number').fill('+44 20 7946 0000')
  await zoom.check()
  await ways.getByRole('button', { name: 'Move Zoom up' }).click()
  await ways.getByRole('button', { name: 'Move Zoom up' }).click()
  await expect(ways.getByRole('button', { name: 'Move Zoom up' })).toBeDisabled()
  await expectInside(ways)
  await shotThemes(page, info, 'booking-ways-editor')
  const meet = [{ kind: 'conference', provider: 'zoom', connectionId: original }, { kind: 'place', location: 'Room 4' }, { kind: 'callMe', phone: '+44 20 7946 0000' }]
  expect(await commit()).toMatchObject({ rules: { meet, location: '', link: '', callback: false } })
  await edit.click()
  await expect(ways.getByRole('checkbox', { checked: true })).toHaveCount(3)
  await expect(ways.getByRole('checkbox').first()).toHaveAccessibleName('Zoom')
  await zoom.uncheck()
  await way(page, 'Phone, they call me').uncheck()
  const one = await commit()
  expect(one).toMatchObject({ rules: { location: 'Room 4' } })
  expect(one.rules).not.toHaveProperty('meet')
  expect(policy).toEqual([])
})

test('saving a booking page after an account switch refreshes choices without losing the form', async ({ page, baseURL }, info) => {
  const { policy, zoom, save, services, commit, writes } = await bookingPage(page, baseURL!, info)
  await zoom.check()
  services.connections[0].id = replacement
  await page.route('**/api/v1/appointments/pages', (route) => route.fulfill({
    status: 422, json: { code: 'rules_conferenceConnectionId', message: 'The meeting connection is unavailable. Choose a connection again.' },
  }), { times: 1 })
  await save.click()
  await expect(page.getByText('The Zoom account has changed.')).toBeVisible()
  await expect(zoom).toBeChecked()
  await expect(save).toBeDisabled()
  await expect(page.getByLabel('Name', { exact: true })).toHaveValue('Review')
  expect(writes).toEqual([])
  await page.getByRole('button', { name: 'Use the new account' }).click()
  expect(await commit()).toMatchObject({ active: true, rules: { conferenceProvider: 'zoom', conferenceConnectionId: replacement } })
  expect(writes).toHaveLength(1)
  expect(policy).toEqual([])
})

test('a different BigBlueButton server needs an explicit choice, even during a slow account check', async ({ page, baseURL }, info) => {
  const { policy, bbb, save, edit, services, commit } = await bookingPage(page, baseURL!, info)
  await bbb.check()
  // Recording is off until the owner allows it, and stays with the page.
  const record = page.getByRole('switch', { name: 'Allow recording' })
  await expect(record).toHaveAttribute('aria-checked', 'false')
  await record.click()
  const rule = { conferenceProvider: 'bigbluebutton', conferenceConnectionId: server, plugNmeetRecording: true, callback: false, talkMeeting: false, plugNmeet: false, link: '' }
  expect(await commit()).toMatchObject({ rules: rule })
  services.bigbluebuttonConnectionId = nextServer
  let release!: () => void
  const gate = new Promise<void>((resolve) => { release = resolve })
  await page.route('**/api/v1/meeting-connections', async (route) => {
    await gate
    await route.fulfill({ json: services })
  }, { times: 1 })
  await edit.click()
  try {
    await expect(page.getByText('Checking meeting services…')).toBeVisible()
    await expect(bbb).toBeChecked()
    await expect(save).toBeDisabled()
    await expect(page.getByLabel('Name', { exact: true })).toBeEditable()
  } finally { release() }
  await expect(page.getByText('The BigBlueButton server has changed.')).toBeVisible()
  await expect(save).toBeDisabled()
  await page.getByRole('button', { name: 'Use the new server' }).click()
  expect(await commit()).toMatchObject({ rules: { ...rule, conferenceConnectionId: nextServer } })
  await edit.click()
  await bbb.uncheck()
  await way(page, 'plugNmeet').check()
  const plug = await commit()
  expect(plug.rules.plugNmeet).toBe(true)
  expect(plug.rules).not.toHaveProperty('plugNmeetRecording')
  expect(plug.rules).not.toHaveProperty('conferenceConnectionId')
  expect(plug.rules).not.toHaveProperty('conferenceProvider')
  expect(policy).toEqual([])
})

// A visible bounding box can be behind the sticky form actions. Check
// the actual page at rest, before a click or tap can scroll it again.
async function exposed(control: Locator) {
  await expect(control).toBeVisible()
  await expect.poll(() => control.evaluate((el) => {
    for (const rect of el.getClientRects()) {
      if (rect.left < -1 || rect.right > innerWidth + 1) return 'outside the page'
      const x = rect.left + rect.width / 2
      for (const y of [rect.top + 2, rect.top + rect.height / 2, rect.bottom - 2]) {
        const hit = document.elementFromPoint(x, y)
        if (!el.contains(hit)) return hit ? `covered by ${hit.tagName}.${hit.className}` : 'off screen'
      }
    }
    return 'clear'
  }), { message: String(control) }).toBe('clear')
}

test('booking editor keeps the focused control and the account clear of Save', async ({ page, baseURL }, info) => {
  const { policy, ways, zoom, services, writes } = await bookingPage(page, baseURL!, info)
  await zoom.check()
  const size = info.project.use.hasTouch ? { width: 320, height: 440 } : { width: 1200, height: 340 }
  await page.setViewportSize(size)
  await page.waitForFunction((h) => innerHeight === h, size.height)
  const form = page.locator('form.appt-form')
  const tabInto = async (before: Locator, picker: Locator) => {
    await before.focus()
    // Stop scrolling with the preceding control in view and the next
    // one at the bar. Only a real Tab may reveal the next field.
    await picker.evaluate((el) => {
      const bar = el.closest('form')!.querySelector('.appt-save')!
      window.scrollBy(0, el.getBoundingClientRect().top - bar.getBoundingClientRect().top)
    })
    await exposed(before)
    await page.keyboard.press('Tab')
    await expect(picker).toBeFocused()
    await exposed(picker)
  }
  const first = form.getByRole('group', { name: 'Page', exact: true })
  await tabInto(first.locator('textarea, button:enabled:visible').last(), way(page, 'In person'))
  await tabInto(way(page, 'Hearth Talk'), zoom)
  await form.getByText(services.connections[0].email!, { exact: true }).scrollIntoViewIfNeeded()
  await tabInto(ways.locator('a, button:enabled').last(), form.getByLabel('Bookings go to'))
  await tabInto(form.getByRole('group', { name: 'Busy from' }).getByRole('checkbox').last(), form.getByLabel('Time zone'))
  expect(writes).toEqual([])
  expect(policy).toEqual([])
})

test('booking editor shows a rejected save above the controls and allows a retry', async ({ page, baseURL }, info) => {
  const { policy, zoom, save, services, edit, writes } = await bookingPage(page, baseURL!, info)
  const touch = info.project.use.hasTouch
  const size = touch ? { width: 320, height: 440 } : { width: 1200, height: 460 }
  await page.setViewportSize(size)
  // WebKit can apply the new size after the next script runs: centring
  // the picker for the old, taller window left it under Save (2026-12-21).
  await page.waitForFunction((h) => innerHeight === h, size.height)
  const form = page.locator('form.appt-form')
  const press = async (control: Locator) => {
    await exposed(control)
    if (touch) await control.tap()
    else await control.click()
  }
  await zoom.evaluate((el) => el.scrollIntoView({ block: 'center' }))
  await press(zoom)
  await expect(zoom).toBeChecked()
  await exposed(form.getByText(services.connections[0].email!, { exact: true }))
  await page.route('**/api/v1/appointments/pages', (route) => route.fulfill({
    status: 422, json: { message: 'Save interrupted. Check the ways to meet and try again.' },
  }), { times: 1 })
  await press(save)
  const alert = form.getByRole('alert')
  await expect(alert).toHaveText('Save interrupted. Check the ways to meet and try again.')
  await exposed(alert)
  await exposed(form.getByRole('button', { name: 'Cancel' }))
  await expect(zoom).toBeChecked()
  expect(writes).toEqual([])
  await press(save)
  await expect(edit).toBeVisible()
  expect(writes).toMatchObject([{ rules: { conferenceProvider: 'zoom', conferenceConnectionId: original } }])
  expect(policy).toEqual([])
})
