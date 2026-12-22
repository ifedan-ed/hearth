// The day names follow the browser locale. Check the longer Portuguese
// names with the same time picker used for a date outside the usual week.
import { expect, test, type Locator, type Page } from '@playwright/test'
import { way } from './booking'
import { api, expectInside, isPhone, makeUser, openApp, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

test.use({ locale: 'pt-BR' })

test('new forms load calendars in parallel and use the account time zone even when it arrives last', async ({ page, baseURL }, info) => {
  const issues = watchPolicy(page)
  const who = unique(info, 'apptzone')
  await makeUser(baseURL!, who, { email: `${who}@hearth.test` })
  const owner = await api(baseURL!, who, password)
  const browserZone = await page.evaluate(() => Intl.DateTimeFormat().resolvedOptions().timeZone)
  const chosen = browserZone === 'Africa/Lagos' ? 'Europe/Berlin' : 'Africa/Lagos'
  await owner.call('PUT', '/me/timezone', { timeZone: chosen })
  await owner.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  const zone = page.getByRole('combobox', { name: 'Time zone' })
  for (const kind of ['pages', 'polls']) {
    let release!: () => void
    const gate = new Promise<void>((ready) => { release = ready })
    await page.route('**/api/v1/me/timezone', async (route) => {
      await gate
      await route.continue()
    }, { times: 1 })
    const pending = page.waitForRequest('**/api/v1/me/timezone')
    const calendars = page.waitForResponse('**/api/v1/pim/collections?kind=calendar')
    const pages = kind === 'pages' ? page.waitForResponse('**/api/v1/appointments/pages') : null
    try {
      await page.goto(`/appointments/${kind}/new`)
      await pending
      await (await calendars).finished()
      if (pages) await (await pages).finished()
      await expect(page.locator('.appt-form')).toHaveCount(0)
    } finally {
      release()
    }
    await expect(zone).toHaveValue(chosen)
    await expect(page.getByLabel('Name', { exact: true })).toBeEditable()
  }
  // An unavailable setting must still allow use of the browser's zone.
  await page.route('**/api/v1/me/timezone', (route) => route.fulfill({ status: 503, json: { message: 'Unavailable' } }), { times: 1 })
  await page.goto('/appointments/pages/new')
  await expect(zone).toHaveValue(browserZone)
  await expect(page.getByText(`Your account time zone is unavailable. Using the browser time zone (${browserZone}).`)).toBeVisible()
  // Even a connection which never answers must release the form. Jump
  // the browser clock past the timeout without delaying the test runner.
  await page.clock.install()
  await page.route('**/api/v1/me/timezone', () => { /* stalled until the client aborts */ }, { times: 1 })
  const pending = page.waitForRequest('**/api/v1/me/timezone')
  await page.goto('/appointments/polls/new')
  await pending
  await page.clock.fastForward(5500)
  await expect(zone).toHaveValue(browserZone)
  await expect(page.getByText(`Your account time zone is unavailable. Using the browser time zone (${browserZone}).`)).toBeVisible()
  await expect(page.getByLabel('Name', { exact: true })).toBeEditable()
  expect(issues).toEqual([])
})

test.describe('Appointment time zones', () => {
  test.use({ locale: 'en-GB', timezoneId: 'UTC' })

  test('owner and public poll labels distinguish clock changes and meetings across midnight', async ({ page, baseURL }, info) => {
    const issues = watchPolicy(page)
    const who = unique(info, 'atimes')
    await makeUser(baseURL!, who, { email: `${who}@hearth.test` })
    const owner = await api(baseURL!, who, password)
    await owner.call('PUT', '/me/timezone', { timeZone: 'Europe/Berlin' })
    const calendarId = (await owner.call('GET', '/pim/collections?kind=calendar')).collections[0].id
    const options = [
      { start: '2027-03-28T00:30:00Z', end: '2027-03-28T01:30:00Z' },
      { start: '2027-10-31T00:05:00Z', end: '2027-10-31T00:15:00Z' },
      { start: '2027-10-31T00:30:00Z', end: '2027-10-31T01:30:00Z' },
      { start: '2027-10-31T01:05:00Z', end: '2027-10-31T01:15:00Z' },
      { start: '2027-12-31T22:30:00Z', end: '2027-12-31T23:15:00Z' },
    ]
    // Three different clocks: the browser's, the owner's and the poll's.
    const poll = await owner.call('POST', '/appointments/polls', {
      title: 'Clock review', description: '', location: '', calendarId, zone: 'America/New_York', options,
    })
    await owner.dispose()
    await signIn(page, who, password)
    await signedIn(page)
    const checkClocks = async (rows: Locator) => {
      await expect(rows).toHaveCount(options.length)
      await expect(rows.nth(0)).toContainText('01:30 UTC+01:00 – 03:30 UTC+02:00')
      await expect(rows.nth(1)).toContainText('02:05 UTC+02:00 – 02:15 UTC+02:00')
      await expect(rows.nth(2)).toContainText('02:30 UTC+02:00 – 02:30 UTC+01:00')
      await expect(rows.nth(3)).toContainText('02:05 UTC+01:00 – 02:15 UTC+01:00')
      expect(await rows.evaluateAll((items) => items.every((el) => el.scrollWidth <= el.clientWidth + 1))).toBe(true)
    }
    const overnight = /31 Dec 2027, 23:30 – .*1 Jan 2028, 00:15/
    // An owner can only cancel future bookings. Use fixed booking times
    // for the display check, independent of the test server's clock.
    await page.route('**/api/v1/appointments/bookings', (route) => route.fulfill({ json: {
      bookings: options.map((o, i) => ({
        ...o, calendarId, id: i + 1, title: 'Consultation', name: 'Guest', email: 'guest@hearth.test',
        pageId: 1, eventUri: `time-${i}.ics`, status: 'booked', zone: 'America/New_York', answers: [],
      })),
    } }))
    const path = `polls/${poll.id}`
    for (const [view, selector] of [[path, '.appt-option'], ['bookings', '.appt-booking']]) {
      let release!: () => void
      const gate = new Promise<void>((ready) => { release = ready })
      await page.route('**/api/v1/me/timezone', async (route) => { await gate; await route.continue() }, { times: 1 })
      const pending = page.waitForRequest('**/api/v1/me/timezone')
      const data = page.waitForResponse('**/api/v1/appointments/' + view)
      const rows = page.locator(selector)
      try {
        await page.goto('/appointments/' + view)
        await pending
        await (await data).finished()
        await expect(rows).toHaveCount(0)
      } finally { release() }
      await expect(page.getByText('Times shown in Europe/Berlin')).toBeVisible()
      await checkClocks(rows)
      const scheduling = view === path
      await expect(rows.last()).toContainText(scheduling ? overnight : /23:30 – .*1 Jan 2028, 00:15/)
      await rows.last().getByRole('button', { name: scheduling ? 'Schedule' : 'Cancel' }).click()
      const confirm = page.getByRole('dialog', { name: scheduling ? 'Schedule' : 'Cancel booking' })
      await expect(confirm).toContainText(overnight)
      await expect(confirm).toContainText('(Europe/Berlin)')
      await confirm.getByRole('button', { name: 'Cancel', exact: true }).click()
      await expect(confirm).toBeHidden()
    }

    await page.route('**/api/v1/me/timezone', (route) => route.fulfill({ status: 503, json: {} }), { times: 1 })
    await page.goto('/appointments/' + path)
    await expect(page.getByText('Your account time zone is unavailable. Using the browser time zone (UTC).')).toBeVisible()
    await page.locator('.appt-option').last().getByRole('button', { name: 'Schedule' }).click()
    const choice = page.getByRole('dialog', { name: 'Schedule' })
    await expect(choice).toContainText('22:30 – 23:15 (UTC)')
    await choice.getByRole('button', { name: 'Cancel' }).click()

    const publicURL = new URL(poll.url)
    publicURL.searchParams.set('tz', 'Europe/Berlin')
    await page.goto(publicURL.href)
    const publicOptions = page.locator('.opt')
    await checkClocks(publicOptions)
    await expect(publicOptions.last()).toContainText('Friday 31 December 2027, 23:30 – Saturday 1 January 2028, 00:15')
    expect(issues).toEqual([])
  })

  test('new polls reject skipped hours and booking dates follow the chosen zone', async ({ page, baseURL }, info) => {
    const issues = watchPolicy(page)
    const who = unique(info, 'adates')
    await makeUser(baseURL!, who, { email: `${who}@hearth.test` })
    const owner = await api(baseURL!, who, password)
    await owner.call('PUT', '/me/timezone', { timeZone: 'Europe/Berlin' })
    await owner.dispose()
    await signIn(page, who, password)
    await signedIn(page)
    await page.clock.setFixedTime(new Date('2026-12-31T22:30:00Z'))
    await page.goto('/appointments/polls/new')
    const date = page.getByLabel('Date', { exact: true })
    const start = page.getByLabel('Start', { exact: true })
    await expect(date).toHaveValue('2027-01-02')
    await expect(start).toHaveValue('00:00')
    await page.getByLabel('Name', { exact: true }).fill('Change day')
    await date.fill('2027-03-28')
    await start.fill('02:30')
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByRole('alert')).toContainText('02:30 on 2027-03-28 doesn’t exist in Europe/Berlin')
    await expect(start).toHaveValue('02:30')
    await start.fill('01:30')
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.locator('.appt-option')).toContainText('01:30 UTC+01:00 – 03:30 UTC+02:00')

    await page.goto('/appointments/pages/new')
    await page.getByRole('combobox', { name: 'Time zone' }).selectOption('Asia/Tokyo')
    const add = page.getByRole('button', { name: 'Add date' })
    await add.click()
    await expect(date).toHaveValue('2027-01-02')
    await add.click()
    await expect(date.nth(1)).toHaveValue('2027-01-03')
    expect(issues).toEqual([])
  })
})

