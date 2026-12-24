// Interview days (docs/interviews-plan.md; internal/interviews), at desktop
// and phone size and on an iPhone: a day is set up by hand from nothing to
// its links, a place is changed by hand and a clash is said; then, by their
// links and with nobody signed in, an applicant and an interviewer see
// their own part. With E2E_CALLS=1 both come into the interview that is on
// and see each other. Pictures interviews-*.
import { expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { audit, type Known } from './a11y'
import { chromeArgs } from './calls'
import { api, expectInside, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test.use({ locale: 'en-US', timezoneId: 'America/New_York' })
test.use({ launchOptions: async ({ browserName }, use) => { await use(browserName === 'chromium' ? { args: chromeArgs } : {}) } })

const known: Known[] = [{ rule: 'color-contrast', target: /\.avatar/, reason: 'the shared avatar, beside its name' }]

const applicants = ['Amara Osei', 'Lucas Meyer', 'Hana Sato', 'Noah Brandt', 'Leila Haddad', 'Mateo Ruiz', 'Grace Lin', 'Omar Farouk']
const rooms = [['Dr. Priya Nair'], ['Dr. Sam Okafor'], ['Dr. Helen Fischer', 'Dr. Tom Reid'], ['Dr. Ines Costa']]
const address = (name: string) => `${name.replace('Dr. ', '').split(' ')[0].toLowerCase()}@example.org`

async function tidy(page: Page, info: TestInfo, scope: string) {
  for (const card of await page.locator(`${scope} .card`).all()) await expectInside(card)
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
  if (isPhone(info)) for (const b of await page.locator(`${scope} .btn:visible`).all()) expect((await b.boundingBox())!.height).toBeGreaterThanOrEqual(43.5)
  expect((await audit(page, info, 'interviews', known, scope)).fresh).toEqual([])
}

// closing leaves a dialog that is a page on a phone.
const back = (page: Page, name: string) => page.getByRole('dialog', { name }).getByRole('button', { name: /^(Back|Close)$/ }).first().click()

test('a day set up from nothing', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const phone = isPhone(info)
  const policy = watchPolicy(page)
  const who = unique(info, 'iv')
  await makeUser(baseURL!, who, { displayName: 'Alex Morgan' })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/meetings')
  await page.getByRole('navigation', { name: 'Meetings' }).getByRole('link', { name: 'Interviews' }).click()
  await expect(page.getByText('No interview days')).toBeVisible()
  await page.getByRole('button', { name: 'New interview day' }).click()
  const fresh = page.getByRole('dialog', { name: 'New interview day' })
  await fresh.getByLabel('Name').fill('Residency interviews')
  await fresh.getByLabel('Date').fill('2032-01-14')
  await fresh.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Residency interviews' })).toBeVisible()
  await expect(page.getByText('Wednesday, January 14, 2032')).toBeVisible()

  // Rooms, the third with two interviewers.
  if (phone) await page.getByRole('button', { name: 'Rooms' }).click()
  for (const [i, people] of rooms.entries()) {
    await page.getByRole('button', { name: 'Add room' }).click()
    const dlg = page.getByRole('dialog', { name: 'New room' })
    await expect(dlg.getByLabel('Room', { exact: true })).toHaveValue(`Room ${i + 1}`)
    for (const [n, name] of people.entries()) {
      if (n > 0) await dlg.getByRole('button', { name: 'Add interviewer' }).click()
      const one = dlg.getByRole('group', { name: `Interviewer ${n + 1}` })
      await one.getByLabel('Interviewer', { exact: true }).fill(name)
      await one.getByLabel('Email').fill(address(name))
    }
    if (i === 2) await shot(page, info, 'interviews-room')
    await dlg.getByRole('button', { name: 'Save' }).last().click()
    await expect(dlg).toBeHidden()
    if (phone && i < rooms.length - 1) await page.getByRole('button', { name: 'Rooms' }).click()
  }

  // Applicants, pasted.
  if (phone) await page.getByRole('button', { name: 'Applicants' }).click()
  await page.getByRole('button', { name: 'Add applicants' }).click()
  const add = page.getByRole('dialog', { name: 'Add applicants' })
  await add.getByLabel(/^Name, email/).fill(applicants.map((n) => `${n}, ${address(n)}`).join('\n'))
  await shot(page, info, 'interviews-applicants')
  await add.getByRole('button', { name: 'Add 8' }).last().click()
  await expect(add).toBeHidden()

  // Noah never meets Dr. Nair.
  if (phone) await page.getByRole('button', { name: 'Applicants' }).click()
  await page.getByRole('button', { name: /^Noah Brandt/ }).click()
  const noah = page.getByRole('dialog', { name: 'Noah Brandt' })
  await noah.getByLabel('Dr. Priya Nair').check()
  await shot(page, info, 'interviews-applicant')
  await noah.getByRole('button', { name: 'Save' }).last().click()
  await expect(noah).toBeHidden()

  await page.getByRole('button', { name: 'Work out timetable' }).click()
  await expect(page.getByText('No clashes')).toBeVisible()
  if (phone) {
    await expect(page.locator('.iv-table .iv-press')).toHaveCount(8)
    await page.getByLabel('Room', { exact: true }).selectOption({ label: 'Room 3: Dr. Fischer, Dr. Reid' })
  } else {
    // Eight applicants in four rooms, one of them kept from one room.
    await expect(page.locator('.iv-seat:not(.iv-free)')).toHaveCount(31)
  }
  await shot(page, info, 'interviews-day')
  await tidy(page, info, '.iv')

  // By hand into two rooms at one time: said, and mended.
  const seat = (time: string, room: string) => phone ? page.locator('.iv-table li', { hasText: time }).getByRole('button') : page.getByRole('button', { name: new RegExp(`^${time}, ${room}:`) })
  if (phone) await page.getByLabel('Room', { exact: true }).selectOption({ index: 1 })
  await seat('9:30 AM', 'Room 2').click()
  const pick = page.getByRole('dialog', { name: '9:30 AM, Room 2' })
  await expect(pick).toBeVisible()
  await shot(page, info, 'interviews-place')
  await pick.getByRole('button', { name: /at this time/ }).first().click()
  await expect(pick).toBeHidden()
  await expect(page.getByText('Clashes', { exact: true })).toBeVisible()
  await expect(page.getByText(/^Also in Room/).first()).toBeVisible()
  await shot(page, info, 'interviews-clash')
  await seat('9:30 AM', 'Room 2').click()
  await pick.getByRole('button', { name: 'Free' }).click()
  await expect(page.getByText('No clashes')).toBeVisible()

  // The times: another start moves every round, on its own.
  if (phone) await page.getByRole('button', { name: 'Times' }).click()
  await page.getByLabel('First interview').fill('10:00')
  await page.getByLabel('First interview').blur()
  if (phone) await back(page, 'Times')
  await expect(seat('10:00 AM', 'Room 2')).toBeVisible()
  await page.reload()
  await expect(seat('10:00 AM', 'Room 2')).toBeVisible()

  await page.goto('/meetings/interviews')
  await expect(page.getByText('8 applicants · 5 interviewers')).toBeVisible()
  await shot(page, info, 'interviews-list')
  await tidy(page, info, '.mtg')
  expect(policy).toEqual([])
})

// A day held now: the third round began two minutes ago. Its zone is the
// one where that is about noon, so no test runs over midnight.
// ago: how many minutes ago that round began; 20 is its length. welcome: the
// welcome is what is on, ago minutes old, and the interviews come later.
async function heldNow(baseURL: string, info: TestInfo, ago = 2, welcome = false) {
  const who = unique(info, 'ivn')
  await makeUser(baseURL, who, { displayName: 'Alex Morgan' })
  const a = await api(baseURL, who, password)
  const utc = new Date()
  // Never Chicago's own time, where the visitors are: their page names their
  // zone only when it is another than the day's.
  let ahead = 12 - utc.getUTCHours()
  const chicago = Number(new Intl.DateTimeFormat('en-US', { timeZone: 'America/Chicago', timeZoneName: 'shortOffset' }).formatToParts(utc).find((x) => x.type === 'timeZoneName')!.value.replace('GMT', ''))
  if (ahead === chicago) ahead++
  const there = new Date(utc.getTime() + ahead * 3_600_000)
  const minute = there.getUTCHours() * 60 + there.getUTCMinutes()
  const zone = `Etc/GMT${ahead > 0 ? '-' : '+'}${Math.abs(ahead)}`
  const d = await a.call('POST', '/interviews', { title: 'Residency interviews', day: there.toISOString().slice(0, 10), zone: ahead ? zone : 'UTC' })
  const at = `/interviews/${d.id}`
  await a.call('PUT', at, { title: d.title, day: d.day, zone: d.zone, starts: welcome ? minute + 60 : minute - 50 - ago, length: 20, gap: 5, each: 0,
    events: [{ id: 0, title: 'Welcome', starts: welcome ? minute - ago : minute - 120, length: 30, who: 'everyone', video: true, quiet: true }, { id: 0, title: 'Social hour', starts: minute + 150, length: 60, who: 'applicants', video: true }] })
  for (const [i, people] of rooms.entries()) await a.call('POST', `${at}/rooms`, { name: `Room ${i + 1}`, people: people.map((name) => ({ name, email: address(name) })) })
  await a.call('POST', `${at}/applicants`, { people: applicants.map((name) => ({ name, email: address(name) })) })
  const day = await a.call('POST', `${at}/timetable`)
  await a.dispose()
  return { ...day, who } as { who: string;  id: number; rooms: { id: number; people: { name: string; link: string }[] }[]; applicants: { id: number; name: string; link: string }[]; places: { room: number; round: number; applicant: number }[] }
}

async function visitor(browser: Browser, info: TestInfo, baseURL: string, link: string) {
  const { defaultBrowserType: _, ...opts } = info.project.use as Record<string, unknown> & { defaultBrowserType?: string }
  const ctx = await browser.newContext({ ...opts, baseURL, locale: 'en-US', timezoneId: 'America/Chicago' })
  const page = await ctx.newPage()
  const policy = watchPolicy(page)
  await page.goto(new URL(link).pathname)
  return { ctx, page, policy }
}

test('a link opens its own part of the day, and its calls', async ({ browser, baseURL }, info) => {
  test.setTimeout(120_000)
  const day = await heldNow(baseURL!, info)
  const person = (round: number) => day.applicants.find((a) => a.id === day.places.find((p) => p.room === day.rooms[0].id && p.round === round)!.applicant)!
  const now = person(2)
  const later = person(3)

  // Waiting for the next round: what is next, and nothing of anybody else.
  const waits = await visitor(browser, info, baseURL!, later.link)
  await expect(waits.page.getByRole('heading', { level: 1, name: later.name })).toBeVisible()
  await expect(waits.page.getByRole('region', { name: 'Next' }).getByText(/^In \d+ min$/)).toBeVisible()
  await expect(waits.page.getByText('Chicago time')).toBeVisible()
  await expect(waits.page.getByRole('button', { name: 'Join' })).toHaveCount(0)
  await shot(waits.page, info, 'interviews-mine-waiting')
  await tidy(waits.page, info, '.iv-page')
  for (const a of day.applicants) if (a.name !== later.name) await expect(waits.page.getByText(a.name)).toHaveCount(0)
  expect(waits.policy).toEqual([])
  await waits.ctx.close()

  const applicant = await visitor(browser, info, baseURL!, now.link)
  await expect(applicant.page.getByRole('region', { name: 'Next' }).getByRole('heading', { name: 'Dr. Priya Nair' })).toBeVisible()
  if (!process.env.E2E_CALLS_PORT) {
    // A timetable without video says what is on all the same.
    await expect(applicant.page.getByRole('region', { name: 'Next' }).getByText(/^Now, /)).toBeVisible()
    await expect(applicant.page.getByRole('button', { name: 'Join' })).toHaveCount(0)
    await applicant.ctx.close()
    return
  }
  await shot(applicant.page, info, 'interviews-mine-now')
  const doctor = await visitor(browser, info, baseURL!, day.rooms[0].people[0].link)
  await expect(doctor.page.getByRole('region', { name: 'Next' }).getByRole('heading', { name: now.name })).toBeVisible()
  await shot(doctor.page, info, 'interviews-mine-interviewer')
  await doctor.page.getByRole('button', { name: 'Join', exact: true }).click()
  await applicant.page.getByRole('button', { name: 'Join', exact: true }).click()
  const call = (p: Page) => p.getByRole('dialog', { name: 'Call: Interview, Room 1' })
  await expect(call(doctor.page).getByText(`${now.name} (guest)`).first()).toBeVisible({ timeout: 40_000 })
  await expect(call(applicant.page).getByText('Dr. Priya Nair (guest)').first()).toBeVisible({ timeout: 40_000 })
  await shot(doctor.page, info, 'interviews-call')
  // A reload comes back into it; Leave gives the timetable, and Join again.
  await applicant.page.reload()
  await expect(call(applicant.page).getByText('Dr. Priya Nair (guest)').first()).toBeVisible({ timeout: 40_000 })
  await call(applicant.page).getByRole('button', { name: 'Leave' }).click()
  await expect(call(applicant.page)).toBeHidden()
  await expect(applicant.page.getByRole('button', { name: 'Join', exact: true })).toBeVisible()
  expect(applicant.policy).toEqual([])
  expect(doctor.policy).toEqual([])
  await applicant.ctx.close()
  await doctor.ctx.close()
})

// The third round is about to end: the interviewer is told, adds two
// minutes, finishes; the applicant is back on their page, and the page takes
// the interviewer on to the next call by itself.
test('an interview comes to its end', async ({ browser, baseURL }, info) => {
  test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs it with a real LiveKit')
  test.setTimeout(150_000)
  const day = await heldNow(baseURL!, info, 18)
  const person = (round: number) => day.applicants.find((a) => a.id === day.places.find((p) => p.room === day.rooms[0].id && p.round === round)!.applicant)!
  const doctor = await visitor(browser, info, baseURL!, day.rooms[0].people[0].link)
  const applicant = await visitor(browser, info, baseURL!, person(2).link)
  const call = (p: Page) => p.getByRole('dialog', { name: 'Call: Interview, Room 1' })
  await applicant.page.getByRole('button', { name: 'Join', exact: true }).click()
  await doctor.page.getByRole('button', { name: 'Join', exact: true }).click()
  await expect(call(doctor.page).getByText(`${person(2).name} (guest)`).first()).toBeVisible({ timeout: 40_000 })
  await expect(call(doctor.page).getByText('Less than 2 minutes left')).toBeVisible({ timeout: 15_000 })
  await expect(call(doctor.page).getByText(new RegExp(`^Next at .*: ${person(3).name}$`))).toBeVisible()
  // Nothing of it on the applicant's side.
  await expect(call(applicant.page).getByText('minutes left')).toHaveCount(0)
  await expect(call(applicant.page).getByRole('button', { name: 'Finish' })).toHaveCount(0)
  await shot(doctor.page, info, 'interviews-2-soon')
  await call(doctor.page).getByRole('button', { name: '2 more minutes' }).click()
  await expect(call(doctor.page).getByText('Less than 2 minutes left')).toHaveCount(0)
  await shot(doctor.page, info, 'interviews-2-time')
  await call(doctor.page).getByRole('button', { name: 'Finish' }).click()
  await expect(call(applicant.page)).toBeHidden({ timeout: 20_000 })
  await expect(applicant.page.getByRole('region', { name: 'Next' }).getByText('Opens by itself at')).toBeVisible()
  await shot(applicant.page, info, 'interviews-2-between')
  await expect(call(doctor.page).getByText(person(3).name).first()).toBeVisible({ timeout: 30_000 })
  await expect(call(doctor.page).getByText(`${person(2).name} (guest)`)).toHaveCount(0)
  // Somebody who is there when a call is open is led straight in.
  const other = await visitor(browser, info, baseURL!, day.rooms[1].people[0].link)
  await other.page.getByRole('button', { name: 'Join', exact: true }).click()
  const second = other.page.getByRole('dialog', { name: 'Call: Interview, Room 2' })
  await expect(second).toBeVisible({ timeout: 30_000 })
  for (const v of [doctor, applicant, other]) {
    expect(v.policy).toEqual([])
    await v.ctx.close()
  }
})

// Nobody presses Finish: when the next round begins, both pages go on by
// themselves, the interviewer's into the next call and the applicant's out of
// this one. At one size, as it waits for the clock.
test('the next round begins, and the pages go on by themselves', async ({ browser, baseURL }, info) => {
  test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs it with a real LiveKit')
  test.skip(info.project.name !== 'desktop', 'the clock is the same at every size')
  test.setTimeout(240_000)
  // Times are whole minutes: begin early in one, so the last minute of the
  // round is long enough to join in.
  const into = Date.now() % 60_000
  if (into > 15_000) await new Promise((r) => setTimeout(r, 60_000 - into))
  const day = await heldNow(baseURL!, info, 24)
  const person = (round: number) => day.applicants.find((a) => a.id === day.places.find((p) => p.room === day.rooms[0].id && p.round === round)!.applicant)!
  const doctor = await visitor(browser, info, baseURL!, day.rooms[0].people[0].link)
  const before = await visitor(browser, info, baseURL!, person(2).link)
  const after = await visitor(browser, info, baseURL!, person(3).link)
  const call = (p: Page) => p.getByRole('dialog', { name: 'Call: Interview, Room 1' })
  await after.page.getByRole('button', { name: 'I am here' }).click()
  await before.page.getByRole('button', { name: 'Join', exact: true }).click()
  await doctor.page.getByRole('button', { name: 'Join', exact: true }).click()
  await expect(call(doctor.page).getByText(`${person(2).name} (guest)`).first()).toBeVisible({ timeout: 25_000 })
  await expect(call(doctor.page).getByText('Time is up')).toBeVisible()
  await expect(call(doctor.page).getByText(`${person(3).name} (guest)`).first()).toBeVisible({ timeout: 90_000 })
  await expect(call(doctor.page).getByText(`${person(2).name} (guest)`)).toHaveCount(0)
  await expect(call(after.page).getByText('Dr. Priya Nair (guest)').first()).toBeVisible()
  await expect(call(before.page)).toBeHidden()
  for (const v of [doctor, before, after]) {
    expect(v.policy).toEqual([])
    await v.ctx.close()
  }
})

// The organiser on the day: one room in its call, one applicant missing and
// somebody there brought in, a message on their page, a round ended.
test('the day as its organiser sees it', async ({ page, browser, baseURL }, info) => {
  test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs it with a real LiveKit')
  test.setTimeout(150_000)
  const day = await heldNow(baseURL!, info, 6)
  const person = (room: number, round: number) => day.applicants.find((a) => a.id === day.places.find((p) => p.room === day.rooms[room].id && p.round === round)!.applicant)!
  const policy = watchPolicy(page)
  await signIn(page, day.who, password)
  await signedIn(page)
  const come = async (link: string) => {
    const v = await visitor(browser, info, baseURL!, link)
    await v.page.getByRole('button', { name: 'Join', exact: true }).click()
    await expect(v.page.getByRole('dialog', { name: /^Call: Interview/ })).toBeVisible({ timeout: 40_000 })
    return v
  }
  const doctor = await come(day.rooms[0].people[0].link)
  const applicant = await come(person(0, 2).link)
  const other = await come(day.rooms[1].people[0].link)
  const waits = await visitor(browser, info, baseURL!, person(0, 3).link)
  await waits.page.getByRole('button', { name: 'I am here' }).click()
  await expect(waits.page.getByText('Opens by itself at')).toBeVisible()
  await waits.page.getByRole('button', { name: 'Message the organiser' }).click()
  await waits.page.getByLabel('Message to the organiser').fill('My camera works now')
  await waits.page.getByRole('button', { name: 'Send' }).click()

  await page.goto(`/meetings/interviews/${day.id}/today`)
  const card = (n: number) => page.locator('.iv-cards > li').nth(n)
  await expect(card(0).getByText('In the call')).toHaveCount(2, { timeout: 30_000 })
  await expect(card(1).getByText('min without applicant')).toBeVisible()
  await expect(page.getByText('Round 3 of 8')).toBeVisible()
  await expect(page.getByRole('region', { name: 'Now' }).getByText('Next round')).toBeVisible()
  await expect(page.getByRole('region', { name: 'Messages' }).getByText('My camera works now')).toBeVisible()
  await shot(page, info, 'interviews-3-today')
  await tidy(page, info, '.iv')

  // Everybody in room 1 reads it.
  await card(0).getByRole('button', { name: 'Message' }).click()
  const tell = page.getByRole('dialog', { name: 'Message Room 1' })
  await tell.getByLabel('Message').fill('We start the next round on time')
  await tell.getByRole('button', { name: 'Send' }).click()
  await expect(applicant.page.getByText('We start the next round on time')).toBeVisible({ timeout: 20_000 })
  await shot(applicant.page, info, 'interviews-3-words')
  await applicant.page.getByRole('button', { name: 'Dismiss' }).click()
  await expect(applicant.page.getByText('We start the next round on time')).toHaveCount(0)

  // The one who waits comes into room 2, whose applicant is not there; their
  // page takes them, and its interviewer, into the same call by itself.
  await page.getByRole('button', { name: 'Bring to Room 2' }).click()
  await expect(card(1).getByText(person(0, 3).name)).toBeVisible()
  await expect(other.page.getByRole('dialog', { name: 'Call: Interview, Room 2' }).getByText(`${person(0, 3).name} (guest)`).first()).toBeVisible({ timeout: 50_000 })
  await expect(card(1).getByText('In the call')).toHaveCount(2, { timeout: 30_000 })

  await card(0).getByRole('button', { name: 'End round' }).click()
  await page.getByRole('dialog', { name: 'End interview' }).getByRole('button', { name: 'End interview' }).click()
  await expect(card(0).getByText(/^Next at/)).toBeVisible()
  await expect(applicant.page.getByRole('dialog', { name: /^Call: / })).toBeHidden({ timeout: 20_000 })
  for (const v of [doctor, applicant, other, waits]) {
    expect(v.policy).toEqual([])
    await v.ctx.close()
  }
  expect(policy).toEqual([])
})

// A welcome: people come in listening, camera and microphone off, and can
// turn them on; the organiser, who speaks, comes in as they chose. Then the
// organiser splits the call into rooms, and each page goes into its own and
// comes back.
test('a welcome, and small rooms', async ({ page, browser, baseURL }, info) => {
  test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs it with a real LiveKit')
  test.setTimeout(150_000)
  const day = await heldNow(baseURL!, info, 2, true)
  const policy = watchPolicy(page)
  await signIn(page, day.who, password)
  await signedIn(page)
  const come = async (link: string) => {
    const v = await visitor(browser, info, baseURL!, link)
    await v.page.getByRole('button', { name: 'Join', exact: true }).click()
    const call = v.page.getByRole('dialog', { name: 'Call: Welcome' })
    await expect(call.getByRole('button', { name: 'Unmute' })).toBeEnabled({ timeout: 40_000 })
    await expect(call.getByRole('button', { name: 'Turn camera on' })).toBeVisible()
    return { ...v, call }
  }
  const one = await come(day.applicants[0].link)
  const two = await come(day.applicants[1].link)
  // Two who only listen see each other, whoever came first.
  await expect(one.call.getByText(`${day.applicants[1].name} (guest)`).first()).toBeVisible()
  await expect(two.call.getByText(`${day.applicants[0].name} (guest)`).first()).toBeVisible()
  await one.call.getByRole('button', { name: 'Unmute' }).click()
  await expect(one.call.getByRole('button', { name: 'Mute' })).toBeVisible()
  await shot(one.page, info, 'interviews-5-welcome')

  await page.goto(`/meetings/interviews/${day.id}`)
  const [organiser] = await Promise.all([page.waitForEvent('popup'), page.getByRole('button', { name: 'Join Welcome' }).click()])
  await organiser.getByRole('button', { name: /^(Start|Join)$/ }).click()
  const call = organiser.getByRole('dialog', { name: 'Call: Welcome' })
  await expect(call.getByText(`${day.applicants[0].name} (guest)`).first()).toBeVisible({ timeout: 40_000 })
  await call.getByRole('button', { name: 'Breakout rooms' }).click()
  const panel = call.getByRole('region', { name: 'Breakout rooms' })
  await panel.getByLabel('Rooms').fill('2')
  await panel.getByRole('button', { name: 'Open rooms' }).click()
  // Two people in two rooms: each alone in theirs.
  for (const v of [one, two]) await expect(v.call.getByText(/^Room [12]$/)).toBeVisible({ timeout: 30_000 })
  await expect(one.call.locator('.call-tile')).toHaveCount(1)
  await shot(organiser, info, 'interviews-5-rooms')
  await panel.getByRole('button', { name: 'Bring everyone back' }).click()
  await expect(one.call.locator('.call-tile')).toHaveCount(3, { timeout: 30_000 })
  await expect(one.call.getByText(/^Room [12]$/)).toHaveCount(0)
  for (const v of [one, two]) {
    expect(v.policy).toEqual([])
    await v.ctx.close()
  }
  expect(policy).toEqual([])
})

test('a link that is not there', async ({ page }) => {
  await page.goto('/interview/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa')
  await expect(page.getByRole('heading', { name: 'This link opens nothing' })).toBeVisible()
})
