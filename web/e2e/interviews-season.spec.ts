// Interview seasons (docs/interviews-plan.md, "A season"; internal/interviews
// season.go), at desktop and phone size and on an iPhone: one list of
// applicants for several interview days. Pictures interviews-season-*.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { audit, type Known } from './a11y'
import { api, expectInside, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test.use({ locale: 'en-US', timezoneId: 'America/New_York' })

const known: Known[] = [{ rule: 'color-contrast', target: /\.avatar/, reason: 'the shared avatar, beside its name' }]

const first = ['Amara', 'Lucas', 'Hana', 'Noah', 'Leila', 'Mateo', 'Grace', 'Omar', 'Ingrid', 'Kofi', 'Yuki', 'Elena', 'Tariq', 'Bo', 'Sofia', 'Emeka', 'Clara', 'Ravi', 'Zoe', 'Pablo']
const last = ['Osei', 'Meyer', 'Sato', 'Brandt', 'Haddad', 'Ruiz', 'Lin', 'Farouk']
const names = first.flatMap((f) => last.slice(0, 3).map((l) => `${f} ${l}`))
const address = (name: string) => `${name.toLowerCase().replace(' ', '.')}@example.org`

async function tidy(page: Page, info: TestInfo, scope = '.mtg') {
  for (const card of await page.locator(`${scope} .card`).all()) await expectInside(card)
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
  if (isPhone(info)) for (const b of await page.locator(`${scope} .btn:visible`).all()) expect((await b.boundingBox())!.height).toBeGreaterThanOrEqual(43.5)
  expect((await audit(page, info, 'interviews-season', known, scope)).fresh).toEqual([])
}

test('a season with its list and its days', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const who = unique(info, 'ivs')
  await makeUser(baseURL!, who, { displayName: 'Alex Morgan' })
  // A day from before, with somebody on it.
  const a = await api(baseURL!, who, password)
  const before = await a.call('POST', '/interviews', { title: 'First interviews', day: '2032-01-14', zone: 'America/New_York' })
  await a.call('POST', `/interviews/${before.id}/applicants`, { people: [{ name: 'Priyanka Rao', email: 'priyanka@example.org' }] })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/meetings/interviews')
  await page.getByRole('button', { name: 'New season' }).click()
  const fresh = page.getByRole('dialog', { name: 'New season' })
  await fresh.getByLabel('Name').fill('Pediatrics 2031-32')
  await fresh.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Pediatrics 2031-32' })).toBeVisible()
  await expect(page).toHaveTitle(/^Pediatrics 2031-32 - /)

  // Sixty applicants from a file: two pages of them, and a search.
  await page.getByRole('button', { name: 'Add applicants' }).click()
  const add = page.getByRole('dialog', { name: 'Add applicants' })
  await add.getByLabel('File with applicants').setInputFiles({ name: 'applicants.csv', mimeType: 'text/csv', buffer: Buffer.from(['Name,Email', ...names.map((n) => `${n},${address(n)}`)].join('\n')) })
  await add.getByRole('button', { name: 'Add 60' }).last().click()
  await expect(add).toBeHidden()
  const list = page.getByRole('region', { name: 'Applicants' })
  await expect(list.getByRole('heading', { name: '60 applicants' })).toBeVisible()
  await expect(list.locator('.iv-press')).toHaveCount(50)
  await page.getByRole('button', { name: 'Next', exact: true }).click()
  await expect(list.locator('.iv-press')).toHaveCount(10)
  await page.getByRole('searchbox', { name: 'Search applicants' }).fill('noah')
  await expect(list.locator('.iv-press')).toHaveCount(3)

  // The day that was there comes in with its applicant; another is new.
  const tabs = page.getByRole('navigation', { name: 'Season' })
  await tabs.getByRole('link', { name: 'Days' }).click()
  await page.getByRole('button', { name: 'Add an existing day' }).click()
  await page.getByRole('dialog', { name: 'Add an existing day' }).getByRole('button', { name: /^First interviews/ }).click()
  await expect(page.getByRole('link', { name: 'First interviews' })).toBeVisible()
  await page.getByRole('button', { name: 'New interview day' }).click()
  const day = page.getByRole('dialog', { name: 'New interview day' })
  await day.getByLabel('Name').fill('Second interviews')
  await day.getByLabel('Date').fill('2032-01-21')
  await day.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Second interviews' })).toBeVisible()
  await page.goBack()
  await expect(page.getByRole('link', { name: 'Second interviews' })).toBeVisible()
  await shot(page, info, 'interviews-season-days')
  await tidy(page, info)

  // By hand onto a day.
  await tabs.getByRole('link', { name: 'Applicants' }).click()
  await expect(list.getByRole('heading', { name: '61 applicants' })).toBeVisible()
  const row = (name: string) => list.getByRole('button', { name: new RegExp(`^${name}`) })
  await page.getByRole('searchbox', { name: 'Search applicants' }).fill('amara')
  await row('Amara Osei').click()
  const one = page.getByRole('dialog', { name: 'Amara Osei' })
  await one.getByLabel('Interview day').selectOption({ label: 'Wed, Jan 21, 2032, Second interviews' })
  await shot(page, info, 'interviews-season-applicant')
  await one.getByRole('button', { name: 'Save' }).last().click()
  await expect(one).toBeHidden()
  await expect(row('Amara Osei')).toContainText('Wed, Jan 21, 2032')
  await row('Amara Sato').click()
  await page.getByRole('switch', { name: 'Does not come' }).click()
  await page.getByRole('button', { name: 'Save' }).last().click()
  await expect(page.getByRole('dialog', { name: 'Amara Sato' })).toBeHidden()
  await expect(list.getByText('Does not come')).toBeVisible()
  await page.getByRole('searchbox', { name: 'Search applicants' }).fill('')
  await shot(page, info, 'interviews-season-list')
  await tidy(page, info)

  // Under Interviews the season stands for its days.
  await page.goto('/meetings/interviews')
  await expect(page.getByText('2 days · 61 applicants')).toBeVisible()
  await expect(page.getByRole('link', { name: 'Second interviews' })).toHaveCount(0)
  await shot(page, info, 'interviews-seasons')
  await tidy(page, info)
  await a.dispose()
  expect(policy).toEqual([])
})