async function keepEditing(page: Page, phone: boolean) {
  await expect.poll(() => page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true })))).toBe(true)
  if (phone) await page.goBack()
  else await page.getByRole('button', { name: 'Cancel' }).click()
  const discard = page.getByRole('dialog', { name: 'Discard' })
  await discard.getByRole('button', { name: 'Cancel' }).click()
  await expect(discard).toBeHidden()
}

// Hold the response while the keyboard moves, then return a validation
// error. The next Save goes to the real server with the same draft.
async function failedSave(page: Page, path: string) {
  let release!: () => void
  const gate = new Promise<void>((ready) => { release = ready })
  await page.route((url) => url.pathname === path, async (route) => {
    await gate
    await route.fulfill({ status: 422, json: { message: 'Save interrupted' } })
  }, { times: 1 })
  const pending = page.waitForRequest((req) => new URL(req.url()).pathname === path)
  const form = page.locator('.appt-form')
  const name = form.getByLabel('Name', { exact: true })
  const initial = await name.inputValue()
  try {
    await form.getByRole('button', { name: 'Save', exact: true }).press('Enter')
    await pending
    await expect(form).toHaveAttribute('aria-busy', 'true')
    await expect(name).toBeDisabled()
    await expect(form.locator('input:enabled, select:enabled, textarea:enabled, button:enabled')).toHaveCount(0)
    await page.keyboard.press('Shift+Tab')
    await expect(form.locator(':focus')).toHaveCount(0)
  } finally {
    release()
  }
  await expect(form.getByRole('alert')).toHaveText('Save interrupted')
  await expect(name).toBeEditable()
  await expect(name).toHaveValue(initial)
  await expect(form.getByRole('button', { name: 'Cancel' })).toBeEnabled()
}

