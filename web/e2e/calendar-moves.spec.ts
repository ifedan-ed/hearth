// Real calendars and conditional writes, including the gap between a
// successful move and saving the rest of the form.
import { expect, test, type Page, type Request, type TestInfo } from '@playwright/test'
import { api, makeUser, password, signIn, signedIn, unique, watchPolicy } from './helpers'

test.use({ timezoneId: 'Europe/Berlin', locale: 'en-GB' })

async function openEvent(page: Page, info: TestInfo, baseURL: string, repeating = false) {
  const policy = watchPolicy(page)
  const user = unique(info, 'mv')
  await makeUser(baseURL, user, { email: `${user}@example.org` })
  const owner = await api(baseURL, user, password)
  await owner.call('PUT', '/me/timezone', { timeZone: 'Europe/Berlin' })
  const src = (await owner.call('GET', '/pim/collections?kind=calendar')).collections[0].id as number
  const dst = (await owner.call('POST', '/pim/collections', { kind: 'calendar', name: 'Work' })).id as number
  const day = repeating ? '2027-03-26' : '2027-03-27'
  const event = await owner.call('POST', `/pim/calendars/${src}/events`, {
    title: 'Budget review', start: `${day}T09:00:00`, end: `${day}T10:00:00`, timeZone: 'Europe/Berlin',
    ...(repeating && { rrule: 'FREQ=DAILY;COUNT=4' }),
  })
  expect(event.etag).toBeTruthy()
  const path = (id: number) => `/pim/calendars/${id}/events/${encodeURIComponent(event.uri)}`
  const list = async (id: number) => (await owner.call('GET',
    `/pim/events?calendars=${id}&from=2027-03-25T00:00:00Z&to=2027-03-31T00:00:00Z`)).events ?? []
  await signIn(page, user, password)
  await signedIn(page)
  await page.goto('/calendar/day/2027-03-27')
  await page.getByRole('button', { name: /^Budget review,/ }).click()
  const ed = page.getByRole('dialog', { name: 'Edit event' })
  await expect(ed.getByLabel('Title')).toHaveValue(event.title)
  await expect(ed.getByLabel('Starts')).toHaveValue('2027-03-27')
  const writes: Request[] = []
  page.on('request', (r) => {
    if (r.method() !== 'GET' && new URL(r.url()).pathname.startsWith('/api/v1/pim/calendars/')) writes.push(r)
  })
  const save = ed.getByRole('button', { name: 'Save', exact: true })
  const calendar = ed.getByLabel('Calendar', { exact: true })
  await calendar.selectOption(String(dst))
  return { owner, event, src, dst, path, list, writes, ed, save, calendar, policy }
}

test('moving an occurrence waits for confirmation and moves the series without rewriting it', async ({ page, baseURL }, info) => {
  const { owner, event, src, dst, path, list, writes, ed, save, calendar, policy } = await openEvent(page, info, baseURL!, true)
  await save.click()
  const confirm = page.getByRole('dialog', { name: 'Move series' })
  await expect(confirm).toContainText('Move every occurrence of “Budget review” to “Work”?')
  await confirm.getByRole('button', { name: 'Cancel' }).click()
  await expect(confirm).toBeHidden()
  await expect(calendar).toHaveValue(String(dst))
  expect(writes).toHaveLength(0)
  expect(await list(src)).toHaveLength(4)
  expect(await list(dst)).toEqual([])

  await save.click()
  await confirm.getByRole('button', { name: 'Move series' }).click()
  await expect(ed).toBeHidden()
  expect(writes).toHaveLength(1)
  expect(writes[0].method()).toBe('POST')
  expect(new URL(writes[0].url()).pathname).toBe('/api/v1' + path(src) + '/move')
  expect(writes[0].postDataJSON()).toEqual({ to: dst, etag: event.etag })
  expect(await list(src)).toEqual([])
  expect(await list(dst)).toHaveLength(4)
  expect(await owner.call('GET', path(dst))).toMatchObject({
    etag: event.etag, calendarId: dst, start: event.start, end: event.end, rrule: event.rrule,
  })
  await owner.dispose()
  expect(policy).toEqual([])
})