// Applicants choose their date (internal/interviews dates.go): the organiser
// opens days, two applicants use their links on their own devices, one waits,
// and the organiser is shown what they changed.
test('applicants choose their date', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(120_000)
  const who = unique(info, 'ivd')
  await makeUser(baseURL!, who, { displayName: 'Alex Morgan' })
  const a = await api(baseURL!, who, password)
  const season = await a.call('POST', '/interview-seasons', { title: 'Pediatrics 2031-32' })
  const at = `/interview-seasons/${season.id}`
  for (const [title, day] of [['First interviews', '2032-01-14'], ['Second interviews', '2032-01-21']]) await a.call('POST', '/interviews', { title, day, zone: 'America/New_York', season: season.id })
  const listed = await a.call('POST', `${at}/applicants`, { people: names.slice(0, 12).map((name) => ({ name, email: address(name) })) })
  const linkOf = (name: string) => new URL(listed.applicants.find((x: { name: string }) => x.name === name).link).pathname
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/meetings/interviews/season/${season.id}/days`)
  for (const [on, places] of [['Wed, Jan 14, 2032', '1'], ['Wed, Jan 21, 2032', '8']]) {
    await page.getByRole('button', { name: `Places on ${on}` }).click()
    const dialog = page.getByRole('dialog', { name: on })
    await dialog.getByLabel('Places for applicants to choose').fill(places)
    await dialog.getByRole('button', { name: 'Save' }).last().click()
    await expect(dialog).toBeHidden()
  }
  await expect(page.getByText('8 places until Wed, Jan 14, 2032')).toBeVisible()

  // Amara takes the only place of the first day.
  const theirs = async (name: string) => {
    const { defaultBrowserType: _, ...opts } = info.project.use as Record<string, unknown>
    const context = await browser.newContext({ ...opts, baseURL, locale: 'en-US', timezoneId: 'America/New_York' })
    const p = await context.newPage()
    await p.goto(linkOf(name))
    await expect(p.getByRole('heading', { level: 1, name })).toBeVisible()
    return p
  }
  const amara = await theirs('Amara Osei')
  await expect(amara.getByRole('heading', { name: 'Choose your interview date' })).toBeVisible()
  await shot(amara, info, 'interviews-dates-choose')
  await amara.getByRole('button', { name: 'Choose Wednesday, January 14, 2032' }).click()
  const date = (p: Page) => p.getByRole('region', { name: 'Your date' })
  await expect(date(amara)).toContainText('Wednesday, January 14, 2032')

  // Lucas takes the other day and waits for the first.
  const lucas = await theirs('Lucas Osei')
  await lucas.getByRole('button', { name: 'Choose Wednesday, January 21, 2032' }).click()
  await expect(date(lucas)).toContainText('Wednesday, January 21, 2032')
  await lucas.getByRole('button', { name: 'Wait for Wednesday, January 14, 2032' }).click()
  await lucas.getByRole('button', { name: 'Wait', exact: true }).click()
  await expect(lucas.getByText('Waiting', { exact: true })).toBeVisible()
  await shot(lucas, info, 'interviews-dates')
  for (const p of [amara, lucas]) {
    await expectInside(p.locator('.iv-dates'))
    expect(await p.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
    expect((await audit(p, info, 'interviews-dates', known)).fresh).toEqual([])
    if (isPhone(info)) for (const b of await p.locator('.iv-dates .btn:visible').all()) expect((await b.boundingBox())!.height).toBeGreaterThanOrEqual(43.5)
  }
  await page.reload()
  await expect(page.getByText(/1 place until .* · 1 waiting/)).toBeVisible()
  await shot(page, info, 'interviews-season-places')
  await tidy(page, info)

  // With a timetable there, Amara cancels: Lucas moves up, and the day says so.
  const first = (await a.call('GET', at)).days[0].id
  await a.call('POST', `/interviews/${first}/rooms`, { name: 'Room 1', people: [{ name: 'Dr. Priya Nair', email: 'priya@example.org' }] })
  await a.call('POST', `/interviews/${first}/timetable`)
  await amara.getByRole('button', { name: 'Cancel interviews' }).click()
  await amara.getByRole('button', { name: 'Cancel interviews' }).last().click()
  await expect(amara.getByRole('heading', { name: 'You’re not coming to the interviews' })).toBeVisible()
  await lucas.reload()
  await expect(date(lucas)).toContainText('Wednesday, January 14, 2032')
  await page.reload()
  await expect(page.getByText('2 changes')).toBeVisible()
  await page.getByRole('link', { name: 'First interviews' }).click()
  const changes = page.getByRole('region', { name: 'Changes' })
  await expect(changes.getByText('Lucas Osei')).toBeVisible()
  await expect(changes.getByText('Amara Osei')).toBeVisible()
  await shot(page, info, 'interviews-day-changes')
  await tidy(page, info, '.iv')
  await changes.getByRole('button', { name: 'Seen' }).click()
  await expect(changes).toHaveCount(0)
  await a.dispose()
  await amara.context().close()
  await lucas.context().close()
})

// The season's score list (internal/interviews ranking.go): by average until
// the organiser moves somebody, by the handle, the keys or a typed place.
test('a score list in an order of one’s own', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const who = unique(info, 'ivr')
  await makeUser(baseURL!, who, { displayName: 'Alex Morgan' })
  const a = await api(baseURL!, who, password)
  const season = await a.call('POST', '/interview-seasons', { title: 'Pediatrics 2031-32' })
  const people = names.slice(0, 12)
  type Someone = { id: number; name: string; link: string }
  const token = (p: Someone) => new URL(p.link).pathname.split('/').at(-1)
  let last = 0
  for (const [n, on] of ['2032-01-14', '2032-01-21'].entries()) {
    const at = `/interviews/${(last = (await a.call('POST', '/interviews', { title: `Interviews ${n + 1}`, day: on, zone: 'America/New_York', season: season.id })).id)}`
    for (const [i, name] of ['Dr. Priya Nair', 'Dr. Sam Okafor'].entries()) await a.call('POST', `${at}/rooms`, { name: `Room ${i + 1}`, people: [{ name }] })
    await a.call('POST', `${at}/applicants`, { people: people.slice(n * 6, n * 6 + 6).map((name) => ({ name, email: address(name) })) })
    const day = await a.call('POST', `${at}/timetable`) as { rooms: { people: Someone[] }[]; applicants: Someone[] }
    // The later in the list, the lower the marks; the last has none yet.
    for (const x of day.applicants) {
      const place = people.indexOf(x.name)
      if (place === 11) continue
      for (const [i, r] of day.rooms.entries()) {
        const marks = Object.fromEntries([1, 2, 3, 4].map((c) => [c, 5 - Math.floor((place + i + c) / 4)]).map(([c, m]) => [c, Math.max(1, m)]))
        const got = await page.request.put(`/api/v1/interview/${token(r.people[0])}/applicants/${x.id}/sheet`, { headers: { Origin: new URL(baseURL!).origin }, data: { marks, notes: '', done: true } })
        expect(got.status(), await got.text()).toBe(200)
      }
    }
  }
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/meetings/interviews/season/${season.id}/scores`)
  const scores = page.getByRole('region', { name: 'Scores' })
  const order = () => scores.locator('.iv-ranking b:not(.iv-average)').allTextContents()
  await expect.poll(order).toEqual(people)
  // saved is the order the server has.
  const saved = async () => ((await a.call('GET', `/interview-seasons/${season.id}/scores`)).rows as { name: string }[]).map((r) => r.name)
  const put = (of: string[], from: number, to: number) => { const x = [...of]; x.splice(to, 0, ...x.splice(from, 1)); return x }

  // Dragged: the fourth to the second place.
  let want = put(people, 3, 1)
  const handle = (name: string) => scores.getByRole('button', { name: new RegExp(`^Move ${name},`) })
  await handle(people[3]).scrollIntoViewIfNeeded()
  const from = (await handle(people[3]).boundingBox())!
  const to = (await handle(people[1]).boundingBox())!
  await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2)
  await page.mouse.down()
  await page.mouse.move(to.x + to.width / 2, to.y + to.height / 2, { steps: 6 })
  await page.mouse.up()
  await expect.poll(order).toEqual(want)
  await expect.poll(saved).toEqual(want)
  // With a finger, on Chromium's phones: the third to the fifth and back,
  // the page staying where it is.
  if (info.project.use.hasTouch && page.context().browser()!.browserType().name() === 'chromium') {
    const finger = async (name: string, over: string) => {
      const a = (await handle(name).boundingBox())!
      const b = (await handle(over).boundingBox())!
      const cdp = await page.context().newCDPSession(page)
      const x = a.x + a.width / 2, y0 = a.y + a.height / 2, y1 = b.y + b.height / 2
      const at = (y: number) => [{ x, y, id: 1, radiusX: 8, radiusY: 8, force: 1 }]
      const scroll = () => page.evaluate(() => [scrollY, ...[...document.querySelectorAll('*')].map((e) => e.scrollTop)].join())
      const before = await scroll()
      await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: at(y0) })
      for (let i = 1; i <= 12; i++) {
        await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: at(y0 + ((y1 - y0) * i) / 12) })
        await page.waitForTimeout(16)
      }
      await expect(scores.locator('.iv-held')).toContainText(name)
      expect(await scroll()).toBe(before)
      await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
      await cdp.detach()
      await expect(scores.locator('.iv-held')).toHaveCount(0)
    }
    const third = want[2]
    await finger(third, want[4])
    want = put(want, 2, 4)
    await expect.poll(order).toEqual(want)
    await expect.poll(saved).toEqual(want)
    await finger(third, want[2])
    want = put(want, 4, 2)
    await expect.poll(order).toEqual(want)
    await expect.poll(saved).toEqual(want)
  }
  // By the keys: that one two down, the handle keeping the focus.
  await handle(people[3]).focus()
  await page.keyboard.press('ArrowDown')
  await expect(handle(people[3])).toBeFocused()
  await page.keyboard.press('ArrowDown')
  want = put(want, 1, 3)
  await expect.poll(order).toEqual(want)
  await expect.poll(saved).toEqual(want)
  await expect(handle(people[3])).toBeFocused()
  // By its place, typed: the ninth is first.
  await scores.getByRole('button', { name: `Place of ${people[8]}: 9` }).click()
  const place = page.getByRole('dialog', { name: people[8] })
  await place.getByLabel('Place (1 to 12)').fill('1')
  await place.getByRole('button', { name: 'Move' }).last().click()
  want = put(want, 8, 0)
  await expect.poll(order).toEqual(want)
  await expect.poll(saved).toEqual(want)
  await shot(page, info, 'interviews-season-scores')
  await tidy(page, info)

  // Sorted by the average they were given, and searched.
  await scores.getByLabel('Sort by').selectOption('average')
  await expect.poll(order).toEqual(people)
  await expect(scores.getByRole('button', { name: /^Move / })).toHaveCount(0)
  await scores.getByLabel('Sort by').selectOption('place')
  await page.getByRole('searchbox', { name: 'Search applicants' }).fill('lucas')
  await expect.poll(async () => (await order()).length).toBe(3)
  await page.getByRole('searchbox', { name: 'Search applicants' }).fill('')

  // Hidden on one day, there are numbers on the whole list until shown.
  await a.call('PATCH', `/interviews/${last}/scores`, { blind: true })
  await page.reload()
  await expect(scores.getByRole('button', { name: 'Show names' })).toBeVisible()
  expect((await order()).every((x) => /^Applicant \d+$/.test(x))).toBe(true)
  await shot(page, info, 'interviews-season-scores-blind')
  await tidy(page, info)
  await scores.getByRole('button', { name: 'Show names' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Show names' }).click()
  await expect.poll(order).toEqual(want)
  const [file] = await Promise.all([page.waitForEvent('download'), scores.getByRole('link', { name: 'Export to Excel' }).click()])
  expect(file.suggestedFilename()).toBe('Scores.xlsx')
  await file.saveAs(info.outputPath('Scores.xlsx'))
  await info.attach('scores', { path: info.outputPath('Scores.xlsx') })
  await a.dispose()
})