function box(control: Locator) {
  return control.evaluate((el) => {
    const { left, right, top, bottom, height, width } = el.getBoundingClientRect()
    return { left, right, top, bottom, height, width, mid: top + height / 2 }
  })
}

async function checkHours(day: Locator, phone: boolean) {
  const row = await box(day)
  const name = await box(day.locator('label'))
  const add = await box(day.getByRole('button', { name: /^Add hours to / }))
  expect(add.left).toBeGreaterThanOrEqual(name.right)
  expect(add.right).toBeLessThanOrEqual(row.right + 1)
  if (phone) {
    expect(Math.abs(add.mid - name.mid)).toBeLessThan(1)
    expect(Math.min(add.width, add.height)).toBeGreaterThanOrEqual(44)
  }
  let bottom = name.bottom
  for (const pair of await day.locator('.appt-span').all()) {
    const from = await box(pair.getByLabel(/ from$/))
    const to = await box(pair.getByLabel(/ to$/))
    const remove = await box(pair.getByRole('button', { name: /^Remove / }))
    expect(from.left).toBeGreaterThanOrEqual(row.left - 1)
    expect(from.right).toBeLessThan(to.left)
    expect(to.right).toBeLessThan(remove.left)
    expect(remove.right).toBeLessThanOrEqual(row.right + 1)
    expect(Math.abs(from.mid - to.mid)).toBeLessThan(1)
    expect(Math.abs(from.mid - remove.mid)).toBeLessThan(1)
    if (phone) {
      expect(from.top).toBeGreaterThan(bottom)
      expect(Math.min(from.width, to.width, remove.width, from.height, to.height, remove.height)).toBeGreaterThanOrEqual(44)
    }
    bottom = from.bottom
  }
}