test('a failed edit after a move keeps the draft and retries only at its new location', async ({ page, baseURL }, info) => {
  const { owner, event, src, dst, path, list, writes, ed, save, calendar, policy } = await openEvent(page, info, baseURL!)
  const target = '/api/v1' + path(dst)
  await page.route((url) => url.pathname === target, async (route) => {
    expect(route.request().method()).toBe('PUT')
    await route.fulfill({ status: 503, json: { message: 'Save interrupted' } })
  }, { times: 1 })
  await ed.getByLabel('Title').fill('Revised budget')
  await save.click()
  await expect(ed.getByRole('alert')).toHaveText('Save interrupted')
  await expect(ed.getByRole('alert')).toBeInViewport()
  await expect(ed.getByRole('status')).toContainText('The event moved to “Work”.')
  await expect(ed.getByLabel('Title')).toHaveValue('Revised budget')
  await expect(calendar).toHaveValue(String(dst))
  expect(await list(src)).toEqual([])
  expect(await owner.call('GET', path(dst))).toMatchObject({ title: event.title, etag: event.etag })
  await ed.getByRole('button', { name: 'Close', exact: true }).click()
  const discard = page.getByRole('dialog', { name: 'Discard' })
  await expect(discard).toContainText('The event stays in “Work”.')
  await discard.getByRole('button', { name: 'Cancel' }).click()
  await expect(discard).toBeHidden()
  await save.click()
  await expect(ed).toBeHidden()
  expect(writes.map((r) => [r.method(), new URL(r.url()).pathname])).toEqual([
    ['POST', '/api/v1' + path(src) + '/move'], ['PUT', target], ['PUT', target],
  ])
  for (const r of writes.slice(1)) {
    expect(r.postDataJSON()).toMatchObject({
      event: { title: 'Revised budget', calendarId: dst, uri: event.uri }, scope: 'all', etag: event.etag,
    })
  }
  expect(await owner.call('GET', path(dst))).toMatchObject({ title: 'Revised budget', calendarId: dst })
  await owner.dispose()
  expect(policy).toEqual([])
})

test('a concurrent edit prevents a stale move and leaves both calendars unchanged', async ({ page, baseURL }, info) => {
  const { owner, event, src, dst, path, list, writes, ed, save, calendar, policy } = await openEvent(page, info, baseURL!)
  await ed.getByLabel('Title').fill('My draft')
  const newer = await owner.call('PUT', path(src), { event: { ...event, title: 'Edited elsewhere' }, scope: 'all', etag: event.etag })
  expect(newer.etag).not.toBe(event.etag)
  const response = page.waitForResponse((r) => new URL(r.url()).pathname === '/api/v1' + path(src) + '/move')
  await save.click()
  expect((await response).status()).toBe(412)
  await expect(ed.getByRole('alert')).toContainText(/changed|reload/i)
  await expect(ed.getByLabel('Title')).toHaveValue('My draft')
  await expect(calendar).toHaveValue(String(dst))
  expect(writes).toHaveLength(1)
  expect(writes[0].postDataJSON()).toEqual({ to: dst, etag: event.etag })
  // The stale editor must not be able to delete the new version either.
  await ed.getByRole('button', { name: 'Delete', exact: true }).click()
  const deleting = page.waitForResponse((r) => r.request().method() === 'DELETE' && new URL(r.url()).pathname === '/api/v1' + path(src))
  await page.getByRole('dialog', { name: 'Delete', exact: true }).getByRole('button', { name: 'Delete', exact: true }).click()
  expect((await deleting).status()).toBe(412)
  await expect(ed.getByLabel('Title')).toHaveValue('My draft')
  expect(await owner.call('GET', path(src))).toMatchObject({ title: 'Edited elsewhere', calendarId: src, etag: newer.etag })
  expect(await list(dst)).toEqual([])
  await owner.dispose()
  expect(policy).toEqual([])
})

