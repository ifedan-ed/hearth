// Notes' diary (screens/notes/Diary.tsx, internal/notes/diary.go): Notes
// offers one while there is none; it holds one page a day, its file named
// by the date, shown under years and months with a calendar that opens or
// makes any day. The day is found by its date: another language, another
// device and a page titled as before 2026-12-23 all come to the same page.
// Desktop, phone and the iPhone.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { audit } from './a11y'
import { api, isPhone, makeUser, nav, openApp, password, placeShare, shot, shotThemes, signIn, signedIn, unique, uploadFile, watchPolicy } from './helpers'

const full = { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' } as const
const written = (day: string, locale: string, style: Intl.DateTimeFormatOptions = full) => new Intl.DateTimeFormat(locale, { ...style, timeZone: 'UTC' }).format(new Date(day + 'T00:00:00Z'))
const before = (day: string, n: number) => new Date(Date.parse(day) - n * 86_400_000).toISOString().slice(0, 10)
// The browser's day (a new account has no zone of its own).
const browserDay = (page: Page) => page.evaluate(() => {
  const d = new Date(), two = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}`
})

const list = (page: Page) => page.getByRole('region', { name: 'Pages' })
const pages = (page: Page) => page.locator('.notes-pages [data-sel-index]')
const heading = (page: Page, day: string, locale = 'en-US') => page.getByRole('region', { name: 'Page', exact: true }).getByRole('heading', { name: written(day, locale), exact: true })

async function backToList(page: Page, info: TestInfo) {
  if (isPhone(info)) await page.getByRole('button', { name: 'Back to the pages' }).click()
}

// inCalendar presses a day in the calendar, turning to its month first.
async function inCalendar(page: Page, day: string) {
  const cal = list(page).getByRole('group', { name: 'Days' })
  const cell = cal.getByRole('button', { name: new RegExp(`^${written(day, 'en-US')}`) })
  // The list stands once the days have come, so a day's mark can be told.
  // The calendar first: a browser that does not know the section for a
  // diary yet shows its pages as a plain list for a moment.
  await expect(cal).toBeVisible()
  await expect(list(page).getByRole('grid', { name: 'Pages' })).toBeVisible()
  for (let i = 0; i < 24 && !(await cell.count()); i++) await cal.getByRole('button', { name: 'Previous month' }).click()
  return cell
}

test('notes: a diary has one page a day, under years and months', async ({ page, baseURL, browser }, info) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'nd')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Notes')
  const day = await browserDay(page)

  // Offered once, in the navigation: a press makes it and opens today.
  const offer = (await nav(page, 'Notebooks')).getByRole('button', { name: 'Diary', exact: true })
  await shot(page, info, 'nd0-offer')
  await offer.click()
  await expect(heading(page, day)).toBeVisible()
  await expect(page).toHaveTitle(new RegExp(`^${written(day, 'en-US')} - Notes`))
  const first = page.url()
  // The whole date shows, wrapped on a phone, never cut off.
  await expect.poll(() => heading(page, day).evaluate((el) => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
  await page.getByRole('textbox', { name: 'Page text' }).click()
  await page.keyboard.type('Rain all morning, then the market.')
  await expect(page.locator('.note-status')).toHaveText('Saved')
  await shotThemes(page, info, 'nd1-today')

  // On disk: a folder of days named by their dates, and the kind in the
  // notebook's settings file, where sync clients see it.
  const a = await api(baseURL!, name, password)
  const kept = await a.call('GET', '/files/list?path=' + encodeURIComponent('/Notebooks/Diary/Days'))
  expect(JSON.stringify(kept)).toContain(`"${day}.md"`)
  const settings = await page.evaluate(async () => (await fetch('/api/v1/files/content?path=' + encodeURIComponent('/Notebooks/Diary/_notebook.json'))).text())
  expect(JSON.parse(settings).kind).toBe('diary')

  // Older days: two in the month before, one two years ago, one titled as
  // diaries were before 2026-12-23, and a page that is no day's.
  const nb = (await a.call('GET', '/notes/notebooks')).notebooks.find((b: { name: string }) => b.name === 'Diary')
  const sec = nb.sections[0].id
  const month = (m: string, n: number) => new Date(Date.UTC(+m.slice(0, 4), +m.slice(5, 7) - 1 - n, 1)).toISOString().slice(0, 7)
  const lastMonth = month(day, 1), longAgo = month(day, 24)
  for (const d of [`${lastMonth}-03`, `${lastMonth}-17`, `${longAgo}-05`]) await a.call('PUT', `/notes/sections/${sec}/days/${d}`)
  const old = `${lastMonth}-09`
  await uploadFile(baseURL!, name, `/Notebooks/Diary/Days/${written(old, 'en-GB')}.md`, Buffer.from(`---\ncreated: ${old}T18:00:00Z\n---\n\nWritten before.\n`))
  await a.call('POST', `/notes/sections/${sec}/pages`, { title: 'Books to read' })

  // The list: this month open, older ones folded.
  await page.goto(`/notes/s/${sec}`)
  await expect(list(page).getByRole('heading', { level: 1, name: 'Diary' })).toBeVisible()
  const fold = (text: string) => list(page).getByRole('button', { name: new RegExp(`^${text} \\d+$`) })
  const thisMonth = written(`${day.slice(0, 7)}-01`, 'en-US', { month: 'long' }), before1 = written(`${lastMonth}-01`, 'en-US', { month: 'long' })
  await expect(fold(day.slice(0, 4))).toHaveAttribute('aria-expanded', 'true')
  await expect(fold(thisMonth)).toHaveAttribute('aria-expanded', 'true')
  await expect(fold(longAgo.slice(0, 4))).toHaveAttribute('aria-expanded', 'false')
  await expect(pages(page)).toHaveCount(2)
  await expect(pages(page).first()).toContainText('Rain all morning')
  await expect(pages(page).last()).toContainText('Books to read')
  await shotThemes(page, info, 'nd2-list')
  const found = await audit(page, info, 'diary', [], '.notes-list')
  expect(found.fresh, 'the diary: serious accessibility findings').toEqual([])

  // Another month opens in place, newest day first, the old title's page
  // on its day.
  if (lastMonth.slice(0, 4) !== day.slice(0, 4)) await fold(lastMonth.slice(0, 4)).click()
  await fold(before1).click()
  await expect(pages(page)).toHaveCount(5)
  const nums = await list(page).locator('.nd-num').allTextContents()
  expect(nums).toEqual([String(+day.slice(8)), '17', '9', '3'])
  await shot(page, info, 'nd3-months')

  // The calendar marks the days with a page. A marked day opens it, the
  // old title's too; yesterday is made with a press, and once.
  const oldCell = await inCalendar(page, old)
  await expect(oldCell).toHaveAccessibleName(/has a page/)
  await oldCell.click()
  await expect(page.getByLabel('Page title')).toHaveValue(written(old, 'en-GB'))
  await backToList(page, info)
  const yesterday = before(day, 1)
  await page.goto(`/notes/s/${sec}`)
  const cell = await inCalendar(page, yesterday)
  await expect(cell).not.toHaveAccessibleName(/has a page/)
  await cell.click()
  await expect(heading(page, yesterday)).toBeVisible()
  const made = page.url()
  await backToList(page, info)
  await expect(cell).toHaveAccessibleName(/has a page/)
  await expect(cell).toHaveAttribute('aria-pressed', isPhone(info) ? 'false' : 'true')
  await (await inCalendar(page, yesterday)).click()
  await expect(heading(page, yesterday)).toBeVisible()
  expect(page.url()).toBe(made)
  await shot(page, info, 'nd4-yesterday')
  await backToList(page, info)

  // Today: the same page as at first, not a second one.
  await list(page).getByRole('button', { name: 'Today' }).click()
  await expect(heading(page, day)).toBeVisible()
  expect(page.url()).toBe(first)

  // In German, on another device: the same page, written in German.
  const de = await browser.newContext({ ...info.project.use, baseURL, locale: 'de-DE' })
  const p2 = await de.newPage()
  await signIn(p2, name, password)
  await signedIn(p2)
  await p2.goto(`/notes/s/${sec}`)
  await list(p2).getByRole('button', { name: 'Today' }).click()
  await expect(heading(p2, day, 'de-DE')).toBeVisible()
  expect(p2.url()).toBe(first)
  await de.close()

  // Deleting a day from its menu takes it out of the list and the calendar.
  await backToList(page, info)
  const row = pages(page).filter({ hasText: written(yesterday, 'en-US', { weekday: 'long' }) }).first()
  await row.hover()
  await row.getByRole('button', { name: `Actions for ${written(yesterday, 'en-US')}` }).click()
  await page.getByRole('menuitem', { name: 'Delete' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await expect(await inCalendar(page, yesterday)).not.toHaveAccessibleName(/has a page/)

  // With a diary there is no offer, and New notebook makes notebooks.
  const n = await nav(page, 'Notebooks')
  await expect(n.getByRole('button', { name: 'Do not offer a diary' })).toHaveCount(0)
  await n.getByRole('button', { name: 'New notebook' }).click()
  const d = page.getByRole('dialog', { name: 'New notebook' })
  await expect(d.getByLabel('Name')).toBeVisible()
  await expect(d.getByRole('tab', { name: 'Diary' })).toHaveCount(0)
  await d.getByLabel('Name').fill('Plain')
  await d.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'General' })).toBeVisible()
  await expect(list(page).getByRole('button', { name: 'Today' })).toHaveCount(0)
  await a.dispose()
  expect(policy).toEqual([])
})

test('notes: a diary is offered until refused, and New notebook still makes one', async ({ page, baseURL }, info) => {
  const name = unique(info, 'ndr')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Notes')
  await (await nav(page, 'Notebooks')).getByRole('button', { name: 'Do not offer a diary' }).click()
  await page.reload()
  const n = await nav(page, 'Notebooks')
  await expect(n.getByRole('button', { name: 'New notebook' })).toBeVisible()
  await expect(n.getByRole('button', { name: 'Diary', exact: true })).toHaveCount(0)
  await n.getByRole('button', { name: 'New notebook' }).click()
  const d = page.getByRole('dialog', { name: 'New notebook' })
  await d.getByRole('tab', { name: 'Diary' }).click()
  await d.getByLabel('Name').fill('Journal')
  await d.getByRole('button', { name: 'Create' }).click()
  await expect(list(page).getByRole('heading', { level: 1, name: 'Journal' })).toBeVisible()
  await list(page).getByRole('button', { name: 'Today' }).click()
  await expect(heading(page, await browserDay(page))).toBeVisible()
})

test('notes: a diary shared to read opens its days and makes none; once the share ends, no access', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'ndo'), reader = unique(info, 'ndb')
  await makeUser(baseURL!, owner)
  const readerId = (await makeUser(baseURL!, reader)).id
  const a = await api(baseURL!, owner, password)
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Diary', kind: 'diary' })
  const sec = nb.sections[0].id
  await signIn(page, reader, password)
  await signedIn(page)
  const day = await browserDay(page)
  await a.call('PUT', `/notes/sections/${sec}/days/${day}`)
  const share = await a.call('POST', '/shares', { path: '/Notebooks/Diary', type: 'user', withId: readerId, permissions: 1 })
  await placeShare(baseURL!, reader, share.id)
  await page.goto(`/notes/s/${sec}`)
  await expect(await inCalendar(page, before(day, 1))).toBeDisabled()
  await expect(list(page).getByRole('button', { name: 'Today' })).toHaveCount(0)
  // On the first of a month the day before turned the calendar back.
  await page.reload()
  await (await inCalendar(page, day)).click()
  await expect(heading(page, day)).toBeVisible()
  await a.call('DELETE', `/shares/${share.id}`)
  await a.dispose()
  await page.goto(`/notes/s/${sec}`)
  await expect(page.getByRole('heading', { name: "This notebook doesn't exist, or isn't shared with you any more" })).toBeVisible()
  await expect(page.getByRole('group', { name: 'Days' })).toHaveCount(0)
})