// knobInPlace: a switch's knob stands 4 px from its end, on the right when
// on and the left when off, centred, once it has stopped moving. The
// touch room round it on phones is the switch's clear border.
async function knobInPlace(sw: Locator, on: boolean) {
  const at = await sw.evaluate(async (el) => {
    await Promise.all(el.firstElementChild!.getAnimations().map((a) => a.finished))
    const k = el.firstElementChild!.getBoundingClientRect(), r = el.getBoundingClientRect()
    return { left: k.left - r.left - el.clientLeft, right: r.right - el.clientLeft - k.right, off: (k.top + k.bottom) / 2 - (r.top + r.bottom) / 2 }
  })
  expect(on ? at.right : at.left).toBeCloseTo(4, 0)
  expect(Math.abs(at.off)).toBeLessThan(0.6)
}

test('switches in Settings, on and off, have their knob in place', async ({ page, baseURL }, info) => {
  const who = unique(info, 'knobs')
  await makeUser(baseURL!, who, { email: `${who}@hearth.test` })
  await signIn(page, who, password)
  await signedIn(page)
  // As someone who has used Talk, one switch off.
  await page.route((u) => u.pathname === '/api/v1/talk/rooms', async (route) => {
    const response = await route.fetch(), json = await response.json()
    json.me = { ...json.me, ready: true, switches: { ...json.me.switches, online: true, lastSeen: false, typing: true } }
    await route.fulfill({ response, json })
  })
  await page.goto('/settings/talk')
  await expect(page.getByRole('switch', { name: 'Online status' })).toBeEnabled()
  await knobInPlace(page.getByRole('switch', { name: 'Online status' }), true)
  await knobInPlace(page.getByRole('switch', { name: 'Last seen' }), false)
  await shotThemes(page, info, 'settings-switches')
})