test('Enter never invites an attendee from a previous query or a longer matching address', async ({ page, baseURL }, info) => {
  const { owner, src, calendar, writes, ed, policy } = await openEvent(page, info, baseURL!)
  await calendar.selectOption(String(src))
  const input = ed.getByLabel('Attendees')
  const address = 'alex@example.org'
  let release!: () => void
  const held = new Promise<void>((resolve) => { release = resolve })
  const slow = (url: URL) => url.pathname === '/api/v1/pim/attendees' && url.searchParams.get('q') === 'ann'
  await page.route((url) => url.pathname === '/api/v1/pim/attendees', async (route) => {
    const url = new URL(route.request().url())
    const query = url.searchParams.get('q')
    if (slow(url)) await held
    const email = query === address ? address + '.uk' : query + '@example.org'
    await route.fulfill({ json: { people: [{ email, name: 'Search result', from: 'user' }] } })
  })
  await input.fill('bob')
  const bob = ed.getByRole('button', { name: /Search result bob@example/ })
  await expect(bob).toBeVisible()
  const requested = page.waitForRequest((r) => slow(new URL(r.url())))
  const response = page.waitForResponse((r) => slow(new URL(r.url())))
  await input.fill('ann')
  await requested
  try {
    await expect(bob).toBeHidden()
    await input.press('Enter')
    await expect(input).toHaveValue('ann')
    await input.fill(address)
    await expect(ed.getByRole('button', { name: /Search result alex@example.org.uk/ })).toBeVisible()
  } finally { release() }
  await (await response).finished()
  await input.press('Enter')
  await expect(ed.getByRole('button', { name: 'Remove ' + address, exact: true })).toBeVisible()
  await expect(ed.locator('.att-list li')).toHaveCount(1)
  await expect(ed.getByRole('listbox')).toBeHidden()
  expect(writes).toEqual([])
  await owner.dispose()
  expect(policy).toEqual([])
})

test('a typed attendee is invited without Enter', async ({ page, baseURL }, info) => {
  const { owner, src, calendar, path, ed, save, policy } = await openEvent(page, info, baseURL!)
  await calendar.selectOption(String(src))
  await ed.getByLabel('Attendees').fill('ana@outside.example')
  await save.click()
  await expect(ed).toBeHidden()
  expect((await owner.call('GET', path(src))).attendees).toMatchObject([{ email: 'ana@outside.example' }])
  await owner.dispose()
  expect(policy).toEqual([])
})

test('a new event opened by a link waits for the calendars and can be saved', async ({ page, baseURL }, info) => {
  const user = unique(info, 'link')
  await makeUser(baseURL!, user, { email: `${user}@example.org` })
  await signIn(page, user, password)
  await signedIn(page)
  await page.route((url) => url.pathname === '/api/v1/pim/collections', async (route) => {
    await new Promise((r) => setTimeout(r, 2000))
    await route.continue()
  })
  await page.goto('/calendar/new?attendee=ana@outside.example')
  const ed = page.getByRole('dialog', { name: 'New event' })
  await ed.getByLabel('Title').fill('With Ana')
  await ed.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(ed).toBeHidden()
  await expect(page.getByText('Event created')).toBeVisible()
})

