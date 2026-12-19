// The day names follow the browser locale. Check the longer Portuguese
// names with the same time picker used for a date outside the usual week.
import { expect, test, type Locator, type Page } from '@playwright/test'
import { api, isPhone, makeUser, openApp, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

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
  expect(issues).toEqual([])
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

test('appointment type and weekly and date-specific hours fit the editor', async ({ page, baseURL }, info) => {
  const issues = watchPolicy(page)
  const who = unique(info, 'layout')
  await makeUser(baseURL!, who, { email: `${who}@hearth.test` })
  await signIn(page, who, password)
  await signedIn(page)
  await openApp(page, 'Appointments')
  await page.getByRole('button', { name: 'New page' }).click()
  const type = page.getByRole('combobox', { name: 'Appointment type' })
  await expect(type).toBeVisible()
  const label = await box(page.getByText('Appointment type', { exact: true }))
  const select = await box(type)
  expect(select.top).toBeGreaterThan(label.bottom)
  expect(Math.abs(select.width - (await box(page.getByLabel('Bookings go to'))).width)).toBeLessThan(1)
  if (isPhone(info)) expect(select.height).toBeGreaterThanOrEqual(44)
  await type.selectOption('phone')
  await expect(page.getByLabel('Location', { exact: true })).toHaveCount(0)
  // Changing the meeting type alone must protect the draft.
  await keepEditing(page, isPhone(info))
  await expect(type).toHaveValue('phone')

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
  await expect(type).toHaveValue('phone')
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