test('ways to meet and weekly and date-specific hours fit the editor', async ({ page, baseURL }, info) => {
  const issues = watchPolicy(page)
  const who = unique(info, 'layout')
  await makeUser(baseURL!, who, { email: `${who}@hearth.test` })
  await signIn(page, who, password)
  await signedIn(page)
  await openApp(page, 'Appointments')
  await page.getByRole('button', { name: 'New page' }).click()
  // A switch that is on has its knob at the end, centred: a button's own
  // padding once made the track longer than the knob's way on phones.
  await knobInPlace(page.getByRole('switch', { name: 'Taking bookings' }), true)
  // Ways to meet: a tick shows what the way needs, in line with the form.
  const place = way(page, 'In person'), phone = way(page, 'Phone, I call them')
  await place.check()
  await phone.check()
  const location = page.getByLabel('Location', { exact: true })
  await expect(location).toBeVisible()
  const card = page.getByRole('group', { name: 'How to meet' })
  await expectInside(card)
  if (isPhone(info)) {
    for (const row of await card.locator('.appt-way-head label, .appt-way-order button').all()) expect((await box(row)).height).toBeGreaterThanOrEqual(44)
  }
  await expect(card.getByRole('button', { name: 'Move In person up' })).toBeDisabled()
  await card.getByRole('button', { name: 'Move Phone, I call them up' }).click()
  await expect(card.getByRole('checkbox').first()).toHaveAccessibleName('Phone, I call them')
  await place.uncheck()
  await expect(location).toHaveCount(0)
  // Changing the ways alone must protect the draft.
  await keepEditing(page, isPhone(info))
  await expect(phone).toBeChecked()

  const monday = page.getByRole('group', { name: 'segunda-feira', exact: true })
  await checkHours(monday, isPhone(info))
  await monday.getByRole('button', { name: /^Add hours to / }).click()
  await expect(monday.getByLabel(/ from$/)).toHaveCount(2)
  await page.getByRole('button', { name: 'Add date' }).click()
  const hours = page.getByRole('group', { name: 'Hours', exact: true })
  await hours.getByRole('switch').click()
  await expect(hours.getByLabel('Hours from')).toHaveValue('09:00')
  await checkHours(hours, isPhone(info))
  await shotThemes(page, info, 'appt-layout')

  if (isPhone(info)) {
    await page.setViewportSize({ width: 320, height: 568 })
    await checkHours(monday, true)
    await checkHours(hours, true)
    for (const card of await page.locator('.appt-hours-card').all()) {
      expect(await card.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
    }
  }
  await monday.getByRole('button', { name: /^Remove 17:00/ }).click()
  await expect(monday.getByLabel(/ from$/)).toHaveCount(1)
  await monday.getByLabel(/ to$/).fill('23:30')
  const add = monday.getByRole('button', { name: /^Add hours to / })
  await add.click()
  await expect(monday.getByLabel(/ from$/).last()).toHaveValue('23:30')
  await expect(monday.getByLabel(/ to$/).last()).toHaveValue('23:59')
  await expect(add).toBeDisabled()
  await page.getByLabel('Name', { exact: true }).fill('Evening sessions')
  await failedSave(page, '/api/v1/appointments/pages')
  await expect(phone).toBeChecked()
  await expect(monday.getByLabel(/ to$/).last()).toHaveValue('23:59')
  const create = page.waitForRequest((req) => req.method() === 'POST' && req.url().endsWith('/api/v1/appointments/pages'))
  await page.getByRole('button', { name: 'Save' }).click()
  expect((await create).postDataJSON().rules.weekly[1][1]).toEqual({ from: '23:30', to: '24:00' })
  await page.getByRole('link', { name: 'Evening sessions' }).click()
  await expect(add).toBeDisabled()
  // A freshly opened page can be cancelled without a discard prompt.
  await page.getByRole('button', { name: 'Cancel' }).click()
  await expect(page.getByRole('link', { name: 'Evening sessions' })).toBeVisible()
  expect(issues).toEqual([])
})

async function checkTimes(row: Locator, phone: boolean) {
  const date = await box(row.getByLabel('Date'))
  const time = await box(row.getByLabel('Start'))
  const remove = await box(row.getByRole('button', { name: 'Remove time' }))
  expect(date.width).toBeGreaterThanOrEqual(160)
  expect(time.width).toBeGreaterThanOrEqual(130)
  expect(time.right).toBeLessThan(remove.left)
  if (phone) {
    expect(date.bottom).toBeLessThan(time.top)
    expect(date.right).toBeLessThan(remove.left)
    expect(Math.min(remove.width, remove.height, date.height, time.height)).toBeGreaterThanOrEqual(44)
  } else expect(date.right).toBeLessThan(time.left)
}

test('poll dates keep their year visible and cancelling an edit preserves the saved poll', async ({ page, baseURL }, info) => {
  const issues = watchPolicy(page)
  const who = unique(info, 'poll')
  await makeUser(baseURL!, who, { email: `${who}@hearth.test` })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/appointments/polls')
  await page.getByRole('button', { name: 'New poll' }).click()
  const name = page.getByLabel('Name', { exact: true })
  await name.fill('Team dinner')
  const first = page.locator('.appt-option-row').first()
  const date = first.getByLabel('Date')
  const day = await date.inputValue()
  const add = page.getByRole('button', { name: 'Add time' })
  await date.fill('')
  await expect(add).toBeDisabled()
  await date.fill(day)
  await add.click()
  await expect(page.locator('.appt-option-row')).toHaveCount(2)
  await checkTimes(first, isPhone(info))
  await shotThemes(page, info, 'appt-poll-layout')
  if (isPhone(info)) {
    await page.setViewportSize({ width: 320, height: 568 })
    await checkTimes(first, true)
  }
  const save = page.getByRole('button', { name: 'Save', exact: true })
  const edit = page.getByRole('button', { name: 'Edit poll' })
  await save.click()
  await edit.click()
  const start = first.getByLabel('Start')
  await start.fill('18:30')
  await failedSave(page, '/api/v1' + new URL(page.url()).pathname)
  await keepEditing(page, isPhone(info))
  await expect(start).toHaveValue('18:30')
  await save.click()
  await edit.click()
  await expect(start).toHaveValue('18:30')
  await name.fill('Unsaved title')
  await page.getByRole('button', { name: 'Cancel' }).click()
  await page.getByRole('dialog', { name: 'Discard' }).getByRole('button', { name: 'Discard' }).click()
  await expect(edit).toBeVisible()
  await expect(page.getByRole('heading', { level: 1, name: 'Team dinner' })).toBeVisible()
  await expect(page).toHaveURL(/\/appointments\/polls\/\d+$/)
  expect(issues).toEqual([])
})
