// An interview day's scores (docs/interviews-plan.md, "Scores"), at desktop
// and phone size and on an iPhone, with made-up people: an interviewer fills
// in a sheet by their link, with the application beside it, and sees the
// other's only once theirs is sent; the organiser reads the table, hides and
// shows the names and exports it. With E2E_CALLS=1 also beside a call.
// Pictures interviews-scores-*.
import { readFile } from 'node:fs/promises'
import { expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { audit, type Known } from './a11y'
import { chromeArgs } from './calls'
import { api, expectInside, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test.use({ locale: 'en-US', timezoneId: 'America/New_York' })
test.use({ launchOptions: async ({ browserName }, use) => { await use(browserName === 'chromium' ? { args: chromeArgs } : {}) } })

const known: Known[] = [{ rule: 'color-contrast', target: /\.avatar/, reason: 'the shared avatar, beside its name' }]

const applicants = ['Amara Osei', 'Lucas Meyer', 'Hana Sato', 'Noah Brandt', 'Leila Haddad']
const rooms = [['Dr. Priya Nair'], ['Dr. Sam Okafor'], ['Dr. Helen Fischer', 'Dr. Tom Reid']]

type Someone = { id: number; name: string; link: string }
type Day = { id: number; rooms: { id: number; people: Someone[] }[]; applicants: Someone[]; places: { room: number; round: number; applicant: number }[] }

const tokenOf = (p: Someone) => new URL(p.link).pathname.split('/').at(-1)!

// held is a day whose third round began two minutes ago, everybody with an
// application. Its zone is one where it is about noon.
async function held(baseURL: string, info: TestInfo) {
  const who = unique(info, 'ivs')
  await makeUser(baseURL, who, { displayName: 'Alex Morgan' })
  const a = await api(baseURL, who, password)
  const utc = new Date()
  const ahead = 12 - utc.getUTCHours()
  const there = new Date(utc.getTime() + ahead * 3_600_000)
  const minute = there.getUTCHours() * 60 + there.getUTCMinutes()
  const d = await a.call('POST', '/interviews', { title: 'Residency interviews', day: there.toISOString().slice(0, 10), zone: ahead ? `Etc/GMT${ahead > 0 ? '-' : '+'}${Math.abs(ahead)}` : 'UTC' })
  const at = `/interviews/${d.id}`
  await a.call('PUT', at, { title: d.title, day: d.day, zone: d.zone, starts: minute - 52, length: 20, gap: 5, each: 0, events: [] })
  for (const [i, people] of rooms.entries()) await a.call('POST', `${at}/rooms`, { name: `Room ${i + 1}`, people: people.map((name) => ({ name })) })
  await a.call('POST', `${at}/applicants`, { people: applicants.map((name) => ({ name })) })
  const day = await a.call('POST', `${at}/timetable`) as Day
  const pdf = await readFile('e2e/fixtures/abstract.pdf')
  for (const p of day.applicants) await a.raw('PUT', `${at}/applicants/${p.id}/application`, pdf, 'application/pdf')
  await a.dispose()
  return { who, day }
}

// send has an interviewer send a sheet, by their link alone.
async function send(page: Page, by: Someone, about: Someone, marks: number[], notes: string) {
  const r = await page.request.put(`/api/v1/interview/${tokenOf(by)}/applicants/${about.id}/sheet`, { headers: { Origin: new URL(by.link).origin }, data: { marks: Object.fromEntries(marks.map((m, i) => [i + 1, m])), notes, done: true } })
  expect(r.status(), await r.text()).toBe(200)
}

async function visitor(browser: Browser, info: TestInfo, baseURL: string, link: string) {
  const { defaultBrowserType: _, ...opts } = info.project.use as Record<string, unknown> & { defaultBrowserType?: string }
  const ctx = await browser.newContext({ ...opts, baseURL, locale: 'en-US' })
  const page = await ctx.newPage()
  const policy = watchPolicy(page)
  await page.goto(new URL(link).pathname)
  return { ctx, page, policy }
}

async function tidy(page: Page, info: TestInfo, scope: string) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
  if (isPhone(info)) for (const b of await page.locator(`${scope} button:visible`).all()) expect((await b.boundingBox())!.height, await b.textContent() ?? '').toBeGreaterThanOrEqual(43.5)
  expect((await audit(page, info, 'interviews-scores', known, scope)).fresh).toEqual([])
}

const back = (page: Page, name: string) => page.getByRole('dialog', { name }).getByRole('button', { name: /^(Back|Close)$/ }).first().click()
const give = (within: ReturnType<Page['getByRole']>, criterion: string, mark: number) => within.getByRole('group', { name: criterion }).getByRole('button', { name: String(mark) }).click()

test('a sheet filled in and sent by a link, the others’ after it', async ({ browser, page, baseURL }, info) => {
  test.setTimeout(120_000)
  const { day } = await held(baseURL!, info)
  const [nair, okafor] = [day.rooms[0].people[0], day.rooms[1].people[0]]
  const lucas = day.applicants[1]
  await send(page, okafor, lucas, [3, 4, 5, 2], 'Knew the rural track well.')

  const v = await visitor(browser, info, baseURL!, nair.link)
  const row = v.page.getByRole('listitem').filter({ hasText: 'Lucas Meyer' })
  await row.getByRole('button', { name: 'Scores for Lucas Meyer' }).click()
  const sheet = v.page.getByRole('dialog', { name: 'Lucas Meyer' })
  await expect(sheet.getByRole('button', { name: 'Done' })).toBeDisabled()
  await give(sheet, 'Communication', 5)
  await give(sheet, 'Clinical reasoning', 4)
  await give(sheet, 'Teamwork', 3)
  await give(sheet, 'Teamwork', 4)
  await sheet.getByLabel('Notes').fill('Ran the free clinic’s Saturday rota for two years.')
  await expect(sheet.getByText('Saved')).toBeVisible()
  await expect(sheet.getByText('rural track')).toHaveCount(0)
  await shot(v.page, info, 'interviews-scores-sheet')
  await tidy(v.page, info, '.iv-form')

  // The application beside it, over it on a phone.
  await sheet.getByRole('button', { name: 'Application.pdf' }).click()
  await expect(v.page.locator('.iv-pdf canvas').first()).toBeVisible({ timeout: 20_000 })
  await shot(v.page, info, 'interviews-scores-application')
  if (isPhone(info)) await back(v.page, 'Application')
  else await sheet.getByRole('button', { name: 'Application.pdf' }).click()

  // Closed at once after typing: it arrives all the same.
  await sheet.getByLabel('Notes').fill('Ran the free clinic’s Saturday rota for two years. Asked good questions.')
  await back(v.page, 'Lucas Meyer')
  await v.page.reload()
  await row.getByRole('button', { name: 'Scores for Lucas Meyer' }).click()
  await expect(sheet.getByLabel('Notes')).toHaveValue(/good questions\.$/)
  await expect(sheet.getByRole('group', { name: 'Teamwork' }).getByRole('button', { name: '4' })).toHaveAttribute('aria-pressed', 'true')

  await sheet.getByRole('button', { name: 'Done' }).click()
  await expect(sheet.getByText('Sent', { exact: true })).toBeVisible()
  await expect(sheet.getByText('Knew the rural track well.')).toBeVisible()
  await shot(v.page, info, 'interviews-scores-sent')
  await tidy(v.page, info, '.iv-form')
  await back(v.page, 'Lucas Meyer')
  await expect(row.getByRole('button', { name: 'Scores for Lucas Meyer, sent' })).toBeVisible()
  await shot(v.page, info, 'interviews-scores-mine')
  await tidy(v.page, info, '.iv-page')
  expect(v.policy).toEqual([])
  await v.ctx.close()

  // An applicant's page has none of it.
  const a = await visitor(browser, info, baseURL!, lucas.link)
  await expect(a.page.getByRole('heading', { level: 1, name: 'Lucas Meyer' })).toBeVisible()
  await expect(a.page.getByText(/score|sheet|Communication/i)).toHaveCount(0)
  await a.ctx.close()
})

test('the organiser’s table, its names hidden and shown', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const phone = isPhone(info)
  const { who, day } = await held(baseURL!, info)
  const people = day.rooms.flatMap((r) => r.people)
  for (const [i, a] of day.applicants.entries()) {
    for (const [n, p] of people.entries()) {
      if (i === 4 && n > 1) continue // Leila: two sheets are missing.
      await send(page, p, a, [5 - ((i + n) % 3), 4, 3 + ((i * n) % 3), 5 - (i % 4)], n % 2 ? '' : `${a.name.split(' ')[0]} spoke about their work with care.`)
    }
  }
  const policy = watchPolicy(page)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/meetings/interviews/${day.id}`)
  await page.getByRole('navigation', { name: 'Interview day' }).getByRole('link', { name: 'Scores' }).click()
  const table = page.getByRole('region', { name: 'Scores', exact: true })
  const lines = phone ? table.locator('.iv-card') : table.locator('tbody tr:not(.iv-given)')
  await expect(lines).toHaveCount(5)
  await expect(lines.first()).toContainText('Amara Osei')
  await expect(lines.filter({ hasText: 'Leila Haddad' })).toContainText('2 of 4')
  await lines.filter({ hasText: 'Leila Haddad' }).getByRole('button').first().click()
  await expect(table.getByText('Not sent: Dr. Helen Fischer, Dr. Tom Reid')).toBeVisible()
  await expect(table.getByText('Leila spoke about their work with care.')).toBeVisible()
  await shot(page, info, 'interviews-scores-table')
  await tidy(page, info, '.iv')

  // Sorted by the average, the highest first.
  if (phone) await table.getByLabel('Sort by').selectOption('average')
  else await table.getByRole('button', { name: 'Average' }).click()
  const averages = (await lines.locator(phone ? '.iv-average' : 'td:nth-child(2)').allTextContents()).map(Number)
  expect(averages).toEqual([...averages].sort((a, b) => b - a))
  expect(averages.every((v) => v >= 1 && v <= 5)).toBe(true)

  // Set up: a criterion more, and the names hidden.
  await table.getByRole('button', { name: 'Set up scoring' }).click()
  const setup = page.getByRole('dialog', { name: 'Set up scoring' })
  await setup.getByRole('button', { name: 'Add criterion' }).click()
  await setup.getByLabel('Criterion 5', { exact: true }).fill('Curiosity')
  await setup.getByRole('switch', { name: 'Blind scores' }).click()
  await setup.getByRole('switch', { name: 'Interviewers without the application' }).click()
  await setup.getByLabel('Dr. Priya Nair').check()
  // From its top: a button half under the page's bar is measured as half.
  await setup.getByLabel('Criterion 1', { exact: true }).focus()
  await setup.getByLabel('Criterion 1', { exact: true }).evaluate((el) => el.scrollIntoView({ block: 'center' }))
  await shot(page, info, 'interviews-scores-setup')
  await tidy(page, info, 'dialog[open]')
  await setup.getByRole('button', { name: 'Save' }).last().click()
  await expect(setup).toBeHidden()
  await expect(table.getByText('Applicant 1', { exact: true })).toBeVisible()
  await expect(table.getByText('Curiosity').first()).toBeAttached()
  await lines.first().getByRole('button').first().click()
  await expect(table.getByText('Interviewer', { exact: true }).first()).toBeVisible()
  for (const p of [...day.applicants, ...people]) await expect(page.getByText(p.name)).toHaveCount(0)
  await expect(page.getByText('with care')).toHaveCount(0)
  await shot(page, info, 'interviews-scores-blind')
  await tidy(page, info, '.iv')
  const [file] = await Promise.all([page.waitForEvent('download'), table.getByRole('link', { name: 'Export to Excel' }).click()])
  expect(file.suggestedFilename()).toBe('Scores.xlsx')

  await table.getByRole('button', { name: 'Show names' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Show names' }).click()
  await expect(table.getByText('Amara Osei')).toBeVisible()
  await expect(table.getByRole('button', { name: 'Show names' })).toHaveCount(0)

  // The application in an applicant's editor.
  await page.getByRole('navigation', { name: 'Interview day' }).getByRole('link', { name: 'Set up' }).click()
  if (phone) await page.getByRole('button', { name: 'Applicants' }).click()
  await (phone ? page.getByRole('dialog', { name: 'Applicants' }) : page.getByRole('region', { name: 'Applicants' })).getByRole('button', { name: /^Amara Osei/ }).click()
  const amara = page.getByRole('dialog', { name: 'Amara Osei' })
  await expect(amara.getByRole('link', { name: 'Application.pdf' })).toBeVisible()
  await amara.getByRole('button', { name: 'Remove' }).click()
  await amara.getByLabel('Application as a PDF').setInputFiles('e2e/fixtures/abstract.pdf')
  await expect(amara.getByRole('link', { name: 'Application.pdf' })).toBeVisible()
  await shot(page, info, 'interviews-scores-editor')
  await tidy(page, info, 'dialog[open]')
  expect(policy).toEqual([])
})

test('the sheet beside the call', async ({ browser, baseURL }, info) => {
  test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs it with a real LiveKit')
  test.setTimeout(150_000)
  const { day } = await held(baseURL!, info)
  const applicant = day.applicants.find((a) => a.id === day.places.find((p) => p.room === day.rooms[0].id && p.round === 2)!.applicant)!
  const doctor = await visitor(browser, info, baseURL!, day.rooms[0].people[0].link)
  const other = await visitor(browser, info, baseURL!, applicant.link)
  const call = (p: Page) => p.getByRole('dialog', { name: 'Call: Interview, Room 1' })
  await other.page.getByRole('button', { name: 'Join', exact: true }).click()
  await doctor.page.getByRole('button', { name: 'Join', exact: true }).click()
  await expect(call(doctor.page).getByText(`${applicant.name} (guest)`).first()).toBeVisible({ timeout: 40_000 })
  const button = call(doctor.page).getByRole('button', { name: 'Scores', exact: true })
  const sheet = doctor.page.getByRole('complementary', { name: `Scores for ${applicant.name}` })
  // On a phone the call comes first; the sheet opens over it.
  if (isPhone(info)) {
    await expect(sheet).toHaveCount(0)
    await button.click()
  }
  await give(sheet, 'Communication', 5)
  await give(sheet, 'Clinical reasoning', 4)
  await sheet.getByLabel('Notes').fill('Asked good questions about the rural track.')
  await expect(sheet.getByText('Saved')).toBeVisible()
  await expectInside(sheet)
  await shot(doctor.page, info, 'interviews-scores-call')
  await sheet.getByRole('button', { name: 'Application.pdf' }).click()
  const paper = doctor.page.getByRole('complementary', { name: `Application of ${applicant.name}` })
  await expect(paper.locator('canvas').first()).toBeVisible({ timeout: 20_000 })
  await shot(doctor.page, info, 'interviews-scores-call-application')
  await paper.getByRole('button', { name: 'Close Application' }).click()
  await sheet.getByRole('button', { name: 'Done' }).click()
  await expect(sheet.getByText('Sent', { exact: true })).toBeVisible()
  await sheet.getByRole('button', { name: `Close ${applicant.name}` }).click()
  await expect(sheet).toHaveCount(0)
  await button.click()
  await expect(sheet.getByLabel('Notes')).toHaveValue(/rural track/)
  // Nothing of it with the applicant.
  await expect(call(other.page).getByRole('button', { name: 'Scores' })).toHaveCount(0)
  for (const v of [doctor, other]) {
    expect(v.policy).toEqual([])
    await v.ctx.close()
  }
})