test.describe('Auckland clock changes', () => {
  test.use({ timezoneId: 'Pacific/Auckland' })

  async function openDay(page: Page, baseURL: string, info: TestInfo, day: string) {
    const user = unique(info, 'nzt')
    await makeUser(baseURL, user, { email: `${user}@example.org` })
    const owner = await api(baseURL, user, password)
    await owner.call('PUT', '/me/timezone', { timeZone: 'Pacific/Auckland' })
    await owner.dispose()
    await signIn(page, user, password)
    await signedIn(page)
    await page.goto('/calendar/day/' + day)
    const create = page.getByRole('main').getByRole('button', { name: 'New event' })
    await expect(create).toBeEnabled()
    return create
  }

  test('a repeated hour saves the first instant and a skipped hour advances the grid selection', async ({ page, baseURL }, info) => {
    const policy = watchPolicy(page)
    const create = await openDay(page, baseURL!, info, '2027-04-04')
    await create.click()
    const ed = page.getByRole('dialog', { name: 'New event' })
    await ed.getByLabel('Title').fill('Clock review')
    await ed.getByLabel('Start time').fill('02:30')
    await ed.getByLabel('End time').fill('03:30')
    const post = page.waitForResponse((r) => r.request().method() === 'POST' && /\/pim\/calendars\/\d+\/events$/.test(new URL(r.url()).pathname))
    await ed.getByRole('button', { name: 'Save', exact: true }).click()
    const saved = await post
    expect(saved.status()).toBe(201)
    expect(saved.request().postDataJSON()).toMatchObject({ timeZone: 'Pacific/Auckland', start: '2027-04-04T02:30:00', end: '2027-04-04T03:30:00' })
    expect(await saved.json()).toMatchObject({ timeZone: 'UTC', start: '2027-04-03T13:30:00', end: '2027-04-03T15:30:00' })
    await page.getByRole('button', { name: /^Clock review, 0?2:30 – 0?3:30/ }).press('Enter')
    const reopened = page.getByRole('dialog', { name: 'Edit event' })
    await expect(reopened.getByLabel('Starts')).toHaveValue('2027-04-03')
    await expect(reopened.getByLabel('Start time')).toHaveValue('13:30')
    await expect(reopened.getByLabel('End time')).toHaveValue('15:30')
    await expect(reopened.getByRole('button', { name: /^UTC/ })).toBeVisible()

    // Click inside the 01:30 half-hour. The suggested end of 02:30 is
    // skipped in spring, so the editor must show 03:30, a real hour later.
    await page.goto('/calendar/day/2027-09-26')
    await expect(create).toBeEnabled()
    const day = page.locator('.tg-col[data-day="2027-09-26"]')
    await page.locator('.tg-body').evaluate((el) => { el.scrollTop = 0 })
    const hour = await day.evaluate((el) => el.clientHeight / 24)
    await day.click({ position: { x: 24, y: hour * 1.75 } })
    await expect(ed.getByLabel('Starts')).toHaveValue('2027-09-26')
    await expect(ed.getByLabel('Start time')).toHaveValue('01:30')
    await expect(ed.getByLabel('End time')).toHaveValue('03:30')
    expect(policy).toEqual([])
  })

  test('a missing grid hour keeps its duration and skipped typed times keep the draft', async ({ page, baseURL }, info) => {
    const policy = watchPolicy(page)
    await openDay(page, baseURL!, info, '2027-09-26')
    const day = page.locator('.tg-col[data-day="2027-09-26"]')
    await page.locator('.tg-body').evaluate((el) => { el.scrollTop = 0 })
    const hour = await day.evaluate((el) => el.clientHeight / 24)
    await day.click({ position: { x: 24, y: hour * 2.75 } })
    const ed = page.getByRole('dialog', { name: 'New event' })
    const start = ed.getByLabel('Start time'), end = ed.getByLabel('End time')
    await expect(start).toHaveValue('03:30')
    await expect(end).toHaveValue('04:30')

    await ed.getByLabel('Title').fill('Spring planning')
    const save = ed.getByRole('button', { name: 'Save', exact: true })
    const alert = ed.getByRole('alert')
    const writes: Request[] = []
    page.on('request', (r) => {
      if (r.method() === 'POST' && /\/pim\/calendars\/\d+\/events$/.test(new URL(r.url()).pathname)) writes.push(r)
    })
    // Moving the start also moves the end by the selected wall length.
    await start.fill('02:30')
    await save.click()
    await expect(alert).toContainText('The start time is skipped')
    await expect(start).toHaveValue('02:30')
    await expect(ed.getByLabel('Title')).toHaveValue('Spring planning')
    await start.fill('01:30')
    await expect(alert).toBeHidden()
    await expect(end).toHaveValue('02:30')
    await save.click()
    await expect(alert).toContainText('The end time is skipped')
    await expect(end).toHaveValue('02:30')
    await expect(ed.getByLabel('Title')).toHaveValue('Spring planning')
    expect(writes).toHaveLength(0)
    await end.fill('03:30')
    await expect(alert).toBeHidden()
    await save.click()
    await expect(ed).toBeHidden()
    await expect(page.getByRole('button', { name: /^Spring planning, 0?1:30 – 0?3:30/ })).toBeVisible()
    expect(writes).toHaveLength(1)
    expect(policy).toEqual([])
  })
})

