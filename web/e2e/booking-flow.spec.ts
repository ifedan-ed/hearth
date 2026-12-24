// The public booking page step by step, as people without an account use
// it: a month, a day, a time, the details, the confirmation; with the
// script (steps put in place without a new page), with none at all, by
// keyboard, in another zone, and two people wanting one time. Then the
// owner's preview of it. Desktop, phone and the iPhone (WebKit), light and
// dark. Screenshots booking-*.
import { gzipSync } from 'node:zlib'
import { expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { api, bookerAddress, isPhone, makeUser, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'
import { pickDay, pickTime, way } from './booking'

test.setTimeout(120_000)

const nine = [{ from: '09:00', to: '17:00' }]
const always = Array.from({ length: 7 }, () => nine)

// page makes an owner and their booking page.
async function bookingPage(info: TestInfo, baseURL: string, rules: object = {}) {
  const who = unique(info, 'bflow')
  await makeUser(baseURL, who, { email: `${who}@hearth.test`, displayName: 'Ada Owner' })
  const a = await api(baseURL, who, password)
  await a.call('PUT', '/me/timezone', { timeZone: 'Africa/Lagos' })
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const pg = await a.call('POST', '/appointments/pages', { title: 'Consultation', active: true, calendarId: cal, rules: {
    description: 'A first talk about your plans. Bring drawings if you have them.', durations: [30, 60], location: '', link: '',
    meet: [{ kind: 'call' }, { kind: 'link', link: 'https://meet.example.net/ada' }, { kind: 'place', location: 'Room 4, Main building' }],
    questions: [{ label: 'What would you like to discuss?', required: true }], busyCalendars: [cal], zone: 'Africa/Lagos', weekly: always, overrides: [],
    bufferBefore: 0, bufferAfter: 0, minNotice: 1440, maxPerDay: 0, horizon: 60, step: 30, reminder: 0, ...rules } })
  return { a, pg, who }
}

async function visitor(browser: Browser, info: TestInfo, baseURL: string, more: object = {}) {
  const { viewport, userAgent, deviceScaleFactor, isMobile, hasTouch } = info.project.use
  const ctx = await browser.newContext({ viewport, userAgent, deviceScaleFactor, isMobile, hasTouch, baseURL, timezoneId: 'Europe/London', locale: 'en-GB', ...more })
  const page = await ctx.newPage()
  return { ctx, page, policy: watchPolicy(page) }
}

// Nothing scrolls sideways, and what is pressed is big enough for a thumb.
async function fits(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
  const small = await page.locator('main a, main button:not(.first), main select, main input:not([type=hidden]):not([type=radio]), main textarea, .way > label').evaluateAll((all) => all.flatMap((el) => {
    const r = el.getBoundingClientRect()
    const field = el.matches('input, select, textarea') && parseFloat(getComputedStyle(el).fontSize) < 16
    return r.width && (r.height < 43.5 || r.width < 43.5 || field) ? [`${el.tagName} ${el.textContent} ${Math.round(r.width)}x${Math.round(r.height)}`] : []
  }))
  expect(small).toEqual([])
}

test('a month, a day, a time, the details: one page that keeps its place in the address', async ({ browser, baseURL }, info) => {
  const { a, pg } = await bookingPage(info, baseURL!)
  const { ctx, page, policy } = await visitor(browser, info, baseURL!)
  await page.goto(pg.url)
  await expect(page).toHaveURL(/tz=Europe%2FLondon/)
  const html = await (await ctx.request.get(page.url())).text()
  console.log(`booking page: ${Buffer.byteLength(html)} bytes, ${gzipSync(html).length} gzipped`)
  await expect(page.locator('.days')).toHaveRole('grid')
  await expect(page.getByText('Phone call, video call or in person')).toBeVisible()
  expect(await page.content()).not.toContain('meet.example.net')
  await fits(page)
  await shotThemes(page, info, 'booking-1-month')
  await page.evaluate(() => { Reflect.set(window, 'kept', true) })
  const wide = (await page.locator('main').boundingBox())!.width

  // A day shows its times at once, from the page itself.
  let asked = 0
  page.on('request', (r) => { if (r.url().includes('/p/book/') && !/[?&]m=/.test(r.url())) asked++ })
  const times = await pickDay(page, 3)
  expect(asked).toBe(0)
  await expect(page.locator('#day')).toBeFocused()
  await expect(page).toHaveURL(/[?&]d=\d{4}-\d\d-\d\d/)
  if (!isPhone(info)) await expect.poll(async () => (await page.locator('main').boundingBox())!.width).toBeGreaterThan(wide)
  await fits(page)
  await shotThemes(page, info, 'booking-2-day')

  // A time splits into itself and Next; another one takes its place.
  await times.nth(0).click()
  const label = (await times.nth(2).innerText()).trim()
  // Choosing one moves none of the others.
  const places = () => page.locator('.slots li').evaluateAll((all) => all.map((el) => [(el as HTMLElement).offsetLeft, (el as HTMLElement).offsetTop]))
  const before = await places()
  await times.nth(2).click()
  expect(await places()).toEqual(before)
  await expect(page.locator('.slots .on')).toHaveCount(1)
  await expect(page.locator('.slots .on .slot')).toHaveText(label)
  await expect(page.locator('.slots .next')).toBeFocused()
  await expect(page).toHaveURL(/[?&]t=\d+/)
  await fits(page)
  await shotThemes(page, info, 'booking-3-time')
  // The address alone brings all of it back.
  const address = page.url()
  await page.reload()
  await expect(page.locator('.slots .on .slot')).toHaveText(label)
  const day = await page.locator('#day').innerText()
  await page.evaluate(() => { Reflect.set(window, 'kept', true) })
  await page.locator('.slots .next').click()
  await expect(page.getByRole('heading', { name: 'Your details' })).toBeFocused()
  await expect(page.locator('.when')).toBeInViewport()
  await expect(page.locator('.when')).toContainText(label)
  await expect(page.locator('.when')).toContainText(day.replace(/ \w+$/, ''))
  expect(await page.evaluate(() => Reflect.get(window, 'kept'))).toBe(true)

  // What is typed stays, through the page's Back and the browser's.
  await page.getByLabel('Name').fill('Sam Okafor')
  const sam = bookerAddress('Sam')
  await page.getByLabel('Email').fill(sam)
  await expect(page.getByLabel('Email')).toHaveCSS('font-weight', '400')
  await page.getByRole('button', { name: 'Back to the times' }).click()
  await expect(page.locator('.slots .on .slot')).toHaveText(label)
  await page.locator('.slots .next').click()
  await expect(page.getByLabel('Name')).toHaveValue('Sam Okafor')
  await page.getByLabel('What would you like to discuss?').fill('The garden')
  await page.goBack()
  await expect(page.locator('.days')).toBeVisible()
  await page.goForward()
  await expect(page.getByLabel('What would you like to discuss?')).toHaveValue('The garden')
  await expect(page.getByLabel('Email')).toHaveValue(sam)
  expect(await page.evaluate(() => Reflect.get(window, 'kept'))).toBe(true)

  // The booker picks how to meet; a call asks for their number, starting
  // at where they are, and a number with its own code says the country.
  const ways = page.getByRole('group', { name: 'How to meet' })
  await expect(ways.getByRole('radio', { checked: true })).toHaveCount(0)
  const phone = page.getByLabel('Phone number'), country = page.getByLabel('Country code')
  await expect(phone).toBeHidden()
  await ways.getByRole('radio', { name: /^Video call/ }).check()
  await expect(phone).toBeHidden()
  await ways.getByRole('radio', { name: /^Phone call/ }).check()
  await expect(phone).toHaveAttribute('required', '')
  await expect(country.locator('option:checked')).toHaveText('United Kingdom (+44)')
  await phone.fill('+234 801 234 5678')
  await expect(country).toHaveValue('NG')
  await phone.fill('+1 (202) 555-0142')
  await expect(country).toHaveValue('US')
  await country.selectOption('GB')
  await phone.fill('020 7946 00')
  await fits(page)
  await shotThemes(page, info, 'booking-4-details')
  await page.getByRole('button', { name: 'Book' }).click()
  await expect(page.getByRole('alert')).toHaveText(/^Enter a phone number/)
  await expect(phone).toHaveAttribute('aria-invalid', 'true')
  await expect(page.getByLabel('Name')).toHaveValue('Sam Okafor')
  await phone.fill('020 7946 0000')
  await page.getByRole('button', { name: 'Book' }).click()
  await expect(page.getByRole('status')).toHaveText('Booked')
  await expect(page.getByText('Ada Owner calls you on +44 207 946 0000')).toBeVisible()
  await expect(page.getByRole('link', { name: 'Join meeting' })).toHaveCount(0)
  const google = new URL((await page.getByRole('link', { name: 'Google Calendar' }).getAttribute('href'))!)
  expect(google.searchParams.get('text')).toBe('Consultation with Ada Owner')
  const [booked] = (await a.call('GET', '/appointments/bookings')).bookings
  expect(google.searchParams.get('dates')).toBe([booked.start, booked.end].map((t: string) => new Date(t).toISOString().replace(/[-:]|\.\d+/g, '')).join('/'))
  expect(new URL(address).searchParams.get('t')).toBe(String(Date.parse(booked.start) / 1000))
  const ics = await ctx.request.get((await page.getByRole('link', { name: 'Calendar file' }).getAttribute('href'))!)
  expect(await ics.text()).toContain('BEGIN:VEVENT')
  await fits(page)
  await shotThemes(page, info, 'booking-5-booked')

  // Moving it: the same calendar, and one button.
  await page.getByRole('link', { name: 'Reschedule' }).click()
  await expect(page.getByText(/^Now: /)).toBeVisible()
  await pickTime(page, 4)
  await expect(page.getByLabel('Name')).toHaveCount(0)
  await shotThemes(page, info, 'booking-6-move')
  await page.getByRole('button', { name: 'Move here' }).click()
  await expect(page.getByRole('status')).toHaveText('Moved')
  await page.getByRole('link', { name: 'Cancel' }).click()
  await expect(page.getByRole('heading', { name: 'Cancel this booking?' })).toBeVisible()
  await fits(page)
  expect(policy).toEqual([])
  await ctx.close()
  await a.dispose()
})

test('booking works with scripts off, and a time taken meanwhile keeps what was typed', async ({ browser, baseURL }, info) => {
  const { a, pg } = await bookingPage(info, baseURL!)
  const { ctx, page } = await visitor(browser, info, baseURL!, { javaScriptEnabled: false })
  await page.goto(pg.url + '?tz=Europe%2FLondon')
  const month = await page.locator('#month').innerText()
  await page.getByRole('link', { name: 'Next month' }).click()
  await expect(page.locator('#month')).not.toHaveText(month)
  await page.locator('.days .free').nth(1).click()
  // A page of its own, opened at the times and not at its top.
  await expect(page.locator('#day')).toBeInViewport()
  const slots = page.locator('.slots .slot')
  const before = await slots.count(), taken = (await slots.nth(1).innerText()).trim()
  await slots.nth(1).click()
  await expect(page.locator('.slots .next')).toBeInViewport()
  await page.getByRole('link', { name: 'Next, ' + taken }).click()
  await page.getByLabel('Name').fill('Bo Lind')
  await page.getByLabel('Email').fill(bookerAddress('Bo'))
  await page.getByLabel('What would you like to discuss?').fill('Roof & <walls>')
  await expect(page.getByLabel('Phone number')).toBeHidden()
  await page.getByRole('radio', { name: /^Phone call/ }).check()
  await page.getByLabel('Country code').selectOption('NG')
  await page.getByLabel('Phone number').fill('0801 234 5678')

  // Someone else books it first.
  const other = await visitor(browser, info, baseURL!)
  await other.page.goto(page.url())
  await other.page.getByLabel('Name').fill('Sam Okafor')
  await other.page.getByLabel('Email').fill(bookerAddress('Sam'))
  await other.page.getByLabel('What would you like to discuss?').fill('The garden')
  await other.page.getByRole('radio', { name: /^In person/ }).check()
  await other.page.getByRole('button', { name: 'Book' }).click()
  await expect(other.page.getByRole('status')).toHaveText('Booked')
  await expect(other.page.getByText('Room 4, Main building').first()).toBeVisible()
  await other.ctx.close()

  await page.getByRole('button', { name: 'Book' }).click()
  await expect(page.getByRole('alert')).toContainText('no longer free')
  await expect(slots).toHaveCount(before - 1)
  await expect(slots.filter({ hasText: taken })).toHaveCount(0)
  await fits(page)
  await shotThemes(page, info, 'booking-7-taken')
  // Another month and back, then another time: nothing is typed twice.
  await page.getByRole('button', { name: 'Previous month' }).click()
  await page.getByRole('button', { name: 'Next month' }).click()
  await page.locator('.days .free').nth(1).click()
  await slots.nth(3).click()
  await page.getByRole('button', { name: /^Next, / }).click()
  await expect(page.getByLabel('Name')).toHaveValue('Bo Lind')
  await expect(page.getByLabel('Phone number')).toHaveValue('0801 234 5678')
  await expect(page.getByLabel('Country code')).toHaveValue('NG')
  await expect(page.getByLabel('What would you like to discuss?')).toHaveValue('Roof & <walls>')
  // Enter in a field books; it is not the Back button.
  await page.getByLabel('Email').press('Enter')
  await expect(page.getByRole('status')).toHaveText('Booked')
  const names = (await a.call('GET', '/appointments/bookings')).bookings.map((b: { name: string }) => b.name).sort()
  expect(names).toEqual(['Bo Lind', 'Sam Okafor'])
  await ctx.close()
  await a.dispose()
})

test('two people press Book for one time together: one is booked, the other picks again', async ({ browser, baseURL }, info) => {
  const { a, pg } = await bookingPage(info, baseURL!, { meet: undefined, questions: [], durations: [30] })
  const people = await Promise.all(['Sam', 'Bo'].map(async (name) => {
    const v = await visitor(browser, info, baseURL!)
    await v.page.goto(pg.url)
    // The second time of a day that has two: late in the day the first
    // day has one alone, and none is left to pick again.
    await pickTime(v.page, 1)
    await v.page.getByLabel('Name').fill(name)
    await v.page.getByLabel('Email').fill(bookerAddress(name))
    return { ...v, name }
  }))
  await Promise.all(people.map((v) => v.page.getByRole('button', { name: 'Book' }).click()))
  await Promise.all(people.map((v) => expect(v.page.getByRole('status').or(v.page.getByRole('alert'))).toBeVisible()))
  const late = (await people[0].page.getByRole('alert').count()) ? people[0] : people[1]
  await expect(late.page.getByRole('alert')).toContainText('what you typed is kept')
  await late.page.locator('.slots .slot').first().click()
  await late.page.locator('.slots .next').click()
  await expect(late.page.getByLabel('Name')).toHaveValue(late.name)
  await late.page.getByRole('button', { name: 'Book' }).click()
  await expect(late.page.getByRole('status')).toHaveText('Booked')
  const list = (await a.call('GET', '/appointments/bookings')).bookings
  expect(new Set(list.map((b: { start: string }) => b.start)).size).toBe(2)
  for (const v of people) {
    expect(v.policy.filter((m) => !m.includes('409'))).toEqual([])
    await v.ctx.close()
  }
  await a.dispose()
})

test('the calendar by keyboard, and in another zone and clock', async ({ browser, baseURL }, info) => {
  const { a, pg } = await bookingPage(info, baseURL!, { zone: 'UTC' })
  const { ctx, page, policy } = await visitor(browser, info, baseURL!, { locale: 'en-US', timezoneId: 'America/New_York' })
  await page.goto(pg.url)
  await expect(page.locator('html')).toHaveAttribute('data-zone', 'America/New_York')
  // American weeks and clocks.
  await expect(page.locator('.days th').first()).toHaveText('Sun')
  await expect(page.locator('.zone')).toContainText(/America\/New York · \d{1,2}:\d\d [ap]m/)
  // The calendar is one stop, at the first free day.
  const stops = page.locator('.days [data-day][tabindex="0"]')
  await expect(stops).toHaveCount(1)
  await stops.focus()
  const at = () => page.evaluate(() => document.activeElement?.getAttribute('data-day') ?? '')
  const first = await at()
  const plus = (d: string, n: number) => new Date(Date.parse(d) + n * 86_400_000).toISOString().slice(0, 10)
  // Through every day, months turning by themselves, disabled days too.
  let day = first
  for (const [key, by] of [['ArrowRight', 1], ['ArrowDown', 7], ['ArrowDown', 7], ['ArrowDown', 7], ['ArrowDown', 7], ['ArrowLeft', -1], ['ArrowUp', -7]] as const) {
    await page.keyboard.press(key)
    day = plus(day, by)
    await expect.poll(at).toBe(day)
  }
  await expect(stops).toHaveCount(1)
  await page.keyboard.press('Home')
  // The week's first day, or the month's when the week began before it.
  day = [plus(day, -new Date(day).getUTCDay()), day.slice(0, 8) + '01'].sort()[1]
  await expect.poll(at).toBe(day)
  await page.keyboard.press('PageDown')
  await expect.poll(async () => (await at()).slice(0, 7)).toBe(new Date(Date.UTC(+day.slice(0, 4), +day.slice(5, 7), 1)).toISOString().slice(0, 7))
  await page.keyboard.press('PageUp')
  await expect.poll(async () => (await at()).slice(0, 7)).toBe(day.slice(0, 7))
  const free = page.locator('.days .free').first()
  await free.focus()
  await page.keyboard.press('Enter')
  await expect(page.locator('#day')).toBeFocused()
  await expect(free).toHaveAttribute('aria-current', 'true')
  await expect(page.locator('.slots .slot').first()).toHaveText(/^\d{1,2}:\d\d [ap]m$/)
  await page.keyboard.press('Tab')
  await page.keyboard.press('Enter')
  await expect(page.locator('.slots .next')).toBeFocused()

  // The zone: chosen from a list with the time in each, back to the day.
  await page.getByRole('link', { name: 'Change time zone' }).click()
  await expect(page.getByRole('heading', { name: 'Time zone' })).toBeFocused()
  await page.getByText('Asia', { exact: true }).click()
  await fits(page)
  await shotThemes(page, info, 'booking-8-zones')
  await page.getByRole('link', { name: /^Tokyo/ }).click()
  await expect(page.locator('.zone')).toContainText('Asia/Tokyo')
  await expect(page).toHaveURL(/tz=Asia%2FTokyo/)
  if (isPhone(info)) {
    await page.setViewportSize({ width: 320, height: 568 })
    await pickDay(page)
    await fits(page)
  }
  expect(policy).toEqual([])
  await ctx.close()
  await a.dispose()
})

test('the owner sees the page as visitors will before saving it', async ({ page, baseURL }, info) => {
  const { a, pg, who } = await bookingPage(info, baseURL!)
  await a.dispose()
  const policy = watchPolicy(page)
  if (!isPhone(info)) await page.setViewportSize({ width: 1600, height: 1000 })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/appointments/pages/${pg.id}`)
  if (isPhone(info)) await page.getByRole('button', { name: 'Preview', exact: true }).click()
  const inside = page.frameLocator('iframe[title="Preview of the booking page"]')
  await expect(inside.locator('h1')).toHaveText('Consultation')
  await expect(inside.locator('.slots li').first()).toBeVisible()
  if (!isPhone(info)) {
    await page.getByLabel('Name', { exact: true }).fill('First talk')
    await way(page, 'In person').uncheck()
    await expect(inside.locator('h1')).toHaveText('First talk')
    await expect(inside.locator('.facts')).not.toContainText('in person')
    // While someone types, the page shown is never blank and stays where
    // it was scrolled to: the next one takes its place only once drawn.
    // Found and read in one step: a locator finds the frames first and
    // reads them a moment later, when one may have been replaced.
    const seen = () => page.evaluate(() => [...document.querySelectorAll<HTMLIFrameElement>('iframe[title="Preview of the booking page"]')].map((f) => {
      const w = f.contentWindow!
      return { drawn: !!w.document.querySelector('h1'), y: Math.round(w.scrollY), visible: getComputedStyle(f).visibility }
    }))
    await page.locator('iframe[title="Preview of the booking page"]').evaluate((f) => (f as HTMLIFrameElement).contentWindow!.scrollTo(0, 150))
    const at = (await seen())[0].y
    // How far it goes depends on the first day's times left, by the hour.
    expect(at).toBeGreaterThan(20)
    for (const t of ['First talk a', 'First talk ab', 'First talk abc']) {
      await page.getByLabel('Name', { exact: true }).fill(t)
      for (let i = 0; i < 12; i++) {
        expect(await seen()).toEqual([{ drawn: true, y: at, visible: 'visible' }])
        await page.waitForTimeout(60)
      }
      await expect(inside.locator('h1')).toHaveText(t)
    }
    expect((await seen())[0].y).toBe(at)
    // The end of the link takes what an address can hold.
    await page.getByLabel('End of the link').fill('1700 Big Ave')
    await expect(page.getByLabel('End of the link')).toHaveValue('1700-big-ave')
  }
  await page.getByRole('tab', { name: 'Details' }).click()
  await expect(inside.locator('.ways')).toBeVisible()
  // Safari's engine puts the screenshot tool's stylesheet into the frame
  // too, which refuses it; watchPolicy's mark needs a script, and the
  // frame runs none. The page's own style is judged before the pictures.
  expect(policy).toEqual([])
  await shotThemes(page, info, 'booking-9-preview')
  await page.getByRole('tab', { name: 'Booked' }).click()
  await expect(inside.locator('.done')).toHaveText('Booked')
  // Opened by itself, elsewhere than in the editor, it is refused.
  const refused = await page.goto('/api/v1/appointments/preview?step=time&draft=%7B%7D')
  expect(refused!.status()).toBe(403)
  expect(policy.filter((m) => !m.includes('403') && !m.startsWith('Refused to apply a stylesheet'))).toEqual([])
})