test('busy times use the displayed wall hours on both daylight-saving transition days', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const user = unique(info, 'bty')
  const bob = unique(info, 'btb')
  await makeUser(baseURL!, user, { email: `${user}@example.org` })
  await makeUser(baseURL!, bob, { displayName: 'Bob Builder', email: `${bob}@example.org` })
  const owner = await api(baseURL!, user, password)
  await owner.call('PUT', '/me/timezone', { timeZone: 'Europe/Berlin' })
  await owner.dispose()
  await signIn(page, user, password)
  await signedIn(page)
  await page.goto('/calendar/day/2027-03-28')
  await page.getByRole('main').getByRole('button', { name: 'New event' }).click()
  const ed = page.getByRole('dialog', { name: 'New event' })
  await ed.getByLabel('Attendees').fill(bob)
  await ed.getByRole('button', { name: new RegExp(`Bob Builder ${bob}@`) }).click()
  for (const [day, from, to, hour] of [['2027-03-28', '05', '19', 11], ['2027-10-31', '06', '20', 13]] as const) {
    const request = page.waitForRequest('**/api/v1/pim/free-busy')
    if (day === '2027-03-28') await ed.getByRole('button', { name: 'Show busy times' }).click()
    else await ed.getByLabel('Starts').fill(day)
    expect((await request).postDataJSON()).toMatchObject({ from: `${day}T${from}:00:00.000Z`, to: `${day}T${to}:00:00.000Z` })
    const grid = ed.getByLabel('Busy times', { exact: true })
    await expect(grid).toBeVisible()
    const track = grid.locator('.fb-track')
    const width = (await track.boundingBox())!.width
    await track.click({ position: { x: width * (hour - 7) / 14, y: 10 } })
    await expect(ed.getByLabel('Start time')).toHaveValue(`${hour}:00`)
    await expect(ed.getByLabel('End time')).toHaveValue(`${hour + 1}:00`)
  }
  // Old suggestions must disappear when availability cannot be loaded
  // for the next day. A manual retry keeps the time and the guest list.
  await page.route('**/api/v1/pim/free-busy', (route) => route.fulfill({ status: 503, json: {} }), { times: 1 })
  await ed.getByLabel('Starts').fill('2027-11-01')
  await expect(ed.getByRole('alert')).toContainText('Couldn’t load busy times')
  await expect(ed.getByLabel('Busy times', { exact: true })).toBeHidden()
  await ed.getByRole('button', { name: 'Try again' }).click()
  await expect(ed.getByLabel('Busy times', { exact: true })).toContainText('Bob Builder')
  await expect(ed.getByLabel('Start time')).toHaveValue('13:00')
  await ed.getByLabel('Attendees').fill(`visitor-${user}@outside.example`)
  await ed.getByLabel('Attendees').press('Enter')
  await expect(ed.getByLabel('Busy times', { exact: true })).toContainText('Free for attendees with known availability')
  await expect(ed.getByLabel('Busy times', { exact: true })).not.toContainText('Free for everyone')
  expect(policy).toEqual([])
})

test('drag preview and save agree across the clock change and a stale drag cannot undo another edit', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const user = unique(info, 'dst')
  await makeUser(baseURL!, user, { email: `${user}@example.org` })
  const owner = await api(baseURL!, user, password)
  await owner.call('PUT', '/me/timezone', { timeZone: 'Europe/Berlin' })
  const src = (await owner.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const event = await owner.call('POST', `/pim/calendars/${src}/events`, {
    title: 'Review', start: '2027-03-27T09:00:00', end: '2027-03-27T10:00:00', timeZone: 'Europe/Berlin',
  })
  const path = `/pim/calendars/${src}/events/${encodeURIComponent(event.uri)}`
  const put = () => page.waitForResponse((r) => r.request().method() === 'PUT' && new URL(r.url()).pathname === '/api/v1' + path)
  await signIn(page, user, password)
  await signedIn(page)
  await page.goto('/calendar/week/2027-03-27')
  const grid = (day: number) => page.locator(`.tg-col[data-day="2027-03-${day}"]`)
  const review = (day: number) => grid(day).getByRole('button', { name: /^Review, 0?9:00 – 10:00/ })
  const drag = async (from: number, to: number) => {
    await expect(review(from)).toBeVisible()
    const box = (await review(from).boundingBox())!
    const target = (await grid(to).boundingBox())!
    await page.mouse.move(box.x + box.width / 2, box.y + 8)
    await page.mouse.down()
    await page.mouse.move(target.x + target.width / 2, box.y + 8, { steps: 6 })
    await expect(review(to)).toBeVisible()
    const saving = put()
    await page.mouse.up()
    return saving
  }
  expect((await drag(27, 28)).ok()).toBe(true)
  const saved = await owner.call('GET', path)
  expect(saved).toMatchObject({ start: '2027-03-28T09:00:00', end: '2027-03-28T10:00:00' })

  // Another device changes the time between grabbing the event and the
  // editor loading its details. The drag was based on the older time.
  await page.reload()
  await expect(review(28)).toBeVisible()
  await page.route((url) => url.pathname === '/api/v1' + path, async (route) => {
    expect(route.request().method()).toBe('GET')
    await owner.call('PUT', path, {
      event: { ...saved, start: '2027-03-28T11:00:00', end: '2027-03-28T12:00:00' }, scope: 'all', etag: saved.etag,
    })
    await route.continue()
  }, { times: 1 })
  expect((await drag(28, 27)).status()).toBe(412)
  await expect(grid(28).getByRole('button', { name: /^Review, 11:00 – 12:00/ })).toBeVisible()
  expect(await owner.call('GET', path)).toMatchObject({ start: '2027-03-28T11:00:00', end: '2027-03-28T12:00:00' })
  await owner.dispose()
  expect(policy).toEqual([])
})
